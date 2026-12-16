package powerbi

// Power BI field mapping: which fields (table and column or measure) each
// visual of a report page uses. Power BI only shows this in the Edit view, which
// reports opened inside a published app do not offer, so this needs the same
// report opened from its workspace.
//
// What it does, in order: switch the report to Editing (nothing changes until
// someone saves, and nothing here saves), open the Selection pane, select each
// visual from that pane (never by clicking inside the visual, so no data point
// is clicked and no cross-filter applied), read the field wells of the
// Visualizations pane, then put everything back (pane closed, Viewing again).
// With all pages it does that for every page of the report (the pages are
// switched from the page tabs, which Editing keeps) and adds a summary of which
// visuals use which table and column.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// PBIFieldRef is one field in a field well. Table and Column are the source
// ('DIM_DATE'[DATE_KEY]); Name is what the well shows (it can be renamed).
type PBIFieldRef struct {
	Name   string `json:"name"`
	Table  string `json:"table,omitempty"`
	Column string `json:"column,omitempty"`
}

// PBIWell is one field well of a visual (Rows, Columns, Values, X-axis, ...).
type PBIWell struct {
	Well   string        `json:"well"`
	Fields []PBIFieldRef `json:"fields"`
}

// PBIVisualFields is one visual of the page as listed in the Selection pane.
type PBIVisualFields struct {
	Name    string    `json:"name"`            // the Selection pane name (a title or the visual type)
	Group   string    `json:"group,omitempty"` // enclosing groups, outermost first
	Type    string    `json:"type,omitempty"`  // Power BI's visual type, e.g. Matrix, Slicer
	Wells   []PBIWell `json:"wells"`
	Filters []string  `json:"filters,omitempty"` // filters applied to this visual only
}

// PBIFieldsPage is the visuals of one page (all-pages mode).
type PBIFieldsPage struct {
	Page    string            `json:"page"`
	Visuals []PBIVisualFields `json:"visuals"`
}

// PBIColumnUse is one field of a table and the visuals that use it.
type PBIColumnUse struct {
	Column  string   `json:"column"`
	Visuals []string `json:"visuals"` // "Page / Visual [Type] (well)"
}

// PBITableUse is one table of the model and the fields of it the report uses.
type PBITableUse struct {
	Table   string         `json:"table"`
	Columns []PBIColumnUse `json:"columns"`
}

// PBIFields is what PowerBIFields returns.
type PBIFields struct {
	Report   string            `json:"report"`
	Page     string            `json:"page,omitempty"`
	Visuals  []PBIVisualFields `json:"visuals,omitempty"` // the open (or requested) page
	Pages    []PBIFieldsPage   `json:"pages,omitempty"`   // all pages
	Usage    []PBITableUse     `json:"usage,omitempty"`   // by table, then field
	ReportID string            `json:"reportId,omitempty"`
	CachedAt string            `json:"cachedAt,omitempty"` // set when this came from the cache
	Warnings []string          `json:"warnings,omitempty"`
}

// loadCachedFields finds a saved read of the report: the same scope, or (for the
// open page) the page inside a saved all-pages read.
func loadCachedFields(reportID, scope, openPage string) *PBIFields {
	var f PBIFields
	if t, ok := cacheGet("fields", reportID+"-"+scope, &f); ok {
		f.CachedAt = fmtSaved(t)
		return &f
	}
	if scope == "all" || openPage == "" {
		return nil
	}
	var all PBIFields
	t, ok := cacheGet("fields", reportID+"-all", &all)
	if !ok {
		return nil
	}
	for _, p := range all.Pages {
		if p.Page == openPage {
			r := &PBIFields{Report: all.Report, Page: p.Page, Visuals: p.Visuals, ReportID: reportID, CachedAt: fmtSaved(t)}
			r.Usage = pbiUsage([]PBIFieldsPage{p}, false)
			return r
		}
	}
	return nil
}

