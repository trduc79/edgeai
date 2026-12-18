package outlook

// Outlook on the web helpers: list folders and messages, read a message, and
// search. Like the Teams helpers they drive the open Outlook tab the way a user
// would (click a folder, scroll the list, use the search box) and parse the
// DOM; they never read tokens or call the Graph/OWA APIs, and they never send,
// move, delete or flag mail.
//
// One side effect cannot be avoided: opening an unread message can mark it as
// read, depending on the user's Outlook "mark as read" setting.

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// Outlook web entry points.
const (
	MailWorkURL     = "https://outlook.cloud.microsoft/mail/"
	MailPersonalURL = "https://outlook.live.com/mail/"
)

// mailBudget keeps one command under the session's 3-minute request timeout.
const mailBudget = 150 * time.Second

// MailFlavor classifies a URL: "work" (Microsoft 365), "personal" (outlook.live.com)
// or "" (not an Outlook mail page; the calendar and other apps share the host).
func MailFlavor(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !(u.Path == "/mail" || strings.HasPrefix(u.Path, "/mail/")) {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case h == "outlook.live.com":
		return "personal"
	case h == "outlook.cloud.microsoft" || h == "outlook.office.com" || h == "outlook.office365.com" ||
		strings.HasSuffix(h, ".outlook.office.com"):
		return "work"
	}
	return ""
}

// MailFolder is one folder of the folder pane.
type MailFolder struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Path     string `json:"path"` // Parent/Child for nested folders
	ID       string `json:"id,omitempty"`
	Account  string `json:"account,omitempty"`
	Items    *int   `json:"items,omitempty"`
	Unread   int    `json:"unread,omitempty"`
	Selected bool   `json:"selected,omitempty"`
	Favorite bool   `json:"favorite,omitempty"`
	Level    int    `json:"level,omitempty"`
}

// MailRow is one line of the message list.
type MailRow struct {
	Index       int    `json:"index"` // position in the list as loaded from the top
	ID          string `json:"id"`
	From        string `json:"from"`
	FromEmail   string `json:"fromEmail,omitempty"`
	Subject     string `json:"subject"`
	Time        string `json:"time"`           // as Outlook shows it
	Date        string `json:"date,omitempty"` // RFC 3339, when Time could be parsed
	Preview     string `json:"preview,omitempty"`
	Unread      bool   `json:"unread,omitempty"`
	Attachments bool   `json:"attachments,omitempty"`
	Flagged     bool   `json:"flagged,omitempty"`
	Folder      string `json:"folder,omitempty"` // search results: the folder the message lives in (Outlook's row tag)
	Selected    bool   `json:"selected,omitempty"`
}

// MailMessage is one message of a conversation.
type MailMessage struct {
	From        string   `json:"from"`
	To          []string `json:"to,omitempty"`
	Cc          []string `json:"cc,omitempty"`
	Time        string   `json:"time,omitempty"`
	Text        string   `json:"text"`
	Attachments []string `json:"attachments,omitempty"`
}

// MailThread is what MailRead returns: the conversation open in the reading pane.
type MailThread struct {
	Account   string        `json:"account"`
	Folder    string        `json:"folder,omitempty"`
	ID        string        `json:"id,omitempty"`
	Subject   string        `json:"subject"`
	Messages  []MailMessage `json:"messages"`
	Collapsed int           `json:"collapsed,omitempty"` // older messages Outlook shows folded
	Text      string        `json:"text,omitempty"`      // not an ordinary email: the pane's text
	Warnings  []string      `json:"warnings,omitempty"`
}

