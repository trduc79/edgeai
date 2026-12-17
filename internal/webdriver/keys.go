package webdriver

import (
	"strings"

	"edgeai/internal/browser"
)

// Selenium's special keys are private-use code points inside the text of send_keys.
var specialKeys = map[rune]string{
	0xE003: "Backspace", 0xE004: "Tab", 0xE006: "Enter", 0xE007: "Enter", 0xE00C: "Escape", 0xE00D: "Space",
	0xE00E: "PageUp", 0xE00F: "PageDown", 0xE010: "End", 0xE011: "Home", 0xE012: "ArrowLeft", 0xE013: "ArrowUp",
	0xE014: "ArrowRight", 0xE015: "ArrowDown", 0xE017: "Delete",
}

var modifierKeys = map[rune]string{0xE008: "Shift", 0xE009: "Control", 0xE00A: "Alt", 0xE03D: "Meta"}

// typeKeys sends text to the focused element: plain characters as typed text (so any language, emoji and
// paste-like input work), special keys as key presses, and a character typed while Control, Alt or Meta is
// held as a chord ("Control+a"). The modifiers stay held until the NULL key (U+E000) or the end, as in
// WebDriver.
func typeKeys(b *browser.Browser, sid, text string) error {
	var buf strings.Builder
	var held []string
	flush := func() error {
		if buf.Len() == 0 {
			return nil
		}
		t := buf.String()
		buf.Reset()
		err := b.CallWatch(sid, "Input.insertText", map[string]any{"text": t}, nil)
		if browser.IsDialogOpened(err) {
			return nil
		}
		return err
	}
	press := func(key string) error {
		err := b.PressOn(sid, strings.Join(append(append([]string{}, held...), key), "+"))
		if browser.IsDialogOpened(err) {
			return nil
		}
		return err
	}
	for _, r := range text {
		if m, ok := modifierKeys[r]; ok {
			if err := flush(); err != nil {
				return err
			}
			held = append(held, m)
			continue
		}
		if r == 0xE000 { // NULL: release every modifier
			if err := flush(); err != nil {
				return err
			}
			held = nil
			continue
		}
		if k, ok := specialKeys[r]; ok {
			if err := flush(); err != nil {
				return err
			}
			if err := press(k); err != nil {
				return err
			}
			continue
		}
		chordHeld := false
		for _, h := range held {
			if h != "Shift" {
				chordHeld = true
			}
		}
		if chordHeld {
			if err := flush(); err != nil {
				return err
			}
			if err := press(string(r)); err != nil {
				return err
			}
			continue
		}
		buf.WriteRune(r)
	}
	return flush()
}
