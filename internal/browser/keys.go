package browser

import "strings"

type keyDef struct {
	key, code, text string
	vk              int
}

var namedKeys = map[string]keyDef{
	"enter":      {"Enter", "Enter", "\r", 13},
	"tab":        {"Tab", "Tab", "", 9},
	"escape":     {"Escape", "Escape", "", 27},
	"esc":        {"Escape", "Escape", "", 27},
	"backspace":  {"Backspace", "Backspace", "", 8},
	"delete":     {"Delete", "Delete", "", 46},
	"space":      {" ", "Space", " ", 32},
	"arrowup":    {"ArrowUp", "ArrowUp", "", 38},
	"arrowdown":  {"ArrowDown", "ArrowDown", "", 40},
	"arrowleft":  {"ArrowLeft", "ArrowLeft", "", 37},
	"arrowright": {"ArrowRight", "ArrowRight", "", 39},
	"home":       {"Home", "Home", "", 36},
	"end":        {"End", "End", "", 35},
	"pageup":     {"PageUp", "PageUp", "", 33},
	"pagedown":   {"PageDown", "PageDown", "", 34},
	"f5":         {"F5", "F5", "", 116},
}

func keyInfo(k string) keyDef {
	if d, ok := namedKeys[strings.ToLower(k)]; ok {
		return d
	}
	if len(k) == 1 {
		c := k[0]
		up := strings.ToUpper(k)
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			return keyDef{k, "Key" + up, k, int(up[0])}
		case c >= '0' && c <= '9':
			return keyDef{k, "Digit" + k, k, int(c)}
		}
		return keyDef{k, "", k, 0}
	}
	return keyDef{k, k, "", 0}
}
