package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"edgeai/internal/cdp"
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

func TestLoadFailureSince(t *testing.T) {
	b := New(cdp.Options{})
	b.ev.track("s1", "t1")
	seq := b.ev.mark()
	if got := b.loadFailure("s1", seq); got != "" {
		t.Fatalf("no failure yet, got %q", got)
	}
	b.ev.mu.Lock()
	b.ev.add(b.ev.tabs["s1"], logEntry{kind: "docfail", text: "net::ERR_INTERNET_DISCONNECTED"})
	b.ev.mu.Unlock()
	if got := b.loadFailure("s1", seq); got != "net::ERR_INTERNET_DISCONNECTED" {
		t.Fatalf("failure = %q", got)
	}
	if got := b.loadFailure("s1", b.ev.mark()); got != "" {
		t.Fatalf("an event before the mark must not count, got %q", got)
	}
}

func TestIsTimeoutErr(t *testing.T) {
	if !isTimeoutErr(fmt.Errorf("Runtime.evaluate: %w", context.DeadlineExceeded)) {
		t.Fatal("a wrapped deadline must count as a timeout")
	}
	if isTimeoutErr(fmt.Errorf("cdp -32000: target closed")) {
		t.Fatal("a protocol error is not a timeout")
	}
}

func TestNetworkHint(t *testing.T) {
	cases := map[string]string{
		"net::ERR_INTERNET_DISCONNECTED": "no network connection",
		"net::ERR_NAME_NOT_RESOLVED":     "host name could not be resolved",
		"net::ERR_CONNECTION_REFUSED":    "server refused the connection",
		"net::ERR_CONNECTION_TIMED_OUT":  "server did not answer",
		"net::ERR_ABORTED":               "stopped the request",
		"something else":                 "",
	}
	for in, want := range cases {
		if got := networkHint(in); !strings.Contains(got, want) {
			t.Errorf("networkHint(%q) = %q, want %q", in, got, want)
		}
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