func (v PBIVisualFields) writeTo(sb *strings.Builder) {
	sb.WriteString("\n" + v.Name)
	if v.Type != "" {
		sb.WriteString(" [" + v.Type + "]")
	}
	if v.Group != "" {
		sb.WriteString("  (in " + v.Group + ")")
	}
	sb.WriteString("\n")
	used := 0
	for _, w := range v.Wells {
		if len(w.Fields) > 0 {
			used++
		}
	}
	if used == 0 {
		sb.WriteString("  (no fields)\n")
	}
	for _, w := range v.Wells {
		for i, fr := range w.Fields {
			label := ""
			if i == 0 {
				label = w.Well
			}
			src := fr.Name
			if fr.Table != "" {
				src = fmt.Sprintf("'%s'[%s]", fr.Table, fr.Column)
				if fr.Name != "" && fr.Name != fr.Column {
					src += " as " + fr.Name
				}
			}
			fmt.Fprintf(sb, "  %-14s %s\n", label, src)
		}
	}
	for _, fl := range v.Filters {
		if strings.HasSuffix(fl, " is (All)") {
			continue // no restriction: only real filters are worth showing
		}
		fmt.Fprintf(sb, "  %-14s %s\n", "filter", fl)
	}
}

// Transcript renders the mapping as readable text.
func (f *PBIFields) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Report: %s\n", f.Report)
	if f.CachedAt != "" {
		fmt.Fprintf(&sb, "(from the cache, read %s: add --refresh to read it again)\n", f.CachedAt)
	}
	if len(f.Pages) == 0 {
		if f.Page != "" {
			fmt.Fprintf(&sb, "Page: %s\n", f.Page)
		}
		for _, v := range f.Visuals {
			v.writeTo(&sb)
		}
	}
	for _, p := range f.Pages {
		fmt.Fprintf(&sb, "\n=== Page: %s (%d visuals) ===\n", p.Page, len(p.Visuals))
		for _, v := range p.Visuals {
			v.writeTo(&sb)
		}
	}
	if len(f.Usage) > 0 {
		sb.WriteString("\n=== Fields by table ===\n")
		for _, t := range f.Usage {
			fmt.Fprintf(&sb, "\n%s\n", t.Table)
			for _, c := range t.Columns {
				fmt.Fprintf(&sb, "  %s\n", c.Column)
				for _, v := range c.Visuals {
					fmt.Fprintf(&sb, "      %s\n", v)
				}
			}
		}
	}
	for _, w := range f.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// pbiUsage groups the fields of all visuals by table and field. page is "" when
// the report has a single page of interest (it is then left out of the labels).
func pbiUsage(pages []PBIFieldsPage, withPage bool) []PBITableUse {
	type key struct{ t, c string }
	seen := map[key]map[string]bool{}
	use := map[key][]string{}
	for _, p := range pages {
		for _, v := range p.Visuals {
			for _, w := range v.Wells {
				for _, fr := range w.Fields {
					if fr.Table == "" {
						continue
					}
					label := v.Name
					if v.Type != "" {
						label += " [" + v.Type + "]"
					}
					label += " (" + w.Well + ")"
					if withPage && p.Page != "" {
						label = p.Page + " / " + label
					}
					k := key{fr.Table, fr.Column}
					if seen[k] == nil {
						seen[k] = map[string]bool{}
					}
					if !seen[k][label] {
						seen[k][label] = true
						use[k] = append(use[k], label)
					}
				}
			}
		}
	}
	byTable := map[string]*PBITableUse{}
	var tables []string
	for k, vs := range use {
		t := byTable[k.t]
		if t == nil {
			t = &PBITableUse{Table: k.t}
			byTable[k.t] = t
			tables = append(tables, k.t)
		}
		t.Columns = append(t.Columns, PBIColumnUse{Column: k.c, Visuals: vs})
	}
	sort.Strings(tables)
	out := make([]PBITableUse, 0, len(tables))
	for _, n := range tables {
		t := byTable[n]
		sort.Slice(t.Columns, func(i, j int) bool { return t.Columns[i].Column < t.Columns[j].Column })
		out = append(out, *t)
	}
	return out
}

var appReportURL = regexp.MustCompile(`^(https://[^/]+/groups/[^/]+)/apps/[^/]+(/reports/.*)$`)

