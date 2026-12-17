package webdriver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
)

// call sends one WebDriver command and returns the HTTP status and the "value".
func call(t *testing.T, base, method, path string, body any) (int, any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, base+path, rd)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Value any `json:"value"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out.Value
}

func TestRejectsBrowsersAndForeignHosts(t *testing.T) {
	s := New(func(string) (*browser.Browser, error) { return nil, nil }, "")
	defer s.Close()
	ts := httptest.NewServer(s)
	defer ts.Close()
	req, _ := http.NewRequest("GET", ts.URL+"/status", nil)
	req.Header.Set("Origin", "https://evil.example")
	if resp, _ := http.DefaultClient.Do(req); resp == nil || resp.StatusCode != 401 {
		t.Fatalf("a request with an Origin must be refused")
	}
	req, _ = http.NewRequest("GET", ts.URL+"/status", nil)
	req.Host = "evil.example"
	if resp, _ := http.DefaultClient.Do(req); resp == nil || resp.StatusCode != 401 {
		t.Fatalf("a foreign Host must be refused")
	}
	if code, _ := call(t, ts.URL, "GET", "/wd/hub/status", nil); code != 200 {
		t.Fatalf("status: %d", code)
	}
	if code, v := call(t, ts.URL, "POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{"browserName": "firefox"}}}); code != 500 || !strings.Contains(v.(map[string]any)["message"].(string), "Microsoft Edge") {
		t.Fatalf("firefox must not be accepted: %d %v", code, v)
	}
}

func TestTokenIsRequired(t *testing.T) {
	s := New(func(string) (*browser.Browser, error) { return nil, nil }, "sesame")
	defer s.Close()
	ts := httptest.NewServer(s)
	defer ts.Close()
	if code, _ := call(t, ts.URL, "GET", "/status", nil); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/status", nil)
	req.SetBasicAuth("selenium", "sesame")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("with the token: %v %v", resp, err)
	}
}

// TestLive drives a real Edge (set EDGEAI_TEST_ENDPOINT to its debug address, e.g. http://127.0.0.1:9333).
// It opens one tab on a data: page and closes it again.
func TestLive(t *testing.T) {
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

	code, v := call(t, ts.URL, "POST", "/wd/hub/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{"browserName": "MicrosoftEdge"}}})
	if code != 200 {
		t.Fatalf("new session: %d %v", code, v)
	}
	sid := v.(map[string]any)["sessionId"].(string)
	base := "/wd/hub/session/" + sid
	defer call(t, ts.URL, "DELETE", base, nil)

	page := `data:text/html,<title>start</title><input id=a><button id=b onclick="document.title=document.getElementById('a').value">go</button><div id=hide style="display:none">x</div><select id=s><option>one<option value=2>two</select>`
	if code, v := call(t, ts.URL, "POST", base+"/url", map[string]any{"url": page}); code != 200 {
		t.Fatalf("navigate: %d %v", code, v)
	}
	el := func(css string) string {
		code, v := call(t, ts.URL, "POST", base+"/element", map[string]any{"using": "css selector", "value": css})
		if code != 200 {
			t.Fatalf("find %s: %d %v", css, code, v)
		}
		return v.(map[string]any)[elementKey].(string)
	}
	a, btn := el("#a"), el("#b")
	if code, v := call(t, ts.URL, "POST", base+"/element/"+a+"/value", map[string]any{"text": "héllo"}); code != 200 {
		t.Fatalf("send keys: %d %v", code, v)
	}
	if code, v := call(t, ts.URL, "POST", base+"/element/"+btn+"/click", nil); code != 200 {
		t.Fatalf("click: %d %v", code, v)
	}
	if _, v := call(t, ts.URL, "GET", base+"/title", nil); v != "héllo" {
		t.Fatalf("title after click = %v", v)
	}
	if _, v := call(t, ts.URL, "GET", base+"/element/"+a+"/property/value", nil); v != "héllo" {
		t.Fatalf("value property = %v", v)
	}
	if _, v := call(t, ts.URL, "GET", base+"/element/"+el("#hide")+"/displayed", nil); v != false {
		t.Fatalf("hidden div displayed = %v", v)
	}
	// hidden element: the click says why
	code, v = call(t, ts.URL, "POST", base+"/element/"+el("#hide")+"/click", nil)
	if code != 400 || !strings.Contains(v.(map[string]any)["message"].(string), "not visible") {
		t.Fatalf("click on hidden: %d %v", code, v)
	}
	// clear, then a special key
	call(t, ts.URL, "POST", base+"/element/"+a+"/clear", nil)
	call(t, ts.URL, "POST", base+"/element/"+a+"/value", map[string]any{"text": "abc"}) // a b Backspace c
	if _, v := call(t, ts.URL, "GET", base+"/element/"+a+"/property/value", nil); v != "ac" {
		t.Fatalf("after backspace value = %v", v)
	}
	// select an option by clicking it
	opts := func() string {
		_, v := call(t, ts.URL, "POST", base+"/execute/sync", map[string]any{"script": "return document.getElementById('s').value"})
		return v.(string)
	}
	_, ov := call(t, ts.URL, "POST", base+"/elements", map[string]any{"using": "css selector", "value": "#s option"})
	second := ov.([]any)[1].(map[string]any)[elementKey].(string)
	call(t, ts.URL, "POST", base+"/element/"+second+"/click", nil)
	if opts() != "2" {
		t.Fatalf("select value = %v", opts())
	}
	// scripts: arguments in, elements out, async callback
	_, v = call(t, ts.URL, "POST", base+"/execute/sync", map[string]any{"script": "return [arguments[0].id, arguments[1] + 1, document.querySelector('#a')]", "args": []any{map[string]any{elementKey: a}, 41}})
	l := v.([]any)
	if l[0] != "a" || l[1].(float64) != 42 || l[2].(map[string]any)[elementKey] != a {
		t.Fatalf("execute result: %v", v)
	}
	_, v = call(t, ts.URL, "POST", base+"/execute/async", map[string]any{"script": "var cb=arguments[arguments.length-1]; setTimeout(function(){cb('later')},50)"})
	if v != "later" {
		t.Fatalf("async result: %v", v)
	}
	if code, v = call(t, ts.URL, "POST", base+"/execute/sync", map[string]any{"script": "throw new Error('boom')"}); code != 500 || !strings.Contains(v.(map[string]any)["message"].(string), "boom") {
		t.Fatalf("script error: %d %v", code, v)
	}
	// a missing element is a 404 "no such element"
	if code, v = call(t, ts.URL, "POST", base+"/element", map[string]any{"using": "css selector", "value": "#nope"}); code != 404 || v.(map[string]any)["error"] != "no such element" {
		t.Fatalf("missing element: %d %v", code, v)
	}
	// after a navigation the old reference is stale
	call(t, ts.URL, "POST", base+"/url", map[string]any{"url": "data:text/html,<p>two</p>"})
	if code, v = call(t, ts.URL, "GET", base+"/element/"+a+"/text", nil); code != 404 || v.(map[string]any)["error"] != "stale element reference" {
		t.Fatalf("stale: %d %v", code, v)
	}
	// windows: a second tab and back
	_, v = call(t, ts.URL, "POST", base+"/window/new", map[string]any{"type": "tab"})
	h2 := v.(map[string]any)["handle"].(string)
	_, hs := call(t, ts.URL, "GET", base+"/window/handles", nil)
	if len(hs.([]any)) != 2 {
		t.Fatalf("handles: %v", hs)
	}
	call(t, ts.URL, "DELETE", base+"/window", nil)
	_, hs = call(t, ts.URL, "GET", base+"/window/handles", nil)
	if len(hs.([]any)) != 1 || hs.([]any)[0] == h2 {
		t.Fatalf("handles after close: %v", hs)
	}
	if code, _ := call(t, ts.URL, "GET", base+"/screenshot", nil); code != 200 {
		t.Fatalf("screenshot: %d", code)
	}
	if code, _ := call(t, ts.URL, "DELETE", base, nil); code != 200 {
		t.Fatalf("delete session: %d", code)
	}
	if code, _ := call(t, ts.URL, "GET", base+"/title", nil); code != 404 {
		t.Fatalf("a deleted session must be 404, got %d", code)
	}
}
