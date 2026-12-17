// Package webdriver serves a W3C WebDriver endpoint (the protocol Selenium's RemoteWebDriver speaks, with
// Selenium Grid's /status and /wd/hub path) on top of edgeai's browser layer, so a Selenium script can drive
// tabs of an existing Edge profile.
//
// It is not a full WebDriver: it covers the commands scripts use every day (sessions, navigation, elements,
// clicking and typing, scripts, windows, cookies, screenshots, timeouts) and leaves out what is rarely needed
// (the Actions API, frames, shadow roots, printing, file uploads). Where it can do better than a plain driver it
// does: sessions pick their Edge profile (the "edgeai:profile" capability), can get a window of their own
// ("edgeai:isolate"), retry a click that is blocked for a moment ("edgeai:autoWait", ms), and say what is in
// the way when a click or key cannot be delivered.
package webdriver

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"edgeai/internal/browser"
)

// Provider returns the browser of a profile; "" means the only running one.
type Provider func(profile string) (*browser.Browser, error)

// elementKey is the key of a W3C element reference ("what a W3C element reference is called").
const elementKey = "element-6066-11e4-a52e-4f735466cecf"

const (
	maxSessions = 8
	idleTimeout = 5 * time.Minute
	maxBody     = 8 << 20
)

// wdError is a WebDriver error: its code decides the HTTP status.
type wdError struct{ code, msg string }

func (e *wdError) Error() string { return e.code + ": " + e.msg }

func wderr(code, format string, a ...any) *wdError {
	return &wdError{code, fmt.Sprintf(format, a...)}
}

var statusOf = map[string]int{
	"invalid argument": 400, "invalid element state": 400, "invalid selector": 400, "element not interactable": 400,
	"element click intercepted": 400, "invalid cookie domain": 400, "unable to set cookie": 500,
	"invalid session id": 404, "no such element": 404, "no such window": 404, "no such alert": 404,
	"no such cookie": 404, "stale element reference": 404, "unknown command": 404, "unknown method": 405,
	"unsupported operation": 500, "session not created": 500, "unexpected alert open": 500, "javascript error": 500,
	"script timeout": 500, "timeout": 500, "unknown error": 500,
}

// Server is the WebDriver endpoint. It is an http.Handler.
type Server struct {
	prov  Provider
	token string

	mu       sync.Mutex
	sessions map[string]*session
	stopc    chan struct{}
	once     sync.Once
}

// New makes a server. A non-empty token is required from every client (HTTP basic password or bearer).
func New(p Provider, token string) *Server {
	s := &Server{prov: p, token: token, sessions: map[string]*session{}, stopc: make(chan struct{})}
	go s.janitor()
	return s
}

// Close stops the idle-session janitor. Open sessions and their tabs are left alone.
func (s *Server) Close() { s.once.Do(func() { close(s.stopc) }) }

func (s *Server) janitor() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stopc:
			return
		case <-t.C:
		}
		var idle []*session
		s.mu.Lock()
		for id, ss := range s.sessions {
			if time.Since(ss.last()) > idleTimeout {
				idle = append(idle, ss)
				delete(s.sessions, id)
			}
		}
		s.mu.Unlock()
		for _, ss := range idle {
			ss.close()
		}
	}
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"value": v})
}

func replyErr(w http.ResponseWriter, err error) {
	var we *wdError
	if !errors.As(err, &we) {
		we = &wdError{"unknown error", err.Error()}
	}
	st := statusOf[we.code]
	if st == 0 {
		st = 500
	}
	reply(w, st, map[string]any{"error": we.code, "message": we.msg, "stacktrace": ""})
}

