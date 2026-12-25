// Package browser is a small, AI-oriented layer over raw CDP: tabs, page
// snapshot with numbered element refs, real (trusted) mouse/keyboard input,
// screenshots. It attaches to an Edge you already run and never closes it.
package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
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
	*core // the connection, shared by every view of it

	Opts    cdp.Options
	Timeout time.Duration // per-command timeout
	// OnDialog answers JS dialogs opened by an action: "accept", "dismiss", or ""
	// to leave them open for an explicit Dialog() call (needs a persistent
	// connection, e.g. MCP mode: a new connection cannot see an older dialog).
	OnDialog string

	selected string // targetId: this view's default tab

	// Owner names who is acting (an MCP session, a job); "" for a plain CLI call. Tabs are
	// leased to owners (see lease.go). Isolate opens the tabs this view creates in a window
	// of its own; Hold leases every tab it attaches to for as long as it lives (a job).
	Owner   string
	Label   string // what the owner is doing (shown to anyone who meets its tabs)
	Isolate bool
	Hold    bool
}

// core is the part of a Browser that all its views share: one CDP connection and its sessions.
type core struct {
	Endpoint string
	Source   string

	mu       sync.Mutex
	conn     *cdp.Conn
	sessions map[string]string // targetId -> sessionId
	ev       *events
	enabled  map[string]bool // sessionId -> feedback domains enabled
	pump     map[string]bool // sessionId -> page is hidden: force frames while waiting (Teams)
	awake    map[string]bool // sessionId -> focus emulation is on, so a minimized or covered tab keeps rendering (mirror.go)
	leases   leaseBook
	casts    sync.Map // targetId -> *screencast (mirror.go)

	wins    []*winSlot          // the window pool (window.go)
	winOf   map[string]*winSlot // owner -> its window
	opened  map[string][]string // owner -> tabs it opened in its window
	janitor bool
	closed  bool
}

// Tab describes one open tab.
type Tab struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Selected bool   `json:"selected"`
	Busy     string `json:"busy,omitempty"` // leased to someone else: who and for what
	Title    string `json:"title"`
	URL      string `json:"url"`
	targetID string
}

// View returns another handle on the same connection that acts as owner: it has its own
// default tab and dialog setting, and the leases it takes are the owner's.
func (b *Browser) View(owner string, isolate, hold bool) *Browser {
	nb := &Browser{core: b.core, Opts: b.Opts, Timeout: b.Timeout, OnDialog: b.OnDialog, selected: b.selected,
		Owner: owner, Isolate: isolate, Hold: hold}
	if nb.selected == "" {
		nb.selected = nb.loadSelected()
	}
	return nb
}

// remember makes id this view's default tab; only a plain CLI call shares it through a file.
func (b *Browser) remember(id string) {
	b.selected = id
	if b.Owner == "" {
		b.saveSelected(id)
	}
}

func New(o cdp.Options) *Browser {
	return &Browser{Opts: o, Timeout: 30 * time.Second, core: &core{sessions: map[string]string{}, ev: newEvents(), enabled: map[string]bool{}, winOf: map[string]*winSlot{}, opened: map[string][]string{}}}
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
			b.ev = newEvents()
			b.enabled = map[string]bool{}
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
		hint := ""
		msg := err.Error()
		switch {
		case strings.Contains(msg, "refused") || strings.Contains(msg, "actively refused"):
			hint = "\nHint: nothing is listening. " + src + " is probably stale: Edge was closed or debugging was switched off. " +
				"Re-enable it (edge://inspect/#remote-debugging) or relaunch the clone."
		case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline"):
			hint = "\nHint: Edge did not accept the connection in time. In attach mode, look for an \"Allow remote debugging?\" prompt in Edge."
		case strings.Contains(msg, "HTTP 403") || strings.Contains(msg, "HTTP 4"):
			hint = "\nHint: Edge refused the connection (the prompt was declined, or policy blocks remote debugging)."
		}
		return nil, fmt.Errorf("connect %s: %w%s", ws, err, hint)
	}
	c.Subscribe(b.ev.handle)
	b.conn, b.Endpoint, b.Source = c, ws, src
	if b.selected == "" {
		b.selected = b.loadSelected()
	}
	return c, nil
}

// Close detaches. Edge and all tabs stay open.
func (b *Browser) Close() {
	b.leases.releaseAll()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.conn != nil {
		_ = b.conn.Close()
		b.conn = nil
	}
}

func (b *Browser) Call(session, method string, params, out any) error {
	c, err := b.Connect()
	if err != nil {
		return err
	}
	ctx, cancel := b.ctx()
	defer cancel()
	return c.Call(ctx, session, method, params, out)
}

// callWatch is call() for commands that a JavaScript dialog can block (input
// events, insertText, evaluate). If a dialog opens while waiting, it returns at
// once with errDialogOpened instead of hanging until the dialog is answered.
func (b *Browser) CallWatch(sid, method string, params, out any) error {
	c, err := b.Connect()
	if err != nil {
		return err
	}
	ctx, cancel := b.ctx()
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx, sid, method, params, out); cancel() }()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-tick.C:
			if b.ev.dialog(sid) != nil {
				return errDialogOpened // the pending call finishes when the dialog closes
			}
		}
	}
}

var errDialogOpened = errors.New("a dialog opened")

