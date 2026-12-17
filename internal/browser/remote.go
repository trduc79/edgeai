package browser

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Remote control of a tab from the portal's Screen panel: a click, wheel turn or key typed on the live
// image is replayed in the page as trusted input. Positions arrive as fractions (0-1) of the image, so
// they do not depend on the size the frame was scaled to; the viewport size in CSS pixels turns them
// into page coordinates.

// RemoteInput is one input event.
type RemoteInput struct {
	Kind   string  `json:"kind"`   // click | down | drag | up | move | wheel | key | text
	X      float64 `json:"x"`      // 0-1 across the image
	Y      float64 `json:"y"`      // 0-1 down the image
	Button string  `json:"button"` // left (default) | right | middle
	Clicks int     `json:"clicks"` // 1 click, 2 double click
	DY     float64 `json:"dy"`     // wheel: CSS pixels, positive scrolls down
	DX     float64 `json:"dx"`
	Key    string  `json:"key"` // key: a key or chord such as "a", "Enter", "Control+A"
	Text   string  `json:"text"` // text: inserted as typed text (paste, accents, IME)
	Mods   int     `json:"mods"`
}

// Remote replays ev in a tab and returns a short description of what it did.
func (b *Browser) Remote(tab string, ev RemoteInput) (string, error) {
	sid, _, err := b.On(tab)
	if err != nil {
		return "", err
	}
	b.keepAwake(sid)
	if ev.Kind == "text" {
		if ev.Text == "" || len(ev.Text) > 32000 {
			return "", errors.New("no text, or too long")
		}
		return fmt.Sprintf("text (%d chars)", len([]rune(ev.Text))), b.CallWatch(sid, "Input.insertText", map[string]any{"text": ev.Text}, nil)
	}
	if ev.Kind == "key" {
		return "key " + ev.Key, b.remoteKey(sid, ev.Key)
	}
	if ev.X < 0 || ev.X > 1 || ev.Y < 0 || ev.Y > 1 || math.IsNaN(ev.X) || math.IsNaN(ev.Y) {
		return "", errors.New("position outside the screen")
	}
	var vp struct{ W, H float64 }
	if err := b.EvalIn(sid, fsWatchJS, &vp); err != nil || vp.W <= 0 || vp.H <= 0 {
		return "", fmt.Errorf("cannot read the page size: %v", err)
	}
	x, y := ev.X*vp.W, ev.Y*vp.H
	btn := ev.Button
	if btn != "right" && btn != "middle" {
		btn = "left"
	}
	switch ev.Kind {
	case "move":
		return "", b.CallWatch(sid, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y, "modifiers": ev.Mods}, nil)
	case "wheel":
		dy, dx := clampDelta(ev.DY), clampDelta(ev.DX)
		return fmt.Sprintf("wheel %.0f", dy), b.Call(sid, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseWheel", "x": x, "y": y, "deltaX": dx, "deltaY": dy, "modifiers": ev.Mods}, nil)
	case "down": // left button pressed, held: the start of a drag (text selection)
		return "", b.CallWatch(sid, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1, "modifiers": ev.Mods}, nil)
	case "drag": // pointer moved with the left button held
		return "", b.CallWatch(sid, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y, "button": "left", "buttons": 1, "modifiers": ev.Mods}, nil)
	case "up":
		return "", b.CallWatch(sid, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1, "modifiers": ev.Mods}, nil)
	case "click":
		n := ev.Clicks
		if n < 1 || n > 3 {
			n = 1
		}
		bits := map[string]int{"left": 1, "right": 2, "middle": 4}[btn]
		press := func() error {
			for _, e := range []map[string]any{
				{"type": "mouseMoved", "x": x, "y": y, "modifiers": ev.Mods},
				{"type": "mousePressed", "x": x, "y": y, "button": btn, "buttons": bits, "clickCount": n, "modifiers": ev.Mods},
				{"type": "mouseReleased", "x": x, "y": y, "button": btn, "clickCount": n, "modifiers": ev.Mods},
			} {
				if err := b.CallWatch(sid, "Input.dispatchMouseEvent", e, nil); err != nil && !errors.Is(err, errDialogOpened) {
					return err
				}
			}
			return nil
		}
		if err := press(); err != nil {
			return "", err
		}
		if btn == "left" {
			// A page may only go fullscreen while its window is in the foreground. If this click asked for that and
			// was refused, bring the window forward (only then: it raises the real window) and click again.
			time.Sleep(60 * time.Millisecond)
			var refused bool
			if b.EvalIn(sid, "(()=>{const r=!!window.__eaiFsErr;window.__eaiFsErr=0;return r})()", &refused) == nil && refused {
				id, _, _ := b.On(tab)
				_ = b.Call("", "Target.activateTarget", map[string]any{"targetId": id}, nil)
				_ = b.Call(sid, "Page.bringToFront", nil, nil)
				time.Sleep(300 * time.Millisecond)
				if err := press(); err != nil {
					return "", err
				}
			}
		}
		return fmt.Sprintf("%s click at %.0f,%.0f", btn, x, y), nil
	}
	return "", fmt.Errorf("unknown input kind %q", ev.Kind)
}

