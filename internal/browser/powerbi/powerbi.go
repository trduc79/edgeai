package powerbi

// Power BI on the web helpers: find the bookmarked Power BI pages, open one,
// list the reports and pages of a published app, and read what a report page
// shows (slicer selections, cards, tables, chart labels, filters). Like the
// Teams and Outlook helpers they drive the open tab the way a user would and
// parse the DOM; they never read tokens, never call the Power BI REST API and
// never export or change a setting or the filter pane. The clicks are on the
// navigation pane (to open another page or report) and, in slicers.go, on
// slicers (view state only, never saved).

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// pbiBudget keeps one command under the session's 3-minute request timeout.
const pbiBudget = 100 * time.Second

// PowerBIKind classifies a URL: "report", "dashboard", "app" (an app's landing
// page), "home" (browse, home, workspaces lists) or "other" for any other page
// on a Power BI host; "" when the URL is not Power BI at all.
func PowerBIKind(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	if !(h == "powerbi.com" || strings.HasSuffix(h, ".powerbi.com") || h == "app.fabric.microsoft.com") {
		return ""
	}
	p := "/" + strings.Trim(u.Path, "/") + "/"
	switch {
	case strings.Contains(p, "/reports/"):
		return "report"
	case strings.Contains(p, "/dashboards/"):
		return "dashboard"
	case strings.Contains(p, "/apps/"):
		return "app"
	case strings.HasPrefix(p, "/browse/") || strings.HasPrefix(p, "/home/") || p == "//" || strings.HasPrefix(p, "/groups/"):
		return "home"
	}
	return "other"
}

// PBIBookmark is a bookmark that points at Power BI.
type PBIBookmark struct {
	browser.Bookmark
	Kind string `json:"kind"`
}

// PBIBookmarkList is the result of PowerBIBookmarks.
type PBIBookmarkList struct {
	File      string        `json:"file"`
	Bookmarks []PBIBookmark `json:"bookmarks"`
	Next      string        `json:"next,omitempty"`
	Note      string        `json:"note,omitempty"`
}

func pbiBookmarks(all []browser.Bookmark) []PBIBookmark {
	var out []PBIBookmark
	for _, bm := range all {
		if k := PowerBIKind(bm.URL); k != "" {
			out = append(out, PBIBookmark{bm, k})
		}
	}
	return out
}

// PowerBIBookmarks lists the profile's bookmarks that point at Power BI,
// optionally filtered by words that must all appear in title, URL or folder.
func (b *Client) PowerBIBookmarks(profile, query string) (*PBIBookmarkList, error) {
	path, err := browser.BookmarksPath(b.Opts, profile)
	if err != nil {
		return nil, err
	}
	all, err := browser.ReadBookmarks(path)
	if err != nil {
		return nil, err
	}
	var pbi []browser.Bookmark
	for _, p := range pbiBookmarks(all) {
		pbi = append(pbi, p.Bookmark)
	}
	m := browser.FilterBookmarks(pbi, query)
	res := &PBIBookmarkList{File: path, Bookmarks: []PBIBookmark{}, Note: browser.BookmarksNote(b.Opts, profile, path),
		Next: "open one with `powerbi open <index|text>`, then `powerbi read`"}
	for _, bm := range m {
		res.Bookmarks = append(res.Bookmarks, PBIBookmark{bm, PowerBIKind(bm.URL)})
	}
	return res, nil
}

// pickPBIBookmark chooses a Power BI bookmark by its index (as listed by
// PowerBIBookmarks) or by words in its title/folder/URL.
func pickPBIBookmark(all []browser.Bookmark, which string) (browser.Bookmark, error) {
	which = strings.TrimSpace(which)
	if which == "" {
		return browser.Bookmark{}, errors.New("powerbi open: give a bookmark index or search text (list them with `powerbi bookmarks`), or a Power BI URL")
	}
	var pbi []browser.Bookmark
	for _, p := range pbiBookmarks(all) {
		pbi = append(pbi, p.Bookmark)
	}
	if i, err := strconv.Atoi(which); err == nil {
		for _, bm := range pbi {
			if bm.Index == i {
				return bm, nil
			}
		}
		return browser.Bookmark{}, fmt.Errorf("bookmark %d is not a Power BI page (see `powerbi bookmarks`)", i)
	}
	return browser.PickBookmark(pbi, which)
}

