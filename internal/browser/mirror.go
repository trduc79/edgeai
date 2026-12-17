package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"edgeai/internal/cdp"
)

// Live view of a tab (the portal's Screen panel).
//
// Page.captureScreenshot is no good for this: it waits for the browser to paint a new frame, so on a
// page that is not changing it stalls (every other call timed out), and the only cure, activating the
// tab, would switch tabs and raise the window while someone is working. Page.startScreencast is made
// for it: the browser pushes a frame when the page changes, we keep the newest, and a request just
// returns it. The screencast runs only while frames are being asked for (it stops 8 s after the last
// request), and it never activates a tab.

const (
	castIdle  = 8 * time.Second // stop the screencast after this long without a request
	castFirst = 4 * time.Second // how long to wait for the first frame of a screencast
)

type screencast struct {
	mu      sync.Mutex
	running bool
	conn    *cdp.Conn
	sid     string
	quality int
	width   int
	frame   []byte
	at      time.Time
	seq     uint64        // counts frames, never reset: a streaming viewer asks for "newer than N"
	changed chan struct{} // closed (and replaced) when a frame arrives or the run ends; wakes streaming viewers
	ready   chan struct{} // closed by the first frame of this run
	lastReq time.Time
	unsub   func()
}

// stopLocked ends the run (the caller holds mu).
func (sc *screencast) stopLocked() {
	if !sc.running {
		return
	}
	sc.running = false
	sc.bumpLocked()
	if sc.unsub != nil {
		sc.unsub()
		sc.unsub = nil
	}
	conn, sid := sc.conn, sc.sid
	select {
	case <-conn.Done():
	default:
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = conn.Call(ctx, sid, "Page.stopScreencast", nil, nil)
		}()
	}
}

// bumpLocked wakes everyone waiting for the next frame (the caller holds mu).
func (sc *screencast) bumpLocked() {
	if sc.changed != nil {
		close(sc.changed)
	}
	sc.changed = make(chan struct{})
}

// Mirror returns the newest JPEG frame of a tab and when the page last changed (a page that is not
// changing keeps its last frame), starting a screencast for the tab if none runs. quality is 1-100,
// maxWidth caps the frame width in pixels (0 = as is).
func (b *Browser) Mirror(tab string, quality, maxWidth int) ([]byte, time.Time, error) {
	sc, err := b.cast(tab, quality, maxWidth)
	if err != nil {
		return nil, time.Time{}, err
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.frame == nil {
		return nil, time.Time{}, errors.New("no frame yet")
	}
	return sc.frame, sc.at, nil
}

// MirrorNext is Mirror for a streaming viewer: it returns the newest frame once it is newer than
// after (a seq from an earlier call; 0 asks for whatever is there), or ok=false after wait with no new
// frame (the page is not changing; at is still when it last did). Calling it in a loop keeps the
// screencast alive and costs nothing while the page is still.
func (b *Browser) MirrorNext(tab string, quality, maxWidth int, after uint64, wait time.Duration) (jpg []byte, at time.Time, seq uint64, ok bool, err error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		sc, err := b.cast(tab, quality, maxWidth)
		if err != nil {
			return nil, time.Time{}, after, false, err
		}
		sc.mu.Lock()
		if sc.frame != nil && sc.seq > after {
			jpg, at, seq = sc.frame, sc.at, sc.seq
			sc.mu.Unlock()
			return jpg, at, seq, true, nil
		}
		if sc.changed == nil {
			sc.changed = make(chan struct{})
		}
		ch, quiet, conn := sc.changed, sc.at, sc.conn
		sc.mu.Unlock()
		select {
		case <-ch: // a frame, or the run ended (cast starts a new one)
		case <-deadline.C:
			return nil, quiet, after, false, nil
		case <-conn.Done():
			return nil, time.Time{}, after, false, errors.New("the browser connection closed")
		}
	}
}