// allowed keeps web pages and other machines out: a browser tab can reach 127.0.0.1 too.
func (s *Server) allowed(r *http.Request) error {
	if r.Header.Get("Origin") != "" {
		return wderr("unknown error", "requests from a web page are not allowed")
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return wderr("unknown error", "this server answers on localhost only (Host %q)", r.Host)
	}
	if s.token != "" {
		got := ""
		if _, pw, ok := r.BasicAuth(); ok {
			got = pw
		} else if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
			got = strings.TrimPrefix(a, "Bearer ")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			return wderr("unknown error", "missing or wrong token (use it as the password of HTTP basic auth)")
		}
	}
	return nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := s.allowed(r); err != nil {
		reply(w, 401, map[string]any{"error": "unknown error", "message": err.Error(), "stacktrace": ""})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/wd/hub")
	var seg []string
	for _, p := range strings.Split(path, "/") {
		if p != "" {
			seg = append(seg, p)
		}
	}
	var body map[string]any
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			replyErr(w, wderr("invalid argument", "request body: %v", err))
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				replyErr(w, wderr("invalid argument", "the body is not a JSON object: %v", err))
				return
			}
		}
	}
	v, err := s.dispatch(r.Method, seg, body)
	if err != nil {
		replyErr(w, err)
		return
	}
	reply(w, 200, v)
}

func (s *Server) dispatch(method string, seg []string, body map[string]any) (any, error) {
	switch {
	case len(seg) == 1 && seg[0] == "status" && method == "GET":
		return s.status(), nil
	case len(seg) == 2 && seg[0] == "edgeai" && seg[1] == "sessions" && method == "GET":
		return s.list(), nil
	case len(seg) == 1 && seg[0] == "session" && method == "POST":
		return s.newSession(body)
	case len(seg) >= 2 && seg[0] == "session":
		ss := s.get(seg[1])
		if ss == nil {
			return nil, wderr("invalid session id", "no session %s (it ended, or timed out after %s without a command)", seg[1], idleTimeout)
		}
		if len(seg) == 2 && method == "DELETE" {
			s.mu.Lock()
			delete(s.sessions, seg[1])
			s.mu.Unlock()
			ss.close()
			return nil, nil
		}
		if len(seg) >= 3 {
			ss.mu.Lock()
			defer ss.mu.Unlock()
			ss.touch()
			return ss.command(method, seg[2:], body)
		}
	}
	return nil, wderr("unknown command", "%s /%s is not supported", method, strings.Join(seg, "/"))
}