// PBIVisual is one visual of the page as read from the DOM.
type PBIVisual struct {
	Type       string     `json:"type"`
	Title      string     `json:"title,omitempty"`
	Label      string     `json:"label,omitempty"` // slicer: the caption next to it
	Text       string     `json:"text,omitempty"`
	Items      []PBIItem  `json:"items,omitempty"` // cards: label and value
	Columns    []string   `json:"columns,omitempty"`
	Rows       [][]string `json:"rows,omitempty"`
	More       bool       `json:"more,omitempty"`  // table scrolls vertically: only the rendered rows are shown
	MoreX      bool       `json:"moreX,omitempty"` // table scrolls horizontally: only the rendered columns are shown
	VI         *int       `json:"vi,omitempty"`    // position among the page's visuals (internal, cleared after reading)
	Values     []string   `json:"values,omitempty"`
	Selected   []string   `json:"selected,omitempty"`
	Points     []string   `json:"points,omitempty"`
	PointsMore int        `json:"pointsMore,omitempty"`
	X          int        `json:"x"`
	Y          int        `json:"y"`
	W          int        `json:"w"`
	H          int        `json:"h"`
}

// PBIItem is one KPI of a card.
type PBIItem struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// PBIPage is what PowerBIRead returns: the report page in the tab.
type PBIPage struct {
	Title    string      `json:"title"`
	Page     string      `json:"page,omitempty"`
	Updated  string      `json:"dataUpdated,omitempty"`
	URL      string      `json:"url"`
	Pages    int         `json:"pages,omitempty"`
	Visuals  []PBIVisual `json:"visuals"`
	Filters  []string    `json:"filters,omitempty"`
	Warnings []string    `json:"warnings,omitempty"`
}

