package browser

import (
	"strings"
	"testing"
)

func TestFixLines(t *testing.T) {
	in := "ReferenceError: x is not defined\n    at edgeai-eval.js:4:3\n    at edgeai-eval.js:9:317"
	got := fixLines(in, 3) // user code has 3 lines -> wrapper lines 2..4
	if !strings.Contains(got, "your code line 3:3") {
		t.Fatalf("line not mapped: %q", got)
	}
	if strings.Contains(got, "317") {
		t.Fatalf("wrapper frame not dropped: %q", got)
	}
}

func TestKeyInfo(t *testing.T) {
	cases := map[string]keyDef{
		"Enter": {"Enter", "Enter", "\r", 13},
		"a":     {"a", "KeyA", "a", 65},
		"7":     {"7", "Digit7", "7", 55},
		"esc":   {"Escape", "Escape", "", 27},
	}
	for in, want := range cases {
		if got := keyInfo(in); got != want {
			t.Errorf("keyInfo(%q) = %+v, want %+v", in, got, want)
		}
	}
}

func TestEvalWrapStartsUserCodeOnLine2(t *testing.T) {
	w := evalWrap("USERCODE", false)
	if lines := strings.Split(w, "\n"); len(lines) < 2 || lines[1] != "USERCODE" {
		t.Fatalf("user code must start on line 2 for line mapping")
	}
}

func TestDedupe(t *testing.T) {
	got := dedupe([]string{"a", "b", "a", "a", "c"}, 2)
	want := []string{"a (×3)", "b", "… and 1 more distinct errors"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
	if !fromExtension("chrome-extension://abc/x.js") || fromExtension("https://bing.com") {
		t.Fatal("fromExtension")
	}
}
