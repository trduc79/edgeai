package teams

// Microsoft Teams web helpers: list chats, read a chat's history, search, and a
// client-side "find" across recent chats. They drive the Teams tab the way a
// user would (click a chat, scroll up for older messages, use the search box)
// and parse the DOM; they never read tokens or call Teams' APIs directly.

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// Teams web entry points.
const (
	TeamsPersonalURL = "https://teams.live.com/v2/"
	TeamsWorkURL     = "https://teams.cloud.microsoft/"
)

// teamsBudget keeps one command under the session's 3-minute request timeout.
const teamsBudget = 150 * time.Second

// TeamsFlavor classifies a URL: "personal", "work", or "" (not Teams).
func TeamsFlavor(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case h == "teams.live.com":
		return "personal"
	case h == "teams.cloud.microsoft" || h == "teams.microsoft.com" || strings.HasSuffix(h, ".teams.microsoft.com"):
		return "work"
	}
	return ""
}

// TeamsChat is one entry of the chat list.
type TeamsChat struct {
	Index   int    `json:"index"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Team    string `json:"team,omitempty"` // channels: the team it belongs to
	Time    string `json:"time,omitempty"`
	Preview string `json:"preview,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Muted   bool   `json:"muted,omitempty"`
	Unread  bool   `json:"unread,omitempty"`
}

// TeamsQuote is the message a reply quotes.
type TeamsQuote struct {
	Author string `json:"author,omitempty"`
	Time   string `json:"time,omitempty"`
	Text   string `json:"text,omitempty"`
}

// TeamsMessage is one chat message.
type TeamsMessage struct {
	ID        string      `json:"id"`
	Time      string      `json:"time"`
	Author    string      `json:"author"`
	Subject   string      `json:"subject,omitempty"`
	Text      string      `json:"text"`
	ReplyTo   *TeamsQuote `json:"replyTo,omitempty"`
	Thread    string      `json:"thread,omitempty"`  // channel reply: id of the post it answers
	Post      bool        `json:"post,omitempty"`    // channel post (thread root)
	Replies   string      `json:"replies,omitempty"` // channel post: Teams' "N replies from ..." summary
	Event     bool        `json:"event,omitempty"`   // system event ("X added Y"), no author
	Edited    bool        `json:"edited,omitempty"`
	Files     []string    `json:"files,omitempty"`
	Reactions []string    `json:"reactions,omitempty"`
}

func (m TeamsMessage) t() time.Time {
	t, err := time.Parse(time.RFC3339Nano, m.Time)
	if err != nil {
		if ms, e := strconv.ParseInt(m.ID, 10, 64); e == nil && ms > 1e12 {
			return time.UnixMilli(ms) // message ids are epoch milliseconds
		}
	}
	return t
}

// TeamsChatLog is what TeamsRead returns.
type TeamsChatLog struct {
	Account   string         `json:"account"`
	Chat      string         `json:"chat"`
	ChatID    string         `json:"chatId,omitempty"`
	Thread    string         `json:"thread,omitempty"`
	Loaded    int            `json:"loaded"`
	Shown     int            `json:"shown"`
	Complete  bool           `json:"complete"` // the start of the conversation was reached
	From      string         `json:"from,omitempty"`
	To        string         `json:"to,omitempty"`
	Messages  []TeamsMessage `json:"messages"`
	Warnings  []string       `json:"warnings,omitempty"`
	Truncated string         `json:"truncated,omitempty"`
}

// TeamsSearchResult is one search hit.
type TeamsSearchResult struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	Chat   string `json:"chat,omitempty"`
	Author string `json:"author,omitempty"`
	Time   string `json:"time,omitempty"`
	Text   string `json:"text"`
	Label  string `json:"label,omitempty"`
	MRI    string `json:"mri,omitempty"`
}

// TeamsOpts are the options shared by the Teams commands.
type TeamsOpts struct {
	Tab     string // explicit tab; otherwise the Teams tab is found by URL
	Account string // personal | work: which Teams tab when both are open
	Limit   int
	Since   time.Time
	Pages   int    // extra "scroll up" loads of older history
	Kind    string // search: messages | people | files | ...
	Chats   int    // find: how many recent chats to scan
	Thread  string // read: id of a channel post whose whole thread to read
	Email   string // work account to pick on Microsoft's "Pick an account" screen (EDGE_LOGIN_EMAIL)

	// Preserve (read, find): a chat that was unread is marked unread again after it was read.
	Preserve bool
}