// Transcript renders the page as readable text: notes, slicer selections, then
// the other visuals in reading order.
func (p *PBIPage) Transcript() string {
	var sb strings.Builder
	title := strings.TrimSuffix(strings.TrimSuffix(p.Title, " — Power BI"), " - Report")
	fmt.Fprintf(&sb, "Report: %s\n", title)
	if p.Page != "" {
		fmt.Fprintf(&sb, "Page: %s\n", p.Page)
	}
	if p.Updated != "" {
		fmt.Fprintf(&sb, "Data updated: %s\n", p.Updated)
	}
	var slicers, rest []PBIVisual
	for _, v := range p.Visuals {
		switch {
		case v.Type == "textbox":
			fmt.Fprintf(&sb, "\n%s\n", v.Text)
		case strings.Contains(strings.ToLower(v.Type), "slicer"):
			slicers = append(slicers, v)
		default:
			rest = append(rest, v)
		}
	}
	if len(slicers) > 0 {
		sb.WriteString("\nSlicers (current selection):\n")
		for _, v := range slicers {
			name := v.Label
			if name == "" {
				name = v.Title
			} else if v.Title != "" && v.Title != v.Label {
				name += " [" + v.Title + "]"
			}
			sel := strings.Join(v.Selected, ", ")
			if sel == "" {
				sel = "(nothing selected)"
			}
			fmt.Fprintf(&sb, "  %s: %s\n", name, sel)
		}
	}
	for _, v := range rest {
		sb.WriteString("\n")
		head := v.Type
		if v.Title != "" {
			head += ": " + v.Title
		}
		switch {
		case len(v.Items) > 0:
			sb.WriteString("Cards\n")
			for _, it := range v.Items {
				if it.Value == "" {
					fmt.Fprintf(&sb, "  %s\n", it.Label)
				} else {
					fmt.Fprintf(&sb, "  %s: %s\n", it.Label, it.Value)
				}
			}
		case v.Type == "pivotTable" || v.Type == "tableEx" || len(v.Columns) > 0 || len(v.Rows) > 0:
			fmt.Fprintf(&sb, "Table (%s)\n", head)
			if len(v.Columns) == 0 && len(v.Rows) == 0 {
				sb.WriteString("  (no rows rendered: the table is empty or has not loaded)\n")
			}
			if len(v.Columns) > 0 {
				fmt.Fprintf(&sb, "  %s\n", strings.Join(v.Columns, " | "))
			}
			for _, r := range v.Rows {
				fmt.Fprintf(&sb, "  %s\n", strings.Join(r, " | "))
			}
			switch {
			case v.More && v.MoreX:
				sb.WriteString("  (the table scrolls both ways: only the rows and columns Power BI has rendered are shown)\n")
			case v.More:
				sb.WriteString("  (the table scrolls: only the rows Power BI has rendered are shown)\n")
			case v.MoreX:
				sb.WriteString("  (the table scrolls sideways: only the columns Power BI has rendered are shown)\n")
			}
		default:
			fmt.Fprintf(&sb, "Chart (%s)\n", head)
			if v.Text != "" {
				fmt.Fprintf(&sb, "  axes and legend: %s\n", strings.ReplaceAll(v.Text, "\n", ", "))
			}
			if len(v.Points) > 0 {
				fmt.Fprintf(&sb, "  data labels: %s", strings.Join(v.Points, " | "))
				if v.PointsMore > 0 {
					fmt.Fprintf(&sb, " (+%d more)", v.PointsMore)
				}
				sb.WriteString("\n")
			}
		}
	}
	if len(p.Filters) > 0 {
		sb.WriteString("\nFilters pane:\n")
		for _, f := range p.Filters {
			fmt.Fprintf(&sb, "  %s\n", f)
		}
	}
	for _, w := range p.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// PBIOpts are the options shared by the powerbi commands.
type PBIOpts struct {
	Tab     string // explicit tab; otherwise a Power BI tab is found by URL
	Profile string // bookmarks: Edge profile folder
	Report  string // read: open this report of the app first (index or text)
	NewTab  bool   // open: always a new tab (the default unless Tab is set)
	Email   string // work account to pick on Microsoft's "Pick an account" screen (EDGE_LOGIN_EMAIL)
	AllPages   bool   // fields: every page of the report, not only the open one
	Refresh    bool   // model, fields: read again instead of using the cache, and overwrite it
	PointIndex string // drill down: the data point by its index (from `drill <visual> points`)
	PointText  string // drill down: the data point by words in its series and label
}

type pbiState struct {
	Host, Path, URL, Title, Page, Updated string
	Loading, SignedIn                     bool
	Visuals                               int
}

func (b *Client) pbiCall(sid, call string, out any) error {
	return b.EvalIn(sid, "("+pbiLib+")."+call, out)
}

// pbiTab finds the Power BI tab, brings it to the front and waits until the
// app has loaded (signed in, not on the sign-in redirect).
func (b *Client) pbiTab(o PBIOpts) (sid, id string, st pbiState, err error) {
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
			k := PowerBIKind(t.URL)
			if k == "" || t.Busy != "" { // not Power BI, or another owner is driving it
				continue
			}
			// Prefer the selected tab, then a report over a list page.
			if pick == nil || (t.Selected && !pick.Selected) ||
				(t.Selected == pick.Selected && k == "report" && PowerBIKind(pick.URL) != "report") {
				pick = &tabs[i]
			}
		}
		if pick == nil {
			for _, t := range tabs {
				if PowerBIKind(t.URL) != "" && t.Busy != "" {
					return "", "", st, fmt.Errorf("every open Power BI tab is in use by someone else (tab %s: %s). Wait for it to finish, or open the report in a tab of your own with `powerbi open`", t.ID, t.Busy)
				}
			}
			return "", "", st, errors.New("no Power BI tab is open. Open a bookmarked report with `edgeai powerbi open <bookmark>` (list them with `powerbi bookmarks`), sign in once, then retry")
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
	login := &browser.MSLogin{App: "Power BI", Email: o.Email}
	for {
		err = b.pbiCall(sid, "state()", &st)
		if err == nil && st.SignedIn {
			b.pbiDismissSurvey(sid)
			return
		}
		if err == nil {
			clicked, e := b.LoginStep(sid, id, st.Host, isPBILoginPage(st.Host, st.Path), login)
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
			if PowerBIKind(st.URL) == "" {
				return "", "", st, fmt.Errorf("the tab is not on Power BI (it is at %s), so nothing can be read. Open a report with `powerbi open`", st.Host)
			}
			return "", "", st, browser.LoginError("Power BI", id, st.Host)
		}
		b.Tick(sid, 500*time.Millisecond)
	}
}

// isPBILoginPage reports whether host/path is a sign-in page: Microsoft's, or
// Power BI's own sign-in redirect (which hands over to Microsoft's).
func isPBILoginPage(host, path string) bool {
	if browser.IsMicrosoftLoginHost(host) {
		return true
	}
	p := strings.ToLower(path)
	return PowerBIKind("https://"+strings.ToLower(host)+path) != "" && (strings.Contains(p, "singlesignon") || strings.HasPrefix(p, "/signin") || strings.HasPrefix(p, "/login"))
}

// pbiSettle waits until the report stops changing for quiet polls in a row
// (500 ms each; a page that was just opened needs a longer quiet period, since
// visuals fill in one by one). Rendering a big report can take a minute. It
// returns false when the wait ran out first.
func (b *Client) pbiSettle(sid string, wantVisuals bool, quiet int, max time.Duration) (bool, error) {
	type sig struct {
		Sig     string
		Visuals int
		Busy    bool
	}
	end := time.Now().Add(max)
	var prev sig
	stable := 0
	for time.Now().Before(end) {
		b.pbiDismissSurvey(sid) // the rating pop-up covers the report and blocks clicks
		var s sig
		if err := b.pbiCall(sid, "sig()", &s); err != nil {
			return false, err
		}
		if !s.Busy && (s.Visuals > 0 || !wantVisuals) && s.Sig == prev.Sig {
			if stable++; stable >= quiet {
				return true, nil
			}
		} else {
			stable = 0
		}
		prev = s
		b.Tick(sid, 500*time.Millisecond)
	}
	return false, nil
}

// PowerBIStatus reports which Power BI tab is used and what it shows.
func (b *Client) PowerBIStatus(o PBIOpts) (map[string]any, error) {
	_, id, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tab": browser.ShortID(id), "kind": PowerBIKind(st.URL), "title": st.Title, "page": st.Page,
		"dataUpdated": st.Updated, "loading": st.Loading, "visuals": st.Visuals, "signedIn": st.SignedIn}, nil
}

