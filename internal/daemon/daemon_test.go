package daemon

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edgeai/internal/cdp"
	"edgeai/internal/cmds"
)

type fakeRunner struct{ got []cmds.Request }

func (f *fakeRunner) Run(r cmds.Request) (any, error) {
	f.got = append(f.got, r)
	switch r.Cmd {
	case "screenshot":
		return cmds.Image{PNG: []byte("PNGDATA")}, nil
	case "boom":
		return nil, errors.New("kaboom")
	}
	return map[string]any{"cmd": r.Cmd, "args": r.Args}, nil
}
func (f *fakeRunner) Close() {}

func TestGuard(t *testing.T) {
	s := &Server{Runner: &fakeRunner{}, token: "secret"}
	h := s.Handler(5555)
	cases := []struct {
		name, host, auth, origin string
		want                     int
	}{
		{"ok", "127.0.0.1:5555", "Bearer secret", "", 200},
		{"no token", "127.0.0.1:5555", "", "", 401},
		{"wrong token", "127.0.0.1:5555", "Bearer nope", "", 401},
		{"foreign host (DNS rebinding)", "evil.example:5555", "Bearer secret", "", 403},
		{"from a web page", "127.0.0.1:5555", "Bearer secret", "https://evil.example", 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/health", nil)
		req.Host = c.host
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, rec.Code, c.want)
		}
	}
}

// End to end over a real loopback listener with the client.
func TestClientRoundTrip(t *testing.T) {
	t.Setenv("EDGEAI_STATE_DIR", t.TempDir())
	fr := &fakeRunner{}
	s := &Server{Runner: fr, token: "tok"}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: s.Handler(port)}
	go srv.Serve(ln)
	defer srv.Close()

	c := &Client{St: &State{Port: port, Token: "tok"}, http: &http.Client{Timeout: 5 * time.Second}}
	res, err := c.Run(cmds.Request{Cmd: "click", Args: []string{"12"}, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["cmd"] != "click" || !fr.got[0].Force {
		t.Fatalf("bad round trip: %v %+v", res, fr.got)
	}
	img, err := c.Run(cmds.Request{Cmd: "screenshot"})
	if err != nil || string(img.(cmds.Image).PNG) != "PNGDATA" {
		t.Fatalf("image round trip: %v %v", img, err)
	}
	if _, err := c.Run(cmds.Request{Cmd: "boom"}); err == nil || !strings.Contains(err.Error(), "kaboom") {
		t.Fatalf("error not propagated: %v", err)
	}
	bad := &Client{St: &State{Port: port, Token: "wrong"}, http: &http.Client{Timeout: 5 * time.Second}}
	if _, err := bad.Run(cmds.Request{Cmd: "tabs"}); err == nil {
		t.Fatal("wrong token accepted")
	}
}

func TestKeySeparatesTargets(t *testing.T) {
	for _, k := range []string{"EDGE_CDP_ENDPOINT", "EDGE_USER_DATA_DIR", "EDGE_CHANNEL"} {
		t.Setenv(k, "")
	}
	a, _ := Key(cdp.Options{})
	b, _ := Key(cdp.Options{UserDataDir: `C:\clone`})
	c, _ := Key(cdp.Options{Channel: "beta"})
	if a == b || a == c || b == c {
		t.Fatalf("keys collide: %s %s %s", a, b, c)
	}
}

func TestStaleStateRemoved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EDGEAI_STATE_DIR", dir)
	// A port nothing listens on.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	p := filepath.Join(dir, "session-k.json")
	os.WriteFile(p, []byte(fmt.Sprintf(`{"pid":1,"port":%d,"token":"x"}`, port)), 0o600)
	if _, err := Find("k"); err == nil {
		t.Fatal("stale session reported as running")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("stale state file not removed")
	}
}