// Transcript renders the thread as readable text.
func (t *MailThread) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Subject: %s\n", t.Subject)
	if t.Folder != "" {
		fmt.Fprintf(&sb, "Folder: %s\n", t.Folder)
	}
	for i, m := range t.Messages {
		fmt.Fprintf(&sb, "\n=== Message %d of %d ===\n", i+1, len(t.Messages))
		fmt.Fprintf(&sb, "From: %s\n", m.From)
		if len(m.To) > 0 {
			fmt.Fprintf(&sb, "To: %s\n", strings.Join(m.To, "; "))
		}
		if len(m.Cc) > 0 {
			fmt.Fprintf(&sb, "Cc: %s\n", strings.Join(m.Cc, "; "))
		}
		if m.Time != "" {
			fmt.Fprintf(&sb, "Date: %s\n", m.Time)
		}
		if len(m.Attachments) > 0 {
			fmt.Fprintf(&sb, "Attachments: %s\n", strings.Join(m.Attachments, "; "))
		}
		sb.WriteString("\n" + m.Text + "\n")
	}
	if t.Text != "" {
		sb.WriteString("\n" + t.Text + "\n")
	}
	if t.Collapsed > 0 {
		fmt.Fprintf(&sb, "\n(%d earlier message(s) in this conversation are folded in Outlook and not shown)\n", t.Collapsed)
	}
	for _, w := range t.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// MailOpts are the options shared by the mail commands.
type MailOpts struct {
	Tab     string // explicit tab; otherwise the Outlook tab is found by URL
	Account string // work | personal: which Outlook tab when both are open
	Limit   int
	Since   time.Time
	Folder  string // folder to open first: index, id, name or Parent/Child
	Unread  bool   // list/search: only unread messages
	All     bool   // folders: expand collapsed mailboxes and folders first
	Mailbox string // words from the mailbox (email) whose section to open; default: the first one below Favorites
	Email   string // work account to pick on Microsoft's "Pick an account" screen (EDGE_LOGIN_EMAIL)

	// Preserve (read): a message that was unread is marked unread again after it was read.
	Preserve bool
}

type mailState struct {
	Host, Path, URL, Folder string
	SignedIn, Searching     bool
	FolderItems             int
	FolderUnread            int
}

func (b *Client) mailCall(sid, call string, out any) error {
	return b.EvalIn(sid, "("+mailLib+")."+call, out)
}

// mailTab finds the Outlook mail tab, attaches to it and waits until the app is ready.
func (b *Client) mailTab(o MailOpts) (sid, id string, st mailState, err error) {
	if o.Tab != "" {
		sid, id, err = b.On(o.Tab)
		if err != nil {
			return
		}
	} else {
		tabs, e := b.Tabs()
		if e != nil {
			return "", "", st, e
		}
		var cands []browser.Tab
		for _, t := range tabs {
			if f := MailFlavor(t.URL); f != "" && (o.Account == "" || o.Account == f) {
				cands = append(cands, t)
			}
		}
		if len(cands) == 0 {
			return "", "", st, fmt.Errorf("no Outlook mail tab is open. Open one with `edgeai mail open` (%s; `mail open personal` = %s), sign in, then retry",
				MailWorkURL, MailPersonalURL)
		}
		pick := cands[0]
		for _, t := range cands {
			if t.Selected {
				pick = t
			}
		}
		id = pick.TargetID()
		if sid, err = b.Session(id); err != nil {
			return
		}
	}
	if err = b.Visible(sid, id); err != nil {
		return
	}
	deadline := time.Now().Add(45 * time.Second)
	login := &browser.MSLogin{App: "Outlook", Email: o.Email}
	for {
		err = b.mailCall(sid, "state()", &st)
		if err == nil && st.SignedIn {
			err = b.mailEnsureMailbox(sid, o.Mailbox)
			return
		}
		if err == nil {
			clicked, e := b.LoginStep(sid, id, st.Host, browser.IsMicrosoftLoginHost(st.Host), login)
			if e != nil {
				return "", "", st, e
			}
			if clicked {
				continue
			}
		}
		if time.Now().After(deadline) {
			if err != nil {
				return
			}
			if MailFlavor(st.URL) == "" {
				return "", "", st, fmt.Errorf("the tab is not on Outlook mail (it is at %s). Sign in there once, then retry", st.Host)
			}
			return "", "", st, errors.New("Outlook did not finish loading in 45s (no folder pane found). Check the tab with `edgeai screenshot`")
		}
		b.Tick(sid, 500*time.Millisecond)
	}
}