// Version returns the browser product string.
func (b *Browser) Version() (string, error) {
	var v struct {
		Product string `json:"product"`
	}
	err := b.Call("", "Browser.getVersion", nil, &v)
	return v.Product, err
}

// Tabs lists page targets in the browser's own (stable) order.
func (b *Browser) Tabs() ([]Tab, error) {
	var r struct {
		TargetInfos []struct {
			TargetID, Type, Title, URL string
		} `json:"targetInfos"`
	}
	if err := b.Call("", "Target.getTargets", nil, &r); err != nil {
		return nil, err
	}
	var tabs []Tab
	leased := ActiveLeases()
	for _, t := range r.TargetInfos {
		if t.Type != "page" {
			continue
		}
		tab := Tab{Index: len(tabs), ID: ShortID(t.TargetID), Title: t.Title, URL: t.URL, targetID: t.TargetID}
		if li, ok := leased[tabKey(t.TargetID)]; ok && li.Owner != b.Owner {
			tab.Busy = li.String() // someone else is driving it
		}
		tabs = append(tabs, tab)
	}
	sel := b.selectedIn(tabs)
	for i := range tabs {
		tabs[i].Selected = tabs[i].targetID == sel
	}
	return tabs, nil
}

type rawTarget struct {
	TargetID, Type, Title, URL string
	OpenerID                   string `json:"openerId"`
}

func (b *Browser) rawTargets() ([]rawTarget, error) {
	var r struct {
		TargetInfos []rawTarget `json:"targetInfos"`
	}
	err := b.Call("", "Target.getTargets", nil, &r)
	return r.TargetInfos, err
}

func (b *Browser) targetURL(id string) (string, error) {
	var r struct {
		TargetInfo rawTarget `json:"targetInfo"`
	}
	err := b.Call("", "Target.getTargetInfo", map[string]any{"targetId": id}, &r)
	return r.TargetInfo.URL, err
}

// Mode tells whether we are attached to the real profile, a clone, or an explicit endpoint.
func (b *Browser) Mode() string {
	if b.Source == "explicit" || b.Source == "" {
		return "explicit endpoint"
	}
	def, _ := cdp.DefaultUserDataDir(cdp.Options{}.FromEnv().Channel)
	if strings.EqualFold(filepath.Clean(filepath.Dir(b.Source)), filepath.Clean(def)) {
		return "attach (your real profile)"
	}
	return "separate user-data-dir (clone/test profile)"
}