func (s *Server) get(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (s *Server) status() any {
	s.mu.Lock()
	n := len(s.sessions)
	s.mu.Unlock()
	osName := map[string]string{"windows": "WINDOWS", "darwin": "MAC", "linux": "LINUX"}[runtime.GOOS]
	return map[string]any{
		"ready":   n < maxSessions,
		"message": "edgeai WebDriver is ready",
		"nodes": []any{map[string]any{
			"id": "edgeai", "availability": "UP", "maxSessions": maxSessions, "sessionCount": n,
			"osInfo": map[string]any{"name": osName},
			"slots":  []any{map[string]any{"stereotype": map[string]any{"browserName": "MicrosoftEdge", "platformName": osName}}},
		}},
	}
}

func (s *Server) list() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for id, ss := range s.sessions {
		out = append(out, map[string]any{"id": id, "profile": ss.profile, "windows": len(ss.handles), "idleSeconds": int(time.Since(ss.last()).Seconds())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["id"].(string) < out[j]["id"].(string) })
	return out
}

func isEdgeName(n string) bool {
	switch strings.ToLower(n) {
	case "", "microsoftedge", "msedge", "edge":
		return true
	}
	return false
}

// pickCaps merges alwaysMatch with the first firstMatch entry this server can satisfy (or the legacy
// desiredCapabilities).
func pickCaps(body map[string]any) (map[string]any, error) {
	caps := map[string]any{}
	if d, ok := body["desiredCapabilities"].(map[string]any); ok {
		for k, v := range d {
			caps[k] = v
		}
	}
	if c, ok := body["capabilities"].(map[string]any); ok {
		if am, ok := c["alwaysMatch"].(map[string]any); ok {
			for k, v := range am {
				caps[k] = v
			}
		}
		if fm, ok := c["firstMatch"].([]any); ok && len(fm) > 0 {
			chosen := map[string]any{}
			for _, f := range fm {
				if m, ok := f.(map[string]any); ok {
					bn, _ := m["browserName"].(string)
					if isEdgeName(bn) {
						chosen = m
						break
					}
				}
			}
			for k, v := range chosen {
				caps[k] = v
			}
		}
	}
	if bn, _ := caps["browserName"].(string); !isEdgeName(bn) {
		return nil, wderr("session not created", "this server drives Microsoft Edge; browserName %q is not available (ask for MicrosoftEdge or leave it out)", bn)
	}
	return caps, nil
}

func (s *Server) newSession(body map[string]any) (any, error) {
	caps, err := pickCaps(body)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if len(s.sessions) >= maxSessions {
		s.mu.Unlock()
		return nil, wderr("session not created", "%d sessions are open (the most this server runs); end one first", maxSessions)
	}
	s.mu.Unlock()
	profile, _ := caps["edgeai:profile"].(string)
	isolate, _ := caps["edgeai:isolate"].(bool)
	b, err := s.prov(profile)
	if err != nil {
		return nil, wderr("session not created", "%v", err)
	}
	var idb [12]byte
	_, _ = rand.Read(idb[:])
	id := hex.EncodeToString(idb[:])
	ss := &session{id: id, profile: profile, b: b.View("selenium-"+id, isolate, false),
		script: 30 * time.Second, pageLoad: 300 * time.Second, autoWait: 2 * time.Second, used: time.Now()}
	if v, ok := caps["edgeai:autoWait"].(float64); ok && v >= 0 {
		ss.autoWait = time.Duration(v) * time.Millisecond
	}
	if t, ok := caps["timeouts"].(map[string]any); ok {
		ss.setTimeouts(t)
	}
	tab, err := ss.b.NewTab("about:blank")
	if err != nil {
		return nil, wderr("session not created", "cannot open a tab: %v", err)
	}
	ss.handles, ss.cur = []string{tab.TargetID()}, tab.TargetID()
	ss.trackTab(tab.TargetID())
	dlDir, _ := caps["edgeai:downloadDir"].(string)
	prefix, _ := caps["edgeai:downloadPrefix"].(string)
	if want, _ := caps["se:downloadsEnabled"].(bool); want || dlDir != "" || prefix != "" {
		if err := ss.enableDownloads(dlDir, prefix); err != nil {
			ss.close()
			return nil, err
		}
	}
	s.mu.Lock()
	s.sessions[id] = ss
	s.mu.Unlock()

	ver, _ := ss.b.Version()
	ver = ver[strings.LastIndex(ver, "/")+1:]
	osName := strings.ToLower(map[string]string{"windows": "WINDOWS", "darwin": "MAC", "linux": "LINUX"}[runtime.GOOS])
	out := map[string]any{
		"browserName": "MicrosoftEdge", "browserVersion": ver, "platformName": osName,
		"acceptInsecureCerts": false, "pageLoadStrategy": "normal", "setWindowRect": false,
		"strictFileInteractability": false, "unhandledPromptBehavior": "dismiss and notify",
		"timeouts":         map[string]any{"script": ss.script.Milliseconds(), "pageLoad": ss.pageLoad.Milliseconds(), "implicit": ss.implicit.Milliseconds()},
		"edgeai:profile":   profile,
		"edgeai:isolate":   isolate,
		"edgeai:autoWait":  ss.autoWait.Milliseconds(),
		"edgeai:sessionId": id,
	}
	if ss.downloads != "" {
		out["se:downloadsEnabled"] = true
		out["edgeai:downloadDir"] = ss.downloads
		if ss.prefix != "" {
			out["edgeai:downloadPrefix"] = ss.prefix
		}
	}
	return map[string]any{"sessionId": id, "capabilities": out}, nil
}

// ---------------------------------------------------------------- sessions

type session struct {
	id, profile string
	b           *browser.Browser

	mu      sync.Mutex // one command at a time
	handles []string   // target ids of this session's tabs
	cur     string

	script, pageLoad, implicit, autoWait time.Duration

	input        inputState // pointer and key state of the Actions API
	downloads    string     // the session's download folder, "" when downloads are off
	prefix       string     // put in front of the name of each finished download
	ownDownloads bool       // the folder is the session's default one (<Downloads>\<id>)
	dlHeld       bool       // this session holds downloads (see downloads.go)
	items        []*dlItem  // the session's downloads, in the order they started

	usedMu sync.Mutex
	used   time.Time
}

func (ss *session) touch() { ss.usedMu.Lock(); ss.used = time.Now(); ss.usedMu.Unlock() }
func (ss *session) last() time.Time {
	ss.usedMu.Lock()
	defer ss.usedMu.Unlock()
	return ss.used
}

func (ss *session) close() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for _, h := range ss.handles {
		ss.untrackTab(h)
		_, _ = ss.b.CloseTab(h)
	}
	ss.handles, ss.cur = nil, ""
	ss.removeDownloadFolder()
}