// MailOpen opens an Outlook tab ("work" or "personal") and waits for it to load.
func (b *Client) MailOpen(account string) (map[string]any, error) {
	u := map[string]string{"": MailWorkURL, "work": MailWorkURL, "personal": MailPersonalURL}[account]
	if u == "" {
		return nil, errors.New("mail open: say work (outlook.cloud.microsoft) or personal (outlook.live.com)")
	}
	t, err := b.NewTab(u)
	if err != nil {
		return nil, err
	}
	st, err := b.MailStatus(MailOpts{Tab: t.ID})
	if err != nil {
		return map[string]any{"tab": t, "error": err.Error()}, nil
	}
	return st, nil
}

// MailStatus reports which Outlook tab is used and its state.
func (b *Client) MailStatus(o MailOpts) (map[string]any, error) {
	_, id, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tab": browser.ShortID(id), "account": MailFlavor(st.URL), "host": st.Host,
		"folder": st.Folder, "searching": st.Searching, "signedIn": st.SignedIn}, nil
}

// MailFolders lists the folder pane (optionally only folders matching filter).
func (b *Client) MailFolders(o MailOpts, filter string) (map[string]any, error) {
	sid, _, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	var ex paneExpansion
	if o.All {
		// Expand what is collapsed, read, and put the pane back as it was.
		ex = b.mailExpandAll(sid)
		defer b.mailCollapse(sid, ex.Expanded)
	}
	var fs []MailFolder
	if err := b.mailCall(sid, "folders()", &fs); err != nil {
		return nil, err
	}
	if filter != "" {
		f := browser.FoldText(filter)
		var keep []MailFolder
		for _, x := range fs {
			if strings.Contains(browser.FoldText(x.Path), f) {
				keep = append(keep, x)
			}
		}
		fs = keep
	}
	if fs == nil {
		fs = []MailFolder{}
	}
	out := map[string]any{"account": MailFlavor(st.URL), "folders": fs,
		"next": "list one with `mail list <index|name>`; folders that are collapsed in Outlook's pane are not listed (use --all to expand them)"}
	if o.All {
		out["next"] = "list one with `mail list <index|name>`"
		out["expanded"] = len(ex.Expanded)
		if len(ex.Stuck) > 0 {
			out["note"] = fmt.Sprintf("%d item(s) stayed collapsed after the click, usually folders without subfolders; if one has subfolders they are not listed: %s", len(ex.Stuck), strings.Join(ex.Stuck, ", "))
		}
	}
	return out, nil
}

// mailSettle waits until the message list stops changing.
func (b *Client) mailSettle(sid string, max time.Duration) error {
	type sig struct {
		Sig  string
		Rows int
		Busy bool
	}
	end := time.Now().Add(max)
	var prev sig
	stable := 0
	for time.Now().Before(end) {
		var s sig
		if err := b.mailCall(sid, "listSig()", &s); err != nil {
			return err
		}
		if !s.Busy && s.Sig == prev.Sig {
			if stable++; stable >= 2 {
				return nil
			}
		} else {
			stable = 0
		}
		prev = s
		b.Tick(sid, 450*time.Millisecond)
	}
	return nil
}

func (b *Client) mailExitSearch(sid string) error {
	if err := b.mailCall(sid, "exitSearch()", nil); err != nil {
		return err
	}
	return b.mailSettle(sid, 8*time.Second)
}

// mailOpenFolder opens a folder (index, id, name or path) and waits for its list.
func (b *Client) mailOpenFolder(sid, spec string) (MailFolder, error) {
	arg := map[string]any{"text": spec}
	if n, err := strconv.Atoi(spec); err == nil && n >= 0 && len(spec) <= 3 {
		arg = map[string]any{"index": n}
	}
	var r struct {
		OK         bool
		Folder     MailFolder
		Error      string
		Candidates []string
	}
	if err := b.mailCall(sid, "openFolder("+browser.JSArg(arg)+")", &r); err != nil {
		return r.Folder, err
	}
	if !r.OK {
		msg := fmt.Sprintf("folder %q: %s", spec, r.Error)
		if len(r.Candidates) > 0 {
			msg += ". Candidates:\n  " + strings.Join(r.Candidates, "\n  ")
		}
		return r.Folder, errors.New(msg)
	}
	return r.Folder, b.mailSettle(sid, 10*time.Second)
}

