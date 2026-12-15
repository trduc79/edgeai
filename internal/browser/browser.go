// Package browser is a small, AI-oriented layer over raw CDP: tabs, page
// snapshot with numbered element refs, real (trusted) mouse/keyboard input,
// screenshots. It attaches to an Edge you already run and never closes it.
package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"edgeai/internal/cdp"
)

// Browser holds one CDP connection plus per-tab sessions.
type Browser struct {
	Opts     cdp.Options
	Timeout  time.Duration // per-command timeout
	Endpoint string
	Source   string

	mu       sync.Mutex
	conn     *cdp.Conn
	sessions map[string]string // targetId -> sessionId
	selected string            // targetId
}

// Tab describes one open tab.
type Tab struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Selected bool   `json:"selected"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	targetID string
}

func New(o cdp.Options) *Browser {
	return &Browser{Opts: o, Timeout: 30 * time.Second, sessions: map[string]string{}}
}

func (b *Browser) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), b.Timeout)
}

// Connect attaches to Edge (no-op if already connected).
func (b *Browser) Connect() (*cdp.Conn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		select {
		case <-b.conn.Done():
			b.conn = nil
			b.sessions = map[string]string{}
		default:
			return b.conn, nil
		}
	}
	ws, src, err := cdp.Resolve(b.Opts)
	if err != nil {
		return nil, err
	}
	// 60s: in attach mode Edge may ask the user to allow the connection.
	c, err := cdp.Dial(ws, 60*time.Second)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", ws, err)
	}
	b.conn, b.Endpoint, b.Source = c, ws, src
	if b.selected == "" {
		b.selected = loadSelected()
	}
	return c, nil
}

// Close detaches. Edge and all tabs stay open.
func (b *Browser) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		_ = b.conn.Close()
		b.conn = nil
	}
}

func (b *Browser) call(session, method string, params, out any) error {
	c, err := b.Connect()
	if err != nil {
		return err
	}
	ctx, cancel := b.ctx()
	defer cancel()
	return c.Call(ctx, session, method, params, out)
}

// Version returns the browser product string.
func (b *Browser) Version() (string, error) {
	var v struct {
		Product string `json:"product"`
	}
	err := b.call("", "Browser.getVersion", nil, &v)
	return v.Product, err
}

// Tabs lists page targets in the browser's own (stable) order.
func (b *Browser) Tabs() ([]Tab, error) {
	var r struct {
		TargetInfos []struct {
			TargetID, Type, Title, URL string
		} `json:"targetInfos"`
	}
	if err := b.call("", "Target.getTargets", nil, &r); err != nil {
		return nil, err
	}
	var tabs []Tab
	for _, t := range r.TargetInfos {
		if t.Type != "page" {
			continue
		}
		tabs = append(tabs, Tab{Index: len(tabs), ID: shortID(t.TargetID), Title: t.Title, URL: t.URL, targetID: t.TargetID})
	}
	sel := b.selectedIn(tabs)
	for i := range tabs {
		tabs[i].Selected = tabs[i].targetID == sel
	}
	return tabs, nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (b *Browser) selectedIn(tabs []Tab) string {
	for _, t := range tabs {
		if t.targetID == b.selected {
			return t.targetID
		}
	}
	if len(tabs) > 0 {
		return tabs[0].targetID
	}
	return ""
}

// resolve turns "" (selected tab), an index ("2") or an id prefix ("4F6D") into a target id.
func (b *Browser) resolve(tab string) (string, error) {
	tabs, err := b.Tabs()
	if err != nil {
		return "", err
	}
	if len(tabs) == 0 {
		return "", errors.New("no open tabs")
	}
	if tab == "" {
		return b.selectedIn(tabs), nil
	}
	if n, err := strconv.Atoi(tab); err == nil && len(tab) < 4 {
		if n < 0 || n >= len(tabs) {
			return "", fmt.Errorf("tab %d does not exist (0..%d)", n, len(tabs)-1)
		}
		return tabs[n].targetID, nil
	}
	for _, t := range tabs {
		if strings.HasPrefix(t.targetID, strings.ToUpper(tab)) {
			return t.targetID, nil
		}
	}
	return "", fmt.Errorf("no tab with id %q", tab)
}

func (b *Browser) session(targetID string) (string, error) {
	b.mu.Lock()
	s, ok := b.sessions[targetID]
	b.mu.Unlock()
	if ok {
		return s, nil
	}
	var r struct {
		SessionID string `json:"sessionId"`
	}
	if err := b.call("", "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, &r); err != nil {
		return "", err
	}
	b.mu.Lock()
	b.sessions[targetID] = r.SessionID
	b.mu.Unlock()
	return r.SessionID, nil
}

// on resolves a tab and returns its session.
func (b *Browser) on(tab string) (sid, targetID string, err error) {
	targetID, err = b.resolve(tab)
	if err != nil {
		return "", "", err
	}
	sid, err = b.session(targetID)
	return sid, targetID, err
}

// Select makes a tab the default target and brings it to the front.
func (b *Browser) Select(tab string) (Tab, error) {
	id, err := b.resolve(tab)
	if err != nil {
		return Tab{}, err
	}
	_ = b.call("", "Target.activateTarget", map[string]any{"targetId": id}, nil)
	b.selected = id
	saveSelected(id)
	return b.tabInfo(id)
}

func (b *Browser) tabInfo(id string) (Tab, error) {
	tabs, err := b.Tabs()
	if err != nil {
		return Tab{}, err
	}
	for _, t := range tabs {
		if t.targetID == id {
			return t, nil
		}
	}
	return Tab{}, errors.New("tab disappeared")
}

// NewTab opens a tab (optionally at url), selects it and waits for load.
func (b *Browser) NewTab(url string) (Tab, error) {
	if url == "" {
		url = "about:blank"
	}
	var r struct {
		TargetID string `json:"targetId"`
	}
	if err := b.call("", "Target.createTarget", map[string]any{"url": url}, &r); err != nil {
		return Tab{}, err
	}
	b.selected = r.TargetID
	saveSelected(r.TargetID)
	if sid, err := b.session(r.TargetID); err == nil {
		b.waitLoad(sid, 30*time.Second)
	}
	return b.tabInfo(r.TargetID)
}

// CloseTab closes a tab.
func (b *Browser) CloseTab(tab string) (string, error) {
	id, err := b.resolve(tab)
	if err != nil {
		return "", err
	}
	if err := b.call("", "Target.closeTarget", map[string]any{"targetId": id}, nil); err != nil {
		return "", err
	}
	if b.selected == id {
		b.selected = ""
		saveSelected("")
	}
	return shortID(id), nil
}

// Navigate loads url in a tab and waits for the DOM to be ready.
func (b *Browser) Navigate(tab, url string) (Tab, error) {
	sid, id, err := b.on(tab)
	if err != nil {
		return Tab{}, err
	}
	if !regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`).MatchString(url) {
		url = "https://" + url
	}
	var r struct {
		ErrorText string `json:"errorText"`
	}
	if err := b.call(sid, "Page.navigate", map[string]any{"url": url}, &r); err != nil {
		return Tab{}, err
	}
	if r.ErrorText != "" {
		return Tab{}, fmt.Errorf("navigation failed: %s", r.ErrorText)
	}
	time.Sleep(150 * time.Millisecond)
	b.waitLoad(sid, 30*time.Second)
	return b.tabInfo(id)
}

