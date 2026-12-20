package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"edgeai/internal/cdp"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("EDGEAI_STATE_DIR", t.TempDir())
	for _, k := range []string{"EDGE_CDP_ENDPOINT", "EDGE_USER_DATA_DIR", "EDGE_CHANNEL"} {
		t.Setenv(k, "")
	}
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if f() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestLockIsExclusive(t *testing.T) {
	isolate(t)
	a, err := tryLock(lockPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tryLock(lockPath()); err == nil {
		t.Fatal("second holder got the lock")
	}
	a.Unlock()
	b, err := tryLock(lockPath())
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	b.Unlock()
}

// Three processes' worth of nodes: one master, the others promote when it dies without stopping,
// and all leave on a graceful stop.
func TestFailoverAndGracefulStop(t *testing.T) {
	isolate(t)
	nodes := []*Node{{Version: "t", NoSpawn: true}, {Version: "t", NoSpawn: true}, {Version: "t", NoSpawn: true}}
	done := make(chan int, 3)
	for i, n := range nodes {
		i, n := i, n
		go func() { _ = n.Run(); done <- i }()
	}
	var st *State
	waitFor(t, "a master", func() bool { var err error; st, err = Find(); return err == nil })

	// kill the master the way a crash does: nothing is cleaned up, the lock just goes away
	for _, n := range nodes {
		if n.isMaster.Load() {
			n.crash()
		}
	}
	var st2 *State
	waitFor(t, "a standby to take over", func() bool {
		var err error
		st2, err = Find()
		return err == nil && st2.Port != st.Port
	})
	if _, err := os.Stat(stopMarker()); err == nil {
		t.Fatal("a crash left the graceful-stop marker")
	}

	if err := ClientFor(st2).Stop(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // the dead master's Run returns too: all three nodes end
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("a node did not leave after a graceful stop")
		}
	}
}

func TestGuard(t *testing.T) {
	m := &master{token: "secret"}
	h := m.guard(5555, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	cases := []struct {
		name, host, auth, origin string
		want                     int
	}{
		{"ok", "127.0.0.1:5555", "Bearer secret", "", 200},
		{"no token", "127.0.0.1:5555", "", "", 401},
		{"foreign host", "evil.example:5555", "Bearer secret", "", 403},
		{"web page", "127.0.0.1:5555", "Bearer secret", "https://evil.example", 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/health", nil)
		req.Host = c.host
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, rec.Code, c.want)
		}
	}
}

func TestNoProfileSelectedListsChoices(t *testing.T) {
	isolate(t)
	// Two profiles (attach and one clone): the caller has to choose.
	RememberProfile(Spec{Name: "work", Mode: ModeClone, UserDataDir: t.TempDir()})
	m := &master{live: map[string]*liveProfile{}, opening: map[string]*sync.Mutex{}}
	_, err := m.pick(RunRequest{})
	if err == nil || !contains(err.Error(), "NO PROFILE SELECTED") || !contains(err.Error(), "edge_open_profile") {
		t.Fatalf("unhelpful answer: %v", err)
	}
}

func TestOnlyProfileIsUsedWithoutSelecting(t *testing.T) {
	isolate(t)
	// Only the built-in attach profile exists: nothing to choose, so it is used (here
	// it fails to attach, because no Edge is listening, but it no longer asks to select).
	// Point the Edge folders at an empty place so the test never reaches the real Edge.
	empty := t.TempDir()
	t.Setenv("LOCALAPPDATA", empty)
	t.Setenv("HOME", empty)
	t.Setenv("USERPROFILE", empty)
	m := &master{live: map[string]*liveProfile{}, opening: map[string]*sync.Mutex{}}
	_, err := m.pick(RunRequest{})
	if err == nil || contains(err.Error(), "NO PROFILE SELECTED") || !contains(err.Error(), "attach") {
		t.Fatalf("the only profile was not used: %v", err)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool { return indexOf(s, sub) >= 0 })()
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestFromOptionsAndRegistry(t *testing.T) {
	isolate(t)
	if _, ok := FromOptions(cdp.Options{}); ok {
		t.Fatal("empty options must not select a profile")
	}
	s, ok := FromOptions(cdp.Options{UserDataDir: filepath.Join(t.TempDir(), "work")})
	if !ok || s.Mode != ModeClone || s.Name != "work" {
		t.Fatalf("bad spec %+v", s)
	}
	var r registry
	r.Remember(s)
	got, ok := r.Lookup("work")
	if !ok || got.UserDataDir != s.UserDataDir {
		t.Fatalf("registry lost the clone: %+v", got)
	}
}

// Promote: the chosen standby, not just any, becomes master; the old master stays in the group as a
// standby; the portal keeps its port and login code across the change.
func TestPromoteChosenStandby(t *testing.T) {
	isolate(t)
	nodes := []*Node{{ID: 1001, Version: "t", NoSpawn: true}, {ID: 1002, Version: "t", NoSpawn: true}, {ID: 1003, Version: "t", NoSpawn: true}}
	done := make(chan int, 3)
	for i, n := range nodes {
		i, n := i, n
		go func() { _ = n.Run(); done <- i }()
	}
	var master, target *Node
	waitFor(t, "a master", func() bool {
		for _, n := range nodes {
			if n.isMaster.Load() {
				master = n
			}
		}
		return master != nil && master.cur.Load() != nil
	})
	st1, err := Find()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n != master {
			target = n
			break
		}
	}
	if _, err := master.cur.Load().promoteNode(master.id()); err == nil {
		t.Fatal("promoting the master itself was accepted")
	}
	if _, err := master.cur.Load().promoteNode(424242); err == nil {
		t.Fatal("promoting a pid that is not a node was accepted")
	}
	if _, err := master.cur.Load().killNode(424242); err == nil {
		t.Fatal("killing a pid that is not a node was accepted")
	}
	if _, err := master.cur.Load().promoteNode(target.id()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the chosen standby to become master", func() bool { return target.isMaster.Load() && target.cur.Load() != nil })
	if master.isMaster.Load() {
		t.Fatal("the old master did not step down")
	}
	var st2 *State
	waitFor(t, "the new master to answer", func() bool {
		var e error
		st2, e = Find()
		return e == nil && st2.Token != st1.Token
	})
	if st2.Portal != st1.Portal || st2.PortalCode != st1.PortalCode {
		t.Errorf("portal address changed across the promotion: %d/%s -> %d/%s", st1.Portal, st1.PortalCode[:6], st2.Portal, st2.PortalCode[:6])
	}
	// the old master is still in the group: it ends only with the group, on a clean stop
	select {
	case <-done:
		t.Fatal("a node left although only a promote happened")
	default:
	}
	if err := ClientFor(st2).Stop(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Fatal("a node did not leave after the clean stop")
		}
	}
}
