// Package cmds is the single command layer shared by the CLI, the MCP server
// and the long-running session (edgeai serve). A Request is plain data so it
// can be run locally or sent to the session over its local HTTP API.
package cmds

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/browser/cyberark"
	"edgeai/internal/browser/downloads"
	"edgeai/internal/browser/outlook"
	"edgeai/internal/browser/powerbi"
	"edgeai/internal/browser/slack"
	"edgeai/internal/browser/teams"
)

// Request is one command with its options.
type Request struct {
	Cmd      string   `json:"cmd"`
	Args     []string `json:"args,omitempty"`
	Tab      string   `json:"tab,omitempty"`
	Force    bool     `json:"force,omitempty"`
	Submit   bool     `json:"submit,omitempty"`
	Append   bool     `json:"append,omitempty"`
	Full     bool     `json:"full,omitempty"`
	Main     bool     `json:"main,omitempty"`
	Selector string   `json:"selector,omitempty"` // text --selector
	Max      int      `json:"max,omitempty"`      // text/eval size cap
	Limit    int      `json:"limit,omitempty"`    // snapshot/query element cap
	Chars    int      `json:"chars,omitempty"`    // query: text chars per element
	OnDialog string   `json:"onDialog,omitempty"` // accept | dismiss | leave

	// teams
	Account  string `json:"account,omitempty"`            // personal | work
	Since    string `json:"since,omitempty"`              // 2025-01-31 | 7d | 12h
	Pages    int    `json:"pages,omitempty"`              // extra loads of older history
	Kind     string `json:"kind,omitempty"`               // search results tab: messages | people | files ...
	Chats    int    `json:"chats,omitempty"`              // find: recent chats to scan
	JSON     bool   `json:"json,omitempty"`               // structured output instead of a transcript
	Thread   string `json:"thread,omitempty"`             // read: a channel post id, to read its whole thread
	Preserve bool   `json:"preserveReadStatus,omitempty"` // slack read/find: mark an unread conversation unread again afterwards

	// bookmarks
	Profile string `json:"profile,omitempty"` // profile folder, e.g. Default, "Profile 1"
	NewTab  bool   `json:"newTab,omitempty"`  // bookmarks open: in a new tab

	// mail
	Folder    string `json:"folder,omitempty"`    // mail: folder to open first (index, id, name, Parent/Child)
	Unread    bool   `json:"unread,omitempty"`    // mail list/search: only unread messages
	Mailbox   string `json:"mailbox,omitempty"`   // mail: mailbox (email) whose folder section to open; default the first below Favorites
	Parent    string `json:"parent,omitempty"`    // mail mkfolder: parent folder (empty = top level)
	All       bool   `json:"all,omitempty"`       // mail folders: expand collapsed folders first
	Dax       bool   `json:"dax,omitempty"`       // powerbi measures: include each measure's DAX
	Table     string `json:"table,omitempty"`     // powerbi measure(s): only this table
	Refresh   bool   `json:"refresh,omitempty"`   // powerbi model/fields: read again instead of using the cache
	To        string `json:"to,omitempty"`        // mail move: destination folder
	ToMailbox string `json:"toMailbox,omitempty"` // mail move: destination mailbox (when the folder name is in several)
	Yes       bool   `json:"yes,omitempty"`       // mail move: really move; without it only a preview

	// powerbi
	Report             string        `json:"report,omitempty"`     // powerbi read: open this report of the app first (index or name)
	Email              string        `json:"loginEmail,omitempty"` // powerbi: account to pick on the Microsoft account picker
	Index              string        `json:"index,omitempty"`      // powerbi drill down: the data point by index (never read as text)
	Text               string        `json:"text,omitempty"`       // powerbi drill down: the data point by words (never read as an index)
	VM                 string        `json:"vm,omitempty"`         // cyberark: exact machine choice, case-insensitive
	Reason             string        `json:"reason,omitempty"`     // cyberark: access request reason
	AuthTimeout        time.Duration `json:"authTimeout,omitempty"`
	DownloadTimeout    time.Duration `json:"downloadTimeout,omitempty"`
	DownloadExtensions []string      `json:"downloadExtensions,omitempty"`
	DownloadPatterns   []string      `json:"downloadPatterns,omitempty"`

	// who is asking (set by the MCP server and the session; "" for the CLI). An owner's tabs are leased to it
	// so nobody else drives them; Lease makes the request hold every tab it uses until it ends (a background job).
	Owner string `json:"owner,omitempty"`
	Lease bool   `json:"lease,omitempty"`
}