// mailPrepare leaves search mode and opens o.Folder when asked.
func (b *Client) mailPrepare(sid string, o MailOpts, st mailState) (folder string, err error) {
	if st.Searching && (o.Folder != "") {
		if err = b.mailExitSearch(sid); err != nil {
			return
		}
	}
	if o.Folder != "" {
		f, e := b.mailOpenFolder(sid, o.Folder)
		if e != nil {
			return "", e
		}
		return f.Name, nil
	}
	return st.Folder, nil
}

// parseMailTime reads the times Outlook shows in the list and the pane, in its
// US layout ("Mon 12/14/2026 9:30 AM"). Other locales return the zero time.
func parseMailTime(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, f := range []string{"Mon 1/2/2006 3:04 PM", "1/2/2006 3:04 PM", "Mon 1/2/2006 15:04", "1/2/2006 15:04", "Mon 1/2/2006"} {
		if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// mailCollect loads rows from the top of the list, scrolling for more, until it
// has want rows that pass the filters, the list ends, or since is passed
// (the list is newest first).
func (b *Client) mailCollect(sid string, want int, unreadOnly bool, since time.Time, deadline time.Time, keep ...func(MailRow) bool) ([]MailRow, string, error) {
	if err := b.mailCall(sid, "listTop()", nil); err != nil {
		return nil, "", err
	}
	b.Tick(sid, 500*time.Millisecond)
	// Large reads: first scroll to the end with short waits so Outlook loads every page of
	// the list, then walk back from the top; the data is already loaded, so the read pass
	// needs far shorter waits than scrolling and reading one page at a time.
	wait := 800 * time.Millisecond
	if want > 60 {
		for stale, last := 0, -1; stale < 4 && time.Now().Before(deadline); {
			var g struct{ OK, Moved bool }
			if err := b.mailCall(sid, "growList()", &g); err != nil || !g.OK {
				break
			}
			b.Tick(sid, 250*time.Millisecond)
			var n int
			// the list is virtualised: its scroll height grows as pages load
			_ = b.EvalIn(sid, "(function(){var o=document.querySelector('[role=option][data-convid]');var e=o;while(e&&e.scrollHeight<=e.clientHeight+2){e=e.parentElement}return e?e.scrollHeight:0})()", &n)
			if n == last {
				stale++
			} else {
				stale, last = 0, n
			}
		}
		if err := b.mailCall(sid, "listTop()", nil); err != nil {
			return nil, "", err
		}
		b.Tick(sid, 500*time.Millisecond)
		wait = 300 * time.Millisecond
	}
	seen := map[string]bool{}
	out := []MailRow{}
	pos, stale := 0, 0
	for {
		var rows []MailRow
		if err := b.mailCall(sid, "rows()", &rows); err != nil {
			return out, "", err
		}
		added := 0
		for _, r := range rows {
			if r.ID == "" || seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			added++
			r.Index = pos
			pos++
			if t := parseMailTime(r.Time); !t.IsZero() {
				r.Date = t.Format(time.RFC3339)
				if !since.IsZero() && t.Before(since) {
					return out, "", nil
				}
			}
			if unreadOnly && !r.Unread {
				continue
			}
			if len(keep) > 0 && !keep[0](r) {
				continue
			}
			out = append(out, r)
			if len(out) >= want {
				return out, "", nil
			}
		}
		if time.Now().After(deadline) {
			return out, "stopped after the time budget; raise --limit or narrow the query", nil
		}
		var g struct{ OK, Moved bool }
		if err := b.mailCall(sid, "growList()", &g); err != nil {
			return out, "", err
		}
		b.Tick(sid, wait)
		if added == 0 {
			if stale++; stale >= 3 || !g.OK {
				return out, "", nil // the end of the list
			}
		} else {
			stale = 0
		}
	}
}

// MailList lists messages of a folder (the open one unless o.Folder names another).
func (b *Client) MailList(o MailOpts) (map[string]any, error) {
	sid, _, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	if st.Searching && o.Folder == "" {
		if err = b.mailExitSearch(sid); err != nil {
			return nil, err
		}
	}
	folder, err := b.mailPrepare(sid, o, st)
	if err != nil {
		return nil, err
	}
	if o.Limit <= 0 {
		o.Limit = 25
	}
	rows, note, err := b.mailCollect(sid, o.Limit, o.Unread, o.Since, time.Now().Add(mailBudget))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"account": MailFlavor(st.URL), "folder": folder, "shown": len(rows), "messages": rows,
		"next": "read one with `mail read <index|id>`; opening an unread message can mark it as read in Outlook"}
	var after mailState
	if b.mailCall(sid, "state()", &after) == nil && after.FolderItems > 0 {
		out["folderItems"], out["folderUnread"] = after.FolderItems, after.FolderUnread
	}
	if note != "" {
		out["note"] = note
	} else if len(rows) < o.Limit && !o.Unread && o.Since.IsZero() && after.FolderItems > len(rows) {
		out["note"] = fmt.Sprintf("end of the list. Outlook groups messages into conversations, so %d rows can stand for %d messages", len(rows), after.FolderItems)
	}
	return out, nil
}

// mailResolve turns a read spec (index, list id, or words from sender/subject)
// into a list id. The empty string means "the message that is open now".
func (b *Client) mailResolve(sid, spec string, o MailOpts) (id string, warns []string, err error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", nil, nil
	}
	if n, e := strconv.Atoi(spec); e == nil && len(spec) <= 4 {
		rows, _, e := b.mailCollect(sid, n+1, false, time.Time{}, time.Now().Add(mailBudget))
		if e != nil {
			return "", nil, e
		}
		for _, r := range rows {
			if r.Index == n {
				return r.ID, nil, nil
			}
		}
		return "", nil, fmt.Errorf("the list has only %d message(s); no index %d", len(rows), n)
	}
	if len(spec) > 40 && !strings.ContainsAny(spec, " \t") {
		return spec, nil, nil
	}
	rows, _, err := b.mailCollect(sid, 200, false, time.Time{}, time.Now().Add(mailBudget/2))
	if err != nil {
		return "", nil, err
	}
	words := strings.Fields(browser.FoldText(spec))
	var hits []MailRow
	for _, r := range rows {
		hay := browser.FoldText(r.From + " " + r.Subject)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, r)
		}
	}
	if len(hits) == 0 {
		return "", nil, fmt.Errorf("no message among the first %d matches %q (try `mail search`)", len(rows), spec)
	}
	pick := hits[0]
	for _, r := range hits {
		if browser.FoldText(r.Subject) == browser.FoldText(spec) {
			pick = r
			break
		}
	}
	if len(hits) > 1 {
		warns = append(warns, fmt.Sprintf("%d messages match %q; showing the newest (index %d). Use `mail read <index>` for another.", len(hits), spec, pick.Index))
	}
	return pick.ID, warns, nil
}

