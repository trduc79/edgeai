package slack

// Slack web helpers (read-only): list channels and DMs, read a channel, DM or thread, search, and a
// client-side "find" across recent channels. They drive the Slack tab the way a user would (click a
// sidebar row, scroll up for older messages, use the search box) and parse the DOM.

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// SlackURL is where `slack open` starts; Slack then picks the signed-in workspace.
const SlackURL = "https://app.slack.com/client"

const slackBudget = 150 * time.Second

// IsSlack reports whether a URL is a Slack web app page.
func IsSlack(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "app.slack.com" || strings.HasSuffix(h, ".slack.com")
}

// Channel is one sidebar row.
type Channel struct {
	Index   int    `json:"index"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"` // channel | private | im | mpim ...
	Section string `json:"section,omitempty"`
	Starred bool   `json:"starred,omitempty"`
	Muted   bool   `json:"muted,omitempty"`
	Unread  bool   `json:"unread,omitempty"`
}

// Message is one message of a channel or thread.
type Message struct {
	ID          string   `json:"id"` // Slack ts, stable: use it as --thread
	Time        string   `json:"time,omitempty"`
	Author      string   `json:"author,omitempty"`
	Text        string   `json:"text"`
	Attachments []string `json:"attachments,omitempty"`
	Files       []string `json:"files,omitempty"`
	Reactions   []string `json:"reactions,omitempty"`
	Replies     string   `json:"replies,omitempty"` // "3 replies" when the message starts a thread
}

func (m Message) t() time.Time { t, _ := time.Parse(time.RFC3339, m.Time); return t }

// ChannelLog is what Read returns.
type ChannelLog struct {
	Workspace string    `json:"workspace"`
	Channel   string    `json:"channel"`
	ChannelID string    `json:"channelId,omitempty"`
	Thread    string    `json:"thread,omitempty"`
	Loaded    int       `json:"loaded"`
	Shown     int       `json:"shown"`
	Complete  bool      `json:"complete"` // the start of the conversation was reached
	From      string    `json:"from,omitempty"`
	To        string    `json:"to,omitempty"`
	Messages  []Message `json:"messages"`
	Warnings  []string  `json:"warnings,omitempty"`
	Truncated string    `json:"truncated,omitempty"`
}