// Back goes one step back in history.
func (b *Browser) Back(tab string) (Tab, error) {
	sid, id, err := b.on(tab)
	if err != nil {
		return Tab{}, err
	}
	var h struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := b.call(sid, "Page.getNavigationHistory", nil, &h); err != nil {
		return Tab{}, err
	}
	if h.CurrentIndex == 0 {
		return Tab{}, errors.New("no history to go back to")
	}
	if err := b.call(sid, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[h.CurrentIndex-1].ID}, nil); err != nil {
		return Tab{}, err
	}
	time.Sleep(150 * time.Millisecond)
	b.waitLoad(sid, 30*time.Second)
	return b.tabInfo(id)
}

func (b *Browser) waitLoad(sid string, max time.Duration) {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		var state string
		if err := b.eval(sid, "document.readyState", &state); err == nil && (state == "complete" || state == "interactive") {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// eval runs JS in the page and JSON-decodes the value into out.
func (b *Browser) eval(sid, expr string, out any) error {
	var r struct {
		Result struct {
			Type        string          `json:"type"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	err := b.call(sid, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": true, "awaitPromise": true, "userGesture": true,
	}, &r)
	if err != nil {
		return err
	}
	if r.ExceptionDetails != nil {
		msg := r.ExceptionDetails.Exception.Description
		if msg == "" {
			msg = r.ExceptionDetails.Text
		}
		return fmt.Errorf("page error: %s", msg)
	}
	if out == nil {
		return nil
	}
	if len(r.Result.Value) == 0 {
		// undefined / non-serialisable: fall back to the description
		raw, _ := json.Marshal(r.Result.Description)
		return json.Unmarshal(raw, out)
	}
	return json.Unmarshal(r.Result.Value, out)
}

// Eval runs arbitrary JS. Statements containing `return` are wrapped in an async function.
func (b *Browser) Eval(tab, expr string) (any, error) {
	sid, _, err := b.on(tab)
	if err != nil {
		return nil, err
	}
	if regexp.MustCompile(`\breturn\b`).MatchString(expr) {
		expr = "(async () => {" + expr + "})()"
	}
	var v any
	err = b.eval(sid, expr, &v)
	return v, err
}

// Text returns the page's visible text (truncated).
func (b *Browser) Text(tab string, maxChars int) (string, error) {
	sid, id, err := b.on(tab)
	if err != nil {
		return "", err
	}
	var s string
	if err := b.eval(sid, "document.body ? document.body.innerText : ''", &s); err != nil {
		return "", err
	}
	if maxChars > 0 && len(s) > maxChars {
		s = s[:maxChars] + "\n…[truncated]"
	}
	t, _ := b.tabInfo(id)
	return fmt.Sprintf("URL: %s\nTitle: %s\n\n%s", t.URL, t.Title, s), nil
}

// Snapshot lists headings and interactive elements with refs usable by Click/Type.
func (b *Browser) Snapshot(tab string, limit int) (string, error) {
	sid, id, err := b.on(tab)
	if err != nil {
		return "", err
	}
	if limit <= 0 {
		limit = 400
	}
	var lines []string
	if err := b.eval(sid, fmt.Sprintf("(%s)(%d)", snapshotJS, limit), &lines); err != nil {
		return "", err
	}
	t, _ := b.tabInfo(id)
	return fmt.Sprintf("URL: %s\nTitle: %s\nRefs: use the [number] as target for click/type.\n\n%s",
		t.URL, t.Title, strings.Join(lines, "\n")), nil
}

type point struct {
	X, Y  float64
	Found bool
	Desc  string
}

// locate scrolls the target into view and returns its centre in CSS pixels.
func (b *Browser) locate(sid, target string) (point, error) {
	var p point
	t, _ := json.Marshal(target)
	if err := b.eval(sid, fmt.Sprintf("(%s)(%s)", locateJS, t), &p); err != nil {
		return p, err
	}
	if !p.Found {
		return p, fmt.Errorf("element not found: %s (take a new snapshot; refs reset when the page changes)", target)
	}
	return p, nil
}

// Click performs a real mouse click on a ref ("12"), CSS selector, or "text=..." target.
func (b *Browser) Click(tab, target string) (string, error) {
	sid, _, err := b.on(tab)
	if err != nil {
		return "", err
	}
	p, err := b.locate(sid, target)
	if err != nil {
		return "", err
	}
	for _, ev := range []map[string]any{
		{"type": "mouseMoved", "x": p.X, "y": p.Y},
		{"type": "mousePressed", "x": p.X, "y": p.Y, "button": "left", "clickCount": 1},
		{"type": "mouseReleased", "x": p.X, "y": p.Y, "button": "left", "clickCount": 1},
	} {
		if err := b.call(sid, "Input.dispatchMouseEvent", ev, nil); err != nil {
			return "", err
		}
	}
	return "clicked " + p.Desc, nil
}

// Type focuses target, replaces its content (unless appendText) and types text.
func (b *Browser) Type(tab, target, text string, submit, appendText bool) (string, error) {
	sid, _, err := b.on(tab)
	if err != nil {
		return "", err
	}
	p, err := b.locate(sid, target)
	if err != nil {
		return "", err
	}
	t, _ := json.Marshal(target)
	if err := b.eval(sid, fmt.Sprintf("(%s)(%s, %v)", focusJS, t, !appendText), nil); err != nil {
		return "", err
	}
	if err := b.call(sid, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
		return "", err
	}
	if submit {
		if err := b.pressOn(sid, "Enter"); err != nil {
			return "", err
		}
	}
	return "typed into " + p.Desc, nil
}

// Press sends a key or chord such as "Enter", "Escape", "Control+A".
func (b *Browser) Press(tab, key string) error {
	sid, _, err := b.on(tab)
	if err != nil {
		return err
	}
	return b.pressOn(sid, key)
}

func (b *Browser) pressOn(sid, chord string) error {
	parts := strings.Split(chord, "+")
	key := parts[len(parts)-1]
	mods := 0
	for _, m := range parts[:len(parts)-1] {
		switch strings.ToLower(m) {
		case "alt":
			mods |= 1
		case "control", "ctrl":
			mods |= 2
		case "meta", "cmd", "win":
			mods |= 4
		case "shift":
			mods |= 8
		}
	}
	k := keyInfo(key)
	down := map[string]any{"type": "keyDown", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods}
	if k.text != "" && mods&^8 == 0 {
		down["text"] = k.text
	} else {
		down["type"] = "rawKeyDown"
	}
	if err := b.call(sid, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	return b.call(sid, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods}, nil)
}

// Scroll wheels the page by dy CSS pixels (negative = up).
func (b *Browser) Scroll(tab string, dy float64) error {
	sid, _, err := b.on(tab)
	if err != nil {
		return err
	}
	var vp struct{ W, H float64 }
	_ = b.eval(sid, "({W: innerWidth, H: innerHeight})", &vp)
	err = b.call(sid, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseWheel", "x": vp.W / 2, "y": vp.H / 2, "deltaX": 0, "deltaY": dy,
	}, nil)
	time.Sleep(400 * time.Millisecond) // wheel scrolling is applied asynchronously
	return err
}

// WaitFor polls until target exists or timeout.
func (b *Browser) WaitFor(tab, target string, timeout time.Duration) error {
	sid, _, err := b.on(tab)
	if err != nil {
		return err
	}
	t, _ := json.Marshal(target)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var ok bool
		if b.eval(sid, fmt.Sprintf("(%s)(%s, true)", locateJS, t), &struct{ Found *bool }{&ok}) == nil && ok {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", target)
}

// Dialog accepts or dismisses a pending alert/confirm/prompt (they block the page).
func (b *Browser) Dialog(tab string, accept bool, promptText string) error {
	sid, _, err := b.on(tab)
	if err != nil {
		return err
	}
	return b.call(sid, "Page.handleJavaScriptDialog", map[string]any{"accept": accept, "promptText": promptText}, nil)
}

// Screenshot returns PNG bytes. The tab is brought to front first (background tabs don't paint).
func (b *Browser) Screenshot(tab string, fullPage bool) ([]byte, error) {
	sid, id, err := b.on(tab)
	if err != nil {
		return nil, err
	}
	_ = b.call("", "Target.activateTarget", map[string]any{"targetId": id}, nil)
	params := map[string]any{"format": "png"}
	if fullPage {
		var m struct {
			CSSContentSize struct{ Width, Height float64 } `json:"cssContentSize"`
		}
		if err := b.call(sid, "Page.getLayoutMetrics", nil, &m); err == nil {
			params["captureBeyondViewport"] = true
			params["clip"] = map[string]any{"x": 0, "y": 0, "width": m.CSSContentSize.Width, "height": m.CSSContentSize.Height, "scale": 1}
		}
	}
	var r struct {
		Data string `json:"data"`
	}
	if err := b.call(sid, "Page.captureScreenshot", params, &r); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(r.Data)
}

// --- selected-tab persistence for the CLI (each CLI call is a new process) ---

func stateFile() string { return filepath.Join(os.TempDir(), "edgeai-selected-tab") }
func loadSelected() string {
	b, _ := os.ReadFile(stateFile())
	return strings.TrimSpace(string(b))
}
func saveSelected(id string) { _ = os.WriteFile(stateFile(), []byte(id), 0o600) }
