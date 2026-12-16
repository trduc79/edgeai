package browser

// Leases: who may drive a tab, and how many slow jobs may run at once.
//
// Several things share one Edge: the user, several MCP sessions (each a separate
// process, or all going through one `edgeai serve`), and background jobs inside a
// session. Two of them driving the same tab would click over each other, so a tab
// is leased: exactly one owner at a time. A lease is a small file in the state
// directory (so it works across processes), renewed by a heartbeat while its
// holder lives and ignored once it is stale (the holder crashed).
//
//	tab-<targetId>.json   the owner of a tab; every attach to the tab checks it
//	slot-<n>.json         one of the N concurrent-job slots (see TrySlot)
//
// The owner is a name: "" for a plain CLI call (which never takes leases but
// respects them), "mcp-<pid>-<id>" for an MCP session, "mcp-...-/j3" for its job 3.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	leaseStale = 45 * time.Second // a lease whose heartbeat is older than this is dead
	leaseBeat  = 10 * time.Second
)

// StateDir is the folder every edgeai of the user shares (orchestrator, profiles, leases, caches):
// EDGEAI_STATE_DIR, else ~/.edgeai.
func StateDir() string {
	if d := os.Getenv("EDGEAI_STATE_DIR"); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".edgeai")
	}
	return filepath.Join(os.TempDir(), "edgeai")
}

// MigrateLegacyState moves the Power BI cache from the old %LOCALAPPDATA%\edgeai folder to StateDir,
// once, so reads that took minutes are not lost. Sessions and leases there were transient and are left.
func MigrateLegacyState() {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" || os.Getenv("EDGEAI_STATE_DIR") != "" {
		return
	}
	old, dst := filepath.Join(local, "edgeai", "cache"), filepath.Join(StateDir(), "cache")
	if _, err := os.Stat(old); err != nil {
		return
	}
	if _, err := os.Stat(dst); err == nil {
		return
	}
	if os.MkdirAll(StateDir(), 0o700) == nil {
		_ = os.Rename(old, dst)
	}
}

func leaseDir() string { return filepath.Join(StateDir(), "leases") }

var unsafeKey = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func leaseFile(key string) string {
	return filepath.Join(leaseDir(), unsafeKey.ReplaceAllString(key, "_")+".json")
}

// LeaseInfo is one lease file.
type LeaseInfo struct {
	Key   string    `json:"key"`
	Owner string    `json:"owner"`
	Label string    `json:"label,omitempty"` // what the owner is doing
	PID   int       `json:"pid"`
	Since time.Time `json:"since"`
	Beat  time.Time `json:"beat"`
}

func (l LeaseInfo) String() string {
	s := l.Owner
	if l.Label != "" {
		s += " (" + l.Label + ", " + time.Since(l.Since).Round(time.Second).String() + ")"
	}
	return s
}

func readLease(p string) *LeaseInfo {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var li LeaseInfo
	if json.Unmarshal(b, &li) != nil || time.Since(li.Beat) > leaseStale {
		return nil
	}
	return &li
}

