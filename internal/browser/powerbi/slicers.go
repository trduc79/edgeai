package powerbi

// Power BI slicer actions: list the slicers of the page, list the options of
// one, and change its selection (list, dropdown, button tiles, date/number
// range). The page is driven the way a user would: real mouse clicks (Ctrl for
// adding to a selection) and typing. A slicer change is view state only: it is
// not saved with the report and nothing here saves, exports or edits the
// report. The filter pane is not touched.

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
)

const ctrlMod = 2

// PBISlicer is one slicer of the page.
type PBISlicer struct {
	Index    int      `json:"index"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"` // list | dropdown | buttons | date | range
	Selected []string `json:"selected"`
}

// PBISlicerOption is one option of a list, dropdown or button slicer.
type PBISlicerOption struct {
	Text     string `json:"text"`
	Selected bool   `json:"selected"`
}

// PBISlicerList is what PowerBISlicers returns.
type PBISlicerList struct {
	Page     string      `json:"page,omitempty"`
	Slicers  []PBISlicer `json:"slicers"`
	Next     string      `json:"next,omitempty"`
	Warnings []string    `json:"warnings,omitempty"`
}

// Transcript renders the slicers as readable text.
func (l *PBISlicerList) Transcript() string {
	var sb strings.Builder
	if l.Page != "" {
		fmt.Fprintf(&sb, "Page: %s\n", l.Page)
	}
	if len(l.Slicers) == 0 {
		sb.WriteString("No slicers on this page.\n")
	}
	for _, s := range l.Slicers {
		sel := strings.Join(s.Selected, ", ")
		if sel == "" {
			sel = "(nothing selected)"
		}
		fmt.Fprintf(&sb, "%d  %s [%s]: %s\n", s.Index, s.Name, s.Kind, sel)
	}
	for _, w := range l.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	if l.Next != "" {
		sb.WriteString("\n" + l.Next + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

type pbiPoint struct{ X, Y float64 }

type pbiSlicerItem struct {
	Text     string
	Selected bool
	All      bool
	Checkbox bool
	X, Y     float64
}

type pbiSlicerState struct {
	OK       bool
	Kind     string
	Open     bool
	Head     pbiPoint
	Hover    pbiPoint
	Clear    *pbiPoint
	Search   *pbiPoint
	Items    []pbiSlicerItem
	Selected []string
}

// PowerBISlicers lists the slicers of the open page with their kind and selection.
func (b *Client) PowerBISlicers(o PBIOpts) (*PBISlicerList, error) {
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	if _, err = b.pbiSettle(sid, PowerBIKind(st.URL) == "report", 3, pbiBudget); err != nil {
		return nil, err
	}
	var raw []PBISlicer
	if err = b.pbiCall(sid, "slicers()", &raw); err != nil {
		return nil, err
	}
	res := &PBISlicerList{Page: st.Page, Slicers: raw}
	if res.Slicers == nil {
		res.Slicers = []PBISlicer{}
	}
	if len(raw) > 0 {
		res.Next = "`powerbi slicer <index|name> values` lists the options; `set`, `add`, `remove`, `clear` or `range <from> <to>` change it"
	} else {
		res.Warnings = append(res.Warnings, "no slicers rendered: not a report page, still loading, or the slicers are scrolled out of view")
	}
	return res, nil
}

func (b *Client) pbiSlicerState(sid string, idx int) (pbiSlicerState, error) {
	var s pbiSlicerState
	if err := b.pbiCall(sid, fmt.Sprintf("sState(%d)", idx), &s); err != nil {
		return s, err
	}
	if !s.OK {
		return s, errors.New("the slicer is no longer on the page (the page changed?); run `powerbi slicers` again")
	}
	return s, nil
}

// pbiSlicerOpen opens a dropdown slicer's list (no-op for the other kinds).
func (b *Client) pbiSlicerOpen(sid string, idx int) (pbiSlicerState, error) {
	s, err := b.pbiSlicerState(sid, idx)
	if err != nil {
		return s, err
	}
	if s.Open {
		return b.pbiSlicerSettle(sid, idx)
	}
	for try := 0; try < 3 && !s.Open; try++ {
		if err = b.Mouse(sid, s.Head.X, s.Head.Y, "left"); err != nil {
			return s, err
		}
		for i := 0; i < 8 && !s.Open; i++ {
			b.Tick(sid, 250*time.Millisecond)
			if s, err = b.pbiSlicerState(sid, idx); err != nil {
				return s, err
			}
		}
	}
	if !s.Open {
		return s, errors.New("the dropdown did not open (check `edgeai screenshot`)")
	}
	return b.pbiSlicerSettle(sid, idx)
}

// pbiSlicerSettle waits for a slicer's options to finish loading: Power BI renders a
// popup, and the rows after each scroll, lazily and animates them into place. It returns
// once the options are there and neither their texts, states nor positions changed over
// two polls (a list that is truly empty gives up after about 6 s).
func (b *Client) pbiSlicerSettle(sid string, idx int) (pbiSlicerState, error) {
	sig := func(s pbiSlicerState) string {
		var sb strings.Builder
		for _, it := range s.Items {
			fmt.Fprintf(&sb, "%s|%v|%.0f,%.0f;", it.Text, it.Selected, it.X, it.Y)
		}
		return sb.String()
	}
	var s pbiSlicerState
	prev, same := "", 0
	for i := 0; i < 24; i++ {
		var err error
		if s, err = b.pbiSlicerState(sid, idx); err != nil {
			return s, err
		}
		if cur := sig(s); len(s.Items) > 0 && cur == prev {
			if same++; same >= 2 {
				return s, nil
			}
		} else {
			same = 0
			prev = cur
		}
		b.Tick(sid, 250*time.Millisecond)
	}
	return s, nil
}

func (b *Client) pbiSlicerClose(sid string, idx int) {
	if s, err := b.pbiSlicerState(sid, idx); err == nil && s.Kind == "dropdown" && s.Open {
		// Click the header again to close it: Escape can discard the pending selection.
		_ = b.Mouse(sid, s.Head.X, s.Head.Y, "left")
		b.Tick(sid, 500*time.Millisecond)
		if s, err = b.pbiSlicerState(sid, idx); err == nil && s.Open {
			_ = b.PressOn(sid, "Escape")
			b.Tick(sid, 300*time.Millisecond)
		}
	}
}

// pbiSlicerOptions reads every option by scrolling the list from the top.
func (b *Client) pbiSlicerOptions(sid string, idx int) ([]PBISlicerOption, error) {
	if _, err := b.pbiSlicerOpen(sid, idx); err != nil {
		return nil, err
	}
	var ok bool
	_ = b.pbiCall(sid, fmt.Sprintf("sScroll(%d,%s)", idx, browser.JSArg("top")), &ok)
	b.Tick(sid, 300*time.Millisecond)
	var out []PBISlicerOption
	seen := map[string]int{}
	for i := 0; i < 80; i++ {
		s, err := b.pbiSlicerState(sid, idx)
		if err != nil {
			return nil, err
		}
		for _, it := range s.Items {
			if p, dup := seen[it.Text]; dup {
				out[p].Selected = it.Selected
				continue
			}
			seen[it.Text] = len(out)
			out = append(out, PBISlicerOption{it.Text, it.Selected})
		}
		var moved bool
		if err = b.pbiCall(sid, fmt.Sprintf("sScroll(%d,%s)", idx, browser.JSArg("down")), &moved); err != nil {
			return nil, err
		}
		if !moved {
			break
		}
		if _, err := b.pbiSlicerSettle(sid, idx); err != nil {
			return nil, err
		}
	}
	_ = b.pbiCall(sid, fmt.Sprintf("sScroll(%d,%s)", idx, browser.JSArg("top")), &ok)
	return out, nil
}

type pbiFound struct {
	OK         bool
	Ambiguous  bool
	Text       string
	Selected   bool
	Checkbox   bool
	All        bool
	X, Y       float64
	Candidates []string
	Seen       []string
}

// pbiSlicerFind locates an option by text, scrolling a long list down from the top.
func (b *Client) pbiSlicerFind(sid string, idx int, text string) (pbiFound, error) {
	var f pbiFound
	call := func() error {
		return b.pbiCall(sid, fmt.Sprintf("sFind(%d,%s)", idx, browser.JSArg(text)), &f)
	}
	if err := call(); err != nil || f.OK || f.Ambiguous {
		return f, err
	}
	var ok bool
	_ = b.pbiCall(sid, fmt.Sprintf("sScroll(%d,%s)", idx, browser.JSArg("top")), &ok)
	b.Tick(sid, 250*time.Millisecond)
	for i := 0; i < 80; i++ {
		if err := call(); err != nil || f.OK || f.Ambiguous {
			return f, err
		}
		var moved bool
		if err := b.pbiCall(sid, fmt.Sprintf("sScroll(%d,%s)", idx, browser.JSArg("down")), &moved); err != nil {
			return f, err
		}
		if !moved {
			break
		}
		if _, err := b.pbiSlicerSettle(sid, idx); err != nil {
			return f, err
		}
	}
	return f, nil
}

// pbiSlicerOps are the actions of `powerbi slicer <slicer> <action> [values]`.
var pbiSlicerOps = "values, set, add, remove, clear, range"

// PBISlicerResult is what PowerBISlicer returns.
type PBISlicerResult struct {
	Slicer   PBISlicer         `json:"slicer"`
	Action   string            `json:"action"`
	Before   []string          `json:"before"`
	Options  []PBISlicerOption `json:"options,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
	Next     string            `json:"next,omitempty"`
}

// Transcript renders the result as readable text.
func (r *PBISlicerResult) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s [%s]\n", r.Slicer.Name, r.Slicer.Kind)
	if r.Action == "values" {
		for _, o := range r.Options {
			mark := "  "
			if o.Selected {
				mark = "* "
			}
			sb.WriteString("  " + mark + o.Text + "\n")
		}
		sb.WriteString("  (* = selected)\n")
	} else {
		join := func(v []string) string {
			if len(v) == 0 {
				return "(nothing selected)"
			}
			return strings.Join(v, ", ")
		}
		fmt.Fprintf(&sb, "  was: %s\n  now: %s\n", join(r.Before), join(r.Slicer.Selected))
	}
	for _, w := range r.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	if r.Next != "" {
		sb.WriteString("\n" + r.Next + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// PowerBISlicer reads or changes one slicer of the open page. slicer is an index
// or words from its caption (see PowerBISlicers). action is one of values, set
// (only these), add, remove, clear, range (values = from, to; "-" keeps a side).
func (b *Client) PowerBISlicer(o PBIOpts, slicer, action string, values []string) (*PBISlicerResult, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "values", "clear":
	case "set", "add", "remove":
		if len(values) == 0 {
			return nil, fmt.Errorf("powerbi slicer %s: give at least one value", action)
		}
	case "range":
		if len(values) < 1 || len(values) > 2 {
			return nil, errors.New("powerbi slicer range: give <from> <to> (use - to keep one side as it is)")
		}
	default:
		return nil, fmt.Errorf("powerbi slicer: unknown action %q (%s)", action, pbiSlicerOps)
	}
	slicer = strings.TrimSpace(slicer)
	if slicer == "" {
		return nil, errors.New("powerbi slicer: give the slicer index or words of its caption (list them with `powerbi slicers`)")
	}
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	if _, err = b.pbiSettle(sid, PowerBIKind(st.URL) == "report", 3, pbiBudget); err != nil {
		return nil, err
	}
	arg := map[string]any{"text": slicer}
	if n, e := strconv.Atoi(slicer); e == nil && n >= 0 && len(slicer) <= 3 {
		arg = map[string]any{"index": n}
	}
	var rs struct {
		OK         bool
		Error      string
		Candidates []string
		Slicer     PBISlicer
	}
	if err = b.pbiCall(sid, "sResolve("+browser.JSArg(arg)+")", &rs); err != nil {
		return nil, err
	}
	if !rs.OK {
		msg := fmt.Sprintf("slicer %q: %s", slicer, rs.Error)
		if len(rs.Candidates) > 0 {
			msg += ". Choose one:\n  " + strings.Join(rs.Candidates, "\n  ")
		}
		return nil, errors.New(msg)
	}
	sl := rs.Slicer
	res := &PBISlicerResult{Slicer: sl, Action: action, Before: sl.Selected}
	idx := sl.Index
	defer b.pbiSlicerClose(sid, idx)

	isRange := sl.Kind == "date" || sl.Kind == "range"
	switch {
	case action == "range" && !isRange:
		return nil, fmt.Errorf("slicer %q is a %s slicer, not a date or number range; use set, add, remove or clear", sl.Name, sl.Kind)
	case isRange && action != "range" && action != "values":
		return nil, fmt.Errorf("slicer %q is a %s slicer; change it with `range <from> <to>`", sl.Name, sl.Kind)
	case isRange && action == "values":
		return nil, fmt.Errorf("slicer %q is a %s slicer and has no option list; its value is %v", sl.Name, sl.Kind, sl.Selected)
	}

	switch action {
	case "values":
		opts, e := b.pbiSlicerOptions(sid, idx)
		if e != nil {
			return nil, e
		}
		res.Options = opts
		return res, nil
	case "clear":
		if e := b.pbiSlicerClear(sid, idx, res); e != nil {
			return nil, e
		}
	case "range":
		if e := b.pbiSlicerRange(sid, idx, values, res); e != nil {
			return nil, e
		}
	default:
		if e := b.pbiSlicerPick(sid, idx, action, values, res); e != nil {
			return nil, e
		}
	}
	b.Tick(sid, 700*time.Millisecond)
	if _, err = b.pbiSettle(sid, true, 4, 40*time.Second); err != nil {
		return nil, err
	}
	b.pbiSlicerClose(sid, idx)
	s, err := b.pbiSlicerState(sid, idx)
	if err != nil {
		return nil, err
	}
	res.Slicer.Selected = s.Selected
	if s.Kind == "dropdown" {
		res.Slicer.Selected = b.pbiSlicerSummary(sid, idx, s.Selected)
	}
	res.Warnings = append(res.Warnings, "this changes the view only; nothing is saved to the report")
	res.Next = "`powerbi read` shows the page with the new selection"
	return res, nil
}

func (b *Client) pbiSlicerClear(sid string, idx int, res *PBISlicerResult) error {
	if len(res.Before) == 0 || (isAllText(res.Before)) {
		res.Warnings = append(res.Warnings, "nothing was selected, so there was nothing to clear")
		return nil
	}
	s, err := b.pbiSlicerState(sid, idx)
	if err != nil {
		return err
	}
	if s.Kind == "dropdown" || s.Kind == "list" { // "Select all" ticked is the unfiltered state
		if open, e := b.pbiSlicerOpen(sid, idx); e == nil {
			for _, it := range open.Items {
				if it.All && it.Checkbox {
					if it.Selected {
						return nil
					}
					return b.Mouse(sid, it.X, it.Y, "left")
				}
			}
		}
	}
	if s.Clear == nil { // the clear button only shows while the pointer is over the slicer
		if err = b.Mouse(sid, s.Hover.X, s.Hover.Y, ""); err != nil {
			return err
		}
		b.Tick(sid, 400*time.Millisecond)
		if s, err = b.pbiSlicerState(sid, idx); err != nil {
			return err
		}
	}
	if s.Clear == nil {
		return errors.New("this slicer shows no \"Clear selections\" button (it may require a selection); choose another value with `set`")
	}
	return b.Mouse(sid, s.Clear.X, s.Clear.Y, "left")
}

func (b *Client) pbiSlicerPick(sid string, idx int, action string, values []string, res *PBISlicerResult) error {
	if action == "set" {
		if err := b.pbiSlicerDeselectAll(sid, idx, res); err != nil {
			return err
		}
	}
	for n, v := range values {
		if _, err := b.pbiSlicerOpen(sid, idx); err != nil {
			return err
		}
		f, err := b.pbiSlicerFind(sid, idx, v)
		if err != nil {
			return err
		}
		if f.Ambiguous {
			return fmt.Errorf("%q matches several options; be more specific:\n  %s", v, strings.Join(f.Candidates, "\n  "))
		}
		if !f.OK {
			msg := fmt.Sprintf("no option %q in this slicer", v)
			if len(f.Seen) > 0 {
				msg += ". Some options: " + strings.Join(f.Seen[:min(len(f.Seen), 12)], ", ") + " (`powerbi slicer ... values` lists all)"
			}
			return errors.New(msg)
		}
		switch {
		case action == "add" && f.Selected, action == "remove" && !f.Selected:
			res.Warnings = append(res.Warnings, fmt.Sprintf("%q was already %s", f.Text, map[bool]string{true: "selected", false: "not selected"}[f.Selected]))
			continue
		case action == "set" && f.Selected && n == 0 && f.Checkbox && !isAllText(res.Before) && len(res.Before) == 1:
			continue // already the only selection
		}
		// Rows move while Power BI lazy-loads and animates them: wait for the list to stop
		// changing, then take the point again so the click lands on the row.
		if _, err := b.pbiSlicerSettle(sid, idx); err != nil {
			return err
		}
		if g, err := b.pbiSlicerFind(sid, idx, f.Text); err != nil {
			return err
		} else if g.OK {
			f = g
		}
		mods := 0
		if n > 0 || action != "set" {
			mods = ctrlMod // add to the selection instead of replacing it
		}
		if err := b.MouseWith(sid, f.X, f.Y, "left", mods); err != nil {
			return err
		}
		b.Tick(sid, 600*time.Millisecond)
		// Check the click took: the item's state must have flipped (a single-select dropdown
		// closes after a click, so reopen it to look).
		if _, err := b.pbiSlicerOpen(sid, idx); err != nil {
			return err
		}
		if g, err := b.pbiSlicerFind(sid, idx, f.Text); err == nil && g.OK && g.Selected == f.Selected {
			res.Warnings = append(res.Warnings, fmt.Sprintf("clicking %q at (%.0f,%.0f) did not change it (still %s)", f.Text, f.X, f.Y, map[bool]string{true: "selected", false: "not selected"}[g.Selected]))
		}
	}
	return nil
}

func (b *Client) pbiSlicerRange(sid string, idx int, values []string, res *PBISlicerResult) error {
	for k, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || v == "-" {
			continue
		}
		var in struct {
			OK    bool
			Count int
			Value string
			X, Y  float64
		}
		if err := b.pbiCall(sid, fmt.Sprintf("sInput(%d,%d)", idx, k), &in); err != nil {
			return err
		}
		if !in.OK {
			return fmt.Errorf("this slicer has %d input box(es); there is no box %d for %q", in.Count, k+1, v)
		}
		if err := b.Mouse(sid, in.X, in.Y, "left"); err != nil {
			return err
		}
		if err := b.pbiCall(sid, fmt.Sprintf("sInput(%d,%d)", idx, k), &in); err != nil { // focus + select the text
			return err
		}
		if err := b.CallWatch(sid, "Input.insertText", map[string]any{"text": v}, nil); err != nil {
			return err
		}
		if err := b.PressOn(sid, "Enter"); err != nil {
			return err
		}
		b.Tick(sid, 800*time.Millisecond)
		var after struct {
			OK    bool
			Value string
		}
		if err := b.pbiCall(sid, fmt.Sprintf("sInput(%d,%d)", idx, k), &after); err == nil && after.OK && after.Value != v {
			res.Warnings = append(res.Warnings, fmt.Sprintf("box %d shows %q after typing %q: Power BI reformatted it, or rejected it. Use the format the slicer shows (see `powerbi slicers`)", k+1, after.Value, v))
		}
	}
	return nil
}

// isAllText reports whether a dropdown's selection is just its "All" text, which
// means nothing is filtered (not that an option called All is selected).
func isAllText(sel []string) bool { return len(sel) == 1 && strings.EqualFold(sel[0], "All") }

// pbiSlicerDeselectAll leaves a checkbox slicer with nothing ticked, so `set` can tick exactly
// the wanted values: with "Select all" active a click on one option only unticks that option.
// It uses the slicer's "Select all" item (a click flips everything), and does nothing for a
// slicer without one (a plain click there replaces the selection).
func (b *Client) pbiSlicerDeselectAll(sid string, idx int, res *PBISlicerResult) error {
	for try := 0; try < 3; try++ {
		s, err := b.pbiSlicerOpen(sid, idx)
		if err != nil {
			return err
		}
		var all *pbiSlicerItem
		ticked := 0
		for i := range s.Items {
			if s.Items[i].All {
				all = &s.Items[i]
			} else if s.Items[i].Selected {
				ticked++
			}
		}
		if all == nil || !all.Checkbox || (ticked == 0 && !all.Selected) {
			return nil
		}
		// A click on "Select all" unticks everything when it is ticked, and ticks everything otherwise.
		if err := b.Mouse(sid, all.X, all.Y, "left"); err != nil {
			return err
		}
		b.Tick(sid, 600*time.Millisecond)
	}
	res.Warnings = append(res.Warnings, "could not untick the old selection first; other values may stay selected")
	return nil
}

// pbiSlicerSummary names the selection of a dropdown whose header only says "Multiple selections".
func (b *Client) pbiSlicerSummary(sid string, idx int, header []string) []string {
	if len(header) != 1 || !strings.HasPrefix(strings.ToLower(header[0]), "multiple") {
		return header
	}
	opts, err := b.pbiSlicerOptions(sid, idx)
	if err != nil {
		return header
	}
	var on []string
	total := 0
	for _, o := range opts {
		if strings.EqualFold(o.Text, "Select all") {
			continue
		}
		total++
		if o.Selected {
			on = append(on, o.Text)
		}
	}
	if len(on) > 10 {
		return []string{fmt.Sprintf("%d of %d selected (all except: %s)", len(on), total, strings.Join(exceptOf(opts, on), ", "))}
	}
	return on
}

func exceptOf(opts []PBISlicerOption, on []string) []string {
	has := map[string]bool{}
	for _, o := range on {
		has[o] = true
	}
	var out []string
	for _, o := range opts {
		if !strings.EqualFold(o.Text, "Select all") && !has[o.Text] {
			out = append(out, o.Text)
		}
	}
	return out
}
