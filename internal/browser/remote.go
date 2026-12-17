package browser

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Remote control of a tab from the portal's Screen panel: a click, wheel turn or key typed on the live
// image is replayed in the page as trusted input. Positions arrive as fractions (0-1) of the image, so
// they do not depend on the size the frame was scaled to; the viewport size in CSS pixels turns them
// into page coordinates.

// RemoteInput is one input event.
type RemoteInput struct {
	Kind   string  `json:"kind"`   // click | move | wheel | key | text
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
	if err := b.EvalIn(sid, "({W: innerWidth, H: innerHeight})", &vp); err != nil || vp.W <= 0 || vp.H <= 0 {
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
	case "click":
		n := ev.Clicks
		if n < 1 || n > 2 {
			n = 1
		}
		bits := map[string]int{"left": 1, "right": 2, "middle": 4}[btn]
		for _, e := range []map[string]any{
			{"type": "mouseMoved", "x": x, "y": y, "modifiers": ev.Mods},
			{"type": "mousePressed", "x": x, "y": y, "button": btn, "buttons": bits, "clickCount": n, "modifiers": ev.Mods},
			{"type": "mouseReleased", "x": x, "y": y, "button": btn, "clickCount": n, "modifiers": ev.Mods},
		} {
			if err := b.CallWatch(sid, "Input.dispatchMouseEvent", e, nil); err != nil && !errors.Is(err, errDialogOpened) {
				return "", err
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
