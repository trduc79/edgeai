package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortalAuthOriginAndCache(t *testing.T) {
	isolate(t)
	dir := filepath.Join(Dir(), "cache", "powerbi")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "model-x.json"), []byte(`{"kind":"model","key":"x"}`), 0o600)
	m := &master{stop: make(chan struct{})}
	h := m.portalHandler(7000, "code")
	do := func(method, path, origin, host string, cookie bool) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"file":"model-x.json"}`))
		req.Host = host
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if cookie {
			req.AddCookie(&http.Cookie{Name: portalCookie, Value: "code"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	self := "127.0.0.1:7000"
	for _, c := range []struct {
		name   string
		got, w int
	}{
		{"page without login", do("GET", "/", "", self, false), 401},
		{"page with login", do("GET", "/", "", self, true), 200},
		{"foreign host", do("GET", "/", "", "evil.example:7000", true), 403},
		{"purge without origin", do("POST", "/api/cache/purge", "", self, true), 403},
		{"purge foreign origin", do("POST", "/api/cache/purge", "http://evil.example", self, true), 403},
		{"purge without cookie", do("POST", "/api/cache/purge", "http://"+self, self, false), 401},
		{"read outside the cache", do("GET", "/api/cache/read?file=..%2Forchestrator.json", "", self, true), 404},
		{"read entry", do("GET", "/api/cache/read?file=model-x.json", "", self, true), 200},
		{"purge entry", do("POST", "/api/cache/purge", "http://"+self, self, true), 200},
	} {
		if c.got != c.w {
			t.Errorf("%s: got %d, want %d", c.name, c.got, c.w)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "model-x.json")); !os.IsNotExist(err) {
		t.Error("entry was not purged")
	}
	if do("POST", "/login?t=wrong", "", self, false) != 401 || do("GET", "/login?t=code", "", self, false) != 303 {
		t.Error("login code not checked")
	}
}

func TestTildeHidesHome(t *testing.T) {
	home, _ := os.UserHomeDir()
	got := tilde(filepath.Join(home, ".edgeai", "cache"))
	if !strings.HasPrefix(got, "~") || strings.Contains(strings.ToLower(got), strings.ToLower(home)) {
		t.Fatalf("home folder leaked: %q", got)
	}
	if got := tilde("clone " + filepath.Join(home, "x") + " (P)"); !strings.HasPrefix(got, "clone ~") {
		t.Fatalf("mid-string path not shortened: %q", got)
	}
	if tilde(`D:\other\place`) != `D:\other\place` {
		t.Fatal("a path outside home was changed")
	}
}

func TestUserDataDirMatchIsExact(t *testing.T) {
	cl := `"C:\Program Files\msedge.exe" --user-data-dir="C:\x\EdgeAIControl\User Data" --profile-directory=Default --remote-debugging-port=9333`
	if d := userDataDirOf(cl); d != `C:\x\EdgeAIControl\User Data` {
		t.Fatalf("parsed %q", d)
	}
	if sameDir(userDataDirOf(cl), `C:\x\EdgeAIControl\User`) {
		t.Fatal(`"User" matched "User Data"`)
	}
	crash := `msedge.exe --type=crashpad-handler "--user-data-dir=C:\x\EdgeAIControl\User Data" /prefetch:4`
	if sameDir(userDataDirOf(crash), `C:\x\EdgeAIControl\User`) || !sameDir(userDataDirOf(crash), `C:\x\EdgeAIControl\User Data`) {
		t.Fatalf("whole-argument quoting mis-parsed: %q", userDataDirOf(crash))
	}
	if !sameDir(userDataDirOf(`msedge.exe --user-data-dir=C:\x\work\ --foo`), `c:\x\work`) {
		t.Fatal("same dir not recognised")
	}
}