// PowerBIWorkspaceURL turns the URL of a report opened inside an app into the
// URL of the same report in its workspace, which has the Edit view. It returns
// "" when u is not an app report URL.
func PowerBIWorkspaceURL(u string) string {
	if m := appReportURL.FindStringSubmatch(u); m != nil {
		return m[1] + m[2]
	}
	return ""
}

type pbiMode struct {
	Has  bool
	Mode string
}

func (b *Client) pbiWaitMode(sid, want string, max time.Duration) bool {
	end := time.Now().Add(max)
	for time.Now().Before(end) {
		var m pbiMode
		if b.pbiCall(sid, "mode()", &m) == nil && m.Mode == want {
			return true
		}
		b.Tick(sid, 400*time.Millisecond)
	}
	return false
}

func (b *Client) pbiSetMode(sid, want string) error {
	var ok bool
	if err := b.pbiCall(sid, "modeMenu()", &ok); err != nil || !ok {
		return errors.New("the view mode button was not found")
	}
	b.Tick(sid, 700*time.Millisecond)
	if err := b.pbiCall(sid, "pickMode("+browser.JSArg(want)+")", &ok); err != nil || !ok {
		return fmt.Errorf("the %s option was not offered by the view mode menu", want)
	}
	if !b.pbiWaitMode(sid, want, 20*time.Second) {
		return fmt.Errorf("Power BI did not switch to %s in 20s (a prompt may be open; check `edgeai screenshot`)", want)
	}
	b.Tick(sid, time.Second)
	return nil
}

// pbiEditable finds a tab of the report that has the Edit view. A report inside
// an app has none, so its workspace copy is opened in a new tab (its short id is
// returned as opened).
func (b *Client) pbiEditable(o PBIOpts, what string) (sid string, st pbiState, m pbiMode, opened string, err error) {
	sid, _, st, err = b.pbiTab(o)
	if err != nil {
		return
	}
	if err = b.pbiCall(sid, "mode()", &m); err != nil {
		return
	}
	if m.Has {
		return
	}
	w := PowerBIWorkspaceURL(st.URL)
	if w == "" {
		err = fmt.Errorf("this report has no Edit option, so its %s cannot be shown. Open it from its workspace (app.powerbi.com/groups/<workspace>/reports/<id>), where you have edit rights", what)
		return
	}
	t, e := b.NewTab(w)
	if e != nil {
		err = e
		return
	}
	if sid, _, st, err = b.pbiTab(PBIOpts{Tab: t.ID, Email: o.Email}); err != nil {
		return
	}
	if _, err = b.pbiSettle(sid, true, 8, pbiBudget); err != nil {
		return
	}
	if err = b.pbiCall(sid, "mode()", &m); err != nil {
		return
	}
	if !m.Has {
		err = fmt.Errorf("the workspace copy of this report (%s) has no Edit option either: you need edit rights on it. Its tab (%s) is left open", w, browser.ShortID(t.ID))
		return
	}
	opened = browser.ShortID(t.ID)
	return
}

// pbiEditing switches the report to Editing if it is not (switched tells the
// caller to put it back).
func (b *Client) pbiEditing(sid string, m pbiMode) (switched bool, err error) {
	if m.Mode == "editing" {
		return false, nil
	}
	if err = b.pbiSetMode(sid, "editing"); err != nil {
		return false, err
	}
	if _, err = b.pbiSettle(sid, true, 6, 40*time.Second); err != nil {
		return true, err
	}
	return true, nil
}

// pbiViewing is the counterpart of pbiEditing; a failure is only a warning.
func (b *Client) pbiViewing(sid string, warnings *[]string) {
	var ok bool
	_ = b.pbiCall(sid, "ribbonTab("+browser.JSArg("Home")+")", &ok)
	if e := b.pbiSetMode(sid, "viewing"); e != nil {
		*warnings = append(*warnings, "could not switch the report back to Viewing: "+e.Error()+". Nothing was saved; switch it back by hand.")
	}
}