// MailRead opens a message and returns its conversation. spec is an index or
// id from `mail list`, words from the sender or subject, or empty for the
// message that is open now.
func (b *Client) MailRead(o MailOpts, spec string) (*MailThread, error) {
	sid, _, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	folder, err := b.mailPrepare(sid, o, st)
	if err != nil {
		return nil, err
	}
	th := &MailThread{Account: MailFlavor(st.URL), Folder: folder}
	id, warns, err := b.mailResolve(sid, spec, o)
	if err != nil {
		return nil, err
	}
	th.Warnings = append(th.Warnings, warns...)
	if id != "" {
		var r struct {
			OK        bool
			Error     string
			WasUnread bool
			Ready     bool
		}
		if err := b.mailCall(sid, "openRow("+browser.JSArg(id)+")", &r); err != nil {
			return nil, err
		}
		if !r.OK {
			return nil, errors.New(r.Error)
		}
		th.ID = id
		if r.WasUnread && o.Preserve {
			defer func() { th.Warnings = append(th.Warnings, b.restoreMailUnread(sid, id)...) }()
		} else if r.WasUnread {
			th.Warnings = append(th.Warnings, "this message was unread; Outlook may have marked it as read when it opened (its own 'mark as read' setting decides)")
		}
		if !r.Ready {
			th.Warnings = append(th.Warnings, "the reading pane was still loading after 15s; the text below may be incomplete")
		}
	}
	var m struct {
		OK        bool
		Subject   string
		Messages  []MailMessage
		Collapsed int
		Fallback  string
	}
	if err := b.mailCall(sid, "message()", &m); err != nil {
		return nil, err
	}
	if !m.OK {
		return nil, errors.New("no reading pane found; open a message first or pass an index from `mail list`")
	}
	if m.Subject == "" && len(m.Messages) == 0 && m.Fallback == "" {
		return nil, errors.New("no message is open; pass an index from `mail list`")
	}
	th.Subject, th.Messages, th.Collapsed, th.Text = m.Subject, m.Messages, m.Collapsed, m.Fallback
	if th.Messages == nil {
		th.Messages = []MailMessage{}
	}
	return th, nil
}

