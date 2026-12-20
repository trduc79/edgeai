package browser

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"edgeai/internal/cdp"
)

// Dialog is a pending alert/confirm/prompt/beforeunload, which blocks the page.
type Dialog struct {
	Type          string `json:"type"`
	Message       string `json:"message"`
	DefaultPrompt string `json:"defaultPrompt,omitempty"`
}

// Feedback is what every action reports back, so an agent can tell what happened.
type Feedback struct {
	Action     string   `json:"action"`
	Answered   []string `json:"dialogsAnswered,omitempty"`
	Detail     string   `json:"detail,omitempty"`
	Tab        string   `json:"tab"`
	URL        string   `json:"url"`
	Title      string   `json:"title"`
	Navigated  bool     `json:"navigated,omitempty"`
	FromURL    string   `json:"fromUrl,omitempty"`
	Status     int      `json:"status,omitempty"`
	Loading    bool     `json:"stillLoading,omitempty"`
	NewTab     *Tab     `json:"newTab,omitempty"`
	Dialog     *Dialog  `json:"dialog,omitempty"`
	Value      *string  `json:"value,omitempty"`
	PageErrors []string `json:"pageErrors,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
	LoadError  string   `json:"loadError,omitempty"` // the page could not be reached (network, DNS, refused, ...)
	Next       string   `json:"next,omitempty"`
	DurationMs int64    `json:"durationMs"`
}

type logEntry struct {
	seq    int
	kind   string // error | dialog | doc | docfail | nav | loading | load
	text   string
	status int
	url    string
}

type tabState struct {
	targetID string
	dialog   *Dialog
	log      []logEntry
}

type events struct {
	mu   sync.Mutex
	seq  int
	tabs map[string]*tabState // sessionId -> state
}

func newEvents() *events { return &events{tabs: map[string]*tabState{}} }

func (ev *events) track(sid, targetID string) {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if ev.tabs[sid] == nil {
		ev.tabs[sid] = &tabState{targetID: targetID}
	}
}

func (ev *events) add(st *tabState, e logEntry) {
	ev.seq++
	e.seq = ev.seq
	st.log = append(st.log, e)
	if len(st.log) > 200 {
		st.log = st.log[len(st.log)-200:]
	}
}

func (ev *events) mark() int {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	return ev.seq
}

func (ev *events) since(sid string, seq int) []logEntry {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	st := ev.tabs[sid]
	if st == nil {
		return nil
	}
	var out []logEntry
	for _, e := range st.log {
		if e.seq > seq {
			out = append(out, e)
		}
	}
	return out
}

func (ev *events) dialog(sid string) *Dialog {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if st := ev.tabs[sid]; st != nil {
		return st.dialog
	}
	return nil
}

// handle runs on the CDP read goroutine; it must stay non-blocking.
func (ev *events) handle(e cdp.Event) {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	st := ev.tabs[e.SessionID]
	if st == nil {
		return
	}
	switch e.Method {
	case "Page.javascriptDialogOpening":
		var d Dialog
		_ = json.Unmarshal(e.Params, &d)
		st.dialog = &d
		ev.add(st, logEntry{kind: "dialog", text: d.Type + ": " + d.Message})
	case "Page.javascriptDialogClosed":
		st.dialog = nil
	case "Runtime.exceptionThrown":
		var p struct {
			ExceptionDetails struct {
				Text       string     `json:"text"`
				URL        string     `json:"url"`
				StackTrace stackTrace `json:"stackTrace"`
				Exception  struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		_ = json.Unmarshal(e.Params, &p)
		if fromExtension(p.ExceptionDetails.URL) || p.ExceptionDetails.StackTrace.fromExtension() {
			return // browser-extension noise, not the page
		}
		msg := p.ExceptionDetails.Exception.Description
		if msg == "" {
			msg = p.ExceptionDetails.Text
		}
		ev.add(st, logEntry{kind: "error", text: "uncaught: " + firstLine(msg)})
	case "Runtime.consoleAPICalled":
		var p struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
			StackTrace stackTrace `json:"stackTrace"`
		}
		_ = json.Unmarshal(e.Params, &p)
		if (p.Type != "error" && p.Type != "assert") || p.StackTrace.fromExtension() {
			return
		}
		var parts []string
		for _, a := range p.Args {
			if a.Value != nil {
				parts = append(parts, fmt.Sprint(a.Value))
			} else {
				parts = append(parts, a.Description)
			}
		}
		ev.add(st, logEntry{kind: "error", text: "console.error: " + firstLine(strings.Join(parts, " "))})
	case "Log.entryAdded":
		var p struct {
			Entry struct {
				Level, Text, URL, Source string
			} `json:"entry"`
		}
		_ = json.Unmarshal(e.Params, &p)
		if p.Entry.Level == "error" && !fromExtension(p.Entry.URL) {
			t := p.Entry.Text
			if p.Entry.URL != "" && !strings.Contains(t, p.Entry.URL) {
				t += " (" + p.Entry.URL + ")"
			}
			ev.add(st, logEntry{kind: "error", text: firstLine(t)})
		}
	case "Network.responseReceived":
		var p struct {
			Type     string `json:"type"`
			FrameID  string `json:"frameId"`
			Response struct {
				URL    string `json:"url"`
				Status int    `json:"status"`
			} `json:"response"`
		}
		_ = json.Unmarshal(e.Params, &p)
		if p.Type == "Document" && p.FrameID == st.targetID {
			ev.add(st, logEntry{kind: "doc", status: p.Response.Status, url: p.Response.URL})
		}
	case "Network.loadingFailed":
		var p struct {
			Type      string `json:"type"`
			ErrorText string `json:"errorText"`
			Canceled  bool   `json:"canceled"`
		}
		_ = json.Unmarshal(e.Params, &p)
		if p.Type == "Document" && !p.Canceled {
			ev.add(st, logEntry{kind: "docfail", text: p.ErrorText})
		}
	case "Page.frameStartedLoading":
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(e.Params, &p)
		if p.FrameID == st.targetID {
			ev.add(st, logEntry{kind: "loading"})
		}
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ID, ParentID, URL string
			} `json:"frame"`
		}
		_ = json.Unmarshal(e.Params, &p)
		if p.Frame.ParentID == "" {
			ev.add(st, logEntry{kind: "nav", url: p.Frame.URL})
		}
	case "Page.navigatedWithinDocument":
		var p struct {
			FrameID, URL string
		}
		_ = json.Unmarshal(e.Params, &p)
		if p.FrameID == st.targetID {
			ev.add(st, logEntry{kind: "nav", url: p.URL})
		}
	case "Page.loadEventFired":
		ev.add(st, logEntry{kind: "load"})
	}
}

type stackTrace struct {
	CallFrames []struct {
		URL string `json:"url"`
	} `json:"callFrames"`
}

func (st stackTrace) fromExtension() bool {
	return len(st.CallFrames) > 0 && fromExtension(st.CallFrames[0].URL)
}

func fromExtension(u string) bool {
	return strings.HasPrefix(u, "chrome-extension://") || strings.HasPrefix(u, "extension://") || strings.HasPrefix(u, "edge-extension://")
}

// dedupe folds repeated messages into "msg (×N)", keeping first-seen order.
func dedupe(msgs []string, max int) []string {
	count := map[string]int{}
	var order []string
	for _, m := range msgs {
		if count[m] == 0 {
			order = append(order, m)
		}
		count[m]++
	}
	var out []string
	for _, m := range order {
		if count[m] > 1 {
			m = fmt.Sprintf("%s (×%d)", m, count[m])
		}
		out = append(out, m)
		if len(out) == max {
			if len(order) > max {
				out = append(out, fmt.Sprintf("… and %d more distinct errors", len(order)-max))
			}
			break
		}
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 240 {
		s = s[:240] + "…"
	}
	return s
}

// observe runs action on a tab and reports what changed: navigation, HTTP status,
// dialogs, page errors, and tabs it opened (which become the selected tab).
func (b *Browser) observe(name, tab string, action func(sid, targetID string) (string, error)) (*Feedback, error) {
	start := time.Now()
	sid, targetID, err := b.On(tab)
	if err != nil {
		return nil, err
	}
	if d := b.ev.dialog(sid); d != nil {
		return nil, dialogErr(d)
	}
	before, _ := b.rawTargets()
	fromURL, _ := b.targetURL(targetID)
	seq := b.ev.mark()

	detail, err := action(sid, targetID)
	if err != nil {
		return nil, err
	}

	// Settle: give the page a moment to react, then wait for any navigation it started.
	time.Sleep(350 * time.Millisecond)
	fb := &Feedback{Action: name, Detail: detail, Tab: ShortID(targetID), FromURL: fromURL}
	fb.Answered = b.autoAnswer(sid)
	if len(fb.Answered) > 0 {
		time.Sleep(300 * time.Millisecond)
	}
	started := false
	for _, e := range b.ev.since(sid, seq) {
		if e.kind == "loading" || e.kind == "nav" {
			started = true
		}
	}
	if started && b.ev.dialog(sid) == nil {
		ok, problem := b.waitLoadSince(sid, seq, 15*time.Second)
		switch {
		case ok:
		case problem != "":
			fb.LoadError = problem // network failure or an unresponsive tab: reported now, not after the wait
		default:
			fb.Loading = true
		}
	}

	// New tabs opened by this action (e.g. target=_blank links, window.open).
	after, _ := b.rawTargets()
	known := map[string]bool{}
	for _, t := range before {
		known[t.TargetID] = true
	}
	for _, t := range after {
		if t.Type != "page" || known[t.TargetID] {
			continue
		}
		if t.OpenerID == targetID || fb.NewTab == nil {
			nsid, err := b.Session(t.TargetID)
			if err == nil {
				if ok, problem := b.waitFreshSince(nsid, seq, 15*time.Second); !ok {
					if problem != "" {
						fb.Warnings = append(fb.Warnings, "the new tab could not load: "+problem+networkHint(problem))
					} else {
						fb.Warnings = append(fb.Warnings, "the new tab was still loading after 15s")
					}
				}
			}
			nt, _ := b.Select(t.TargetID)
			fb.NewTab = &nt
			if t.OpenerID == targetID {
				break
			}
		}
	}

	// Report on the tab the user should look at next.
	reportID, reportSID := targetID, sid
	if fb.NewTab != nil {
		reportID = fb.NewTab.targetID
		reportSID, _ = b.Session(reportID)
		fb.Next = "the action opened a new tab; it is now the selected tab"
	}
	info, _ := b.tabInfo(reportID)
	fb.URL, fb.Title = info.URL, info.Title
	fb.Navigated = fb.NewTab == nil && fromURL != "" && fromURL != info.URL

	for _, e := range b.ev.since(reportSID, seq) {
		switch e.kind {
		case "doc":
			fb.Status = e.status
		case "docfail":
			if fb.LoadError == "" {
				fb.LoadError = e.text
			}
		case "error":
			fb.PageErrors = append(fb.PageErrors, e.text)
		}
	}
	fb.PageErrors = dedupe(fb.PageErrors, 8)
	if fb.NewTab == nil && !fb.Navigated {
		fb.FromURL = ""
	}
	if fb.Status >= 400 {
		fb.Warnings = append(fb.Warnings, fmt.Sprintf("HTTP %d for the page", fb.Status))
	}
	if d := b.ev.dialog(reportSID); d != nil {
		fb.Dialog = d
		fb.Next = "a JavaScript " + d.Type + " dialog is open and blocks the page: answer it with dialog accept|dismiss"
	}
	if fb.Loading {
		fb.Warnings = append(fb.Warnings, "page was still loading after 15s")
	}
	if fb.LoadError != "" {
		fb.Warnings = append(fb.Warnings, "the page could not be reached: "+fb.LoadError+networkHint(fb.LoadError))
	}
	fb.DurationMs = time.Since(start).Milliseconds()
	return fb, nil
}

// autoAnswer answers dialogs per b.OnDialog (up to 5 in a row) and reports them.
func (b *Browser) autoAnswer(sid string) []string {
	if b.OnDialog != "accept" && b.OnDialog != "dismiss" {
		return nil
	}
	var out []string
	for i := 0; i < 5; i++ {
		d := b.ev.dialog(sid)
		if d == nil {
			break
		}
		if err := b.CallT(sid, "Page.handleJavaScriptDialog", map[string]any{"accept": b.OnDialog == "accept"}, nil, 5*time.Second); err != nil {
			break
		}
		b.ev.mu.Lock()
		if st := b.ev.tabs[sid]; st != nil {
			st.dialog = nil
		}
		b.ev.mu.Unlock()
		out = append(out, fmt.Sprintf("%sed %s: %q", strings.TrimSuffix(b.OnDialog, "e"), d.Type, d.Message))
		time.Sleep(150 * time.Millisecond)
	}
	return out
}

func dialogErr(d *Dialog) error {
	return fmt.Errorf("a JavaScript %s dialog is open and blocks this tab: %q. Answer it first with `dialog accept` or `dialog dismiss` (edge_dialog)", d.Type, d.Message)
}