func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (b *Browser) selectedIn(tabs []Tab) string {
	for _, t := range tabs {
		if t.targetID == b.selected && t.Busy == "" {
			return t.targetID
		}
	}
	if b.Owner == "" { // another process (the CLI) may have chosen a tab since this one last looked
		if id := b.loadSelected(); id != "" && id != b.selected {
			for _, t := range tabs {
				if t.targetID == id && t.Busy == "" {
					b.selected = id
					return id
				}
			}
		}
	}
	for _, t := range tabs { // the default tab is gone or in use: any tab nobody else is driving
		if t.Busy == "" {
			return t.targetID
		}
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

// enable turns on the domains that feed per-action feedback. Page.enable comes
// first because it re-reports a dialog that is already open; the others can stall
// while a dialog blocks the page, so they are retried later in that case.
func (b *Browser) enable(sid string) error {
	b.mu.Lock()
	done := b.enabled[sid]
	b.mu.Unlock()
	if done || b.ev.dialog(sid) != nil {
		return nil
	}
	for _, m := range []string{"Page.enable", "Runtime.enable", "Log.enable", "Network.enable"} {
		if err := b.CallT(sid, m, nil, nil, 3*time.Second); err != nil {
			if b.ev.dialog(sid) != nil {
				return nil
			}
			if strings.Contains(err.Error(), "deadline") {
				return errBlocked
			}
			return err
		}
	}
	b.mu.Lock()
	b.enabled[sid] = true
	b.mu.Unlock()
	return nil
}

var errBlocked = errors.New("this tab is not responding. Most likely a JavaScript dialog (alert/confirm/prompt) " +
	"opened before this connection is blocking it, or a script is stuck. If Edge shows a dialog, answer it there; " +
	"otherwise close the tab (`close <tab>`) or select another one")

func (b *Browser) CallT(sid, method string, params, out any, d time.Duration) error {
	c, err := b.Connect()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	return c.Call(ctx, sid, method, params, out)
}

func (b *Browser) Session(targetID string) (string, error) {
	if err := b.checkTab(targetID); err != nil {
		return "", err
	}
	b.mu.Lock()
	s, ok := b.sessions[targetID]
	b.mu.Unlock()
	if ok {
		return s, b.enable(s)
	}
	var r struct {
		SessionID string `json:"sessionId"`
	}
	if err := b.Call("", "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, &r); err != nil {
		return "", err
	}
	b.mu.Lock()
	b.sessions[targetID] = r.SessionID
	b.mu.Unlock()
	b.ev.track(r.SessionID, targetID)
	return r.SessionID, b.enable(r.SessionID)
}

// on resolves a tab and returns its session.
func (b *Browser) On(tab string) (sid, targetID string, err error) {
	targetID, err = b.resolve(tab)
	if err != nil {
		return "", "", err
	}
	sid, err = b.Session(targetID)
	return sid, targetID, err
}

// Select makes a tab the default target and brings it to the front.
func (b *Browser) Select(tab string) (Tab, error) {
	id, err := b.resolve(tab)
	if err != nil {
		return Tab{}, err
	}
	_ = b.Call("", "Target.activateTarget", map[string]any{"targetId": id}, nil)
	b.remember(id)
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
	seq := b.ev.mark()
	id, err := b.createTab(url) // in this owner's own window when the view isolates
	if err != nil {
		return Tab{}, err
	}
	if err := b.claim(id, b.Label); err != nil { // the tab belongs to whoever opened it
		return Tab{}, err
	}
	b.remember(id)
	sid, err := b.Session(id)
	if err == nil {
		if url != "about:blank" {
			if _, problem := b.waitFreshSince(sid, seq, 30*time.Second); problem != "" {
				t, _ := b.tabInfo(id)
				return t, fmt.Errorf("could not load %s: %s%s", url, problem, networkHint(problem))
			}
		} else {
			b.waitLoad(sid, 5*time.Second)
		}
	}
	return b.tabInfo(id)
}

// OpenBackground opens url in a tab without activating it or changing the
// selected target.
func (b *Browser) OpenBackground(url string) (Tab, error) {
	var r struct {
		TargetID string `json:"targetId"`
	}
	if err := b.Call("", "Target.createTarget", map[string]any{"url": url, "background": true}, &r); err != nil {
		return Tab{}, err
	}
	if err := b.claim(r.TargetID, b.Label); err != nil {
		return Tab{}, err
	}
	sid, err := b.Session(r.TargetID)
	if err != nil {
		return Tab{}, err
	}
	b.SetPump(sid, true)
	b.waitLoad(sid, 10*time.Second)
	return b.tabInfo(r.TargetID)
}

// CloseTab closes a tab.
func (b *Browser) CloseTab(tab string) (string, error) {
	id, err := b.resolve(tab)
	if err != nil {
		return "", err
	}
	if err := b.Call("", "Target.closeTarget", map[string]any{"targetId": id}, nil); err != nil {
		return "", err
	}
	if b.selected == id {
		b.remember("")
	}
	b.leases.release(tabKey(id), b.Owner)
	return ShortID(id), nil
}

// Navigate loads url in a tab and waits for the DOM to be ready. A page that
// cannot be reached (no network, DNS failure, refused connection, ...) is an
// error at once, with Edge's own reason, instead of a silent wait.
func (b *Browser) Navigate(tab, url string) (*Feedback, error) {
	if !regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`).MatchString(url) {
		url = "https://" + url
	}
	fb, err := b.observe("navigate", tab, func(sid, _ string) (string, error) {
		var r struct {
			ErrorText string `json:"errorText"`
		}
		if err := b.CallT(sid, "Page.navigate", map[string]any{"url": url}, &r, 15*time.Second); err != nil {
			if isTimeoutErr(err) {
				return "", fmt.Errorf("navigation to %s did not start within 15s (Edge is not responding)%s", url, networkHint(err.Error()))
			}
			return "", err
		}
		if r.ErrorText != "" {
			return "", fmt.Errorf("could not load %s: %s%s", url, r.ErrorText, networkHint(r.ErrorText))
		}
		return "opened " + url, nil
	})
	if err != nil {
		return nil, err
	}
	if fb != nil && fb.LoadError != "" {
		return fb, fmt.Errorf("could not load %s: %s%s", url, fb.LoadError, networkHint(fb.LoadError))
	}
	return fb, nil
}

// Back goes one step back in history.
func (b *Browser) Back(tab string) (*Feedback, error) { return b.history("back", tab, -1) }

// Forward goes one step forward in history.
func (b *Browser) Forward(tab string) (*Feedback, error) { return b.history("forward", tab, 1) }

// loadErr turns a reported page-load failure into an error, so an explicit
// navigation never looks successful when the page could not be reached.
func loadErr(fb *Feedback) error {
	if fb != nil && fb.LoadError != "" {
		return fmt.Errorf("could not load the page: %s%s", fb.LoadError, networkHint(fb.LoadError))
	}
	return nil
}

// history moves delta entries through the tab's navigation history.
func (b *Browser) history(name, tab string, delta int) (*Feedback, error) {
	fb, err := b.observe(name, tab, func(sid, _ string) (string, error) {
		var h struct {
			CurrentIndex int `json:"currentIndex"`
			Entries      []struct {
				ID  int    `json:"id"`
				URL string `json:"url"`
			} `json:"entries"`
		}
		if err := b.Call(sid, "Page.getNavigationHistory", nil, &h); err != nil {
			return "", err
		}
		i := h.CurrentIndex + delta
		if i < 0 {
			return "", errors.New("no history to go back to in this tab")
		}
		if i >= len(h.Entries) {
			return "", errors.New("no history to go forward to in this tab")
		}
		e := h.Entries[i]
		if err := b.Call(sid, "Page.navigateToHistoryEntry", map[string]any{"entryId": e.ID}, nil); err != nil {
			return "", err
		}
		if delta < 0 {
			return "went back to " + e.URL, nil
		}
		return "went forward to " + e.URL, nil
	})
	if err != nil {
		return nil, err
	}
	return fb, loadErr(fb)
}

// muteJS mutes (or unmutes) the page's sound from inside the page: media elements, Web Audio contexts, and
// media that starts later. CDP has no per-tab mute, so this is best effort and lasts until the page navigates.
const muteJS = `(on=>{const w=window;if(!w.__eaiMute){const st=w.__eaiMute={on:false,ctx:new Set()};
 const apply=m=>{try{m.muted=st.on}catch(e){}};
 const play=HTMLMediaElement.prototype.play;HTMLMediaElement.prototype.play=function(){apply(this);return play.apply(this,arguments)};
 for(const k of ['AudioContext','webkitAudioContext']){const C=w[k];if(!C)continue;
  w[k]=new Proxy(C,{construct(t,a,n){const c=Reflect.construct(t,a,n);st.ctx.add(c);if(st.on)c.suspend().catch(()=>{});return c}})}}
 const st=w.__eaiMute;st.on=on;let n=0;
 document.querySelectorAll('audio,video').forEach(m=>{m.muted=on;n++});
 st.ctx.forEach(c=>{try{on?c.suspend():c.resume()}catch(e){}});
 return {muted:on,media:n,contexts:st.ctx.size}})(%v)`

// Mute silences (on) or restores (off) the sound of a tab.
func (b *Browser) Mute(tab string, on bool) (map[string]any, error) {
	sid, _, err := b.On(tab)
	if err != nil {
		return nil, err
	}
	var r map[string]any
	if err := b.evalT(sid, fmt.Sprintf(muteJS, on), &r, 5*time.Second); err != nil {
		return nil, err
	}
	return r, nil
}

// Reload reloads the tab's current page.
func (b *Browser) Reload(tab string) (*Feedback, error) {
	fb, err := b.observe("reload", tab, func(sid, _ string) (string, error) {
		if err := b.Call(sid, "Page.reload", nil, nil); err != nil {
			return "", err
		}
		return "reloaded", nil
	})
	if err != nil {
		return nil, err
	}
	return fb, loadErr(fb)
}

// waitFresh waits until a newly created tab has replaced its initial empty
// document.
func (b *Browser) waitFresh(sid string, max time.Duration) bool {
	ok, _ := b.waitFreshSince(sid, b.ev.mark(), max)
	return ok
}

// waitFreshSince waits until a newly created tab has replaced its initial empty
// document. The tab's target URL is set to the requested URL immediately, but
// the page is still the placeholder about:blank (whose readyState is
// "complete"), so check the document's own location. It returns early with a
// problem when the page failed to load (network, DNS, refused, ...) or Edge's
// error page appeared; "" means only that time ran out.
func (b *Browser) waitFreshSince(sid string, since int, max time.Duration) (bool, string) {
	deadline := time.Now().Add(max)
	strikes := 0
	for time.Now().Before(deadline) {
		if b.ev.dialog(sid) != nil {
			return true, ""
		}
		if f := b.loadFailure(sid, since); f != "" {
			return false, f
		}
		var r struct{ U, S string }
		err := b.evalT(sid, "({U: location.href, S: document.readyState})", &r, 3*time.Second)
		switch {
		case err == nil:
			strikes = 0
			if strings.HasPrefix(r.U, "chrome-error://") {
				return false, "Edge shows its error page (the site could not be reached)"
			}
			if r.U != "about:blank" && r.U != "" && (r.S == "complete" || r.S == "interactive") {
				return true, ""
			}
		case isTimeoutErr(err):
			if strikes++; strikes >= 2 { // 2 x 3s without an answer: the tab is not responding
				return false, errBlocked.Error()
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false, ""
}

// waitLoad waits for readyState interactive/complete; false on timeout or dialog.
func (b *Browser) waitLoad(sid string, max time.Duration) bool {
	ok, _ := b.waitLoadSince(sid, b.ev.mark(), max)
	return ok
}

// waitLoadSince waits for readyState interactive/complete, watching the events
// after since: it stops as soon as the main document failed to load and returns
// Edge's reason, so a dead page is reported in a moment instead of after the
// whole wait. problem is "" when only the time ran out.
func (b *Browser) waitLoadSince(sid string, since int, max time.Duration) (bool, string) {
	deadline := time.Now().Add(max)
	strikes := 0
	for time.Now().Before(deadline) {
		if b.ev.dialog(sid) != nil {
			return true, "" // blocked by a dialog; reported separately
		}
		if f := b.loadFailure(sid, since); f != "" {
			return false, f
		}
		var state string
		err := b.evalT(sid, "document.readyState", &state, 3*time.Second)
		switch {
		case err == nil:
			strikes = 0
			if state == "complete" || state == "interactive" {
				return true, ""
			}
		case isTimeoutErr(err):
			if strikes++; strikes >= 2 { // 2 x 3s without an answer: the tab is not responding
				return false, errBlocked.Error()
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false, ""
}

// loadFailure is the main-document load error recorded after seq, if any.
func (b *Browser) loadFailure(sid string, since int) string {
	for _, e := range b.ev.since(sid, since) {
		if e.kind == "docfail" && e.text != "" {
			return e.text
		}
	}
	return ""
}

// isTimeoutErr reports a CDP call that ran out of time (not a protocol error).
func isTimeoutErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "deadline") || strings.Contains(m, "timeout") || strings.Contains(m, "timed out")
}

// networkHint explains Edge's net:: error in plain words. It is short on
// purpose: the error itself already names the code.
func networkHint(errText string) string {
	t := strings.ToUpper(errText)
	switch {
	case strings.Contains(t, "ERR_INTERNET_DISCONNECTED"):
		return " (this machine has no network connection)"
	case strings.Contains(t, "ERR_NAME_NOT_RESOLVED"):
		return " (the host name could not be resolved: check the URL, DNS and VPN)"
	case strings.Contains(t, "ERR_CONNECTION_REFUSED"):
		return " (the server refused the connection: is the service running?)"
	case strings.Contains(t, "ERR_CONNECTION_TIMED_OUT"), strings.Contains(t, "ERR_TIMED_OUT"):
		return " (the server did not answer: check the network/VPN, the URL, or a firewall)"
	case strings.Contains(t, "ERR_ADDRESS_UNREACHABLE"):
		return " (the address is unreachable: check the network/VPN)"
	case strings.Contains(t, "ERR_CONNECTION_RESET"), strings.Contains(t, "ERR_CONNECTION_CLOSED"):
		return " (the connection was closed by the server or a proxy)"
	case strings.Contains(t, "ERR_PROXY"):
		return " (the proxy did not answer: check the proxy settings)"
	case strings.Contains(t, "ERR_CERT"):
		return " (the site's certificate was refused)"
	case strings.Contains(t, "ERR_BLOCKED_BY_CLIENT"):
		return " (blocked by an extension or policy)"
	case strings.Contains(t, "ERR_ABORTED"):
		return " (the page stopped the request, or it was cancelled)"
	}
	return ""
}

// eval runs JS in the page and JSON-decodes the value into out.
func (b *Browser) EvalIn(sid, expr string, out any) error { return b.evalT(sid, expr, out, 0) }

func (b *Browser) evalT(sid, expr string, out any, timeout time.Duration) error {
	if d := b.ev.dialog(sid); d != nil {
		return dialogErr(d)
	}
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
	params := map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true, "userGesture": true}
	var err error
	if timeout > 0 {
		c, cerr := b.Connect()
		if cerr != nil {
			return cerr
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err = c.Call(ctx, sid, "Runtime.evaluate", params, &r)
		cancel()
	} else {
		err = b.CallWatch(sid, "Runtime.evaluate", params, &r)
	}
	if err != nil {
		if d := b.ev.dialog(sid); d != nil {
			if errors.Is(err, errDialogOpened) {
				return fmt.Errorf("the script opened a %s dialog: %q. Answer it with dialog accept|dismiss", d.Type, d.Message)
			}
			return dialogErr(d)
		}
		if strings.Contains(err.Error(), "deadline") {
			return fmt.Errorf("%w (the page is not responding: busy script, or a blocking dialog)", err)
		}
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

// EvalResult is what Eval reports.
type EvalResult struct {
	OK        bool     `json:"ok"`
	Type      string   `json:"type,omitempty"`
	Value     any      `json:"value,omitempty"`
	Error     string   `json:"error,omitempty"`
	Logs      []string `json:"console,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	URL       string   `json:"url"`
	Navigated string   `json:"navigatedTo,omitempty"`
}

var evalLine = regexp.MustCompile(`edgeai-eval\.js:(\d+):(\d+)`)

// fixLines maps wrapper line numbers back to the user's code (which starts on
// line 2) and drops stack frames that point into the wrapper itself.
func fixLines(s string, userLines int) string {
	var out []string
	for _, ln := range strings.Split(s, "\n") {
		if p := evalLine.FindStringSubmatch(ln); p != nil {
			n, _ := strconv.Atoi(p[1])
			if n-1 < 1 || n-1 > userLines {
				continue // wrapper frame
			}
			ln = evalLine.ReplaceAllString(ln, fmt.Sprintf("your code line %d:%s", n-1, p[2]))
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}

// Eval runs JavaScript in the page. code may be an expression ("document.title")
// or statements with return ("const a = ...; return a.length"). await works.
// Results are made JSON-safe (DOM elements are described), console output is
// captured, and the value is cut to maxChars of JSON.
func (b *Browser) Eval(tab, code string, maxChars int) (*EvalResult, error) {
	sid, id, err := b.On(tab)
	if err != nil {
		return nil, err
	}
	if maxChars <= 0 {
		maxChars = 20000
	}
	var r EvalResult
	userLines := strings.Count(code, "\n") + 1
	seq := b.ev.mark()
	before, _ := b.targetURL(id)
	asExpr := !regexp.MustCompile(`(^|[;{}\s])return\b`).MatchString(code)
	err = b.EvalIn(sid, evalWrap(code, asExpr), &r)
	if err != nil && asExpr && strings.Contains(err.Error(), "SyntaxError") {
		// Not an expression: run it as statements.
		r = EvalResult{}
		err = b.EvalIn(sid, evalWrap(code, false), &r)
	}
	if err != nil {
		return nil, errors.New(fixLines(err.Error(), userLines))
	}
	r.Error = fixLines(r.Error, userLines)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(r.Value)
	if raw := []rune(strings.TrimSpace(buf.String())); len(raw) > maxChars {
		r.Value = string(raw[:maxChars]) + "…"
		r.Truncated = true
	}
	if m, ok := r.Value.(map[string]any); ok && m["$undefined"] == true {
		r.Value = nil
		r.Type = "undefined"
	}
	r.URL, _ = b.targetURL(id)
	if r.URL == before {
		time.Sleep(300 * time.Millisecond) // a navigation the script started may commit a moment later
		r.URL, _ = b.targetURL(id)
	}
	if r.URL != before {
		r.Navigated = r.URL
		b.waitLoadSince(sid, seq, 15*time.Second)
	}
	return &r, nil
}

// Query returns structured data for elements matching a CSS selector (read-only):
// tag, text, href/src/value, id, plus any requested attributes ("html" = outerHTML).
func (b *Browser) Query(tab, selector string, attrs []string, limit, chars int) (any, error) {
	sid, _, err := b.On(tab)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if attrs == nil {
		attrs = []string{}
	}
	if chars <= 0 {
		chars = 300
	}
	sj, _ := json.Marshal(selector)
	aj, _ := json.Marshal(attrs)
	var out map[string]any
	if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%s, %s, %d, %d)", queryJS, sj, aj, limit, chars), &out); err != nil {
		return nil, err
	}
	if e, ok := out["error"].(string); ok {
		return nil, errors.New(e)
	}
	return out, nil
}

// Text returns the page's visible text (truncated). main=true keeps only the main
// content (<article>/<main>), dropping menus, footers and ads where the page marks them.
// selector limits it to the elements matching a CSS selector (all visible matches,
// separated by ---), e.g. the open email body in Gmail: "div[role=main] .a3s".
func (b *Browser) Text(tab string, maxChars int, main bool, selector string) (string, error) {
	sid, id, err := b.On(tab)
	if err != nil {
		return "", err
	}
	var r struct {
		Root, Text, Error string
		Count             int
	}
	if selector != "" {
		sj, _ := json.Marshal(selector)
		if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%s)", selectorTextJS, sj), &r); err != nil {
			return "", err
		}
		if r.Error != "" {
			return "", errors.New(r.Error)
		}
		if r.Count == 0 {
			return "", fmt.Errorf("no element matches %q", selector)
		}
	} else if main {
		err = b.EvalIn(sid, mainTextJS+"()", &r)
	} else {
		r.Root = "body"
		err = b.EvalIn(sid, "document.body ? document.body.innerText : ''", &r.Text)
	}
	if err != nil {
		return "", err
	}
	s := r.Text
	total := len([]rune(s))
	if maxChars == 0 {
		maxChars = 20000
	}
	if maxChars > 0 && total > maxChars {
		s = string([]rune(s)[:maxChars]) + fmt.Sprintf("\n…[truncated: %d of %d chars shown]", maxChars, total)
	}
	t, _ := b.tabInfo(id)
	return fmt.Sprintf("URL: %s\nTitle: %s\nContent root: %s (%d chars)\n\n%s", t.URL, t.Title, r.Root, total, s), nil
}