// MailSearch uses Outlook's search box (scope: the open folder, or o.Folder).
func (b *Client) MailSearch(o MailOpts, query string) (map[string]any, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("mail search: give the text to search for (Outlook syntax works: from:name subject:x hasattachments:yes)")
	}
	sid, id, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	folder, err := b.mailPrepare(sid, o, st)
	if err != nil {
		return nil, err
	}
	if o.Limit <= 0 {
		o.Limit = 25
	}
	if _, err := b.Type(id, "#topSearchInput", query, true, false); err != nil {
		return nil, fmt.Errorf("search box: %w", err)
	}
	// Wait for results or "nothing found": the search is active and not busy,
	// and either a list exists or a few seconds passed without one.
	var ss struct {
		Searching, HasList, Busy bool
	}
	start := time.Now()
	for time.Since(start) < 20*time.Second {
		b.Tick(sid, 500*time.Millisecond)
		if err := b.mailCall(sid, "searchState()", &ss); err != nil {
			return nil, err
		}
		if ss.Searching && !ss.Busy && (ss.HasList || time.Since(start) > 6*time.Second) {
			break
		}
	}
	if err := b.mailSettle(sid, 10*time.Second); err != nil {
		return nil, err
	}
	// Outlook searches ALL folders by default. Restrict it to the open folder, and refuse
	// to return anything if that cannot be done.
	if err := b.mailSearchCurrentFolder(sid); err != nil {
		return nil, err
	}
	inFolder := func(r MailRow) bool { return r.Folder == "" || browser.FoldText(r.Folder) == browser.FoldText(folder) }
	rows, note, err := b.mailCollect(sid, o.Limit, o.Unread, o.Since, time.Now().Add(mailBudget), inFolder)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"account": MailFlavor(st.URL), "folder": folder, "query": query, "shown": len(rows), "messages": rows,
		"scope": "only the folder named above (the search scope is set to Current folder and each row's folder tag is checked); use --folder to search another",
		"next":  "read one with `mail read <index|id>`; leave search with `mail list`"}
	if len(rows) == 0 {
		out["note"] = "no results in this folder"
	} else if note != "" {
		out["note"] = note
	}
	return out, nil
}

// MailMoveOpts says where a message goes.
type MailMoveOpts struct {
	To      string // destination folder: index, id, name or Parent/Child (as in `mail folders`)
	Mailbox string // destination mailbox, when the folder name exists in several (words from its name)
	Confirm bool   // false = preview only; nothing is moved
}