// pbiOpenSelection opens the Selection pane of the View ribbon (opened tells the
// caller to close it again).
func (b *Client) pbiOpenSelection(sid string) (opened bool, err error) {
	var sp struct{ Open bool }
	if err = b.pbiCall(sid, "selectionPane()", &sp); err != nil {
		return
	}
	if sp.Open {
		return
	}
	var ok bool
	_ = b.pbiCall(sid, "ribbonTab("+browser.JSArg("View")+")", &ok)
	b.Tick(sid, 700*time.Millisecond)
	if err = b.pbiCall(sid, "toggleSelection()", &ok); err != nil || !ok {
		return false, errors.New("the Selection button was not found in the View ribbon")
	}
	opened = true
	for i := 0; i < 20 && !sp.Open; i++ {
		b.Tick(sid, 400*time.Millisecond)
		if err = b.pbiCall(sid, "selectionPane()", &sp); err != nil {
			return
		}
	}
	if !sp.Open {
		return true, errors.New("the Selection pane did not open")
	}
	return
}

type pbiSelItem struct {
	Index    int
	Name     string
	Level    int
	Group    bool
	Selected bool
}

type pbiWellsRead struct {
	Type    string
	Wells   []PBIWell
	Filters []string
}

// pbiReadVisuals selects every visual of the open page from the Selection pane
// and reads its field wells. It stops (with a warning) at the deadline.
func (b *Client) pbiReadVisuals(sid string, end time.Time, warnings *[]string) ([]PBIVisualFields, error) {
	// Open every group so that its visuals are listed.
	for i := 0; i < 60; i++ {
		var more bool
		if err := b.pbiCall(sid, "expandOne()", &more); err != nil {
			return nil, err
		}
		if !more {
			break
		}
		b.Tick(sid, 300*time.Millisecond)
	}
	var items []pbiSelItem
	if err := b.pbiCall(sid, "selItems()", &items); err != nil {
		return nil, err
	}
	out := []PBIVisualFields{}
	var stack []string
	for _, it := range items {
		if it.Level < 1 {
			it.Level = 1
		}
		if len(stack) > it.Level-1 {
			stack = stack[:it.Level-1]
		}
		if it.Group {
			for len(stack) < it.Level-1 {
				stack = append(stack, "")
			}
			stack = append(stack[:it.Level-1], it.Name)
			continue
		}
		if time.Now().After(end) {
			*warnings = append(*warnings, "stopped at the time limit; the visuals from "+it.Name+" on are not included")
			break
		}
		var ok bool
		if err := b.pbiCall(sid, fmt.Sprintf("selectItem(%d)", it.Index), &ok); err != nil {
			return nil, err
		}
		var w, prev pbiWellsRead
		stable := 0
		for i := 0; i < 14 && stable < 2; i++ {
			b.Tick(sid, 450*time.Millisecond)
			var cur []pbiSelItem
			if err := b.pbiCall(sid, "selItems()", &cur); err != nil {
				return nil, err
			}
			if it.Index >= len(cur) || !cur[it.Index].Selected {
				stable = 0
				continue
			}
			if err := b.pbiCall(sid, "wells()", &w); err != nil {
				return nil, err
			}
			if fmt.Sprint(w) == fmt.Sprint(prev) {
				stable++
			} else {
				stable = 0
			}
			prev = w
		}
		if stable < 2 {
			*warnings = append(*warnings, "the selection of "+it.Name+" did not settle; its fields may be missing")
		}
		v := PBIVisualFields{Name: it.Name, Group: strings.Join(stack, " / "), Type: w.Type, Wells: w.Wells, Filters: w.Filters}
		if v.Wells == nil {
			v.Wells = []PBIWell{}
		}
		out = append(out, v)
	}
	return out, nil
}