// Snapshot lists headings and interactive elements with refs usable by Click/Type.
func (b *Browser) Snapshot(tab string, limit int) (string, error) {
	sid, id, err := b.On(tab)
	if err != nil {
		return "", err
	}
	if limit <= 0 {
		limit = 400
	}
	var lines []string
	if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%d)", snapshotJS, limit), &lines); err != nil {
		return "", err
	}
	t, _ := b.tabInfo(id)
	return fmt.Sprintf("URL: %s\nTitle: %s\nRefs: use the [number] as target for click/type.\n\n%s",
		t.URL, t.Title, strings.Join(lines, "\n")), nil
}

type located struct {
	Found, BadSelector, Disabled, Visible, Covered, OffScreen, NewTab bool
	Count                                                             int
	X, Y                                                              float64
	Desc, Tag, CoverDesc, CoverText                                   string
	CoverControls                                                     []string
}

// locate scrolls the target into view and finds a point where a click really lands on it.
func (b *Browser) locate(sid, target string) (located, error) {
	var p located
	t, _ := json.Marshal(target)
	if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%s)", locateJS, t), &p); err != nil {
		return p, err
	}
	if !p.Found {
		if p.BadSelector {
			return p, fmt.Errorf("invalid target %q: use a snapshot ref (\"12\"), \"text=...\", or a valid CSS selector", target)
		}
		return p, fmt.Errorf("element not found: %s. Take a new snapshot (refs reset when the page changes) or check the tab with `tabs`", target)
	}
	return p, nil
}