// MailMove moves one message (spec as for `mail read`, from o.Folder or the open
// folder) to a folder of this or another mailbox listed in the folder pane. It is
// the only mail command that changes anything, so without m.Confirm it only
// resolves the message and the destination and reports what it would do.
func (b *Client) MailMove(o MailOpts, spec string, m MailMoveOpts) (map[string]any, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, errors.New("mail move: say which message (index or id from `mail list`, or words from the sender or subject)")
	}
	if strings.TrimSpace(m.To) == "" {
		return nil, errors.New("mail move: give the destination folder with --to (index, name or Parent/Child from `mail folders`; --to-mailbox picks the mailbox)")
	}
	sid, _, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	folder, err := b.mailPrepare(sid, o, st)
	if err != nil {
		return nil, err
	}
	// Destination first: a wrong one must fail before anything is touched.
	darg := map[string]any{"text": m.To}
	if n, e := strconv.Atoi(m.To); e == nil && n >= 0 && len(m.To) <= 3 {
		darg = map[string]any{"index": n}
	}
	if m.Mailbox != "" {
		darg["mailbox"] = m.Mailbox
	}
	var d struct {
		OK         bool
		Folder     MailFolder
		Error      string
		Candidates []string
	}
	if err := b.mailCall(sid, "resolveFolder("+browser.JSArg(darg)+")", &d); err != nil {
		return nil, err
	}
	if !d.OK {
		msg := fmt.Sprintf("destination %q: %s", m.To, d.Error)
		if len(d.Candidates) > 0 {
			msg += ". Candidates:\n  " + strings.Join(d.Candidates, "\n  ")
		}
		return nil, errors.New(msg)
	}
	if d.Folder.Selected {
		return nil, fmt.Errorf("the destination %q is the folder that is already open; pick another one", d.Folder.Path)
	}
	id, warns, err := b.mailResolve(sid, spec, o)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, errors.New("mail move: no message given")
	}
	var r struct {
		OK    bool
		Row   MailRow
		Error string
	}
	if err := b.mailCall(sid, "describeRow("+browser.JSArg(id)+")", &r); err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, errors.New(r.Error)
	}
	dest := d.Folder.Path
	if d.Folder.Account != "" {
		dest = d.Folder.Account + ": " + dest
	}
	out := map[string]any{"account": MailFlavor(st.URL), "from": folder, "to": dest, "id": id,
		"message": map[string]any{"from": r.Row.From, "subject": r.Row.Subject, "time": r.Row.Time}}
	if len(warns) > 0 {
		out["warnings"] = warns
	}
	if !m.Confirm {
		out["moved"], out["dryRun"] = false, true
		out["next"] = "nothing was moved. Repeat the same command with --yes (MCP: confirm=true) to move this message"
		return out, nil
	}
	var mv struct {
		OK    bool
		Error string
	}
	if err := b.mailCall(sid, "moveRow("+browser.JSArg(id)+","+browser.JSArg(map[string]any{"name": d.Folder.Name, "account": d.Folder.Account})+")", &mv); err != nil {
		return nil, err
	}
	if !mv.OK {
		return nil, fmt.Errorf("not moved: %s", mv.Error)
	}
	out["moved"] = true
	return out, nil
}

// mailEnsureMailbox opens the mailbox section of the folder pane when it is
// collapsed (then no folder shows). With no mailbox given it takes the first
// section below Favorites. The section is left open: every later step needs it.
func (b *Client) mailEnsureMailbox(sid, mailbox string) error {
	items, err := b.mailPaneItems(sid)
	if err != nil {
		return err
	}
	var heads []paneItem
	for _, it := range items {
		if it.Lvl == 1 && !it.Fav && it.Expanded != "" {
			heads = append(heads, it)
		}
	}
	if len(heads) == 0 {
		return nil
	}
	pick := heads[0]
	if mailbox != "" {
		found := false
		var names []string
		for _, h := range heads {
			names = append(names, h.Title)
			if strings.Contains(browser.FoldText(h.Title), browser.FoldText(mailbox)) {
				pick, found = h, true
				break
			}
		}
		if !found {
			return fmt.Errorf("no mailbox section matches %q (the pane has: %s)", mailbox, strings.Join(names, ", "))
		}
	}
	if pick.Expanded == "false" && !b.mailPaneToggle(sid, pick.Key, "true") {
		return fmt.Errorf("the mailbox section %q is collapsed and did not open", pick.Title)
	}
	for i := 0; i < 20; i++ { // wait for its folders to be drawn
		var fs []MailFolder
		if b.mailCall(sid, "folders()", &fs) == nil && len(fs) > 0 {
			break
		}
		b.Tick(sid, 250*time.Millisecond)
	}
	return nil
}

