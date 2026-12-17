package webdriver

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
)

// unzipOne reads back the single file of a zip made by downloadZip.
func unzipOne(t *testing.T, b64 string) (string, string) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("not a one-file zip: %v", err)
	}
	f, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, _ := io.ReadAll(f)
	return zr.File[0].Name, string(data)
}

func TestParseSources(t *testing.T) {
	ok := map[string]any{"actions": []any{
		map[string]any{"type": "key", "id": "k", "actions": []any{map[string]any{"type": "keyDown", "value": "a"}, map[string]any{"type": "pause", "duration": 10}}},
		map[string]any{"type": "pointer", "id": "m", "parameters": map[string]any{"pointerType": "mouse"}, "actions": []any{map[string]any{"type": "pointerDown", "button": 0}}},
		map[string]any{"type": "wheel", "id": "w", "actions": []any{map[string]any{"type": "scroll", "deltaY": 100}}},
		map[string]any{"type": "none", "id": "n", "actions": []any{map[string]any{"type": "pause", "duration": 5}}},
	}}
	if srcs, err := parseSources(ok); err != nil || len(srcs) != 4 {
		t.Fatalf("valid sources: %v %d", err, len(srcs))
	}
	bad := map[string]map[string]any{
		"no actions":        {},
		"unknown source":    {"actions": []any{map[string]any{"type": "gamepad"}}},
		"touch pointer":     {"actions": []any{map[string]any{"type": "pointer", "parameters": map[string]any{"pointerType": "touch"}}}},
		"key without value": {"actions": []any{map[string]any{"type": "key", "actions": []any{map[string]any{"type": "keyDown"}}}}},
		"bad button":        {"actions": []any{map[string]any{"type": "pointer", "actions": []any{map[string]any{"type": "pointerDown", "button": 7}}}}},
		"move on a key":     {"actions": []any{map[string]any{"type": "key", "actions": []any{map[string]any{"type": "pointerMove"}}}}},
		"negative pause":    {"actions": []any{map[string]any{"type": "key", "actions": []any{map[string]any{"type": "pause", "duration": -1}}}}},
	}
	for name, body := range bad {
		if _, err := parseSources(body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestKeyNames(t *testing.T) {
	cases := map[string]string{"a": "a", "": "Enter", "": "Control", "": "ArrowLeft", "é": "é"}
	for in, want := range cases {
		if got := keyName(in); got != want {
			t.Errorf("keyName(%q) = %q, want %q", in, got, want)
		}
	}
}

// stubBrowser replaces the browser calls of the download code for the duration of a test: no Edge is needed.
func stubBrowser(t *testing.T) {
	t.Helper()
	profileDownload = func(*browser.Browser, string, bool) error { return nil }
	browserConn = func(*browser.Browser) (*cdp.Conn, error) { return &cdp.Conn{}, nil }
	t.Cleanup(func() {
		profileDownload = func(b *browser.Browser, behavior string, events bool) error {
			return b.Call("", "Browser.setDownloadBehavior", map[string]any{"behavior": behavior, "eventsEnabled": events}, nil)
		}
		browserConn = func(b *browser.Browser) (*cdp.Conn, error) { return b.Connect() }
	})
}

// browserEvent feeds one browser download event to the handler, as the connection would.
func browserEvent(method string, params string) cdp.Event {
	return cdp.Event{Method: method, Params: json.RawMessage(params)}
}

// waitState waits until the session's download with the name has the state.
func waitState(t *testing.T, ss *session, name, state string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range ss.downloadStatus() {
			if m["name"] == name && m["state"] == state {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("download %s never reached %s: %v", name, state, ss.downloadStatus())
}

func TestDownloadFollowsTheTabAndMovesIntoTheFolder(t *testing.T) {
	stubBrowser(t)
	browsersDownloads := t.TempDir() // stands in for the profile's own Downloads folder
	sessionDir := t.TempDir()
	ss := &session{id: "s1"}
	ss.trackTab("TAB1")
	if err := ss.enableDownloads(sessionDir, "run7_"); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(browsersDownloads, "report.csv")
	if err := os.WriteFile(src, []byte("a,b\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// a download of another tab is not this session's
	onBrowserEvent(browserEvent("Browser.downloadWillBegin", `{"frameId":"OTHER","guid":"g0","suggestedFilename":"other.txt"}`))
	onBrowserEvent(browserEvent("Browser.downloadWillBegin", `{"frameId":"TAB1","guid":"g1","suggestedFilename":"report.csv"}`))
	onBrowserEvent(browserEvent("Browser.downloadProgress", `{"guid":"g1","state":"inProgress","receivedBytes":4,"totalBytes":8}`))
	if st := ss.downloadStatus(); len(st) != 1 || st[0]["state"] != "inProgress" {
		t.Fatalf("status while downloading: %v", st)
	}
	onBrowserEvent(browserEvent("Browser.downloadProgress", `{"guid":"g1","state":"completed","receivedBytes":8,"totalBytes":8,"filePath":"`+filepath.ToSlash(src)+`"}`))
	waitState(t, ss, "run7_report.csv", "finished")

	names, err := ss.downloadNames()
	if err != nil || len(names) != 1 || names[0] != "run7_report.csv" {
		t.Fatalf("names = %v, %v", names, err)
	}
	name, data := unzipOne(t, mustZip(t, ss, "run7_report.csv"))
	if name != "run7_report.csv" || data != "a,b\n1,2\n" {
		t.Fatalf("zip = %q %q", name, data)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("the file was not moved out of the browser's folder")
	}
	if _, err := os.Stat(filepath.Join(sessionDir, "run7_report.csv")); err != nil {
		t.Fatal("the file is not in the session folder")
	}
	for _, bad := range []string{"", "../x", "sub/run7_report.csv", "..", "report.csv"} {
		if _, err := ss.downloadZip(bad); err == nil {
			t.Errorf("downloadZip(%q) must be refused", bad)
		}
	}
	if err := ss.deleteDownloads(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sessionDir, "run7_report.csv")); !os.IsNotExist(err) {
		t.Fatal("the finished download was not deleted")
	}
	ss.releaseDownloads()
}

func TestNameCollisionsGetASuffix(t *testing.T) {
	stubBrowser(t)
	dir := t.TempDir()
	ss := &session{id: "s2"}
	ss.trackTab("TAB2")
	if err := ss.enableDownloads(dir, ""); err != nil {
		t.Fatal(err)
	}
	for i, guid := range []string{"a", "b"} {
		src := filepath.Join(t.TempDir(), "x.txt")
		_ = os.WriteFile(src, []byte(guid), 0o600)
		onBrowserEvent(browserEvent("Browser.downloadWillBegin", `{"frameId":"TAB2","guid":"`+guid+`","suggestedFilename":"x.txt"}`))
		onBrowserEvent(browserEvent("Browser.downloadProgress", `{"guid":"`+guid+`","state":"completed","filePath":"`+filepath.ToSlash(src)+`"}`))
		want := []string{"x.txt", "x (1).txt"}[i]
		waitState(t, ss, want, "finished")
	}
	ss.releaseDownloads()
}

func TestCanceledDownloadIsReported(t *testing.T) {
	stubBrowser(t)
	ss := &session{id: "s3"}
	ss.trackTab("TAB3")
	if err := ss.enableDownloads(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	onBrowserEvent(browserEvent("Browser.downloadWillBegin", `{"frameId":"TAB3","guid":"c1","suggestedFilename":"gone.zip"}`))
	onBrowserEvent(browserEvent("Browser.downloadProgress", `{"guid":"c1","state":"canceled"}`))
	st := ss.downloadStatus()
	if len(st) != 1 || st[0]["state"] != "canceled" || st[0]["name"] != "gone.zip" {
		t.Fatalf("status = %v", st)
	}
	if names, _ := ss.downloadNames(); len(names) != 0 {
		t.Fatalf("a canceled download must not be listed: %v", names)
	}
	ss.releaseDownloads()
}

func TestDownloadOptionsAreChecked(t *testing.T) {
	stubBrowser(t)
	ss := &session{id: "s4"}
	if err := ss.enableDownloads("relative/dir", ""); err == nil {
		t.Fatal("a relative download folder must be refused")
	}
	if err := ss.enableDownloads(t.TempDir(), "bad/prefix_"); err == nil {
		t.Fatal("a prefix with a path separator must be refused")
	}
}

func TestMoveFileSuffixesTakenNames(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 3; i++ {
		src := filepath.Join(t.TempDir(), "f.txt")
		_ = os.WriteFile(src, []byte{byte('0' + i)}, 0o600)
		if _, err := moveFile(src, dir, "f.txt"); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"f.txt", "f (1).txt", "f (2).txt"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Fatalf("missing %s: %v", n, err)
		}
	}
}

func mustZip(t *testing.T, ss *session, name string) string {
	t.Helper()
	z, err := ss.downloadZip(name)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// TestLiveActionsAndDownloads drives a real Edge (EDGEAI_TEST_ENDPOINT, as TestLive): key and pointer
// actions on a form, a wheel scroll, then a download through a click, listed and fetched as Selenium does.
func TestLiveActionsAndDownloads(t *testing.T) {
	ep := os.Getenv("EDGEAI_TEST_ENDPOINT")
	if ep == "" {
		t.Skip("EDGEAI_TEST_ENDPOINT not set")
	}
	b := browser.New(cdp.Options{Endpoint: ep})
	defer b.Close()
	s := New(func(string) (*browser.Browser, error) { return b, nil }, "")
	defer s.Close()
	ts := httptest.NewServer(s)
	defer ts.Close()

	dir := t.TempDir()
	code, v := call(t, ts.URL, "POST", "/wd/hub/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{
		"browserName": "MicrosoftEdge", "se:downloadsEnabled": true, "edgeai:downloadDir": dir, "edgeai:downloadPrefix": "live_"}}})
	if code != 200 {
		t.Fatalf("new session: %d %v", code, v)
	}
	caps := v.(map[string]any)["capabilities"].(map[string]any)
	if caps["se:downloadsEnabled"] != true || caps["edgeai:downloadDir"] != dir || caps["edgeai:downloadPrefix"] != "live_" {
		t.Fatalf("session did not report its download settings: %v", caps)
	}
	sid := v.(map[string]any)["sessionId"].(string)
	base := "/wd/hub/session/" + sid
	defer call(t, ts.URL, "DELETE", base, nil)

	page := `data:text/html,<title>start</title><input id=a><button id=b onclick="document.title=document.getElementById('a').value">go</button>` +
		`<div style="height:3000px"></div><a id=dl download="report.txt" href="data:text/plain,hello-download">get the report</a>`
	if code, v := call(t, ts.URL, "POST", base+"/url", map[string]any{"url": page}); code != 200 {
		t.Fatalf("navigate: %d %v", code, v)
	}
	el := func(css string) string {
		_, v := call(t, ts.URL, "POST", base+"/element", map[string]any{"using": "css selector", "value": css})
		return v.(map[string]any)[elementKey].(string)
	}
	input, button, link := el("#a"), el("#b"), el("#dl")
	ref := func(id string) map[string]any { return map[string]any{elementKey: id} }

	// type "hi" with a pointer click on the field and key actions, then click the button with the pointer
	actions := map[string]any{"actions": []any{
		map[string]any{"type": "pointer", "id": "mouse", "parameters": map[string]any{"pointerType": "mouse"}, "actions": []any{
			map[string]any{"type": "pointerMove", "duration": 0, "origin": ref(input), "x": 0, "y": 0},
			map[string]any{"type": "pointerDown", "button": 0},
			map[string]any{"type": "pointerUp", "button": 0},
		}},
		// the key source waits for the three ticks of the pointer's click, as W3C runs same-tick actions together
		map[string]any{"type": "key", "id": "kb", "actions": []any{
			map[string]any{"type": "pause"}, map[string]any{"type": "pause"}, map[string]any{"type": "pause"},
			map[string]any{"type": "keyDown", "value": "h"}, map[string]any{"type": "keyUp", "value": "h"},
			map[string]any{"type": "keyDown", "value": "i"}, map[string]any{"type": "keyUp", "value": "i"},
		}},
	}}
	if code, v := call(t, ts.URL, "POST", base+"/actions", actions); code != 200 {
		t.Fatalf("typing actions: %d %v", code, v)
	}
	if _, v := call(t, ts.URL, "GET", base+"/element/"+input+"/property/value", nil); v != "hi" {
		t.Fatalf("typed value = %v, want hi", v)
	}
	clickButton := map[string]any{"actions": []any{map[string]any{"type": "pointer", "id": "mouse", "actions": []any{
		map[string]any{"type": "pointerMove", "duration": 150, "origin": ref(button), "x": 0, "y": 0},
		map[string]any{"type": "pointerDown", "button": 0}, map[string]any{"type": "pointerUp", "button": 0},
	}}}}
	if code, v := call(t, ts.URL, "POST", base+"/actions", clickButton); code != 200 {
		t.Fatalf("pointer click: %d %v", code, v)
	}
	if _, v := call(t, ts.URL, "GET", base+"/title", nil); v != "hi" {
		t.Fatalf("title after the pointer click = %v", v)
	}
	scroll := map[string]any{"actions": []any{map[string]any{"type": "wheel", "id": "w", "actions": []any{
		map[string]any{"type": "scroll", "x": 10, "y": 10, "deltaX": 0, "deltaY": 400, "duration": 0}}}}}
	if code, v := call(t, ts.URL, "POST", base+"/actions", scroll); code != 200 {
		t.Fatalf("wheel: %d %v", code, v)
	}
	if code, v := call(t, ts.URL, "DELETE", base+"/actions", nil); code != 200 {
		t.Fatalf("release: %d %v", code, v)
	}

	// the download: click the link, watch its status until it is finished, then list and fetch it
	if code, v := call(t, ts.URL, "POST", base+"/element/"+link+"/click", nil); code != 200 {
		t.Fatalf("click the link: %d %v", code, v)
	}
	var names []any
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		_, v := call(t, ts.URL, "GET", base+"/se/files", nil)
		names = v.(map[string]any)["names"].([]any)
		if len(names) > 0 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(names) != 1 || names[0] != "live_report.txt" {
		t.Fatalf("downloads = %v", names)
	}
	_, st := call(t, ts.URL, "GET", base+"/edgeai/downloads", nil)
	if l := st.([]any); len(l) != 1 || l[0].(map[string]any)["state"] != "finished" {
		t.Fatalf("status = %v", st)
	}
	_, v = call(t, ts.URL, "POST", base+"/se/files", map[string]any{"name": "live_report.txt"})
	name, data := unzipOne(t, v.(map[string]any)["contents"].(string))
	if name != "live_report.txt" || data != "hello-download" {
		t.Fatalf("downloaded %q %q", name, data)
	}
	if _, err := os.Stat(filepath.Join(dir, "live_report.txt")); err != nil {
		t.Fatalf("the file is not in the session folder: %v", err)
	}
	if code, _ := call(t, ts.URL, "DELETE", base+"/se/files", nil); code != 200 {
		t.Fatalf("delete downloads: %d", code)
	}
	if _, v := call(t, ts.URL, "GET", base+"/se/files", nil); len(v.(map[string]any)["names"].([]any)) != 0 {
		t.Fatalf("downloads after delete: %v", v)
	}
}