func (p located) warnings() []string {
	var w []string
	if p.Count > 1 {
		w = append(w, fmt.Sprintf("target matched %d elements; used the first (%s). Use a snapshot ref to be precise", p.Count, p.Desc))
	}
	if !p.Visible {
		w = append(w, "element is not visible (zero size or hidden)")
	}
	return w
}

func coveredErr(target string, p located) error {
	msg := fmt.Sprintf("click blocked: %s (%s) is covered by %s", target, p.Desc, p.CoverDesc)
	if p.CoverText != "" {
		msg += fmt.Sprintf("\ncovering layer says: %q", p.CoverText)
	}
	if len(p.CoverControls) > 0 {
		msg += "\nits controls (refs you can click now):\n  " + strings.Join(p.CoverControls, "\n  ")
	}
	msg += "\nDismiss it first (e.g. Accept/Reject/Close), or retry with force to click anyway."
	return errors.New(msg)
}

// Click performs a real mouse click on a ref ("12"), CSS selector, or "text=..." target.
// It refuses when another element (cookie banner, modal...) would receive the click,
// unless force is set.
func (b *Browser) Click(tab, target string, force bool) (*Feedback, error) {
	var warn []string
	fb, err := b.observe("click", tab, func(sid, _ string) (string, error) {
		p, err := b.locate(sid, target)
		if err != nil {
			return "", err
		}
		if p.Disabled {
			return "", fmt.Errorf("%s is disabled; clicking it would do nothing", p.Desc)
		}
		if p.Covered && !force {
			return "", coveredErr(target, p)
		}
		warn = p.warnings()
		if p.Covered {
			warn = append(warn, "clicked although covered by "+p.CoverDesc+" (force)")
		}
		if p.OffScreen {
			warn = append(warn, "element could not be scrolled into view; clicked its computed centre")
		}
		for _, ev := range []map[string]any{
			{"type": "mouseMoved", "x": p.X, "y": p.Y},
			{"type": "mousePressed", "x": p.X, "y": p.Y, "button": "left", "clickCount": 1},
			{"type": "mouseReleased", "x": p.X, "y": p.Y, "button": "left", "clickCount": 1},
		} {
			if err := b.CallWatch(sid, "Input.dispatchMouseEvent", ev, nil); err != nil {
				if errors.Is(err, errDialogOpened) {
					return "clicked " + p.Desc + " (it opened a dialog)", nil
				}
				return "", err
			}
		}
		return "clicked " + p.Desc, nil
	})
	if fb != nil {
		fb.Warnings = append(warn, fb.Warnings...)
		if fb.NewTab == nil && !fb.Navigated && fb.Dialog == nil && len(fb.PageErrors) == 0 {
			fb.Next = "no navigation or new tab; take a snapshot to see what changed on the page"
		}
	}
	return fb, err
}