// Image is a binary (PNG) result.
type Image struct{ PNG []byte }

// Runner executes requests: locally (Local) or through a session (daemon client).
type Runner interface {
	Run(Request) (any, error)
	Close()
}

// Local runs requests against a Browser in this process. Requests of one owner are
// serialised (they drive one tab at a time); requests of different owners run at the
// same time, each through its own view of the one CDP connection, so a background job
// does not hold up the session that started it.
type Local struct {
	B  *browser.Browser
	mu sync.Mutex // guards the maps below
	// DefaultOnDialog applies when a request does not say (CLI: dismiss; session/MCP: leave).
	DefaultOnDialog string
	// DefaultProfile is the Edge profile folder a request without one uses (the global --profile / EDGE_PROFILE).
	DefaultProfile string
	// Isolate opens the tabs of owned requests (MCP sessions, jobs) in windows of their own.
	Isolate bool

	base  sync.Mutex // requests without an owner (the CLI)
	locks map[string]*sync.Mutex
	views map[string]*browser.Browser
}

func (l *Local) Close() { l.B.Close() }

// view returns the owner's view of the browser and the lock that serialises its requests.
func (l *Local) view(r Request) (*browser.Browser, *sync.Mutex) {
	if r.Owner == "" {
		return l.B, &l.base
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.locks == nil {
		l.locks, l.views = map[string]*sync.Mutex{}, map[string]*browser.Browser{}
	}
	if l.locks[r.Owner] == nil {
		l.locks[r.Owner] = &sync.Mutex{}
	}
	v := l.views[r.Owner]
	if v == nil {
		v = l.B.View(r.Owner, l.Isolate, r.Lease)
		l.views[r.Owner] = v
	}
	return v, l.locks[r.Owner]
}

func (l *Local) Run(r Request) (any, error) {
	if r.Profile == "" {
		r.Profile = l.DefaultProfile
	}
	v, mu := l.view(r)
	mu.Lock()
	defer mu.Unlock()
	od := r.OnDialog
	if od == "" {
		od = l.DefaultOnDialog
	}
	if od == "leave" {
		od = ""
	}
	v.OnDialog = od
	v.Label = strings.TrimSpace(r.Cmd + " " + arg(r, 0))
	if r.Lease { // a job: it holds every tab it uses until it is done, then gives them and its window back
		defer func() {
			v.ReleaseAll()
			l.mu.Lock()
			delete(l.views, r.Owner)
			delete(l.locks, r.Owner)
			l.mu.Unlock()
		}()
	}
	return Run(v, r)
}

func arg(r Request, i int) string {
	if i < len(r.Args) {
		return r.Args[i]
	}
	return ""
}

func need(r Request, n int) error {
	if len(r.Args) < n {
		return fmt.Errorf("%s: missing argument (see edgeai --help)", r.Cmd)
	}
	return nil
}

// Run executes one request on b.
func Run(b *browser.Browser, r Request) (any, error) {
	switch r.Cmd {
	case "status":
		v, err := b.Version()
		if err != nil {
			return nil, err
		}
		tabs, _ := b.Tabs()
		return map[string]any{"connected": true, "version": v, "mode": b.Mode(), "tabs": len(tabs), "endpoint": b.Endpoint, "source": b.Source}, nil
	case "tabs":
		return b.Tabs()
	case "select":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Select(arg(r, 0))
	case "open":
		return b.NewTab(arg(r, 0))
	case "close":
		t := r.Tab
		if t == "" {
			t = arg(r, 0)
		}
		id, err := b.CloseTab(t)
		return map[string]string{"closed": id}, err
	case "goto":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Navigate(r.Tab, arg(r, 0))
	case "back":
		return b.Back(r.Tab)
	case "forward":
		return b.Forward(r.Tab)
	case "reload":
		return b.Reload(r.Tab)
	case "mute":
		return b.Mute(r.Tab, arg(r, 0) != "off")
	case "snapshot":
		n := r.Limit
		if n == 0 {
			n, _ = strconv.Atoi(arg(r, 0))
		}
		return b.Snapshot(r.Tab, n)
	case "text":
		return b.Text(r.Tab, r.Max, r.Main, r.Selector)
	case "query":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Query(r.Tab, arg(r, 0), r.Args[1:], r.Limit, r.Chars)
	case "click":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Click(r.Tab, arg(r, 0), r.Force)
	case "type":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		if len(r.Args) == 1 { // no target: the text goes to the focused element
			return b.Type(r.Tab, "", r.Args[0], r.Submit, r.Append)
		}
		return b.Type(r.Tab, arg(r, 0), strings.Join(r.Args[1:], " "), r.Submit, r.Append)
	case "press":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Press(r.Tab, arg(r, 0))
	case "scroll":
		dy := 600.0
		if v, err := strconv.ParseFloat(arg(r, 0), 64); err == nil {
			dy = v
		}
		return "ok", b.Scroll(r.Tab, dy)
	case "wait":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		ms, _ := strconv.Atoi(arg(r, 1))
		if ms == 0 {
			ms = 15000
		}
		return "found", b.WaitFor(r.Tab, arg(r, 0), time.Duration(ms)*time.Millisecond)
	case "dialog":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Dialog(r.Tab, arg(r, 0) == "accept", strings.Join(r.Args[1:], " "))
	case "screenshot":
		png, err := b.Screenshot(r.Tab, r.Full)
		if err != nil {
			return nil, err
		}
		return Image{png}, nil
	case "eval":
		code := strings.Join(r.Args, " ")
		if strings.TrimSpace(code) == "" {
			return nil, errors.New("eval: give JavaScript as an argument or with --file script.js")
		}
		return b.Eval(r.Tab, code, r.Max)
	case "teams":
		return runTeams(b, r)
	case "slack":
		return runSlack(b, r)
	case "mail":
		return runMail(b, r)
	case "powerbi":
		return runPowerBI(b, r)
	case "cyberark":
		return runCyberArk(b, r)
	case "downloads":
		if arg(r, 0) == "keep" {
			match := downloads.Match{Extensions: r.DownloadExtensions, Patterns: r.DownloadPatterns}
			if len(match.Extensions) == 0 && len(match.Patterns) == 0 {
				var err error
				match, err = downloads.MatchFromEnv()
				if err != nil {
					return nil, err
				}
			}
			if !r.Yes {
				return map[string]any{"action": "needs_confirmation", "file": strings.Join(r.Args[1:], " ")}, nil
			}
			return downloads.Keep(b, strings.Join(r.Args[1:], " "), match)
		}
		return downloads.List(b)
	case "bookmarks":
		if arg(r, 0) == "open" {
			return b.BookmarkOpen(r.Profile, strings.Join(r.Args[1:], " "), r.Tab, r.NewTab)
		}
		return b.Bookmarks(r.Profile, strings.Join(r.Args, " "), r.Limit)
	}
	return nil, fmt.Errorf("unknown command %q", r.Cmd)
}

func runCyberArk(b *browser.Browser, r Request) (any, error) {
	client := cyberark.New(b)
	opts := cyberark.Opts{Tab: r.Tab}
	switch sub := arg(r, 0); sub {
	case "", "open":
		return client.OpenUntil(opts, r.AuthTimeout)
	case "accounts":
		return client.List(opts)
	case "keepalive":
		return client.KeepAlive(opts)
	case "connect":
		return client.Connect(opts, strings.Join(r.Args[1:], " "), r.VM, r.Yes)
	case "request":
		return client.Request(opts, strings.Join(r.Args[1:], " "), r.VM, r.Reason, r.Yes)
	case "run":
		return client.Run(opts, strings.Join(r.Args[1:], " "), r.VM, r.Reason, r.AuthTimeout, r.DownloadTimeout, r.Yes,
			downloads.Match{Extensions: r.DownloadExtensions, Patterns: r.DownloadPatterns})
	default:
		return nil, fmt.Errorf("cyberark: unknown subcommand %q (open, accounts, connect, request, keepalive)", sub)
	}
}

// runTeams handles `teams <sub> [args]` (Microsoft Teams web helpers).
func runTeams(b *browser.Browser, r Request) (any, error) {
	since, err := browser.ParseSince(r.Since)
	if err != nil {
		return nil, err
	}
	switch r.Account {
	case "", "personal", "work":
	default:
		return nil, errors.New("--account must be personal or work")
	}
	tc := teams.New(b)
	o := teams.TeamsOpts{Tab: r.Tab, Account: r.Account, Limit: r.Limit, Since: since, Pages: r.Pages, Kind: r.Kind, Chats: r.Chats, Thread: r.Thread, Preserve: r.Preserve, Email: b.LoginEmail(r.Email, r.Profile)}
	sub, rest := arg(r, 0), ""
	if len(r.Args) > 1 {
		rest = strings.Join(r.Args[1:], " ")
	}
	switch sub {
	case "", "status":
		return tc.TeamsStatus(o)
	case "open":
		return tc.TeamsOpen(rest)
	case "chats":
		return tc.TeamsChats(o, rest)
	case "read":
		log, err := tc.TeamsRead(o, rest)
		if err != nil || r.JSON {
			return log, err
		}
		return log.Transcript(), nil
	case "search":
		return tc.TeamsSearch(o, rest)
	case "find":
		return tc.TeamsFind(o, rest)
	}
	return nil, fmt.Errorf("teams: unknown subcommand %q (status, open, chats, read, search, find)", sub)
}

// runSlack handles `slack <sub> [args]` (Slack on the web, read-only).
func runSlack(b *browser.Browser, r Request) (any, error) {
	since, err := browser.ParseSince(r.Since)
	if err != nil {
		return nil, err
	}
	sc := slack.New(b)
	o := slack.Opts{Tab: r.Tab, Limit: r.Limit, Since: since, Pages: r.Pages, Chats: r.Chats, Thread: r.Thread, Preserve: r.Preserve}
	sub, rest := arg(r, 0), ""
	if len(r.Args) > 1 {
		rest = strings.Join(r.Args[1:], " ")
	}
	switch sub {
	case "", "status":
		return sc.Status(o)
	case "open":
		return sc.Open(rest)
	case "channels":
		return sc.Channels(o, rest)
	case "read":
		log, err := sc.Read(o, rest)
		if err != nil || r.JSON {
			return log, err
		}
		return log.Transcript(), nil
	case "search":
		return sc.Search(o, rest)
	case "find":
		return sc.Find(o, rest)
	}
	return nil, fmt.Errorf("slack: unknown subcommand %q (status, open, channels, read, search, find)", sub)
}

// runMail handles `mail <sub> [args]` (Outlook on the web helpers; only `move` changes anything, and only with Yes).
func runMail(b *browser.Browser, r Request) (any, error) {
	since, err := browser.ParseSince(r.Since)
	if err != nil {
		return nil, err
	}
	switch r.Account {
	case "", "personal", "work":
	default:
		return nil, errors.New("--account must be work or personal")
	}
	oc := outlook.New(b)
	o := outlook.MailOpts{Tab: r.Tab, Account: r.Account, Limit: r.Limit, Since: since, Folder: r.Folder, Unread: r.Unread, All: r.All, Mailbox: r.Mailbox, Preserve: r.Preserve, Email: b.LoginEmail(r.Email, r.Profile)}
	sub, rest := arg(r, 0), ""
	if len(r.Args) > 1 {
		rest = strings.Join(r.Args[1:], " ")
	}
	switch sub {
	case "", "status":
		return oc.MailStatus(o)
	case "open":
		return oc.MailOpen(rest)
	case "folders":
		return oc.MailFolders(o, rest)
	case "list":
		if o.Folder == "" {
			o.Folder = rest // `mail list inbox`
		}
		return oc.MailList(o)
	case "read":
		th, err := oc.MailRead(o, rest)
		if err != nil || r.JSON {
			return th, err
		}
		return th.Transcript(), nil
	case "search":
		return oc.MailSearch(o, rest)
	case "menu": // diagnostic: a message's context menu, read-only. `mail menu <message> | <submenu label>`
		msg, sub, _ := strings.Cut(rest, "|")
		return oc.MailMenu(o, strings.TrimSpace(msg), strings.TrimSpace(sub))
	case "foldermenu": // diagnostic: a folder's context menu, read-only. `mail foldermenu <folder>`; --to-mailbox ROOT = a mailbox header
		return oc.MailFolderMenu(o, rest, r.ToMailbox == "root")
	case "move":
		return oc.MailMove(o, rest, outlook.MailMoveOpts{To: r.To, Mailbox: r.ToMailbox, Confirm: r.Yes})
	case "mkfolder": // create a folder or subfolder: mail mkfolder <name> [--parent X] [--to-mailbox Y] [--yes]
		return oc.MailMkfolder(o, outlook.MailMkfolderOpts{Name: rest, Parent: r.Parent, Mailbox: r.ToMailbox, Confirm: r.Yes})
	case "markread":
		return oc.MailMark(o, rest, true, outlook.MailActOpts{Confirm: r.Yes})
	case "markunread":
		return oc.MailMark(o, rest, false, outlook.MailActOpts{Confirm: r.Yes})
	case "flag":
		return oc.MailFlag(o, rest, true, outlook.MailActOpts{Confirm: r.Yes})
	case "unflag":
		return oc.MailFlag(o, rest, false, outlook.MailActOpts{Confirm: r.Yes})
	}
	return nil, fmt.Errorf("mail: unknown subcommand %q (status, open, folders, list, read, search, move, markread, markunread, flag, unflag)", sub)
}

// runPowerBI handles `powerbi <sub> [args]` (Power BI on the web helpers: read, plus slicer changes, which are view state only).
func runPowerBI(b *browser.Browser, r Request) (any, error) {
	pc := powerbi.New(b)
	o := powerbi.PBIOpts{Tab: r.Tab, Profile: r.Profile, Report: r.Report, NewTab: r.NewTab, AllPages: r.All, Refresh: r.Refresh, Email: b.LoginEmail(r.Email, r.Profile), PointIndex: r.Index, PointText: r.Text}
	sub, rest := arg(r, 0), ""
	if len(r.Args) > 1 {
		rest = strings.Join(r.Args[1:], " ")
	}
	switch sub {
	case "", "status":
		return pc.PowerBIStatus(o)
	case "bookmarks":
		return pc.PowerBIBookmarks(r.Profile, rest)
	case "open":
		return pc.PowerBIOpen(o, rest)
	case "pages", "reports":
		return pc.PowerBIPages(o)
	case "cache": // cache [clear <all|id|text>]: what `model` and `fields` have saved
		clear := ""
		if f := strings.Fields(rest); len(f) > 0 {
			if f[0] != "clear" || len(f) < 2 {
				return nil, errors.New("powerbi cache: usage `powerbi cache` (list) or `powerbi cache clear <all|model/report id|text>`")
			}
			clear = f[1]
		}
		return powerbi.PowerBICache(clear)
	case "model": // the semantic model behind the report: tables, columns, measures, relationships
		m, err := pc.PowerBIModel(o)
		if err != nil || r.JSON {
			return m, err
		}
		return m.Transcript(), nil
	case "measures", "measure": // measures [table] [--dax] | measure <name> [--table X]: the model's measures and their DAX
		table, name := "", ""
		if sub == "measure" {
			if strings.TrimSpace(rest) == "" {
				return nil, errors.New("powerbi measure: usage `powerbi measure <name> [--table <table>]` (list the names with `powerbi measures`)")
			}
			name, table = rest, r.Table
		} else {
			table, name = rest, ""
			if r.Table != "" {
				table = r.Table
			}
		}
		m, err := pc.PowerBIMeasures(o, table, name, sub == "measure" || r.Dax)
		if err != nil || r.JSON {
			return m, err
		}
		return m.Transcript(), nil
	case "refresh": // refresh [schedule|history]: refresh the model's Data (--yes), read its schedule or its history
		switch strings.ToLower(strings.TrimSpace(rest)) {
		case "", "data", "now":
			x, err := pc.PowerBIRefresh(o, r.Yes)
			if err != nil || r.JSON {
				return x, err
			}
			return x.Transcript(), nil
		case "schedule":
			x, err := pc.PowerBIRefreshSchedule(o)
			if err != nil || r.JSON {
				return x, err
			}
			return x.Transcript(), nil
		case "history":
			limit := r.Limit
			if r.All {
				limit = 200
			}
			x, err := pc.PowerBIRefreshHistory(o, limit)
			if err != nil || r.JSON {
				return x, err
			}
			return x.Transcript(), nil
		}
		return nil, errors.New("powerbi refresh: usage `powerbi refresh [--yes]` (Data only; without --yes it only checks), `powerbi refresh schedule`, `powerbi refresh history [--limit N|--all] [--refresh]`")
	case "lineage": // lineage [item|workspace]: the Lineage dropdown of the Model view (read-only)
		l, err := pc.PowerBILineage(o, rest)
		if err != nil || r.JSON {
			return l, err
		}
		return l.Transcript(), nil
	case "fields":
		f, err := pc.PowerBIFields(o, rest)
		if err != nil || r.JSON {
			return f, err
		}
		return f.Transcript(), nil
	case "read":
		p, err := pc.PowerBIRead(o, rest)
		if err != nil || r.JSON {
			return p, err
		}
		return p.Transcript(), nil
	case "slicers":
		l, err := pc.PowerBISlicers(o)
		if err != nil || r.JSON {
			return l, err
		}
		return l.Transcript(), nil
	case "drill": // drill [<visual> <up|down|next|expand|mode|points> [args...]]
		if len(r.Args) == 1 {
			l, err := pc.PowerBIDrillList(o)
			if err != nil || r.JSON {
				return l, err
			}
			return l.Transcript(), nil
		}
		if len(r.Args) < 3 {
			return nil, errors.New("powerbi drill: usage `powerbi drill` (list) or `powerbi drill <index|name> <up|down|next|expand|mode|points> [arg...]`")
		}
		d, err := pc.PowerBIDrill(o, r.Args[1], r.Args[2], r.Args[3:])
		if err != nil || r.JSON {
			return d, err
		}
		return d.Transcript(), nil
	case "slicer": // slicer <index|name> <values|set|add|remove|clear|range> [values...]
		if len(r.Args) < 3 {
			return nil, errors.New("powerbi slicer: usage `powerbi slicer <index|name> <values|set|add|remove|clear|range> [value...]` (list slicers with `powerbi slicers`)")
		}
		s, err := pc.PowerBISlicer(o, r.Args[1], r.Args[2], r.Args[3:])
		if err != nil || r.JSON {
			return s, err
		}
		return s.Transcript(), nil
	}
	return nil, fmt.Errorf("powerbi: unknown subcommand %q (status, bookmarks, open, pages, read, fields, model, measures, measure, refresh, lineage, cache, slicers, slicer, drill)", sub)
}