// PowerBIFields lists, for every visual of the page (or of all pages with
// o.AllPages), the fields in its field wells.
func (b *Client) PowerBIFields(o PBIOpts, page string) (res *PBIFields, err error) {
	// The open page and all pages are cached by report id; a named page is always read.
	reportID, scope := "", ""
	if o.AllPages || page == "" {
		if _, _, st0, e := b.pbiTab(o); e == nil {
			reportID = ReportID(st0.URL)
			if o.AllPages {
				scope = "all"
			} else if st0.Page != "" {
				scope = pageScope(st0.Page)
			}
			if !o.Refresh && reportID != "" && scope != "" {
				if r := loadCachedFields(reportID, scope, st0.Page); r != nil {
					return r, nil
				}
			}
		}
	}
	sid, _, m, opened, err := b.pbiEditable(o, "field mapping")
	if err != nil {
		return nil, err
	}
	if page != "" && !o.AllPages {
		if m.Mode == "editing" {
			return nil, errors.New("switch the report back to Viewing first (or use --all for every page), then run `powerbi fields` again")
		}
		if err = b.pbiOpenNav(sid, "page", page); err != nil {
			return nil, err
		}
		if _, err = b.pbiSettle(sid, true, 8, pbiBudget); err != nil {
			return nil, err
		}
	}
	// (Empty wells and "is (All)" filters are left out of the text; --json has everything.)
	var cur pbiState
	if err = b.pbiCall(sid, "state()", &cur); err != nil {
		return nil, err
	}
	res = &PBIFields{Report: strings.TrimSuffix(strings.TrimSuffix(cur.Title, " — Power BI"), " - Report"), Page: cur.Page}

	switched, openedPane := false, false
	defer func() { // put the UI back, whatever happened
		var ok bool
		if openedPane {
			_ = b.pbiCall(sid, "toggleSelection()", &ok)
			b.Tick(sid, 500*time.Millisecond)
		}
		if switched {
			var lost []string // res is nil when the read failed
			w := &lost
			if res != nil {
				w = &res.Warnings
			}
			b.pbiViewing(sid, w)
		}
	}()

	if switched, err = b.pbiEditing(sid, m); err != nil {
		return nil, err
	}
	if openedPane, err = b.pbiOpenSelection(sid); err != nil {
		return nil, err
	}

	if !o.AllPages {
		res.Visuals, err = b.pbiReadVisuals(sid, time.Now().Add(150*time.Second), &res.Warnings)
		if err != nil {
			return nil, err
		}
		res.Usage = pbiUsage([]PBIFieldsPage{{Page: res.Page, Visuals: res.Visuals}}, false)
	} else {
		var nav PBINav
		if err = b.pbiCall(sid, "nav()", &nav); err != nil {
			return nil, err
		}
		end := time.Now().Add(10 * time.Minute)
		for _, p := range nav.Pages {
			if time.Now().After(end) {
				res.Warnings = append(res.Warnings, "stopped at the time limit; the pages from "+p.Name+" on are not included")
				break
			}
			if !p.Current {
				if err = b.pbiOpenNav(sid, "page", fmt.Sprint(p.Index)); err != nil {
					res.Warnings = append(res.Warnings, "page "+p.Name+": "+err.Error())
					continue
				}
				_, _ = b.pbiSettle(sid, true, 6, 40*time.Second)
			}
			vs, e := b.pbiReadVisuals(sid, end, &res.Warnings)
			if e != nil {
				return nil, e
			}
			res.Pages = append(res.Pages, PBIFieldsPage{Page: p.Name, Visuals: vs})
		}
		for _, p := range nav.Pages { // leave the report on the page it was on
			if p.Current && p.Name != "" {
				_ = b.pbiOpenNav(sid, "page", fmt.Sprint(p.Index))
				b.Tick(sid, time.Second)
			}
		}
		res.Usage = pbiUsage(res.Pages, true)
		res.Page = ""
	}
	if reportID != "" && scope != "" && len(res.Warnings) == 0 { // only a complete read is worth keeping
		res.ReportID = reportID
		if e := cachePut("fields", reportID+"-"+scope, res.Report, res); e != nil {
			res.Warnings = append(res.Warnings, "could not save the cache: "+e.Error())
		}
	}
	if opened != "" {
		res.Warnings = append(res.Warnings, "this was an app report (no Edit option there), so its workspace copy was opened in tab "+opened+" and left open")
	}
	if switched {
		res.Warnings = append(res.Warnings, "the report was switched to Editing only to read this and is switched back; nothing was changed or saved")
	}
	return res, nil
}