func writeLease(p string, li LeaseInfo) error {
	b, _ := json.Marshal(li)
	tmp := fmt.Sprintf("%s.%d.tmp", p, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ActiveLeases lists the live leases by key (stale files are removed on the way).
func ActiveLeases() map[string]LeaseInfo {
	out := map[string]LeaseInfo{}
	ents, err := os.ReadDir(leaseDir())
	if err != nil {
		return out
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(leaseDir(), e.Name())
		if li := readLease(p); li != nil {
			out[li.Key] = *li
		} else if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > leaseStale {
			_ = os.Remove(p)
		}
	}
	return out
}

// leaseBook is what this process holds, and the heartbeat that keeps it alive.
type leaseBook struct {
	mu      sync.Mutex
	held    map[string]LeaseInfo
	beating bool
}

// acquire takes key for owner. If someone else holds it, that lease is returned
// (and nothing is taken). Taking it again as the same owner just refreshes it.
func (lb *leaseBook) acquire(key, owner, label string) (holder *LeaseInfo, err error) {
	p := leaseFile(key)
	if err = os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	now := time.Now()
	li := LeaseInfo{Key: key, Owner: owner, Label: label, PID: os.Getpid(), Since: now, Beat: now}
	for try := 0; try < 4; try++ {
		// Create the file complete or not at all: write a temp file, then hard-link it into place
		// (the link fails if the lease exists), so nobody ever reads a half-written lease.
		tmp := fmt.Sprintf("%s.%d.new", p, os.Getpid())
		b, _ := json.Marshal(li)
		if err = os.WriteFile(tmp, b, 0o600); err != nil {
			return nil, err
		}
		err = os.Link(tmp, p)
		_ = os.Remove(tmp)
		if err == nil {
			lb.note(li)
			return nil, nil
		}
		cur := readLease(p)
		switch {
		case cur == nil: // stale or unreadable: take it over
			_ = os.Remove(p)
		case cur.Owner == owner: // ours: refresh
			li.Since = cur.Since
			if err = writeLease(p, li); err != nil {
				return nil, err
			}
			lb.note(li)
			return nil, nil
		default:
			return cur, nil
		}
	}
	return nil, errors.New("could not take the lease " + key)
}

func (lb *leaseBook) note(li LeaseInfo) {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	if lb.held == nil {
		lb.held = map[string]LeaseInfo{}
	}
	lb.held[li.Key] = li
	if !lb.beating {
		lb.beating = true
		go lb.beat()
	}
}

// beat renews everything held, until nothing is held.
func (lb *leaseBook) beat() {
	for {
		time.Sleep(leaseBeat)
		lb.mu.Lock()
		if len(lb.held) == 0 {
			lb.beating = false
			lb.mu.Unlock()
			return
		}
		for k, li := range lb.held {
			if cur := readLease(leaseFile(k)); cur != nil && cur.Owner != li.Owner {
				delete(lb.held, k) // someone took it over (we were too slow): it is not ours any more
				continue
			}
			li.Beat = time.Now()
			lb.held[k] = li
			_ = writeLease(leaseFile(k), li)
		}
		lb.mu.Unlock()
	}
}

// release gives key back if owner holds it.
func (lb *leaseBook) release(key, owner string) {
	lb.mu.Lock()
	li, ok := lb.held[key]
	if ok && li.Owner == owner {
		delete(lb.held, key)
	}
	lb.mu.Unlock()
	if cur := readLease(leaseFile(key)); cur != nil && cur.Owner == owner {
		_ = os.Remove(leaseFile(key))
	}
}

// releaseOwner gives back everything owner holds in this process.
func (lb *leaseBook) releaseOwner(owner string) {
	lb.mu.Lock()
	var keys []string
	for k, li := range lb.held {
		if li.Owner == owner {
			keys = append(keys, k)
		}
	}
	lb.mu.Unlock()
	for _, k := range keys {
		lb.release(k, owner)
	}
}

func (lb *leaseBook) releaseAll() {
	lb.mu.Lock()
	var all []LeaseInfo
	for _, li := range lb.held {
		all = append(all, li)
	}
	lb.mu.Unlock()
	for _, li := range all {
		lb.release(li.Key, li.Owner)
	}
}

// --- tabs ---------------------------------------------------------------------

func tabKey(targetID string) string { return "tab-" + targetID }

func busyErr(targetID string, li *LeaseInfo) error {
	return fmt.Errorf("tab %s is in use by %s: wait for it to finish (a background job: powerbi_job), or use another tab", ShortID(targetID), li)
}

// claim leases a tab to this view's owner (an error if another owner has it).
func (b *Browser) claim(targetID, label string) error {
	if b.Owner == "" {
		return nil
	}
	h, err := b.leases.acquire(tabKey(targetID), b.Owner, label)
	if err != nil {
		return err
	}
	if h != nil {
		return busyErr(targetID, h)
	}
	return nil
}

// checkTab runs before every attach to a tab. A holding view (a job) takes the tab's lease; any
// other view only checks that nobody else has it.
func (b *Browser) checkTab(targetID string) error {
	if b.Hold && b.Owner != "" {
		return b.claim(targetID, b.Label)
	}
	if li := readLease(leaseFile(tabKey(targetID))); li != nil && li.Owner != b.Owner {
		return busyErr(targetID, li)
	}
	return nil
}

// ReleaseAll gives back everything this view's owner holds: its tab leases, and its window.
func (b *Browser) ReleaseAll() {
	if b.Owner == "" {
		return
	}
	b.releaseWindow()
	b.leases.releaseOwner(b.Owner)
}

// --- job slots ------------------------------------------------------------------

var slotBook leaseBook

// TrySlot takes one of max concurrent-job slots, shared by every process of this user. ok is false
// when all are taken; busy then says how many are in use.
func TrySlot(max int, owner, label string) (release func(), ok bool, busy int) {
	if max < 1 {
		max = 1
	}
	for n := 1; n <= max; n++ {
		key := fmt.Sprintf("slot-%d", n)
		if h, err := slotBook.acquire(key, owner, label); err == nil && h == nil {
			return func() { slotBook.release(key, owner) }, true, 0
		}
	}
	for k := range ActiveLeases() {
		if strings.HasPrefix(k, "slot-") {
			busy++
		}
	}
	return nil, false, busy
}
