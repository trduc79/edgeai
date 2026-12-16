package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"edgeai/internal/cdp"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("EDGEAI_STATE_DIR", t.TempDir())
	for _, k := range []string{"EDGE_CDP_ENDPOINT", "EDGE_USER_DATA_DIR", "EDGE_CHANNEL"} {
		t.Setenv(k, "")
	}
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if f() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestLockIsExclusive(t *testing.T) {
	isolate(t)
	a, err := tryLock(lockPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tryLock(lockPath()); err == nil {
		t.Fatal("second holder got the lock")
	}
	a.Unlock()
	b, err := tryLock(lockPath())
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	b.Unlock()
}

// Three processes' worth of nodes: one master, the others promote when it dies without stopping,
// and all leave on a graceful stop.
func TestFailoverAndGracefulStop(t *testing.T) {
	isolate(t)
	nodes := []*Node{{Version: "t", NoSpawn: true}, {Version: "t", NoSpawn: true}, {Version: "t", NoSpawn: true}}
	done := make(chan int, 3)
	for i, n := range nodes {
		i, n := i, n
		go func() { _ = n.Run(); done <- i }()
	}
	var st *State
	waitFor(t, "a master", func() bool { var err error; st, err = Find(); return err == nil })

	// kill the master the way a crash does: nothing is cleaned up, the lock just goes away
	for _, n := range nodes {
		if n.isMaster.Load() {
			n.crash()
		}
	}
	var st2 *State
	waitFor(t, "a standby to take over", func() bool {
		var err error
		st2, err = Find()
		return err == nil && st2.Port != st.Port
	})
	if _, err := os.Stat(stopMarker()); err == nil {
		t.Fatal("a crash left the graceful-stop marker")
	}

	if err := ClientFor(st2).Stop(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // the dead master's Run returns too: all three nodes end
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("a node did not leave after a graceful stop")
		}
	}
}

func TestGuard(t *testing.T) {
	m := &master{token: "secret"}
	h := m.guard(5555, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	cases := []struct {
		name, host, auth, origin string
		want                     int
	}{
		{"ok", "127.0.0.1:5555", "Bearer secret", "", 200},
		{"no token", "127.0.0.1:5555", "", "", 401},
		{"foreign host", "evil.example:5555", "Bearer secret", "", 403},
		{"web page", "127.0.0.1:5555", "Bearer secret", "https://evil.example", 403},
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

func TestNoProfileSelectedListsChoices(t *testing.T) {
	isolate(t)
	m := &master{live: map[string]*liveProfile{}, opening: map[string]*sync.Mutex{}}
	_, err := m.pick(RunRequest{})
	if err == nil || !contains(err.Error(), "NO PROFILE SELECTED") || !contains(err.Error(), "edge_open_profile") {
		t.Fatalf("unhelpful answer: %v", err)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool { return indexOf(s, sub) >= 0 })()
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestFromOptionsAndRegistry(t *testing.T) {
	isolate(t)
	if _, ok := FromOptions(cdp.Options{}); ok {
		t.Fatal("empty options must not select a profile")
	}
	s, ok := FromOptions(cdp.Options{UserDataDir: filepath.Join(t.TempDir(), "OR")})
	if !ok || s.Mode != ModeClone || s.Name != "OR" {
		t.Fatalf("bad spec %+v", s)
	}
	var r registry
	r.Remember(s)
	got, ok := r.Lookup("or")
	if !ok || got.UserDataDir != s.UserDataDir {
		t.Fatalf("registry lost the clone: %+v", got)
	}
}