// teamsCall runs a method of the in-page library.
func (b *Client) teamsCall(sid, call string, out any) error {
	return b.EvalIn(sid, "("+teamsLib+")."+call, out)
}

type teamsState struct {
	Flavor, Host, URL, View, PageTitle, Open, User string
	SignedIn, Login, ChatList, Search              bool
}

// teamsTab finds the Teams tab, attaches to it and waits until the app is ready.
func (b *Client) teamsTab(o TeamsOpts) (sid, id string, st teamsState, err error) {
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
			f := TeamsFlavor(t.URL)
			if f != "" && (o.Account == "" || o.Account == f) {
				cands = append(cands, t)
			}
		}
		if len(cands) == 0 {
			which := "Teams"
			if o.Account != "" {
				which = o.Account + " Teams"
			}
			return "", "", st, fmt.Errorf("no %s tab is open. Open one with `edgeai teams open personal` (%s) or `edgeai teams open work` (%s), sign in, then retry",
				which, TeamsPersonalURL, TeamsWorkURL)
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
	login := &browser.MSLogin{App: "Teams", Email: o.Email}
	for {
		err = b.teamsCall(sid, "state()", &st)
		if err == nil && st.SignedIn {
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
			if st.Login || TeamsFlavor(st.URL) == "" {
				return "", "", st, fmt.Errorf("the Teams tab is not signed in (it is at %s). Sign in in that browser window once, then retry", st.Host)
			}
			return "", "", st, errors.New("Teams did not finish loading in 45s (no app rail found). Check the tab with `edgeai screenshot`")
		}
		b.Tick(sid, 500*time.Millisecond)
	}
}

// restoreTeamsUnread marks a chat that was unread before it was opened unread again (--preserve-read-status),
// through the chat's context menu, and checks the list shows it unread. It returns warnings.
func (b *Client) restoreTeamsUnread(sid string, c TeamsChat) []string {
	name := c.Title
	b.Tick(sid, time.Second) // Teams marks the open chat read a moment after it opens
	var r struct {
		OK, Clicked, Already bool
		Error                string
	}
	if err := b.teamsCall(sid, "markUnread("+browser.JSArg(c.ID)+")", &r); err != nil || !r.OK {
		why := r.Error
		if err != nil {
			why = err.Error()
		}
		return []string{fmt.Sprintf("%q was unread and could not be marked unread again: %s", name, why)}
	}
	for i := 0; i < 16; i++ {
		b.Tick(sid, 250*time.Millisecond)
		var u struct{ Found, Unread bool }
		if b.teamsCall(sid, "isUnread("+browser.JSArg(c.ID)+")", &u) == nil && u.Unread {
			return nil
		}
	}
	return []string{fmt.Sprintf("%q: asked Teams to mark it unread, but the chat list does not show it unread", name)}
}

// TeamsOpen opens a Teams tab ("personal" or "work") and waits for it to load.
func (b *Client) TeamsOpen(account string) (map[string]any, error) {
	u := map[string]string{"personal": TeamsPersonalURL, "work": TeamsWorkURL}[account]
	if u == "" {
		return nil, errors.New("teams open: say personal (teams.live.com) or work (teams.cloud.microsoft)")
	}
	t, err := b.NewTab(u)
	if err != nil {
		return nil, err
	}
	st, err := b.TeamsStatus(TeamsOpts{Tab: t.ID})
	if err != nil {
		return map[string]any{"tab": t, "error": err.Error()}, nil
	}
	return st, nil
}

// TeamsStatus reports which Teams tab is used and its state.
func (b *Client) TeamsStatus(o TeamsOpts) (map[string]any, error) {
	_, id, st, err := b.teamsTab(o)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tab": browser.ShortID(id), "account": st.Flavor, "host": st.Host,
		"view": st.View, "openChat": st.Open, "signedIn": st.SignedIn}, nil
}

type chatsResult struct {
	Total int         `json:"total"`
	Items []TeamsChat `json:"items"`
}

// showChats switches Teams to the Chat view and waits for the list.
func (b *Client) teamsShowChats(sid string) error {
	for i := 0; i < 40; i++ {
		var r struct {
			Clicked bool
			Error   string
		}
		if err := b.teamsCall(sid, "showChats()", &r); err != nil {
			return err
		}
		if r.Error != "" {
			return errors.New(r.Error)
		}
		if !r.Clicked {
			return nil
		}
		b.Tick(sid, 500*time.Millisecond)
	}
	return errors.New("the Teams chat list did not appear")
}

