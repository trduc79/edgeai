package browser

import "unicode/utf8"

// Helpers for the WebDriver Actions API: single key and mouse events, sent to one page, with the modifier
// state the caller tracks.

// modifierDefs are the keys that hold a modifier while they are down, with their CDP modifier bit.
var modifierDefs = map[string]struct {
	key, code string
	vk, bit   int
}{
	"Alt":     {"Alt", "AltLeft", 18, 1},
	"Control": {"Control", "ControlLeft", 17, 2},
	"Meta":    {"Meta", "MetaLeft", 91, 4},
	"Shift":   {"Shift", "ShiftLeft", 16, 8},
}

// ModifierBit returns the CDP modifier bit (Alt 1, Control 2, Meta 4, Shift 8) of a modifier key name, or 0.
func ModifierBit(key string) int { return modifierDefs[key].bit }

// KeyEvent sends one key-down or key-up to a page. key is a key name ("Enter", "ArrowLeft", "Shift") or a
// single character; mods are the CDP modifier bits held now (including this key when it goes down).
func (b *Browser) KeyEvent(sid, key string, down bool, mods int) error {
	if m, ok := modifierDefs[key]; ok {
		typ := "keyUp"
		if down {
			typ = "rawKeyDown"
		}
		return b.CallWatch(sid, "Input.dispatchKeyEvent", map[string]any{
			"type": typ, "key": m.key, "code": m.code, "windowsVirtualKeyCode": m.vk, "modifiers": mods,
		}, nil)
	}
	k := keyInfo(key)
	if k.text == "" && k.vk == 0 && utf8.RuneCountInString(key) == 1 {
		// a printable character without a key code (é, ü, emoji): insert it as text on key down
		if !down {
			return nil
		}
		return b.CallWatch(sid, "Input.insertText", map[string]any{"text": key}, nil)
	}
	ev := map[string]any{"key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods}
	if !down {
		ev["type"] = "keyUp"
	} else if k.text != "" && mods&^8 == 0 {
		ev["type"], ev["text"] = "keyDown", k.text
	} else {
		ev["type"] = "rawKeyDown"
	}
	return b.CallWatch(sid, "Input.dispatchKeyEvent", ev, nil)
}

// PointerEvent sends one mouse event: typ is "mouseMoved", "mousePressed" or "mouseReleased". button is ""
// for a move, otherwise "left", "middle" or "right"; buttons is the CDP bit mask of buttons held now.
func (b *Browser) PointerEvent(sid, typ string, x, y float64, button string, buttons, clickCount, mods int) error {
	ev := map[string]any{"type": typ, "x": x, "y": y, "buttons": buttons, "modifiers": mods}
	if button != "" {
		ev["button"] = button
		ev["clickCount"] = clickCount
	}
	return b.CallWatch(sid, "Input.dispatchMouseEvent", ev, nil)
}

// Wheel scrolls at a viewport point by dx, dy CSS pixels.
func (b *Browser) Wheel(sid string, x, y, dx, dy float64, mods int) error {
	return b.CallWatch(sid, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseWheel", "x": x, "y": y, "deltaX": dx, "deltaY": dy, "modifiers": mods,
	}, nil)
}