// SearchResult is one search hit.
type SearchResult struct {
	ID        string `json:"id"`
	ChannelID string `json:"channelId,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Author    string `json:"author,omitempty"`
	Time      string `json:"time,omitempty"`
	Text      string `json:"text"`
	Replies   string `json:"replies,omitempty"`
	URL       string `json:"url,omitempty"`
}

// Opts are the options shared by the Slack commands.
type Opts struct {
	Tab    string // explicit tab; otherwise the Slack tab is found by URL
	Limit  int
	Since  time.Time
	Pages  int    // extra "scroll up" loads of older history
	Chats  int    // find: how many recent channels to scan
	Thread string // read: ts of a message whose thread to read

	// Preserve puts a conversation that was unread back to unread (from its first unread message)
	// after it was read: opening it in Slack marks it read.
	Preserve bool
}

func (b *Client) call(sid, call string, out any) error {
	return b.EvalIn(sid, "("+slackLib+")."+call, out)
}

type state struct {
	Host, URL, Team, View, Workspace, Open, OpenID, RedirectURL, SignedInWorkspace string
	SignedIn, Login                                                                bool
}

// tab finds the Slack tab, attaches to it and waits until the app is ready. Slack's "open the desktop app"
// pages are skipped: the browser client is opened instead, so the desktop app is never launched.
func (b *Client) tab(o Opts) (sid, id string, st state, err error) {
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
		var pick *browser.Tab
		for i, t := range tabs {
			if IsSlack(t.URL) && (pick == nil || t.Selected) {
				pick = &tabs[i]
			}
		}
		if pick == nil {
			return "", "", st, fmt.Errorf("no Slack tab is open. Open one with `edgeai slack open` (%s), sign in once, then retry", SlackURL)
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
	hops := 0
	for {
		err = b.call(sid, "state()", &st)
		if err == nil && st.SignedIn {
			return
		}
		if err == nil && hops < 3 {
			next := ""
			switch {
			case st.RedirectURL != "": // "Opening Slack..." page that launches the desktop app
				next = st.RedirectURL
			case st.SignedInWorkspace != "": // "Find your workspace", but one is already signed in
				next = st.SignedInWorkspace
			}
			if next != "" {
				hops++
				if _, e := b.Navigate(id, next); e != nil {
					return "", "", st, e
				}
				b.Tick(sid, 1500*time.Millisecond)
				continue
			}
		}
		if time.Now().After(deadline) {
			if err != nil {
				return
			}
			if st.Login || !IsSlack(st.URL) {
				return "", "", st, fmt.Errorf("the Slack tab is not signed in (it is at %s). Sign in in that browser window once (use Slack in the browser, not the app), then retry", st.Host)
			}
			return "", "", st, errors.New("Slack did not finish loading in 45s (no sidebar found). Check the tab with `edgeai screenshot`")
		}
		b.Tick(sid, 500*time.Millisecond)
	}
}

// Open opens a Slack tab (optionally for a workspace id such as T7F1A4ZHB) and waits for it to load.
func (b *Client) Open(workspace string) (map[string]any, error) {
	u := SlackURL
	if w := strings.TrimSpace(workspace); w != "" {
		u += "/" + w
	}
	t, err := b.NewTab(u)
	if err != nil {
		return nil, err
	}
	st, err := b.Status(Opts{Tab: t.ID})
	if err != nil {
		return map[string]any{"tab": t, "error": err.Error()}, nil
	}
	return st, nil
}

// Status reports which Slack tab is used and its state.
func (b *Client) Status(o Opts) (map[string]any, error) {
	_, id, st, err := b.tab(o)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tab": browser.ShortID(id), "workspace": st.Workspace, "workspaceId": st.Team, "host": st.Host,
		"open": st.Open, "openId": st.OpenID, "signedIn": st.SignedIn}, nil
}

// Channels lists the sidebar: channels, then DMs, optionally filtered by name.
func (b *Client) Channels(o Opts, filter string) (map[string]any, error) {
	sid, _, st, err := b.tab(o)
	if err != nil {
		return nil, err
	}
	var r struct{ Items []Channel }
	if err := b.call(sid, "channels()", &r); err != nil {
		return nil, err
	}
	f := browser.FoldText(strings.TrimSpace(filter))
	var items []Channel
	for _, c := range r.Items {
		if f == "" || strings.Contains(browser.FoldText(c.Name), f) || strings.Contains(browser.FoldText(c.Section), f) {
			c.Index = len(items)
			items = append(items, c)
		}
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 100
	}
	res := map[string]any{"workspace": st.Workspace, "total": len(r.Items), "matched": len(items)}
	if len(items) > limit {
		items = items[:limit]
		res["truncated"] = fmt.Sprintf("showing the first %d; raise --limit or add a filter", limit)
	}
	res["items"] = items
	res["note"] = "Slack lists only what is in your sidebar (joined channels and open DMs). Use `slack search` for others."
	return res, nil
}

// opened is a conversation that openChannel selected. When it was unread, FirstUnread is the message
// after Slack's "New" line (what restoreUnread marks unread again).
type opened struct {
	Name, ID    string
	WasUnread   bool
	FirstUnread string
}

// openChannel selects a channel or DM by id or name. An id that is not in the sidebar is opened by address.
// With preserve it also notes whether the conversation was unread, and where.
func (b *Client) openChannel(sid, id string, st state, spec string, preserve bool) (opened, error) {
	var r struct {
		OK        bool
		ID        string
		Name      string
		Already   bool
		WasUnread bool
	}
	if err := b.call(sid, "openChannel("+browser.JSArg(spec)+")", &r); err != nil {
		return opened{}, err
	}
	if !r.OK {
		if isID(spec) && st.Team != "" {
			if _, err := b.Navigate(id, fmt.Sprintf("https://app.slack.com/client/%s/%s", st.Team, spec)); err != nil {
				return opened{}, err
			}
			b.Tick(sid, 2*time.Second)
			return opened{Name: spec, ID: spec}, nil
		}
		return opened{}, fmt.Errorf("no channel or DM named %q in the sidebar; list them with `slack channels`, or use its id", spec)
	}
	o := opened{Name: r.Name, ID: r.ID}
	if r.Already && st.Team != "" { // reload so the newest messages are shown
		if _, err := b.Navigate(id, fmt.Sprintf("https://app.slack.com/client/%s/%s", st.Team, r.ID)); err != nil {
			return opened{}, err
		}
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			b.Tick(sid, 500*time.Millisecond)
			var s2 state
			if b.call(sid, "state()", &s2) == nil && s2.SignedIn {
				var ms pane
				if b.call(sid, "messages('main')", &ms) == nil && len(ms.Messages) > 0 {
					break
				}
			}
		}
		return o, nil
	}
	b.Tick(sid, 1200*time.Millisecond)
	if preserve && r.WasUnread {
		o.WasUnread = true
		var m struct {
			Found bool
			TS    string
		}
		if err := b.call(sid, "unreadMarker()", &m); err == nil && m.Found {
			o.FirstUnread = m.TS
		}
	}
	return o, nil
}

// restoreUnread marks a conversation that was unread before it was opened as unread again, from the
// message after Slack's "New" line: it Alt+clicks that message (Slack's "mark unread" shortcut), scrolling
// the channel up to it first if needed. It returns warnings for what could not be restored.
func (b *Client) restoreUnread(sid, id string, o opened) []string {
	if !o.WasUnread {
		return nil
	}
	if o.FirstUnread == "" {
		return []string{fmt.Sprintf("%s was unread, but its first unread message could not be found: it stays read", o.Name)}
	}
	var loc struct {
		Found bool
		X, Y  float64
	}
	for i := 0; i < 40; i++ {
		if err := b.call(sid, "locate("+browser.JSArg(o.FirstUnread)+")", &loc); err != nil {
			return []string{fmt.Sprintf("%s: could not restore unread: %v", o.Name, err)}
		}
		if loc.Found {
			break
		}
		var ok struct{ OK bool }
		_ = b.call(sid, "older('main')", &ok)
		b.Tick(sid, 600*time.Millisecond)
	}
	if !loc.Found {
		return []string{fmt.Sprintf("%s was unread, but its first unread message (%s) was not found again: it stays read", o.Name, o.FirstUnread)}
	}
	if err := b.MouseWith(sid, loc.X, loc.Y, "left", browser.ModifierBit("Alt")); err != nil {
		return []string{fmt.Sprintf("%s: could not mark it unread: %v", o.Name, err)}
	}
	for i := 0; i < 12; i++ {
		b.Tick(sid, 250*time.Millisecond)
		var ru struct{ Found, Unread bool }
		if b.call(sid, "rowUnread("+browser.JSArg(o.ID)+")", &ru) == nil && ru.Unread {
			return nil
		}
	}
	return []string{fmt.Sprintf("%s: asked Slack to mark it unread from message %s, but the sidebar does not show it unread", o.Name, o.FirstUnread)}
}

func isID(s string) bool {
	if len(s) < 9 || (s[0] != 'C' && s[0] != 'D' && s[0] != 'G') {
		return false
	}
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

type pane struct {
	HasPane  bool
	Title    string
	Loading  bool
	Messages []Message
}

// load collects the messages of the main pane or the thread pane, scrolling up until want messages (or
// everything back to since, plus pages extra loads) are there, or the start was reached.
func (b *Client) load(sid, scope string, want int, since time.Time, pages int, deadline time.Time) (title string, msgs []Message, complete bool, err error) {
	byID := map[string]Message{}
	collect := func() (pane, error) {
		var p pane
		if err := b.call(sid, "messages("+browser.JSArg(scope)+")", &p); err != nil {
			return p, err
		}
		for _, m := range p.Messages {
			if m.ID == "" {
				continue
			}
			if old, ok := byID[m.ID]; ok && m.Author == "" {
				m.Author = old.Author
			}
			byID[m.ID] = m
		}
		return p, nil
	}
	oldest := func() time.Time {
		var o time.Time
		for _, m := range byID {
			if t := m.t(); !t.IsZero() && (o.IsZero() || t.Before(o)) {
				o = t
			}
		}
		return o
	}
	p, err := collect()
	if err != nil {
		return "", nil, false, err
	}
	title = p.Title
	if !p.HasPane {
		return title, nil, false, errors.New("no message pane is open in Slack (name a channel or DM first)")
	}
	stuck := 0
	for done := 0; ; done++ {
		need := len(byID) < want || (!since.IsZero() && (oldest().IsZero() || oldest().After(since))) || done < pages
		if !need || time.Now().After(deadline) {
			break
		}
		n, o := len(byID), oldest()
		var ok struct{ OK bool }
		if err := b.call(sid, "older("+browser.JSArg(scope)+")", &ok); err != nil {
			return title, nil, false, err
		}
		grew := false
		for w := 0; w < 20 && !grew; w++ {
			b.Tick(sid, 250*time.Millisecond)
			if p, err = collect(); err != nil {
				return title, nil, false, err
			}
			grew = len(byID) > n || oldest().Before(o)
			if !grew && !p.Loading && w >= 4 {
				break
			}
		}
		if grew {
			stuck = 0
			continue
		}
		if stuck++; stuck >= 2 {
			complete = true
			break
		}
	}
	for _, m := range byID {
		msgs = append(msgs, m)
	}
	sort.Slice(msgs, func(i, j int) bool { return tsLess(msgs[i].ID, msgs[j].ID) })
	prev := ""
	for i := range msgs { // consecutive messages by one person omit the author
		if msgs[i].Author == "" {
			msgs[i].Author = prev
		} else {
			prev = msgs[i].Author
		}
	}
	return title, msgs, complete, nil
}

func tsLess(a, b string) bool {
	fa, _ := strconv.ParseFloat(a, 64)
	fb, _ := strconv.ParseFloat(b, 64)
	return fa < fb
}

// Read opens a channel or DM (when given) and returns its messages, or one thread's messages.
func (b *Client) Read(o Opts, channel string) (*ChannelLog, error) {
	sid, id, st, err := b.tab(o)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(slackBudget)
	log := &ChannelLog{Workspace: st.Workspace}
	if channel != "" {
		op, err := b.openChannel(sid, id, st, channel, o.Preserve)
		if err != nil {
			return nil, err
		}
		log.ChannelID = op.ID
		defer func() { log.Warnings = append(log.Warnings, b.restoreUnread(sid, id, op)...) }()
	} else {
		log.ChannelID = st.OpenID
	}
	scope := "main"
	if o.Thread != "" {
		if err := b.openThread(sid, o.Thread, deadline); err != nil {
			return nil, err
		}
		scope, log.Thread = "thread", o.Thread
	} else {
		_ = b.call(sid, "closeThread()", &struct{}{})
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 50
		if !o.Since.IsZero() {
			limit = 500
		}
		if o.Thread != "" {
			limit = 1000
		}
	}
	want := limit
	if !o.Since.IsZero() || o.Thread != "" {
		want = 0
	}
	title, msgs, complete, err := b.load(sid, scope, want, o.Since, o.Pages, deadline)
	if err != nil {
		return nil, err
	}
	log.Channel, log.Loaded, log.Complete = title, len(msgs), complete
	if scope == "thread" {
		log.Complete = true
	}
	if !o.Since.IsZero() {
		i := sort.Search(len(msgs), func(i int) bool { return !msgs[i].t().Before(o.Since) })
		msgs = msgs[i:]
	}
	if len(msgs) > limit {
		log.Truncated = fmt.Sprintf("showing the newest %d of %d messages; raise --limit to see more", limit, len(msgs))
		msgs = append([]Message(nil), msgs[len(msgs)-limit:]...)
	}
	log.Messages, log.Shown = msgs, len(msgs)
	if len(msgs) > 0 {
		log.From, log.To = localTime(msgs[0].t()), localTime(msgs[len(msgs)-1].t())
	}
	if time.Now().After(deadline) {
		log.Warnings = append(log.Warnings, "stopped loading older messages at the time limit; use --since to narrow the range")
	}
	return log, nil
}

// openThread shows the thread of message ts, scrolling the channel up to find the message if needed.
func (b *Client) openThread(sid, ts string, deadline time.Time) error {
	for tries := 0; ; tries++ {
		var r struct {
			OK, Found bool
			Error     string
		}
		if err := b.call(sid, "openThread("+browser.JSArg(ts)+")", &r); err != nil {
			return err
		}
		if r.OK {
			b.Tick(sid, 600*time.Millisecond)
			return nil
		}
		if r.Found {
			return fmt.Errorf("thread %s: %s", ts, r.Error)
		}
		if tries >= 40 || time.Now().After(deadline) {
			return fmt.Errorf("message %s was not found in the open channel (open the channel that holds it first, e.g. `slack read <channel> --thread %s`)", ts, ts)
		}
		var ok struct{ OK bool }
		_ = b.call(sid, "older('main')", &ok)
		b.Tick(sid, 700*time.Millisecond)
	}
}

func localTime(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// Transcript renders the log as plain text.
func (l *ChannelLog) Transcript() string {
	var s strings.Builder
	what := l.Channel
	if strings.HasPrefix(l.ChannelID, "C") || strings.HasPrefix(l.ChannelID, "G") {
		what = "#" + what
	}
	if l.Thread != "" {
		what += " (thread " + l.Thread + ")"
	}
	fmt.Fprintf(&s, "%s — %s — %d message(s)", l.Workspace, what, l.Shown)
	if l.From != "" {
		fmt.Fprintf(&s, " from %s to %s", l.From, l.To)
	}
	if !l.Complete {
		s.WriteString(" (older history not loaded)")
	}
	s.WriteString("\n")
	day := ""
	for _, m := range l.Messages {
		d := ""
		if t := m.t(); !t.IsZero() {
			d = t.Local().Format("2006-01-02")
		}
		if d != day {
			day = d
			fmt.Fprintf(&s, "\n── %s ──\n", d)
		}
		clock := "?"
		if t := m.t(); !t.IsZero() {
			clock = t.Local().Format("15:04")
		}
		fmt.Fprintf(&s, "[%s] %s: %s\n", clock, orUnknown(m.Author), strings.ReplaceAll(m.Text, "\n", "\n    "))
		for _, a := range m.Attachments {
			fmt.Fprintf(&s, "    ▸ %s\n", strings.ReplaceAll(a, "\n", "\n      "))
		}
		for _, f := range m.Files {
			fmt.Fprintf(&s, "    📎 %s\n", f)
		}
		if len(m.Reactions) > 0 {
			fmt.Fprintf(&s, "    reactions: %s\n", strings.Join(m.Reactions, "; "))
		}
		if m.Replies != "" {
			fmt.Fprintf(&s, "    ↳ %s (thread id %s)\n", m.Replies, m.ID)
		}
	}
	for _, w := range l.Warnings {
		fmt.Fprintf(&s, "\n! %s\n", w)
	}
	if l.Truncated != "" {
		fmt.Fprintf(&s, "\n(%s)\n", l.Truncated)
	}
	return s.String()
}

func orUnknown(s string) string {
	if s == "" {
		return "(unknown)"
	}
	return s
}

type searchState struct {
	InSearch  bool
	N         int
	First     string
	NoResults bool
	Items     []SearchResult
}

// Search uses Slack's search box and returns the message results.
func (b *Client) Search(o Opts, query string) (map[string]any, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("slack search: give a search query")
	}
	sid, id, st, err := b.tab(o)
	if err != nil {
		return nil, err
	}
	if o.Limit <= 0 {
		o.Limit = 25
	}
	var before searchState
	_ = b.call(sid, "searchResults()", &before)
	if _, err := b.Click(id, "[data-qa=top_nav_search]", false); err != nil {
		return nil, fmt.Errorf("could not open the Slack search box: %w", err)
	}
	b.Tick(sid, 400*time.Millisecond)
	if _, err := b.Type(id, "", query, true, false); err != nil {
		return nil, fmt.Errorf("could not type into the Slack search box: %w", err)
	}
	deadline := time.Now().Add(45 * time.Second)
	var ss searchState
	for {
		b.Tick(sid, 400*time.Millisecond)
		if err := b.call(sid, "searchResults()", &ss); err != nil {
			return nil, err
		}
		if ss.InSearch && (ss.NoResults || (ss.N > 0 && (before.First == "" || ss.First != before.First))) {
			break
		}
		if time.Now().After(deadline) {
			if !ss.InSearch {
				return nil, errors.New("Slack did not open the search results page")
			}
			break
		}
	}
	items := ss.Items
	for i := range items {
		if t := (Message{Time: items[i].Time}).t(); !t.IsZero() {
			items[i].Time = localTime(t)
		}
	}
	res := map[string]any{"workspace": st.Workspace, "query": query, "count": len(items)}
	if len(items) > o.Limit {
		items = items[:o.Limit]
		res["truncated"] = fmt.Sprintf("showing the first %d of %d results on the page; raise --limit", o.Limit, ss.N)
	}
	res["results"] = items
	res["hint"] = "Read a hit with `slack read <channelId> --thread <id>` (channelId and id are in the result)."
	return res, nil
}

// Find scans the recent channels and DMs of the sidebar for text (case and accent-insensitive).
func (b *Client) Find(o Opts, text string) (map[string]any, error) {
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("slack find: give the text to look for")
	}
	sid, id, st, err := b.tab(o)
	if err != nil {
		return nil, err
	}
	var r struct{ Items []Channel }
	if err := b.call(sid, "channels()", &r); err != nil {
		return nil, err
	}
	n := o.Chats
	if n <= 0 {
		n = 10
	}
	var list []Channel
	for _, c := range r.Items {
		if c.Unread || c.Section == "Starred" || c.Kind == "im" || c.Kind == "mpim" || len(list) < n {
			list = append(list, c)
		}
	}
	if len(list) > n {
		list = list[:n]
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 30
	}
	want := browser.FoldText(strings.TrimSpace(text))
	deadline := time.Now().Add(slackBudget)
	var hits []map[string]any
	var scanned, warnings []string
	for _, c := range list {
		if time.Now().After(deadline) {
			break
		}
		op, err := b.openChannel(sid, id, st, c.ID, o.Preserve)
		if err != nil {
			continue
		}
		_ = b.call(sid, "closeThread()", &struct{}{})
		_, msgs, _, err := b.load(sid, "main", 60, o.Since, o.Pages, deadline)
		warnings = append(warnings, b.restoreUnread(sid, id, op)...)
		if err != nil {
			continue
		}
		scanned = append(scanned, c.Name)
		for _, m := range msgs {
			if !o.Since.IsZero() && m.t().Before(o.Since) {
				continue
			}
			hay := m.Text + " " + strings.Join(m.Attachments, " ")
			if strings.Contains(browser.FoldText(hay), want) {
				hits = append(hits, map[string]any{"channel": c.Name, "channelId": c.ID, "id": m.ID, "time": localTime(m.t()), "author": m.Author, "text": strings.TrimSpace(m.Text + "\n" + strings.Join(m.Attachments, "\n"))})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i]["time"].(string) > hits[j]["time"].(string) })
	res := map[string]any{"workspace": st.Workspace, "text": text, "scanned": scanned, "count": len(hits)}
	if len(warnings) > 0 {
		res["warnings"] = warnings
	}
	if len(hits) > limit {
		hits = hits[:limit]
		res["truncated"] = fmt.Sprintf("showing the newest %d hits; raise --limit", limit)
	}
	res["hits"] = hits
	return res, nil
}