// Type focuses target, replaces its content (unless appendText) and types text,
// then reads the field back so the agent can verify it. An empty target types into the element that
// already has focus, and fails (naming what the element is) when that is not a text field.
func (b *Browser) Type(tab, target, text string, submit, appendText bool) (*Feedback, error) {
	if target == "" {
		return b.typeActive(tab, text, submit, appendText)
	}
	var warn []string
	var value *string
	fb, err := b.observe("type", tab, func(sid, _ string) (string, error) {
		p, err := b.locate(sid, target)
		if err != nil {
			return "", err
		}
		if p.Disabled {
			return "", fmt.Errorf("%s is disabled", p.Desc)
		}
		if p.Covered {
			warn = append(warn, "field is covered by "+p.CoverDesc+"; typed via focus anyway")
		}
		warn = append(warn, p.warnings()...)
		t, _ := json.Marshal(target)
		var f struct{ Focused, Editable bool }
		if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%s, %v)", focusJS, t, !appendText), &f); err != nil {
			return "", err
		}
		if !f.Editable {
			warn = append(warn, p.Desc+" does not look like a text field")
		}
		if !f.Focused {
			warn = append(warn, "could not focus "+p.Desc+"; text may have gone elsewhere")
		}
		if err := b.CallWatch(sid, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
			if errors.Is(err, errDialogOpened) {
				return "typing into " + p.Desc + " opened a dialog", nil
			}
			return "", err
		}
		var rv struct {
			Found    bool
			Value    string
			Password bool
		}
		if b.EvalIn(sid, fmt.Sprintf("(%s)(%s)", readValueJS, t), &rv) == nil && rv.Found {
			v := rv.Value
			if !appendText && v != text {
				warn = append(warn, "field value differs from what was typed (the page may reformat, autocomplete or limit input)")
			}
			if rv.Password {
				v = strings.Repeat("•", len([]rune(v)))
			} else if len([]rune(v)) > 200 {
				v = string([]rune(v)[:200]) + "…"
			}
			value = &v
		}
		if submit {
			if err := b.PressOn(sid, "Enter"); err != nil && !errors.Is(err, errDialogOpened) {
				return "", err
			}
			return "typed into " + p.Desc + " and pressed Enter", nil
		}
		return "typed into " + p.Desc, nil
	})
	if fb != nil {
		fb.Value = value
		fb.Warnings = append(warn, fb.Warnings...)
	}
	return fb, err
}