func (ss *session) setTimeouts(t map[string]any) {
	ms := func(k string) (time.Duration, bool) {
		if v, ok := t[k].(float64); ok && v >= 0 {
			return time.Duration(v) * time.Millisecond, true
		}
		return 0, false
	}
	if d, ok := ms("script"); ok {
		ss.script = d
	}
	if d, ok := ms("pageLoad"); ok {
		ss.pageLoad = d
	}
	if d, ok := ms("implicit"); ok {
		ss.implicit = d
	}
}

func (ss *session) tab() (string, error) {
	if ss.cur == "" {
		return "", wderr("no such window", "this session has no open window; open one with a new window command")
	}
	return ss.cur, nil
}

// mapErr turns an error of the browser layer into a WebDriver error.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var we *wdError
	if errors.As(err, &we) {
		return err
	}
	m := err.Error()
	l := strings.ToLower(m)
	switch {
	case strings.Contains(l, "dialog"):
		return wderr("unexpected alert open", "%s", m)
	case strings.Contains(l, "does not exist"), strings.Contains(l, "no open tabs"), strings.Contains(l, "tab disappeared"),
		strings.Contains(l, "no target with given id"), strings.Contains(l, "session with given id not found"):
		return wderr("no such window", "%s", m)
	}
	return wderr("unknown error", "%s", m)
}

// js runs the page helper (see helperJS). script, if set, is a user script whose body is inlined.
func (ss *session) js(op string, args map[string]any, script string) (json.RawMessage, error) {
	tab, err := ss.tab()
	if err != nil {
		return nil, err
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return nil, mapErr(err)
	}
	o, _ := json.Marshal(op)
	a, _ := json.Marshal(args)
	fn := "null"
	if script != "" {
		fn = "function(){\n" + script + "\n}"
	}
	var out struct {
		OK  bool            `json:"ok"`
		V   json.RawMessage `json:"v"`
		Err string          `json:"err"`
		Msg string          `json:"msg"`
	}
	if err := ss.b.EvalIn(sid, fmt.Sprintf("(%s)(%s,%s,%s)", helperJS, o, a, fn), &out); err != nil {
		if strings.Contains(err.Error(), "page error") {
			return nil, wderr("javascript error", "%s", err.Error())
		}
		return nil, mapErr(err)
	}
	if !out.OK {
		return nil, &wdError{out.Err, out.Msg}
	}
	return out.V, nil
}

// retry runs an element operation again for up to autoWait while the page is busy making the element
// usable (an overlay fading out, a button still hidden).
func (ss *session) retry(op string, args map[string]any) (json.RawMessage, error) {
	deadline := time.Now().Add(ss.autoWait)
	for {
		v, err := ss.js(op, args, "")
		var we *wdError
		if err != nil && errors.As(err, &we) && (we.code == "element click intercepted" || we.code == "element not interactable") && time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			continue
		}
		return v, err
	}
}

func (ss *session) eval(expr string, out any) error {
	tab, err := ss.tab()
	if err != nil {
		return err
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return mapErr(err)
	}
	return mapErr(ss.b.EvalIn(sid, expr, out))
}

func str(body map[string]any, k string) string { s, _ := body[k].(string); return s }

func param(rest []string, i int) string {
	if len(rest) > i {
		return rest[i]
	}
	return ""
}