// PowerBIOpen opens a bookmarked Power BI page (by index or words) or a Power
// BI URL, in a new tab (or in o.Tab), and waits until the report has rendered.
func (b *Client) PowerBIOpen(o PBIOpts, which string) (map[string]any, error) {
	which = strings.TrimSpace(which)
	var bm *browser.Bookmark
	target := which
	if !(strings.HasPrefix(which, "https://") && PowerBIKind(which) != "") {
		path, err := browser.BookmarksPath(b.Opts, o.Profile)
		if err != nil {
			return nil, err
		}
		all, err := browser.ReadBookmarks(path)
		if err != nil {
			return nil, err
		}
		pick, err := pickPBIBookmark(all, which)
		if err != nil {
			return nil, err
		}
		bm, target = &pick, pick.URL
	}
	var tabID string
	if o.Tab != "" {
		if _, err := b.Navigate(o.Tab, target); err != nil {
			return nil, err
		}
		tabID = o.Tab
	} else {
		t, err := b.NewTab(target)
		if err != nil {
			return nil, err
		}
		tabID = t.ID
	}
	res := map[string]any{}
	if bm != nil {
		res["bookmark"] = bm
	}
	sid, id, st, err := b.pbiTab(PBIOpts{Tab: tabID, Email: o.Email})
	if err != nil {
		res["error"] = err.Error()
		return res, nil
	}
	ready, err := b.pbiSettle(sid, PowerBIKind(st.URL) == "report", 8, pbiBudget)
	if err != nil {
		return nil, err
	}
	if err = b.pbiCall(sid, "state()", &st); err != nil {
		return nil, err
	}
	res["tab"] = browser.ShortID(id)
	res["title"] = st.Title
	res["page"] = st.Page
	res["dataUpdated"] = st.Updated
	res["visuals"] = st.Visuals
	if !ready {
		res["note"] = "the report was still loading after " + pbiBudget.String() + "; `powerbi read` waits again"
	} else {
		res["next"] = "`powerbi read` for the page, `powerbi pages` for the other pages"
	}
	return res, nil
}