type activeInfo struct {
	Found, Editable, Locked, Body, Password bool
	Tag, Type, Desc, Value                  string
}

// typeActive types into the focused element.
func (b *Browser) typeActive(tab, text string, submit, appendText bool) (*Feedback, error) {
	var value *string
	fb, err := b.observe("type", tab, func(sid, _ string) (string, error) {
		op := "clear"
		if appendText {
			op = "append"
		}
		var a activeInfo
		if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%q)", activeJS, op), &a); err != nil {
			return "", err
		}
		what := a.Tag
		if a.Type != "" {
			what += " type=" + a.Type
		}
		switch {
		case !a.Found || a.Body:
			return "", errors.New("cannot type: no text field has focus (the active element is " + map[bool]string{true: "<" + a.Tag + ">", false: "none"}[a.Found] + "). Click a text field first, or give a target")
		case a.Locked:
			return "", fmt.Errorf("cannot type: the active element is a disabled or read-only field (<%s> %s)", what, a.Desc)
		case !a.Editable:
			return "", fmt.Errorf("cannot type: the active element is not a text field, it is <%s> %s", what, a.Desc)
		}
		if err := b.CallWatch(sid, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
			if errors.Is(err, errDialogOpened) {
				return "typing into " + a.Desc + " opened a dialog", nil
			}
			return "", err
		}
		var rv activeInfo
		if b.EvalIn(sid, fmt.Sprintf("(%s)('read')", activeJS), &rv) == nil && rv.Found {
			v := rv.Value
			if rv.Password {
				v = strings.Repeat("•", len([]rune(v)))
			} else if len([]rune(v)) > 200 {
				v = string([]rune(v)[:200]) + "…"
			}
			value = &v
		}
		if submit {
			if err := b.PressOn(sid, "Enter"); err != nil && !errors.Is(err, errDialogOpened) {
				return "", err
			}
			return "typed into the active element " + a.Desc + " and pressed Enter", nil
		}
		return "typed into the active element " + a.Desc, nil
	})
	if fb != nil {
		fb.Value = value
	}
	return fb, err
}

