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

import (
	"errors"
	"fmt"
	"regexp"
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

// PBIFields is what PowerBIFields returns.
type PBIFields struct {
	Report   string            `json:"report"`
	Page     string            `json:"page,omitempty"`
	Visuals  []PBIVisualFields `json:"visuals"`
	Warnings []string          `json:"warnings,omitempty"`
}

// Transcript renders the mapping as readable text.
func (f *PBIFields) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Report: %s\n", f.Report)
	if f.Page != "" {
		fmt.Fprintf(&sb, "Page: %s\n", f.Page)
	}
	for _, v := range f.Visuals {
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
				fmt.Fprintf(&sb, "  %-14s %s\n", label, src)
			}
		}
		for _, fl := range v.Filters {
			if strings.HasSuffix(fl, " is (All)") {
				continue // no restriction: only real filters are worth showing
			}
			fmt.Fprintf(&sb, "  %-14s %s\n", "filter", fl)
		}
	}
	for _, w := range f.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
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

// PowerBIFields lists, for every visual of the page, the fields in its field wells.
func (b *Client) PowerBIFields(o PBIOpts, page string) (res *PBIFields, err error) {
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	var m pbiMode
	if err = b.pbiCall(sid, "mode()", &m); err != nil {
		return nil, err
	}
	var opened string // tab opened here for the workspace copy of an app report
	if !m.Has {
		// A report inside an app has no Edit option; the same report opened from
		// its workspace does. Derive that URL and open it in a new tab.
		w := PowerBIWorkspaceURL(st.URL)
		if w == "" {
			return nil, errors.New("this report has no Edit option, so its field mapping cannot be shown. Open it from its workspace (app.powerbi.com/groups/<workspace>/reports/<id>), where you have edit rights")
		}
		t, e := b.NewTab(w)
		if e != nil {
			return nil, e
		}
		if sid, _, st, err = b.pbiTab(PBIOpts{Tab: t.ID, Email: o.Email}); err != nil {
			return nil, err
		}
		if _, err = b.pbiSettle(sid, true, 8, pbiBudget); err != nil {
			return nil, err
		}
		if err = b.pbiCall(sid, "mode()", &m); err != nil {
			return nil, err
		}
		if !m.Has {
			return nil, fmt.Errorf("the workspace copy of this report (%s) has no Edit option either: you need edit rights on it. Its tab (%s) is left open", w, browser.ShortID(t.ID))
		}
		opened = browser.ShortID(t.ID)
	}
	if page != "" {
		if m.Mode == "editing" {
			return nil, errors.New("switch pages in view mode (switch the report back to Viewing first), then run `powerbi fields` again")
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
	res = &PBIFields{Report: strings.TrimSuffix(strings.TrimSuffix(cur.Title, " — Power BI"), " - Report"), Page: cur.Page,
		Visuals: []PBIVisualFields{}}

	switched, openedPane := false, false
	defer func() { // put the UI back, whatever happened
		var ok bool
		if openedPane {
			_ = b.pbiCall(sid, "toggleSelection()", &ok)
			b.Tick(sid, 500*time.Millisecond)
		}
		if switched {
			_ = b.pbiCall(sid, "ribbonTab("+browser.JSArg("Home")+")", &ok)
			if e := b.pbiSetMode(sid, "viewing"); e != nil {
				res.Warnings = append(res.Warnings, "could not switch the report back to Viewing: "+e.Error()+". Nothing was saved; switch it back by hand.")
			}
		}
	}()

	if m.Mode != "editing" {
		if err = b.pbiSetMode(sid, "editing"); err != nil {
			return nil, err
		}
		switched = true
		if _, err = b.pbiSettle(sid, true, 6, 40*time.Second); err != nil {
			return nil, err
		}
	}

	var sp struct{ Open bool }
	if err = b.pbiCall(sid, "selectionPane()", &sp); err != nil {
		return nil, err
	}
	if !sp.Open {
		var ok bool
		_ = b.pbiCall(sid, "ribbonTab("+browser.JSArg("View")+")", &ok)
		b.Tick(sid, 700*time.Millisecond)
		if err = b.pbiCall(sid, "toggleSelection()", &ok); err != nil || !ok {
			return nil, errors.New("the Selection button was not found in the View ribbon")
		}
		openedPane = true
		for i := 0; i < 20 && !sp.Open; i++ {
			b.Tick(sid, 400*time.Millisecond)
			if err = b.pbiCall(sid, "selectionPane()", &sp); err != nil {
				return nil, err
			}
		}
		if !sp.Open {
			return nil, errors.New("the Selection pane did not open")
		}
	}

	// Open every group so that its visuals are listed.
	for i := 0; i < 60; i++ {
		var more bool
		if err = b.pbiCall(sid, "expandOne()", &more); err != nil {
			return nil, err
		}
		if !more {
			break
		}
		b.Tick(sid, 300*time.Millisecond)
	}
	type selItem struct {
		Index    int
		Name     string
		Level    int
		Group    bool
		Selected bool
	}
	var items []selItem
	if err = b.pbiCall(sid, "selItems()", &items); err != nil {
		return nil, err
	}

	end := time.Now().Add(150 * time.Second)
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
			res.Warnings = append(res.Warnings, "stopped after 150s; the visuals from "+it.Name+" on are not included")
			break
		}
		var ok bool
		if err = b.pbiCall(sid, fmt.Sprintf("selectItem(%d)", it.Index), &ok); err != nil {
			return nil, err
		}
		type wellsRead struct {
			Type    string
			Wells   []PBIWell
			Filters []string
		}
		var w, prev wellsRead
		stable := 0
		for i := 0; i < 14 && stable < 2; i++ {
			b.Tick(sid, 450*time.Millisecond)
			var cur []selItem
			if err = b.pbiCall(sid, "selItems()", &cur); err != nil {
				return nil, err
			}
			if it.Index >= len(cur) || !cur[it.Index].Selected {
				stable = 0
				continue
			}
			if err = b.pbiCall(sid, "wells()", &w); err != nil {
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
			res.Warnings = append(res.Warnings, "the selection of "+it.Name+" did not settle; its fields may be missing")
		}
		v := PBIVisualFields{Name: it.Name, Group: strings.Join(stack, " / "), Type: w.Type, Wells: w.Wells, Filters: w.Filters}
		if v.Wells == nil {
			v.Wells = []PBIWell{}
		}
		res.Visuals = append(res.Visuals, v)
	}
	if opened != "" {
		res.Warnings = append(res.Warnings, "this was an app report (no Edit option there), so its workspace copy was opened in tab "+opened+" and left open")
	}
	if switched {
		res.Warnings = append(res.Warnings, "the report was switched to Editing only to read this and is switched back; nothing was changed or saved")
	}
	return res, nil
}