// teamsChatList returns at least want chats when the list has that many,
// scrolling the list to load more.
func (b *Client) teamsChatList(sid string, want int, filter string, deadline time.Time) (chatsResult, error) {
	var r chatsResult
	if err := b.teamsShowChats(sid); err != nil {
		return r, err
	}
	grow, still := false, 0
	for {
		prev := r.Total
		if grow {
			if err := b.teamsCall(sid, "growChats()", nil); err != nil {
				return r, err
			}
			b.Tick(sid, 900*time.Millisecond)
		}
		if err := b.teamsCall(sid, fmt.Sprintf("chats(0, %s)", browser.JSArg(filter)), &r); err != nil {
			return r, err
		}
		if len(r.Items) >= want || time.Now().After(deadline) {
			break
		}
		if grow && r.Total == prev {
			if still++; still >= 2 {
				break // the end of the list
			}
		} else {
			still = 0
		}
		grow = true
	}
	if len(r.Items) > want {
		r.Items = r.Items[:want]
	}
	return r, nil
}

// TeamsChats lists chats (most recent first). filter matches title or last message.
func (b *Client) TeamsChats(o TeamsOpts, filter string) (map[string]any, error) {
	sid, _, st, err := b.teamsTab(o)
	if err != nil {
		return nil, err
	}
	if o.Limit <= 0 {
		o.Limit = 30
	}
	r, err := b.teamsChatList(sid, o.Limit, filter, time.Now().Add(40*time.Second))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"account": st.Flavor, "loaded": r.Total, "chats": r.Items,
		"next": "read one with `teams read <index|id|name>`; ids are stable, indexes change as new messages arrive"}
	if filter != "" {
		out["filter"] = filter
	}
	return out, nil
}

var reConvID = regexp.MustCompile(`^\d+:\S+$`)

// teamsOpenChat opens the chat named by spec (index, conversation id, or a
// name) and waits until its messages are shown.
func (b *Client) teamsOpenChat(sid, spec string, deadline time.Time) (TeamsChat, []string, error) {
	var arg map[string]any
	switch n, err := strconv.Atoi(spec); {
	case err == nil && n >= 0 && len(spec) <= 4:
		arg = map[string]any{"index": n}
	case reConvID.MatchString(spec):
		arg = map[string]any{"id": spec}
	default:
		arg = map[string]any{"name": spec}
	}
	if err := b.teamsShowChats(sid); err != nil {
		return TeamsChat{}, nil, err
	}
	var r struct {
		Found  bool
		Total  int
		Chat   TeamsChat
		Others []TeamsChat
	}
	grow := 0
	for {
		if err := b.teamsCall(sid, "open("+browser.JSArg(arg)+")", &r); err != nil {
			return TeamsChat{}, nil, err
		}
		if r.Found {
			break
		}
		// Not loaded yet: scroll the chat list further (it loads more as you scroll).
		var c chatsResult
		if err := b.teamsCall(sid, "growChats()", nil); err != nil {
			return TeamsChat{}, nil, err
		}
		b.Tick(sid, 900*time.Millisecond)
		if err := b.teamsCall(sid, "chats(1, '')", &c); err != nil {
			return TeamsChat{}, nil, err
		}
		if c.Total == r.Total {
			grow++
		} else {
			grow = 0
		}
		if grow >= 2 || time.Now().After(deadline) {
			return TeamsChat{}, nil, fmt.Errorf("no chat matches %q among %d chats in the list. Use `teams chats` (with a filter) or `teams search`", spec, c.Total)
		}
	}
	var warn []string
	if len(r.Others) > 0 {
		var o []string
		for _, c := range r.Others {
			o = append(o, fmt.Sprintf("#%d %q (%s, id %s)", c.Index, c.Title, c.Time, c.ID))
		}
		warn = append(warn, fmt.Sprintf("%d other chats match %q; opened the most recent. Others: %s", len(r.Others), spec, strings.Join(o, "; ")))
	}
	// Wait until the pane shows this conversation (its header carries the id)
	// and its messages settle. If a scripted click did not switch, use a real
	// mouse click on the list entry; never read a different chat by mistake.
	start := time.Now()
	clicked, last, same := false, -1, 0
	for {
		if time.Since(start) > 20*time.Second {
			return r.Chat, warn, fmt.Errorf("Teams did not switch to chat %q (id %s) within 20s", r.Chat.Title, r.Chat.ID)
		}
		b.Tick(sid, 400*time.Millisecond)
		var m struct {
			OpenID   string
			Thread   bool
			Messages []json.RawMessage
		}
		if err := b.teamsCall(sid, "messages()", &m); err != nil {
			return r.Chat, warn, err
		}
		if m.OpenID != r.Chat.ID || m.Thread {
			if !clicked && time.Since(start) > 4*time.Second {
				clicked = true
				target := fmt.Sprintf(`[id="title-chat-list-item_%s"]`, r.Chat.ID)
				if _, err := b.Click(b.IDOf(sid), target, false); err != nil {
					return r.Chat, warn, fmt.Errorf("could not open chat %q: %w", r.Chat.Title, err)
				}
			}
			continue
		}
		if len(m.Messages) == last {
			if same++; same >= 2 {
				return r.Chat, warn, nil
			}
		} else {
			last, same = len(m.Messages), 0
		}
	}
}