// Press sends a key or chord such as "Enter", "Escape", "Control+A".
func (b *Browser) Press(tab, key string) (*Feedback, error) {
	return b.observe("press", tab, func(sid, _ string) (string, error) {
		err := b.PressOn(sid, key)
		if errors.Is(err, errDialogOpened) {
			return "pressed " + key + " (it opened a dialog)", nil
		}
		return "pressed " + key, err
	})
}

func (b *Browser) PressOn(sid, chord string) error {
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
	if err := b.CallWatch(sid, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	return b.CallWatch(sid, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods}, nil)
}

// Scroll wheels the page by dy CSS pixels (negative = up).
func (b *Browser) Scroll(tab string, dy float64) error {
	sid, _, err := b.On(tab)
	if err != nil {
		return err
	}
	var vp struct{ W, H float64 }
	_ = b.EvalIn(sid, "({W: innerWidth, H: innerHeight})", &vp)
	err = b.Call(sid, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseWheel", "x": vp.W / 2, "y": vp.H / 2, "deltaX": 0, "deltaY": dy,
	}, nil)
	time.Sleep(400 * time.Millisecond) // wheel scrolling is applied asynchronously
	return err
}

// WaitFor polls until target exists or timeout.
func (b *Browser) WaitFor(tab, target string, timeout time.Duration) error {
	sid, _, err := b.On(tab)
	if err != nil {
		return err
	}
	t, _ := json.Marshal(target)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var ok bool
		if b.EvalIn(sid, fmt.Sprintf("(%s)(%s, true)", locateJS, t), &struct{ Found *bool }{&ok}) == nil && ok {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", target)
}

// Dialog accepts or dismisses a pending alert/confirm/prompt (they block the page).
func (b *Browser) Dialog(tab string, accept bool, promptText string) (string, error) {
	sid, _, err := b.On(tab)
	if err != nil {
		return "", err
	}
	d := b.ev.dialog(sid)
	if err := b.Call(sid, "Page.handleJavaScriptDialog", map[string]any{"accept": accept, "promptText": promptText}, nil); err != nil {
		if strings.Contains(err.Error(), "No dialog") {
			return "", errors.New("no dialog is open in this tab")
		}
		return "", err
	}
	verb := "dismissed"
	if accept {
		verb = "accepted"
	}
	if d != nil {
		return fmt.Sprintf("%s %s dialog: %q", verb, d.Type, d.Message), nil
	}
	return verb + " dialog", nil
}

// Screenshot returns PNG bytes. The tab is brought to front first (background tabs don't paint).
func (b *Browser) Screenshot(tab string, fullPage bool) ([]byte, error) {
	sid, id, err := b.On(tab)
	if err != nil {
		return nil, err
	}
	_ = b.Call("", "Target.activateTarget", map[string]any{"targetId": id}, nil)
	params := map[string]any{"format": "png"}
	if fullPage {
		var m struct {
			CSSContentSize struct{ Width, Height float64 } `json:"cssContentSize"`
		}
		if err := b.Call(sid, "Page.getLayoutMetrics", nil, &m); err == nil {
			params["captureBeyondViewport"] = true
			params["clip"] = map[string]any{"x": 0, "y": 0, "width": m.CSSContentSize.Width, "height": m.CSSContentSize.Height, "scale": 1}
		}
	}
	var r struct {
		Data string `json:"data"`
	}
	if err := b.Call(sid, "Page.captureScreenshot", params, &r); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(r.Data)
}

// --- selected-tab persistence for the CLI (each CLI call is a new process) ---

// stateFile is where the selected tab is kept between calls. It is per browser (its endpoint, user-data-dir
// and channel): a tab id means nothing in another browser, and one shared file made a call for one profile
// overwrite the choice of every other, so the next call fell back to the first tab.
func (b *Browser) stateFile() string {
	o := b.Opts
	if o.Endpoint == "" && o.UserDataDir == "" && o.Channel == "" {
		return filepath.Join(os.TempDir(), "edgeai-selected-tab")
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(o.Endpoint + "|" + o.UserDataDir + "|" + o.Channel))
	return filepath.Join(os.TempDir(), fmt.Sprintf("edgeai-selected-tab-%08x", h.Sum32()))
}
func (b *Browser) loadSelected() string {
	d, _ := os.ReadFile(b.stateFile())
	return strings.TrimSpace(string(d))
}
func (b *Browser) saveSelected(id string) { _ = os.WriteFile(b.stateFile(), []byte(id), 0o600) }

// TargetID returns the full CDP target id (ID is its short form).
func (t Tab) TargetID() string { return t.targetID }
