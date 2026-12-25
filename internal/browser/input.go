package browser

import (
	"time"
)

// Helpers shared by the app packages (outlook, teams, powerbi).

// mouseButtons maps a CDP button name to its Input.dispatchMouseEvent "buttons" bit.
var mouseButtons = map[string]int{"left": 1, "right": 2}

// Mouse sends a real (trusted) mouse move and, when button is set, a click.
func (b *Browser) Mouse(sid string, x, y float64, button string) error {
	return b.MouseWith(sid, x, y, button, 0)
}

// MouseWith is Mouse with keyboard modifiers held (CDP bits: 1 Alt, 2 Ctrl, 4 Meta, 8 Shift),
// e.g. a Ctrl+click to add an item to a Power BI slicer selection.
func (b *Browser) MouseWith(sid string, x, y float64, button string, mods int) error {
	evs := []map[string]any{{"type": "mouseMoved", "x": x, "y": y, "modifiers": mods}}
	if button != "" {
		evs = append(evs,
			map[string]any{"type": "mousePressed", "x": x, "y": y, "button": button, "buttons": mouseButtons[button], "clickCount": 1, "modifiers": mods},
			map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": button, "clickCount": 1, "modifiers": mods})
	}
	for _, ev := range evs {
		if err := b.CallWatch(sid, "Input.dispatchMouseEvent", ev, nil); err != nil {
			return err
		}
	}
	return nil
}

// SetPump marks a session's page as hidden, so Tick forces frames while waiting
// (Teams' updates stall in a covered window otherwise).
func (b *Browser) SetPump(sid string, on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pump == nil {
		b.pump = map[string]bool{}
	}
	b.pump[sid] = on
}

// Tick waits d. For a hidden page it meanwhile forces rendering: a screenshot
// makes Edge produce a frame (running requestAnimationFrame and pending
// renders) even for a covered window. A 1x1 clip keeps that cheap.
func (b *Browser) Tick(sid string, d time.Duration) {
	b.mu.Lock()
	on := b.pump[sid]
	b.mu.Unlock()
	if !on {
		time.Sleep(d)
		return
	}
	var visibility string
	if b.EvalIn(sid, "document.visibilityState", &visibility) == nil && visibility == "visible" {
		time.Sleep(d)
		return
	}
	end := time.Now().Add(d)
	shot := map[string]any{"format": "jpeg", "quality": 1, "clip": map[string]any{"x": 0, "y": 0, "width": 1, "height": 1, "scale": 1}}
	for {
		_ = b.CallT(sid, "Page.captureScreenshot", shot, nil, 3*time.Second)
		left := time.Until(end)
		if left <= 0 {
			return
		}
		time.Sleep(min(left, 100*time.Millisecond))
	}
}

// IDOf returns the target id of an attached session.
func (b *Browser) IDOf(sid string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	for t, s := range b.sessions {
		if s == sid {
			return t
		}
	}
	return ""
}

// Visible brings a tab to the front. Teams does not render chat
// switches or older history while its page is hidden (a background tab, a
// minimized window, or a window covered by others), so this restores a
// minimized window and reports when the page still is not visible.
func (b *Browser) Visible(sid, id string) error {
	visible := func() bool {
		var v string
		return b.EvalIn(sid, "document.visibilityState", &v) == nil && v == "visible"
	}
	if visible() {
		return nil
	}
	_ = b.Call("", "Target.activateTarget", map[string]any{"targetId": id}, nil)
	_ = b.Call(sid, "Page.bringToFront", nil, nil)
	var w struct {
		WindowID int `json:"windowId"`
		Bounds   struct {
			WindowState string `json:"windowState"`
		} `json:"bounds"`
	}
	if b.Call("", "Browser.getWindowForTarget", map[string]any{"targetId": id}, &w) == nil && w.Bounds.WindowState == "minimized" {
		_ = b.Call("", "Browser.setWindowBounds", map[string]any{"windowId": w.WindowID, "bounds": map[string]any{"windowState": "normal"}}, nil)
		_ = b.Call(sid, "Page.bringToFront", nil, nil)
	}
	for i := 0; i < 10; i++ {
		if visible() {
			b.SetPump(sid, false)
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Still hidden: the window is covered by others (Windows does not let a
	// background process raise it). Edge then renders no frames, so Teams'
	// updates stall. Waits pump frames instead (see Tick).
	b.SetPump(sid, true)
	return nil
}