// PBINav is the navigation pane of a published app.
type PBINav struct {
	Reports []struct {
		Index    int    `json:"index"`
		Name     string `json:"name"`
		Expanded bool   `json:"expanded"`
	} `json:"reports"`
	Pages []struct {
		Index   int    `json:"index"`
		Name    string `json:"name"`
		Report  string `json:"report,omitempty"`
		Current bool   `json:"current,omitempty"`
	} `json:"pages"`
}

// PowerBIPages lists the reports of the open app and the pages of the open report.
func (b *Client) PowerBIPages(o PBIOpts) (map[string]any, error) {
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	var n PBINav
	if err := b.pbiCall(sid, "nav()", &n); err != nil {
		return nil, err
	}
	res := map[string]any{"title": st.Title, "reports": n.Reports, "pages": n.Pages}
	if len(n.Reports) == 0 && len(n.Pages) == 0 {
		res["note"] = "no app navigation pane found (not a published app, or the pane is collapsed); `powerbi read` still reads the open page"
	} else {
		res["next"] = "`powerbi read <page index|name>` opens a page and reads it; `powerbi read --report <index|name>` switches report first"
	}
	return res, nil
}

// pbiOpenNav clicks a navigation item (kind "page" or "report") and waits for the render.
func (b *Client) pbiOpenNav(sid, kind, spec string) error {
	arg := map[string]any{"kind": kind, "text": spec}
	if n, err := strconv.Atoi(spec); err == nil && n >= 0 && len(spec) <= 3 {
		arg = map[string]any{"kind": kind, "index": n}
	}
	var r struct {
		OK         bool
		Error      string
		Candidates []string
	}
	if err := b.pbiCall(sid, "openNav("+browser.JSArg(arg)+")", &r); err != nil {
		return err
	}
	if !r.OK {
		msg := fmt.Sprintf("%s %q: %s", kind, spec, r.Error)
		if len(r.Candidates) > 0 {
			msg += ". Choose one:\n  " + strings.Join(r.Candidates, "\n  ")
		}
		return errors.New(msg)
	}
	b.Tick(sid, time.Second) // let the navigation start before judging "settled"
	return nil
}

// PowerBIRead reads the report page in the tab. With page (and/or o.Report) it
// first opens that page or report from the app's navigation pane.
func (b *Client) PowerBIRead(o PBIOpts, page string) (*PBIPage, error) {
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	if o.Report != "" {
		if err := b.pbiOpenNav(sid, "report", o.Report); err != nil {
			return nil, err
		}
	}
	if page != "" {
		if err := b.pbiOpenNav(sid, "page", page); err != nil {
			return nil, err
		}
	}
	navigated := o.Report != "" || page != ""
	quiet := 3
	if navigated {
		quiet = 8
	}
	ready, err := b.pbiSettle(sid, PowerBIKind(st.URL) == "report" || navigated, quiet, pbiBudget)
	if err != nil {
		return nil, err
	}
	var p PBIPage
	if err := b.pbiCall(sid, "snapshot()", &p); err != nil {
		return nil, err
	}
	if p.Visuals == nil {
		p.Visuals = []PBIVisual{}
	}
	if !ready {
		p.Warnings = append(p.Warnings, "the report was still loading when read; run `powerbi read` again for the finished page")
	}
	if len(p.Visuals) == 0 {
		p.Warnings = append(p.Warnings, "no visuals found: this is not a report page (a list or home page), or it has not rendered. Open a report with `powerbi open`")
	}
	b.pbiExpandTables(sid, &p)
	p.Warnings = append(p.Warnings, "only visuals rendered on screen are read, and chart values are the labels Power BI exposes; use `screenshot` to see the page itself")
	return &p, nil
}