func (ss *session) command(method string, rest []string, body map[string]any) (any, error) {
	key, id, p := strings.Join(rest, "/"), "", ""
	switch {
	case len(rest) >= 2 && rest[0] == "element" && rest[1] != "active":
		id, key = rest[1], "element/:id"
		if len(rest) > 2 {
			key += "/" + rest[2]
		}
		p = param(rest, 3)
	case len(rest) == 2 && rest[0] == "cookie":
		key, p = "cookie/:name", rest[1]
	}
	switch method + " " + key {
	case "GET url":
		var u string
		return u, ss.evalInto("location.href", &u)
	case "POST url":
		u := str(body, "url")
		if u == "" {
			return nil, wderr("invalid argument", "url is required")
		}
		tab, err := ss.tab()
		if err != nil {
			return nil, err
		}
		_, err = ss.b.Navigate(tab, u)
		return nil, mapErr(err)
	case "GET title":
		var t string
		return t, ss.evalInto("document.title", &t)
	case "GET source":
		var t string
		return t, ss.evalInto("document.documentElement.outerHTML", &t)
	case "POST back", "POST forward", "POST refresh":
		tab, err := ss.tab()
		if err != nil {
			return nil, err
		}
		switch key {
		case "back":
			_, err = ss.b.Back(tab)
		case "forward":
			_, err = ss.b.Forward(tab)
		default:
			_, err = ss.b.Reload(tab)
		}
		if err != nil && strings.Contains(err.Error(), "no history") {
			err = nil // going back from the first page is not an error in WebDriver
		}
		return nil, mapErr(err)
	case "GET screenshot":
		tab, err := ss.tab()
		if err != nil {
			return nil, err
		}
		png, err := ss.b.Screenshot(tab, false)
		return base64.StdEncoding.EncodeToString(png), mapErr(err)
	case "GET timeouts":
		return map[string]any{"script": ss.script.Milliseconds(), "pageLoad": ss.pageLoad.Milliseconds(), "implicit": ss.implicit.Milliseconds()}, nil
	case "POST timeouts":
		ss.setTimeouts(body)
		return nil, nil

	case "GET window":
		if _, err := ss.tab(); err != nil {
			return nil, err
		}
		return ss.cur, nil
	case "GET window/handles":
		return append([]string{}, ss.handles...), nil
	case "POST window":
		h := str(body, "handle")
		for _, x := range ss.handles {
			if x == h {
				ss.cur = h
				return nil, nil
			}
		}
		return nil, wderr("no such window", "no window %q in this session (it has %d)", h, len(ss.handles))
	case "DELETE window":
		tab, err := ss.tab()
		if err != nil {
			return nil, err
		}
		_, err = ss.b.CloseTab(tab)
		if err != nil {
			return nil, mapErr(err)
		}
		ss.untrackTab(tab)
		var rest2 []string
		for _, h := range ss.handles {
			if h != tab {
				rest2 = append(rest2, h)
			}
		}
		ss.handles, ss.cur = rest2, ""
		if len(rest2) > 0 {
			ss.cur = rest2[len(rest2)-1]
		}
		return append([]string{}, ss.handles...), nil
	case "POST window/new":
		t, err := ss.b.NewTab("about:blank")
		if err != nil {
			return nil, mapErr(err)
		}
		ss.handles = append(ss.handles, t.TargetID())
		ss.cur = t.TargetID()
		ss.trackTab(ss.cur)
		typ := str(body, "type")
		if typ == "" {
			typ = "tab"
		}
		return map[string]any{"handle": ss.cur, "type": typ}, nil
	case "GET window/rect", "POST window/rect", "POST window/maximize", "POST window/minimize", "POST window/fullscreen":
		var r map[string]any
		return r, ss.evalInto("({x:screenX,y:screenY,width:outerWidth,height:outerHeight})", &r)

	case "POST element", "POST elements":
		return ss.find(str(body, "using"), str(body, "value"), "", key == "elements")
	case "POST element/:id/element", "POST element/:id/elements":
		return ss.find(str(body, "using"), str(body, "value"), id, key == "element/:id/elements")
	case "GET element/active":
		v, err := ss.js("active", nil, "")
		return v, err
	case "GET element/:id/text", "GET element/:id/name", "GET element/:id/rect", "GET element/:id/displayed",
		"GET element/:id/enabled", "GET element/:id/selected":
		return ss.js(map[string]string{"text": "text", "name": "name", "rect": "rect", "displayed": "displayed", "enabled": "enabled", "selected": "selected"}[rest[2]], map[string]any{"id": id}, "")
	case "GET element/:id/attribute":
		return ss.js("attr", map[string]any{"id": id, "name": p}, "")
	case "GET element/:id/property":
		return ss.js("prop", map[string]any{"id": id, "name": p}, "")
	case "GET element/:id/css":
		return ss.js("css", map[string]any{"id": id, "name": p}, "")
	case "POST element/:id/click":
		return nil, ss.click(id)
	case "POST element/:id/clear":
		_, err := ss.js("clear", map[string]any{"id": id}, "")
		return nil, err
	case "POST element/:id/value":
		text := str(body, "text")
		if text == "" {
			if arr, ok := body["value"].([]any); ok { // the legacy form: a list of strings
				for _, x := range arr {
					text += fmt.Sprint(x)
				}
			}
		}
		return nil, ss.sendKeys(id, text)

	case "POST execute/sync", "POST execute", "POST execute/async":
		script := str(body, "script")
		if script == "" {
			return nil, wderr("invalid argument", "script is required")
		}
		args, _ := body["args"].([]any)
		if args == nil {
			args = []any{}
		}
		return ss.js("exec", map[string]any{"args": args, "async": key == "execute/async", "timeout": ss.script.Milliseconds()}, script)

	case "POST alert/accept", "POST alert/dismiss":
		tab, err := ss.tab()
		if err != nil {
			return nil, err
		}
		if _, err := ss.b.Dialog(tab, key == "alert/accept", ""); err != nil {
			if strings.Contains(err.Error(), "no dialog") {
				return nil, wderr("no such alert", "no alert, confirm or prompt is open in this window")
			}
			return nil, mapErr(err)
		}
		return nil, nil
	case "GET alert/text", "POST alert/text":
		return nil, wderr("unsupported operation", "reading or filling an alert's text is not supported; accept or dismiss it")

	case "GET cookie":
		return ss.cookies("")
	case "GET cookie/:name":
		c, err := ss.cookies(p)
		if err != nil {
			return nil, err
		}
		if l := c.([]any); len(l) > 0 {
			return l[0], nil
		}
		return nil, wderr("no such cookie", "no cookie named %q on this page", p)
	case "POST cookie":
		return nil, ss.addCookie(body)
	case "DELETE cookie", "DELETE cookie/:name":
		return nil, ss.deleteCookies(p)

	case "POST actions":
		srcs, err := parseSources(body)
		if err != nil {
			return nil, err
		}
		return nil, ss.performActions(srcs)
	case "DELETE actions":
		return nil, ss.releaseActions()

	case "GET edgeai/downloads":
		if ss.downloads == "" {
			return nil, wderr("unsupported operation", "downloads are not enabled for this session (ask for se:downloadsEnabled or edgeai:downloadDir)")
		}
		return ss.downloadStatus(), nil
	case "GET se/files":
		names, err := ss.downloadNames()
		if err != nil {
			return nil, err
		}
		return map[string]any{"names": names}, nil
	case "POST se/files":
		zipped, err := ss.downloadZip(str(body, "name"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"contents": zipped}, nil
	case "DELETE se/files":
		return nil, ss.deleteDownloads()
	}
	return nil, wderr("unknown command", "%s /session/%s/%s is not supported", method, ss.id, strings.Join(rest, "/"))
}

func (ss *session) evalInto(expr string, out any) error { return ss.eval(expr, out) }

func (ss *session) find(using, value, root string, many bool) (any, error) {
	deadline := time.Now().Add(ss.implicit)
	for {
		raw, err := ss.js("find", map[string]any{"using": using, "value": value, "root": root}, "")
		if err != nil {
			return nil, err
		}
		var list []json.RawMessage
		_ = json.Unmarshal(raw, &list)
		if len(list) > 0 || !time.Now().Before(deadline) {
			if many {
				if list == nil {
					list = []json.RawMessage{}
				}
				return list, nil
			}
			if len(list) == 0 {
				return nil, wderr("no such element", "no element matches %s %q (waited %s; the page may still be loading, or the element is inside a frame, which is not supported yet)", using, value, ss.implicit)
			}
			return list[0], nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (ss *session) click(id string) error {
	raw, err := ss.retry("point", map[string]any{"id": id})
	if err != nil {
		return err
	}
	var p struct {
		X, Y   float64
		Option bool
	}
	_ = json.Unmarshal(raw, &p)
	if p.Option {
		_, err := ss.js("optclick", map[string]any{"id": id}, "")
		return err
	}
	tab, err := ss.tab()
	if err != nil {
		return err
	}
	_, err = ss.b.ClickAt(tab, p.X, p.Y)
	return mapErr(err)
}

func (ss *session) sendKeys(id, text string) error {
	raw, err := ss.retry("prepare", map[string]any{"id": id})
	if err != nil {
		return err
	}
	var p struct{ File bool }
	_ = json.Unmarshal(raw, &p)
	if p.File {
		return wderr("unsupported operation", "uploading a file through a file input is not supported yet")
	}
	tab, err := ss.tab()
	if err != nil {
		return err
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return mapErr(err)
	}
	return mapErr(typeKeys(ss.b, sid, text))
}

// ---------------------------------------------------------------- cookies

func (ss *session) cookies(name string) (any, error) {
	tab, err := ss.tab()
	if err != nil {
		return nil, err
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return nil, mapErr(err)
	}
	var u string
	if err := ss.eval("location.href", &u); err != nil {
		return nil, err
	}
	var r struct {
		Cookies []struct {
			Name, Value, Domain, Path, SameSite string
			Expires                             float64
			HTTPOnly, Secure, Session           bool
		} `json:"cookies"`
	}
	if err := ss.b.Call(sid, "Network.getCookies", map[string]any{"urls": []string{u}}, &r); err != nil {
		return nil, mapErr(err)
	}
	out := []any{}
	for _, c := range r.Cookies {
		if name != "" && c.Name != name {
			continue
		}
		m := map[string]any{"name": c.Name, "value": c.Value, "path": c.Path, "domain": c.Domain, "secure": c.Secure, "httpOnly": c.HTTPOnly}
		if !c.Session && c.Expires > 0 {
			m["expiry"] = int64(c.Expires)
		}
		if c.SameSite != "" {
			m["sameSite"] = c.SameSite
		}
		out = append(out, m)
	}
	return out, nil
}

func (ss *session) addCookie(body map[string]any) error {
	c, _ := body["cookie"].(map[string]any)
	name, value := str(c, "name"), str(c, "value")
	if name == "" {
		return wderr("invalid argument", "cookie.name is required")
	}
	tab, err := ss.tab()
	if err != nil {
		return err
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return mapErr(err)
	}
	params := map[string]any{"name": name, "value": value, "path": "/"}
	if p := str(c, "path"); p != "" {
		params["path"] = p
	}
	if d := str(c, "domain"); d != "" {
		params["domain"] = d
	} else {
		var u string
		if err := ss.eval("location.href", &u); err != nil {
			return err
		}
		params["url"] = u
	}
	for _, k := range []string{"secure", "httpOnly"} {
		if v, ok := c[k].(bool); ok {
			params[k] = v
		}
	}
	if v, ok := c["expiry"].(float64); ok {
		params["expires"] = v
	}
	if v := str(c, "sameSite"); v != "" {
		params["sameSite"] = v
	}
	var r struct{ Success bool }
	if err := ss.b.Call(sid, "Network.setCookie", params, &r); err != nil {
		return mapErr(err)
	}
	if !r.Success {
		return wderr("unable to set cookie", "the browser refused cookie %q (check its domain, secure and sameSite)", name)
	}
	return nil
}

func (ss *session) deleteCookies(name string) error {
	tab, err := ss.tab()
	if err != nil {
		return err
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return mapErr(err)
	}
	cur, err := ss.cookies(name)
	if err != nil {
		return err
	}
	var u string
	if err := ss.eval("location.href", &u); err != nil {
		return err
	}
	for _, c := range cur.([]any) {
		m := c.(map[string]any)
		if err := ss.b.Call(sid, "Network.deleteCookies", map[string]any{"name": m["name"], "url": u}, nil); err != nil {
			return mapErr(err)
		}
	}
	return nil
}
