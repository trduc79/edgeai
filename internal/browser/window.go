package browser

// Windows for owners. A view with Isolate (an MCP session, a job) does not open its
// tabs in the user's window but in one of its own, so that what it does can be told
// apart and cannot land in a window the user is working in.
//
// A window is kept alive by an "anchor" tab (about:blank) that we own: closing the last
// tab of a window would close the window, and the window is worth keeping to reuse.
// An owner takes an idle window from the pool (or a new one when none is idle) and opens
// its tabs from the anchor with window.open (CDP cannot place a tab in a given window).
// When the owner is done (a job ends) the tabs it opened are closed and the window goes
// back to the pool. A window idle for EDGEAI_WINDOW_IDLE (default 5m) is closed, but the
// last window is always kept. Only windows made here are ever closed, never the user's.
//
// Edge's tab groups are not reachable over CDP (they are an extension API), so windows
// are the grouping there is.

import (
	"fmt"
	"os"
	"sort"
	"time"
)

type winSlot struct {
	anchor string // targetId of the about:blank tab that holds the window open
	owner  string // "" = idle, in the pool
	last   time.Time
}

func windowIdle() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("EDGEAI_WINDOW_IDLE")); err == nil && d > 0 {
		return d
	}
	return 5 * time.Minute
}

func (b *Browser) liveTargets() (map[string]rawTarget, error) {
	ts, err := b.rawTargets()
	if err != nil {
		return nil, err
	}
	m := map[string]rawTarget{}
	for _, t := range ts {
		if t.Type == "page" {
			m[t.TargetID] = t
		}
	}
	return m, nil
}

// windowFor returns the anchor of the window this view opens its tabs in: the one it already
// has, else an idle one from the pool, else a new window.
func (b *Browser) windowFor() (string, error) {
	live, err := b.liveTargets()
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	if b.winOf == nil {
		b.winOf = map[string]*winSlot{}
	}
	// forget windows that were closed by hand
	kept := b.wins[:0]
	for _, w := range b.wins {
		if _, ok := live[w.anchor]; ok {
			kept = append(kept, w)
		} else if b.winOf[w.owner] == w {
			delete(b.winOf, w.owner)
		}
	}
	b.wins = kept
	if w := b.winOf[b.Owner]; w != nil {
		w.last = time.Now()
		b.mu.Unlock()
		return w.anchor, nil
	}
	for _, w := range b.wins {
		if w.owner == "" {
			w.owner, w.last = b.Owner, time.Now()
			b.winOf[b.Owner] = w
			b.mu.Unlock()
			if err := b.claim(w.anchor, "window of "+b.Owner); err != nil {
				return "", err
			}
			return w.anchor, nil
		}
	}
	b.mu.Unlock()

	var r struct {
		TargetID string `json:"targetId"`
	}
	if err := b.Call("", "Target.createTarget", map[string]any{"url": "about:blank", "newWindow": true}, &r); err != nil {
		return "", err
	}
	w := &winSlot{anchor: r.TargetID, owner: b.Owner, last: time.Now()}
	b.mu.Lock()
	b.wins = append(b.wins, w)
	b.winOf[b.Owner] = w
	if !b.janitor {
		b.janitor = true
		go b.sweepWindows()
	}
	b.mu.Unlock()
	if err := b.claim(w.anchor, "window of "+b.Owner); err != nil {
		return "", err
	}
	return w.anchor, nil
}

// createTab opens a tab: in the owner's own window when this view isolates, else in whatever
// window Edge picks. It returns the new tab's target id.
func (b *Browser) createTab(url string) (string, error) {
	if b.Isolate && b.Owner != "" {
		if anchor, err := b.windowFor(); err == nil {
			if id, err := b.openFrom(anchor, url); err == nil {
				b.mu.Lock()
				if b.opened == nil {
					b.opened = map[string][]string{}
				}
				b.opened[b.Owner] = append(b.opened[b.Owner], id)
				b.mu.Unlock()
				return id, nil
			}
		}
		// the window could not be used (closed meanwhile, popup blocked): fall back to a plain tab
	}
	var r struct {
		TargetID string `json:"targetId"`
	}
	err := b.Call("", "Target.createTarget", map[string]any{"url": url}, &r)
	return r.TargetID, err
}

// openFrom opens url in a new tab of the anchor's window and returns that tab's target id.
func (b *Browser) openFrom(anchor, url string) (string, error) {
	before, err := b.liveTargets()
	if err != nil {
		return "", err
	}
	sid, err := b.Session(anchor)
	if err != nil {
		return "", err
	}
	var js int
	if err = b.EvalIn(sid, fmt.Sprintf("(window.open(%s, '_blank'), 0)", JSArg(url)), &js); err != nil {
		return "", err
	}
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(150 * time.Millisecond) {
		now, err := b.liveTargets()
		if err != nil {
			return "", err
		}
		for id, t := range now {
			if _, was := before[id]; !was && t.OpenerID == anchor {
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("the window of %s did not open a tab (a pop-up blocker?)", b.Owner)
}

// releaseWindow ends this view's use of its window. A holding view (a job) closes the tabs it
// opened and returns the window to the pool; a session just lets go of it.
func (b *Browser) releaseWindow() {
	b.mu.Lock()
	w := b.winOf[b.Owner]
	delete(b.winOf, b.Owner)
	opened := b.opened[b.Owner]
	delete(b.opened, b.Owner)
	if w != nil {
		w.owner, w.last = "", time.Now()
	}
	b.mu.Unlock()
	if !b.Hold {
		return
	}
	for _, id := range opened {
		_ = b.Call("", "Target.closeTarget", map[string]any{"targetId": id}, nil)
		b.leases.release(tabKey(id), b.Owner)
	}
}

// sweepWindows closes pool windows that have been idle too long, keeping at least one.
func (b *Browser) sweepWindows() {
	for {
		time.Sleep(30 * time.Second)
		b.mu.Lock()
		if b.closed {
			b.janitor = false
			b.mu.Unlock()
			return
		}
		idle := windowIdle()
		var old []*winSlot
		for _, w := range b.wins {
			if w.owner == "" && time.Since(w.last) > idle {
				old = append(old, w)
			}
		}
		sort.Slice(old, func(i, j int) bool { return old[i].last.Before(old[j].last) })
		var drop []*winSlot
		for _, w := range old {
			if len(b.wins)-len(drop) <= 1 {
				break // keep one window open
			}
			drop = append(drop, w)
		}
		if len(drop) > 0 {
			kept := b.wins[:0]
			for _, w := range b.wins {
				gone := false
				for _, d := range drop {
					gone = gone || d == w
				}
				if !gone {
					kept = append(kept, w)
				}
			}
			b.wins = kept
		}
		b.mu.Unlock()
		for _, w := range drop {
			_ = b.Call("", "Target.closeTarget", map[string]any{"targetId": w.anchor}, nil)
		}
	}
}