type paneState struct {
	Title    string
	Messages []TeamsMessage
	AtTop    bool
	HasPane  bool
	Loading  bool
}

// teamsLoad collects messages of the open chat, scrolling up for older ones
// until it has want messages, reaches since, has done pages extra loads, hits
// the start of the conversation, or the deadline passes.
func (b *Client) teamsLoad(sid string, want int, since time.Time, pages int, deadline time.Time) (title string, msgs []TeamsMessage, complete, timedOut bool, err error) {
	byID := map[string]TeamsMessage{}
	collect := func() (paneState, error) {
		var p paneState
		if err := b.teamsCall(sid, "messages()", &p); err != nil {
			return p, err
		}
		for _, m := range p.Messages {
			m.Text = cleanLegacy(m.Text)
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
		return "", nil, false, false, err
	}
	title = p.Title
	if !p.HasPane {
		return title, nil, false, false, errors.New("no message pane is open in Teams (open a chat first, or name one)")
	}
	stuck := 0
	for done := 0; ; done++ {
		need := len(byID) < want || (!since.IsZero() && (oldest().IsZero() || oldest().After(since))) || done < pages
		if !need {
			break
		}
		if time.Now().After(deadline) {
			timedOut = true
			break
		}
		n, o := len(byID), oldest()
		var ok struct{ OK bool }
		if err := b.teamsCall(sid, "older()", &ok); err != nil {
			return title, nil, false, timedOut, err
		}
		// Wait for older messages to arrive: up to ~6s while Teams shows its
		// progress bar, but only ~1s when nothing is loading.
		grew := false
		for w := 0; w < 24 && !grew; w++ {
			b.Tick(sid, 250*time.Millisecond)
			if p, err = collect(); err != nil {
				return title, nil, false, timedOut, err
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
			complete = true // nothing older arrives: start of the conversation
			break
		}
	}
	for _, m := range byID {
		msgs = append(msgs, m)
	}
	sort.Slice(msgs, func(i, j int) bool {
		ti, tj := msgs[i].t(), msgs[j].t()
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return msgs[i].ID < msgs[j].ID
	})
	// Consecutive messages by the same person may omit the author.
	prev := ""
	for i := range msgs {
		switch {
		case msgs[i].Event:
		case msgs[i].Author == "":
			msgs[i].Author = prev
		default:
			prev = msgs[i].Author
		}
	}
	return title, msgs, complete, timedOut, nil
}

// teamsOpenThread shows the whole thread of channel post mid, scrolling the
// channel up to find the post if it is not loaded.
func (b *Client) teamsOpenThread(sid, mid string, deadline time.Time) error {
	if !regexp.MustCompile(`^\d+$`).MatchString(mid) {
		return fmt.Errorf("--thread wants a post id (a number from the post's \"id\"), got %q", mid)
	}
	misses := 0
	for {
		var r struct{ OK, Already, Found bool }
		if err := b.teamsCall(sid, "openThread("+browser.JSArg(mid)+")", &r); err != nil {
			return err
		}
		if r.Already {
			return nil
		}
		if r.OK {
			break
		}
		if r.Found {
			return nil // the post has no collapsed replies: all of them are shown inline
		}
		if misses++; misses > 40 || time.Now().After(deadline) {
			return fmt.Errorf("post %s not found in this channel (open the right channel first, or pass it as the chat)", mid)
		}
		if err := b.teamsCall(sid, "older()", nil); err != nil {
			return err
		}
		b.Tick(sid, 700*time.Millisecond)
	}
	for wait := time.Now().Add(15 * time.Second); time.Now().Before(wait); {
		b.Tick(sid, 300*time.Millisecond)
		var m struct{ Thread bool }
		if err := b.teamsCall(sid, "messages()", &m); err != nil {
			return err
		}
		if m.Thread {
			b.Tick(sid, 600*time.Millisecond)
			return nil
		}
	}
	return fmt.Errorf("the thread of post %s did not open", mid)
}

// TeamsRead returns messages of a chat: chat = index | conversation id | name,
// or "" for the chat that is open now.
func (b *Client) TeamsRead(o TeamsOpts, chat string) (*TeamsChatLog, error) {
	sid, _, st, err := b.teamsTab(o)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(teamsBudget)
	log := &TeamsChatLog{Account: st.Flavor}
	if chat != "" {
		c, warn, err := b.teamsOpenChat(sid, chat, deadline)
		if err != nil {
			return nil, err
		}
		log.ChatID, log.Warnings = c.ID, warn
		if o.Preserve && c.Unread {
			defer func() { log.Warnings = append(log.Warnings, b.restoreTeamsUnread(sid, c)...) }()
		}
	}
	if o.Thread != "" {
		if err := b.teamsOpenThread(sid, o.Thread, deadline); err != nil {
			return nil, err
		}
		log.Thread = o.Thread
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 50
		if !o.Since.IsZero() {
			limit = 500
		}
		if o.Thread != "" {
			limit = 1000 // a whole thread
		}
	}
	want := limit
	if !o.Since.IsZero() {
		want = 0 // load back to since instead
	}
	title, msgs, complete, timedOut, err := b.teamsLoad(sid, want, o.Since, o.Pages, deadline)
	if err != nil {
		return nil, err
	}
	log.Chat, log.Loaded, log.Complete = title, len(msgs), complete
	if o.Thread != "" {
		var th []TeamsMessage
		for _, m := range msgs {
			if m.ID == o.Thread || m.Thread == o.Thread {
				th = append(th, m)
			}
		}
		msgs = th
	}
	if !o.Since.IsZero() {
		i := sort.Search(len(msgs), func(i int) bool { return !msgs[i].t().Before(o.Since) })
		msgs = msgs[i:]
	}
	if len(msgs) > limit {
		log.Truncated = fmt.Sprintf("showing the newest %d of %d messages; raise --limit to see more", limit, len(msgs))
		all := msgs
		msgs = append([]TeamsMessage(nil), all[len(all)-limit:]...)
		// Channels: keep the post that each kept reply answers, for context.
		kept, roots := map[string]bool{}, map[string]bool{}
		for _, m := range msgs {
			kept[m.ID] = true
			if m.Thread != "" {
				roots[m.Thread] = true
			}
		}
		var extra []TeamsMessage
		for _, m := range all[:len(all)-limit] {
			if roots[m.ID] && !kept[m.ID] {
				extra = append(extra, m)
			}
		}
		if len(extra) > 0 {
			msgs = append(extra, msgs...) // both parts are in time order, and extra is older
			log.Truncated += fmt.Sprintf(" (plus %d older posts that shown replies answer)", len(extra))
		}
	}
	log.Messages, log.Shown = msgs, len(msgs)
	if len(msgs) > 0 {
		log.From, log.To = localTime(msgs[0].t()), localTime(msgs[len(msgs)-1].t())
	}
	if timedOut {
		log.Warnings = append(log.Warnings, "stopped loading older messages at the time limit; use --since to narrow the range")
	}
	return log, nil
}

func localTime(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// Transcript renders a chat log as compact text (fewer tokens than JSON).
func (l *TeamsChatLog) Transcript() string {
	var s strings.Builder
	fmt.Fprintf(&s, "Teams (%s) chat: %s", l.Account, l.Chat)
	if l.ChatID != "" {
		fmt.Fprintf(&s, "  [id %s]", l.ChatID)
	}
	fmt.Fprintf(&s, "\n%d messages shown", l.Shown)
	if l.Shown > 0 {
		fmt.Fprintf(&s, " (%s .. %s)", l.From, l.To)
	}
	if l.Complete {
		s.WriteString("; start of the conversation reached")
	} else {
		s.WriteString("; older history exists or was not checked (use --since DATE or --pages N)")
	}
	s.WriteString("\n")
	for _, w := range l.Warnings {
		s.WriteString("warning: " + w + "\n")
	}
	if l.Truncated != "" {
		s.WriteString("note: " + l.Truncated + "\n")
	}
	s.WriteString("\n")
	if l.channelLike() {
		l.threads(&s)
		return strings.TrimRight(s.String(), "\n")
	}
	day := ""
	for _, m := range l.Messages {
		t := m.t()
		if d := t.Local().Format("Monday 2006-01-02"); !t.IsZero() && d != day {
			day = d
			s.WriteString("--- " + d + " ---\n")
		}
		clock := "??:??"
		if !t.IsZero() {
			clock = t.Local().Format("15:04")
		}
		author := m.Author
		if author == "" {
			author = "?"
		}
		if m.Event {
			fmt.Fprintf(&s, "[%s] * %s\n", clock, browser.OneLine(m.Text, 300))
			continue
		}
		fmt.Fprintf(&s, "[%s] %s: ", clock, author)
		if m.Subject != "" {
			s.WriteString("[" + m.Subject + "] ")
		}
		s.WriteString(strings.ReplaceAll(m.Text, "\n", "\n    "))
		if m.Edited {
			s.WriteString(" (edited)")
		}
		s.WriteString("\n")
		if q := m.ReplyTo; q != nil {
			fmt.Fprintf(&s, "    ↳ replying to %s (%s): %s\n", q.Author, q.Time, browser.OneLine(q.Text, 200))
		}
		if len(m.Files) > 0 {
			s.WriteString("    files: " + strings.Join(m.Files, ", ") + "\n")
		}
		if len(m.Reactions) > 0 {
			s.WriteString("    reactions: " + strings.Join(m.Reactions, ", ") + "\n")
		}
	}
	return strings.TrimRight(s.String(), "\n")
}

func (l *TeamsChatLog) channelLike() bool {
	for _, m := range l.Messages {
		if m.Post || m.Thread != "" {
			return true
		}
	}
	return false
}

// threads renders channel messages as posts with their replies underneath.
func (l *TeamsChatLog) threads(s *strings.Builder) {
	replies := map[string][]TeamsMessage{}
	have := map[string]bool{}
	for _, m := range l.Messages {
		if m.Thread != "" {
			replies[m.Thread] = append(replies[m.Thread], m)
		} else {
			have[m.ID] = true
		}
	}
	line := func(m TeamsMessage, indent string) {
		if m.Event {
			fmt.Fprintf(s, "%s[%s] * %s\n", indent, localTime(m.t()), browser.OneLine(m.Text, 300))
			return
		}
		fmt.Fprintf(s, "%s[%s] %s: ", indent, localTime(m.t()), orUnknown(m.Author))
		if m.Subject != "" {
			s.WriteString("[" + m.Subject + "] ")
		}
		s.WriteString(strings.ReplaceAll(m.Text, "\n", "\n"+indent+"    "))
		if m.Edited {
			s.WriteString(" (edited)")
		}
		s.WriteString("\n")
		if q := m.ReplyTo; q != nil {
			fmt.Fprintf(s, "%s    ↳ quoting %s (%s): %s\n", indent, q.Author, q.Time, browser.OneLine(q.Text, 200))
		}
		if len(m.Files) > 0 {
			s.WriteString(indent + "    files: " + strings.Join(m.Files, ", ") + "\n")
		}
		if len(m.Reactions) > 0 {
			s.WriteString(indent + "    reactions: " + strings.Join(m.Reactions, ", ") + "\n")
		}
	}
	// Replies whose post is not loaded (older than the loaded range).
	for _, m := range l.Messages {
		if m.Thread != "" && !have[m.Thread] {
			fmt.Fprintf(s, "(reply to post %s, which is not loaded)\n", m.Thread)
			line(m, "  ")
		}
	}
	for _, m := range l.Messages {
		if m.Thread != "" {
			continue
		}
		fmt.Fprintf(s, "=== post %s\n", m.ID)
		line(m, "")
		for _, r := range replies[m.ID] {
			line(r, "  ")
		}
		if m.Replies != "" && l.Thread == "" {
			fmt.Fprintf(s, "  (%s; read the whole thread with --thread %s)\n", m.Replies, m.ID)
		}
		s.WriteString("\n")
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

type searchState struct {
	InSearch, NoResults, Busy, HasNext bool
	Query, FirstCard                   string
	Cards                              int
	Tabs                               []struct {
		Kind, Label string
		Selected    bool
	}
}

// waitSearch waits until search results (or "no results") are shown and stable.
func (b *Client) waitSearch(sid, prevFirst string, deadline time.Time) (searchState, error) {
	var st searchState
	lastSig, same := "", 0
	start := time.Now()
	for time.Now().Before(deadline) {
		b.Tick(sid, 500*time.Millisecond)
		if err := b.teamsCall(sid, "searchState()", &st); err != nil {
			return st, err
		}
		if !st.InSearch || st.Busy || (st.Cards == 0 && !st.NoResults) {
			same = 0
			continue
		}
		// The previous results stay on screen until new ones arrive: give
		// them a few seconds to change before accepting the same first card.
		if prevFirst != "" && st.FirstCard == prevFirst && time.Since(start) < 4*time.Second {
			continue
		}
		sig := fmt.Sprintf("%d|%v|%s", st.Cards, st.NoResults, st.FirstCard)
		if sig == lastSig {
			if same++; same >= 2 {
				return st, nil
			}
		} else {
			lastSig, same = sig, 0
		}
	}
	return st, fmt.Errorf("timed out waiting for Teams search results (inSearch=%v busy=%v cards=%d noResults=%v)", st.InSearch, st.Busy, st.Cards, st.NoResults)
}

// TeamsSearch runs a search in the Teams search box and returns the results of
// one results tab (kind: messages, people, files, ... default messages).
func (b *Client) TeamsSearch(o TeamsOpts, query string) (map[string]any, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("teams search: give a search query")
	}
	sid, id, st, err := b.teamsTab(o)
	if err != nil {
		return nil, err
	}
	kind := strings.ToLower(o.Kind)
	if kind == "" {
		kind = "messages"
	}
	if o.Limit <= 0 {
		o.Limit = 25
	}
	deadline := time.Now().Add(60 * time.Second)
	var before searchState
	_ = b.teamsCall(sid, "searchState()", &before)

	if _, err := b.Type(id, "[data-tid=AUTOSUGGEST_INPUT], #ms-searchux-input", query, true, false); err != nil {
		return nil, fmt.Errorf("could not type into the Teams search box: %w", err)
	}
	ss, err := b.waitSearch(sid, before.FirstCard, deadline)
	if err != nil {
		return nil, err
	}
	if !ss.InSearch {
		return nil, errors.New("Teams did not open the search results page")
	}
	var tabs []string
	sel := ""
	for _, t := range ss.Tabs {
		tabs = append(tabs, t.Kind)
		if t.Selected {
			sel = t.Kind
		}
	}
	if sel != kind {
		var r struct {
			OK      bool
			Already bool
			Tabs    []string
		}
		if err := b.teamsCall(sid, "searchTab("+browser.JSArg(kind)+")", &r); err != nil {
			return nil, err
		}
		if !r.OK {
			return nil, fmt.Errorf("no %q results tab; this Teams offers: %s", kind, strings.Join(tabs, ", "))
		}
		if !r.Already {
			b.Tick(sid, 800*time.Millisecond)
			if ss, err = b.waitSearch(sid, ss.FirstCard, deadline); err != nil {
				return nil, err
			}
		}
	}
	var results []TeamsSearchResult
	pages := 1
	var warning string
	for {
		var page []TeamsSearchResult
		if err := b.teamsCall(sid, "searchResults()", &page); err != nil {
			return nil, err
		}
		results = append(results, page...)
		if len(results) >= o.Limit || !ss.HasNext {
			break
		}
		if time.Now().After(deadline) {
			warning = "stopped loading search pages at the time limit; raise --limit carefully or narrow the query"
			break
		}
		var r struct{ OK bool }
		if err := b.teamsCall(sid, "searchNext()", &r); err != nil {
			warning = fmt.Sprintf("could not load the next search page after page %d: %v", pages, err)
			break
		} else if !r.OK {
			warning = fmt.Sprintf("Teams did not load the next search page after page %d", pages)
			break
		}
		pages++
		if ss, err = b.waitSearch(sid, ss.FirstCard, deadline); err != nil {
			return nil, err
		}
	}
	more := ss.HasNext
	if len(results) > o.Limit {
		results, more = results[:o.Limit], true
	}
	out := map[string]any{"account": st.Flavor, "query": query, "kind": kind, "count": len(results),
		"results": results, "tabs": tabs, "pages": pages}
	if warning != "" {
		out["warning"] = warning
	}
	if more {
		out["more"] = "more results exist; raise --limit"
	}
	if len(results) == 0 {
		out["next"] = "no hits. Teams search uses a server index that can miss messages (often in personal Teams); " +
			"`teams find <text>` scans the recent chats' history in the page instead"
	} else if kind == "messages" {
		out["next"] = "read the surrounding conversation with `teams read \"<chat>\" --since <date>`"
	}
	return out, nil
}

// TeamsFindHit is one match of TeamsFind.
type TeamsFindHit struct {
	Chat    string `json:"chat"`
	ChatID  string `json:"chatId"`
	Time    string `json:"time"`
	Author  string `json:"author"`
	Text    string `json:"text"`
	Matched string `json:"matched,omitempty"` // "reply quote" when only the quoted text matched
}

// TeamsFind scans the most recent chats (their loaded history) for text,
// ignoring case and accents. Slower than search, but sees every message the
// page can load, which the server-side search index may not.
func (b *Client) TeamsFind(o TeamsOpts, text string) (map[string]any, error) {
	q := browser.FoldText(text)
	if q == "" {
		return nil, errors.New("teams find: give the text to look for")
	}
	sid, _, st, err := b.teamsTab(o)
	if err != nil {
		return nil, err
	}
	if o.Chats <= 0 {
		o.Chats = 10
	}
	perChat := o.Limit
	if perChat <= 0 {
		perChat = 150
	}
	deadline := time.Now().Add(teamsBudget)
	list, err := b.teamsChatList(sid, o.Chats, "", time.Now().Add(30*time.Second))
	if err != nil {
		return nil, err
	}
	var hits []TeamsFindHit
	var scanned []map[string]any
	var warnings []string
	stopped := false
	for _, c := range list.Items {
		if time.Now().After(deadline) {
			stopped = true
			break
		}
		if _, _, err := b.teamsOpenChat(sid, c.ID, deadline); err != nil {
			scanned = append(scanned, map[string]any{"chat": c.Title, "error": err.Error()})
			continue
		}
		restore := func() {}
		if o.Preserve && c.Unread {
			c := c
			restore = func() { warnings = append(warnings, b.restoreTeamsUnread(sid, c)...) }
		}
		want := perChat
		if !o.Since.IsZero() {
			want = 0
		}
		_, msgs, complete, timedOut, err := b.teamsLoad(sid, want, o.Since, o.Pages, deadline)
		restore()
		if err != nil {
			scanned = append(scanned, map[string]any{"chat": c.Title, "error": err.Error()})
			continue
		}
		n := 0
		for _, m := range msgs {
			if !o.Since.IsZero() && m.t().Before(o.Since) {
				continue
			}
			n++
			h := TeamsFindHit{Chat: c.Title, ChatID: c.ID, Time: localTime(m.t()), Author: m.Author, Text: m.Text}
			switch {
			case strings.Contains(browser.FoldText(m.Text+" "+strings.Join(m.Files, " ")), q):
			case m.ReplyTo != nil && strings.Contains(browser.FoldText(m.ReplyTo.Text), q):
				h.Matched = "reply quote"
			default:
				continue
			}
			hits = append(hits, h)
		}
		s := map[string]any{"chat": c.Title, "messages": n, "complete": complete}
		if timedOut {
			s["warning"] = "stopped loading older messages at the time limit"
		}
		if len(msgs) > 0 {
			s["from"] = localTime(msgs[0].t())
		}
		scanned = append(scanned, s)
	}
	out := map[string]any{"account": st.Flavor, "text": text, "count": len(hits), "hits": hits, "scanned": scanned}
	if stopped {
		out["warning"] = "stopped at the time limit before scanning every chat; narrow with --since or --chats"
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return out, nil
}

var (
	reURIObject = regexp.MustCompile(`(?s)<URIObject\b[^>]*\btype="([^"]*)"[^>]*>.*?(?:<OriginalName v="([^"]*)"\s*/?>.*?)?</URIObject>`)
	reAnchor    = regexp.MustCompile(`(?s)<a\b[^>]*>(.*?)</a>`)
	reTag       = regexp.MustCompile(`</?[a-zA-Z][a-zA-Z0-9]*(?:\s[^<>]*)?/?>`)
)

// cleanLegacy turns markup that old Skype-era messages show as literal text
// (<URIObject> shared files, <a href> links) into plain text.
func cleanLegacy(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	s = reURIObject.ReplaceAllStringFunc(s, func(m string) string {
		p := reURIObject.FindStringSubmatch(m)
		kind := strings.ToLower(strings.SplitN(p[1], ".", 2)[0])
		if kind == "" {
			kind = "file"
		}
		if p[2] != "" {
			return "[shared " + kind + ": " + p[2] + "]"
		}
		return "[shared " + kind + "]"
	})
	s = reAnchor.ReplaceAllString(s, "$1")
	if strings.Contains(s, "</") || strings.Contains(s, "/>") {
		s = reTag.ReplaceAllString(s, "")
	}
	return html.UnescapeString(s)
}