func clampDelta(d float64) float64 {
	if math.IsNaN(d) {
		return 0
	}
	return math.Max(-3000, math.Min(3000, d))
}

// remoteKey types one printable character as text, or presses a named key or chord.
func (b *Browser) remoteKey(sid, key string) error {
	if key == "" {
		return errors.New("no key")
	}
	if r := []rune(key); len(r) == 1 && !strings.ContainsAny(key, "+") || key == "+" {
		// a printable character (the shift state is already in the character itself)
		k := keyInfo(key)
		down := map[string]any{"type": "keyDown", "key": key, "code": k.code, "windowsVirtualKeyCode": k.vk, "text": key}
		if err := b.CallWatch(sid, "Input.dispatchKeyEvent", down, nil); err != nil && !errors.Is(err, errDialogOpened) {
			return err
		}
		return b.CallWatch(sid, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": key, "code": k.code, "windowsVirtualKeyCode": k.vk}, nil)
	}
	err := b.PressOn(sid, key)
	if errors.Is(err, errDialogOpened) {
		return nil
	}
	return err
}

// ctxJS watches right clicks in the page. It runs after the page's own handlers (bubble phase on window): when the
// page did not handle the click itself, it cancels the browser's native context menu (which opens in the real Edge
// window, cannot be seen on the live picture and swallows the next click) and records what was under the pointer,
// so the portal can show its own menu.
const ctxJS = `(()=>{const w=window;if(!w.__eaiCtxOn){w.__eaiCtxOn=1;
 w.addEventListener('contextmenu',e=>{const h=e.defaultPrevented,t=e.target,a=t&&t.closest?t.closest('a[href]'):null,im=t&&t.closest?t.closest('img[src]'):null;
  if(!h)e.preventDefault();
  w.__eaiCtx={handled:h,link:a?a.href:'',image:im?im.currentSrc||im.src:'',text:String(getSelection()||'').slice(0,4000),editable:!!(t&&(t.isContentEditable||/^(INPUT|TEXTAREA)$/.test(t.tagName)))}},false)}
 w.__eaiCtx=null;return 1})()`

// RemoteWithContext is Remote; for a right click it also returns what the page had under the pointer (see ctxJS),
// or nil if the page could not tell.
func (b *Browser) RemoteWithContext(tab string, ev RemoteInput) (string, map[string]any, error) {
	if ev.Kind != "click" || ev.Button != "right" {
		what, err := b.Remote(tab, ev)
		return what, nil, err
	}
	sid, _, err := b.On(tab)
	if err != nil {
		return "", nil, err
	}
	_ = b.evalT(sid, ctxJS, nil, 3*time.Second)
	what, err := b.Remote(tab, ev)
	var c map[string]any
	if err == nil {
		_ = b.evalT(sid, "window.__eaiCtx", &c, 3*time.Second)
	}
	return what, c, err
}

// fsWatchJS reports the viewport size and remembers when the page's fullscreen request was refused (see Remote).
const fsWatchJS = `(()=>{const w=window;if(!w.__eaiFsOn){w.__eaiFsOn=1;document.addEventListener('fullscreenerror',()=>{w.__eaiFsErr=1},true)}return {W:innerWidth,H:innerHeight}})()`

// IsDialogOpened reports whether err only says that a JS dialog (alert, confirm, prompt) opened during the call.
func IsDialogOpened(err error) bool { return errors.Is(err, errDialogOpened) }

// ClickAt clicks the viewport point (x, y) of a tab with a real mouse click, then waits for what the click set off
// (a navigation, a new tab) like Click does.
func (b *Browser) ClickAt(tab string, x, y float64) (*Feedback, error) {
	return b.observe("click", tab, func(sid, _ string) (string, error) {
		b.keepAwake(sid)
		for _, e := range []map[string]any{
			{"type": "mouseMoved", "x": x, "y": y},
			{"type": "mousePressed", "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1},
			{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1},
		} {
			if err := b.CallWatch(sid, "Input.dispatchMouseEvent", e, nil); err != nil {
				if errors.Is(err, errDialogOpened) {
					return "clicked (it opened a dialog)", nil
				}
				return "", err
			}
		}
		return "clicked", nil
	})
}