// cast returns the tab's running screencast with a first frame, starting it if needed.
func (b *Browser) cast(tab string, quality, maxWidth int) (*screencast, error) {
	sid, tid, err := b.On(tab)
	if err != nil {
		return nil, err
	}
	conn, err := b.Connect()
	if err != nil {
		return nil, err
	}
	if quality <= 0 || quality > 100 {
		quality = 50
	}
	b.keepAwake(sid)
	v, _ := b.casts.LoadOrStore(tid, &screencast{})
	sc := v.(*screencast)

	sc.mu.Lock()
	sc.lastReq = time.Now()
	if sc.running && (sc.conn != conn || sc.sid != sid || sc.quality != quality || sc.width != maxWidth) {
		sc.stopLocked() // another connection, session or setting: start over so no frame of the old one is served
	}
	if !sc.running {
		sc.running, sc.conn, sc.sid, sc.quality, sc.width = true, conn, sid, quality, maxWidth
		sc.frame, sc.at, sc.ready = nil, time.Time{}, make(chan struct{})
		var once sync.Once
		ready := sc.ready
		sc.unsub = conn.Subscribe(func(ev cdp.Event) {
			if ev.Method != "Page.screencastFrame" || ev.SessionID != sid {
				return
			}
			var p struct {
				Data      string `json:"data"`
				SessionID int    `json:"sessionId"`
			}
			if json.Unmarshal(ev.Params, &p) != nil {
				return
			}
			go func() { // the browser sends no further frame until this one is acknowledged
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = conn.Call(ctx, sid, "Page.screencastFrameAck", map[string]any{"sessionId": p.SessionID}, nil)
			}()
			jpg, err := base64.StdEncoding.DecodeString(p.Data)
			if err != nil {
				return
			}
			sc.mu.Lock()
			if sc.ready == ready { // still the run this handler belongs to
				sc.frame, sc.at = jpg, time.Now()
				sc.seq++
				sc.bumpLocked()
			}
			sc.mu.Unlock()
			once.Do(func() { close(ready) })
		})
		params := map[string]any{"format": "jpeg", "quality": quality, "everyNthFrame": 1}
		if maxWidth > 0 {
			params["maxWidth"] = maxWidth
		}
		sc.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := conn.Call(ctx, sid, "Page.startScreencast", params, nil)
		if err != nil && strings.Contains(err.Error(), "already active") {
			// the asynchronous stop of the previous run has not reached the browser yet: finish it, then start
			_ = conn.Call(ctx, sid, "Page.stopScreencast", nil, nil)
			err = conn.Call(ctx, sid, "Page.startScreencast", params, nil)
		}
		cancel()
		sc.mu.Lock()
		if err != nil {
			sc.stopLocked()
			sc.mu.Unlock()
			return nil, err
		}
		go b.castJanitor(sc)
	}
	ready := sc.ready
	sc.mu.Unlock()

	if ready != nil {
		select {
		case <-ready:
		case <-time.After(castFirst):
			return nil, errors.New("no frame: the browser paints nothing for this tab (it is probably hidden behind another tab or the window is minimized; select the tab in the browser)")
		case <-conn.Done():
			return nil, errors.New("the browser connection closed")
		}
	}
	return sc, nil
}

// castJanitor stops an idle screencast, or one whose connection ended.
func (b *Browser) castJanitor(sc *screencast) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		sc.mu.Lock()
		if !sc.running {
			sc.mu.Unlock()
			return
		}
		dead := false
		select {
		case <-sc.conn.Done():
			dead = true
		default:
		}
		if dead || time.Since(sc.lastReq) > castIdle {
			sc.stopLocked()
			sc.mu.Unlock()
			return
		}
		sc.mu.Unlock()
	}
}

// keepAwake makes a tab that is being watched or remote-controlled render even when its window is
// minimized or covered. Edge then reports the page as hidden and paints no frames: the screencast goes
// silent and an input event (a wheel turn, a click) is never handled, because the renderer only handles
// input when it produces a frame. Focus emulation makes the page count as visible and focused without
// restoring or raising the window. It is per session and kept for the session's life.
func (b *Browser) keepAwake(sid string) {
	b.mu.Lock()
	if b.awake == nil {
		b.awake = map[string]bool{}
	}
	done := b.awake[sid]
	b.awake[sid] = true
	b.mu.Unlock()
	if done {
		return
	}
	if err := b.Call(sid, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, nil); err != nil {
		b.mu.Lock()
		delete(b.awake, sid) // try again on the next request
		b.mu.Unlock()
	}
}