// mailSearchCurrentFolder sets the search scope to "Current folder" through the
// filter panel (Outlook's default is "All folders"), re-runs the search, and
// verifies the scope. It returns an error rather than leave a wider scope on.
func (b *Client) mailSearchCurrentFolder(sid string) error {
	type scope struct {
		Label, Value string
		HasButton    bool
		HasSelect    bool
		X, Y         float64
	}
	read := func() (scope, error) {
		var s scope
		err := b.mailCall(sid, "scopeInfo()", &s)
		return s, err
	}
	s, err := read()
	if err != nil {
		return err
	}
	if !s.HasButton {
		return errors.New("search scope: the search filter button was not found, so the scope cannot be limited to the folder")
	}
	closePanel := func() {
		for i := 0; i < 3 && s.HasSelect; i++ {
			_ = b.Mouse(sid, s.X, s.Y, "left")
			b.Tick(sid, 500*time.Millisecond)
			if n, e := read(); e == nil {
				s = n
			}
		}
	}
	if scopeIsFolder(s.Label) {
		closePanel()
		return nil
	}
	_ = b.mailCall(sid, "blurActive()", nil) // a focused search box would show suggestions instead of the filter panel
	if err := b.Mouse(sid, s.X, s.Y, "left"); err != nil {
		return err
	}
	for i := 0; i < 15 && !s.HasSelect; i++ {
		b.Tick(sid, 200*time.Millisecond)
		if s, err = read(); err != nil {
			return err
		}
	}
	if !s.HasSelect {
		b.mailCloseMenus(sid)
		return errors.New("search scope: the filter panel did not open, so the scope cannot be limited to the folder")
	}
	var set struct {
		OK          bool
		Value, Text string
	}
	if err := b.mailCall(sid, "scopeSet("+browser.JSArg("currentFolder")+")", &set); err != nil {
		return err
	}
	if !set.OK {
		b.mailCloseMenus(sid)
		return errors.New("search scope: could not select \"Current folder\"")
	}
	var btn struct {
		OK   bool
		X, Y float64
	}
	if err := b.mailCall(sid, "panelSearchButton()", &btn); err != nil {
		return err
	}
	if !btn.OK {
		b.mailCloseMenus(sid)
		return errors.New("search scope: the filter panel has no Search button")
	}
	if err := b.Mouse(sid, btn.X, btn.Y, "left"); err != nil {
		return err
	}
	b.Tick(sid, 1000*time.Millisecond)
	if err := b.mailSettle(sid, 15*time.Second); err != nil {
		return err
	}
	if s, err = read(); err != nil {
		return err
	}
	if !scopeIsFolder(s.Label) {
		return fmt.Errorf("search scope: Outlook still reports %q; not returning results from a wider scope", s.Label)
	}
	closePanel() // the open panel covers the list header and ribbon
	return nil
}

// scopeIsFolder reads the filter button's label ("Search filters, All folders, 0 other
// filters applied"). Outlook names a folder scope by the folder ("..., Inbox, ...") or
// "Current folder"; "All folders" and "Subfolders" are the wider scopes.
func scopeIsFolder(label string) bool {
	l := strings.ToLower(label)
	return l != "" && !strings.Contains(l, "all folders") && !strings.Contains(l, "subfolders")
}
