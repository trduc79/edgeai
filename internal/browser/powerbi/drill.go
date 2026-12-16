package powerbi

// Power BI drill up / drill down on visuals that have a hierarchy (a matrix, or a
// chart with several fields on its axis). It uses the controls a user sees in the
// visual's header (shown while the pointer is over it): Drill up, the Drill down
// on/off toggle, "Go to the next level" and "Expand all down one level", plus a real
// click on a data point while Drill down is on. Like slicers it changes the view
// only (nothing is saved), and the Drill down toggle is put back as it was found.

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// PBIDrillVisual is one visual that may have a hierarchy.
type PBIDrillVisual struct {
	Index     int             `json:"index"`
	Type      string          `json:"type"`
	Title     string          `json:"title,omitempty"`
	Drillable bool            `json:"drillable"`
	Mode      string          `json:"drillDown,omitempty"` // on | off (the Drill down toggle)
	Can       map[string]bool `json:"can,omitempty"`       // up, mode, next, expand: which controls are enabled
}

// PBIDrillList is what PowerBIDrillList returns.
type PBIDrillList struct {
	Page     string           `json:"page,omitempty"`
	Visuals  []PBIDrillVisual `json:"visuals"`
	Next     string           `json:"next,omitempty"`
	Warnings []string         `json:"warnings,omitempty"`
}

func (v PBIDrillVisual) name() string {
	s := v.Type
	if v.Title != "" {
		s += ` "` + v.Title + `"`
	}
	return s
}

func (v PBIDrillVisual) controls() string {
	var on []string
	for _, k := range []string{"up", "mode", "next", "expand"} {
		if v.Can[k] {
			on = append(on, k)
		}
	}
	return strings.Join(on, ", ")
}

// Transcript renders the list as readable text.
func (l *PBIDrillList) Transcript() string {
	var sb strings.Builder
	if l.Page != "" {
		fmt.Fprintf(&sb, "Page: %s\n", l.Page)
	}
	for _, v := range l.Visuals {
		if !v.Drillable {
			fmt.Fprintf(&sb, "%d  %s: no hierarchy\n", v.Index, v.name())
			continue
		}
		fmt.Fprintf(&sb, "%d  %s: drill down %s; can: %s\n", v.Index, v.name(), v.Mode, v.controls())
	}
	if len(l.Visuals) == 0 {
		sb.WriteString("No charts or tables on this page.\n")
	}
	for _, w := range l.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	if l.Next != "" {
		sb.WriteString("\n" + l.Next + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

type pbiDrillInfo struct {
	OK         bool
	Index      int
	Type       string
	Title      string
	Drillable  bool
	Mode       string
	Can        map[string]bool
	At         map[string]pbiPoint
	Hit        map[string]bool // the control is the top element at its point, so a click reaches it
	Text       string
	Points     []string
	PointCount int
}

func (i pbiDrillInfo) visual() PBIDrillVisual {
	return PBIDrillVisual{Index: i.Index, Type: i.Type, Title: i.Title, Drillable: i.Drillable, Mode: i.Mode, Can: i.Can}
}

// pbiDrillRead hovers the visual (its header controls are only rendered under the pointer)
// and reads it, retrying briefly while the header appears.
func (b *Client) pbiDrillRead(sid string, idx int, x, y float64, wantControls bool) (pbiDrillInfo, error) {
	var in pbiDrillInfo
	for try := 0; try < 6; try++ {
		if err := b.Mouse(sid, x, y, ""); err != nil {
			return in, err
		}
		b.Tick(sid, 400*time.Millisecond)
		if err := b.pbiCall(sid, fmt.Sprintf("dInfo(%d)", idx), &in); err != nil {
			return in, err
		}
		if !in.OK {
			return in, errors.New("the visual is no longer on the page (the page changed?); run `powerbi drill` again")
		}
		if in.Drillable || !wantControls && try >= 2 {
			break
		}
	}
	return in, nil
}

// PowerBIDrillList lists the charts and tables of the page and which have a hierarchy.
func (b *Client) PowerBIDrillList(o PBIOpts) (*PBIDrillList, error) {
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	if _, err = b.pbiSettle(sid, PowerBIKind(st.URL) == "report", 3, pbiBudget); err != nil {
		return nil, err
	}
	b.pbiDismissOverlay(sid)
	var vs []struct {
		Index       int
		CX, CY      float64
		Type, Title string
	}
	if err = b.pbiCall(sid, "dList()", &vs); err != nil {
		return nil, err
	}
	res := &PBIDrillList{Page: st.Page, Visuals: []PBIDrillVisual{}}
	end := time.Now().Add(pbiBudget)
	for _, v := range vs {
		if time.Now().After(end) {
			res.Warnings = append(res.Warnings, "stopped early; the visuals from "+strconv.Itoa(v.Index)+" on are not listed")
			break
		}
		in, err := b.pbiDrillRead(sid, v.Index, v.CX, v.CY, false)
		if err != nil {
			return nil, err
		}
		res.Visuals = append(res.Visuals, in.visual())
	}
	drillable := false
	for _, v := range res.Visuals {
		drillable = drillable || v.Drillable
	}
	if drillable {
		res.Next = "`powerbi drill <index|name> up|next|expand|mode on|off|points|down <point>` (down needs a chart's data point; see `points`)"
	}
	return res, nil
}

// PBIDrillView is what a visual shows at one moment.
type PBIDrillView struct {
	Mode       string          `json:"drillDown,omitempty"`
	Text       string          `json:"text,omitempty"` // axes, legend, headers
	Points     []string        `json:"points,omitempty"`
	PointCount int             `json:"pointCount,omitempty"`
	Can        map[string]bool `json:"can,omitempty"`
}

func viewOf(i pbiDrillInfo) PBIDrillView {
	return PBIDrillView{Mode: i.Mode, Text: i.Text, Points: i.Points, PointCount: i.PointCount, Can: i.Can}
}

func (v PBIDrillView) same(o PBIDrillView) bool {
	return v.Text == o.Text && strings.Join(v.Points, "|") == strings.Join(o.Points, "|") && v.PointCount == o.PointCount
}

// PBIDrillPoint is one clickable data point of a chart.
type PBIDrillPoint struct {
	Index  int     `json:"index"`
	Series string  `json:"series,omitempty"`
	Label  string  `json:"label"`
	X      float64 `json:"-"`
	Y      float64 `json:"-"`
	Hit    bool    `json:"-"`
}

// PBIDrillResult is what PowerBIDrill returns.
type PBIDrillResult struct {
	Visual   PBIDrillVisual  `json:"visual"`
	Action   string          `json:"action"`
	Before   *PBIDrillView   `json:"before,omitempty"`
	After    *PBIDrillView   `json:"after,omitempty"`
	Points   []PBIDrillPoint `json:"points,omitempty"`
	Warnings []string        `json:"warnings,omitempty"`
	Next     string          `json:"next,omitempty"`
}

func shorten(s string, n int) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", ", ")), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Transcript renders the result as readable text.
func (r *PBIDrillResult) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d  %s\n", r.Visual.Index, r.Visual.name())
	if r.Action == "points" {
		for _, p := range r.Points {
			s := p.Label
			if p.Series != "" {
				s = p.Series + ": " + p.Label
			}
			fmt.Fprintf(&sb, "  %d  %s\n", p.Index, s)
		}
		if len(r.Points) == 0 {
			sb.WriteString("  (no data points rendered)\n")
		}
	}
	show := func(tag string, v *PBIDrillView) {
		if v == nil {
			return
		}
		fmt.Fprintf(&sb, "  %s: %s\n", tag, shorten(v.Text, 220))
		if len(v.Points) > 0 {
			more := ""
			if v.PointCount > len(v.Points) {
				more = fmt.Sprintf(" (+%d more)", v.PointCount-len(v.Points))
			}
			fmt.Fprintf(&sb, "       data: %s%s\n", shorten(strings.Join(v.Points, " | "), 220), more)
		}
	}
	if r.Action != "points" {
		show("was", r.Before)
		show("now", r.After)
		if r.After != nil {
			fmt.Fprintf(&sb, "  drill down: %s; can: %s\n", r.After.Mode, PBIDrillVisual{Can: r.After.Can}.controls())
		}
	}
	for _, w := range r.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	if r.Next != "" {
		sb.WriteString("\n" + r.Next + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// matchDrillIndex picks the data point with exactly this index.
func matchDrillIndex(pts []PBIDrillPoint, n int) (PBIDrillPoint, error) {
	for _, p := range pts {
		if p.Index == n {
			return p, nil
		}
	}
	return PBIDrillPoint{}, fmt.Errorf("no data point with index %d (list them with `powerbi drill <visual> points`)", n)
}

// matchDrillText picks a data point by words that must all appear in "series label"
// (any case), listing the candidates when there is not exactly one. Text is the default way to
// name a data point and is never read as an index, so a year such as 2026 matches by text.
func matchDrillText(pts []PBIDrillPoint, spec string) (PBIDrillPoint, error) {
	spec = strings.TrimSpace(spec)
	var hit []PBIDrillPoint
	for _, p := range pts {
		hay := strings.ToLower(p.Series + " " + p.Label)
		ok := spec != ""
		for _, w := range strings.Fields(strings.ToLower(spec)) {
			ok = ok && strings.Contains(hay, w)
		}
		if ok {
			hit = append(hit, p)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	list := hit
	msg := "ambiguous"
	if len(hit) == 0 {
		list, msg = pts, "no match"
	}
	var lines []string
	for _, p := range list[:min(len(list), 12)] {
		lines = append(lines, fmt.Sprintf("%d  %s %s", p.Index, p.Series, p.Label))
	}
	return PBIDrillPoint{}, fmt.Errorf("data point text %q: %s. Choose one by giving more words, or by index with --index <n>:\n  %s", spec, msg, strings.Join(lines, "\n  "))
}

// selectDrillPoint picks the data point: by --index (o.PointIndex) or by --text (o.PointText). Words given
// without either are text: a bare argument is never read as an index, so `down 2026` is the label 2026.
// An index must be asked for explicitly.
func selectDrillPoint(pts []PBIDrillPoint, o PBIOpts, words []string) (PBIDrillPoint, error) {
	switch {
	case o.PointIndex != "" && o.PointText != "":
		return PBIDrillPoint{}, errors.New("give the data point as --index or --text, not both")
	case o.PointIndex != "":
		n, err := strconv.Atoi(strings.TrimSpace(o.PointIndex))
		if err != nil || n < 0 {
			return PBIDrillPoint{}, fmt.Errorf("--index %q is not a data point index (a number from `powerbi drill <visual> points`)", o.PointIndex)
		}
		return matchDrillIndex(pts, n)
	case o.PointText != "":
		return matchDrillText(pts, o.PointText)
	}
	return matchDrillText(pts, strings.Join(words, " "))
}

// PowerBIDrill drills one visual. action: up, next, expand, mode (args: on|off),
// points (list the data points), down (args: a data point's index or words).
func (b *Client) PowerBIDrill(o PBIOpts, visual, action string, args []string) (*PBIDrillResult, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "up", "next", "expand", "points":
	case "mode":
		if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
			return nil, errors.New("powerbi drill mode: give on or off")
		}
	case "down":
		if len(args) == 0 && o.PointIndex == "" && o.PointText == "" {
			return nil, errors.New("powerbi drill down: give the data point as words (text, the default) or with --index <n> / -i <n> (see `powerbi drill <visual> points`)")
		}
	default:
		return nil, fmt.Errorf("powerbi drill: unknown action %q (up, down, next, expand, mode, points)", action)
	}
	if strings.TrimSpace(visual) == "" {
		return nil, errors.New("powerbi drill: give the visual's index or words of its title or type (list them with `powerbi drill`)")
	}
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	if _, err = b.pbiSettle(sid, PowerBIKind(st.URL) == "report", 3, pbiBudget); err != nil {
		return nil, err
	}
	b.pbiDismissOverlay(sid)
	arg := map[string]any{"text": strings.TrimSpace(visual)}
	if n, e := strconv.Atoi(strings.TrimSpace(visual)); e == nil && n >= 0 && len(strings.TrimSpace(visual)) <= 3 {
		arg = map[string]any{"index": n}
	}
	var pk struct {
		OK         bool
		Error      string
		Candidates []string
		Index      int
		X, Y       float64
	}
	if err = b.pbiCall(sid, "dPick("+browser.JSArg(arg)+")", &pk); err != nil {
		return nil, err
	}
	if !pk.OK {
		msg := fmt.Sprintf("visual %q: %s", visual, pk.Error)
		if len(pk.Candidates) > 0 {
			msg += ". Choose one:\n  " + strings.Join(pk.Candidates, "\n  ")
		}
		return nil, errors.New(msg)
	}
	idx := pk.Index
	b.Tick(sid, 300*time.Millisecond) // the scroll into view
	var pk2 struct{ X, Y float64 }
	if err = b.pbiCall(sid, "dPick("+browser.JSArg(map[string]any{"index": idx})+")", &pk2); err != nil {
		return nil, err
	}
	hx, hy := pk2.X, pk2.Y
	// Hover a data point rather than the plot background: that is what brings the header up.
	var hov []struct {
		X, Y float64
		Hit  bool
	}
	if e := b.pbiCall(sid, fmt.Sprintf("dData(%d)", idx), &hov); e == nil {
		for _, h := range hov {
			if h.Hit {
				hx, hy = h.X, h.Y
				break
			}
		}
	}

	info, err := b.pbiDrillRead(sid, idx, hx, hy, true)
	if err != nil {
		return nil, err
	}
	res := &PBIDrillResult{Visual: info.visual(), Action: action}
	before := viewOf(info)
	res.Before = &before

	if action == "points" {
		var pts []PBIDrillPoint
		var raw []struct {
			Index         int
			Series, Label string
			X, Y          float64
			Hit           bool
		}
		if err = b.pbiCall(sid, fmt.Sprintf("dData(%d)", idx), &raw); err != nil {
			return nil, err
		}
		for _, r := range raw {
			pts = append(pts, PBIDrillPoint{r.Index, r.Series, r.Label, r.X, r.Y, r.Hit})
		}
		res.Points = pts[:min(len(pts), 100)]
		res.Before = nil
		if len(pts) > 100 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%d data points; the first 100 are listed", len(pts)))
		}
		return res, nil
	}
	if !info.Drillable {
		return nil, fmt.Errorf("%s has no hierarchy, so there is nothing to drill (its header shows no drill controls). `powerbi drill` lists the visuals that have one", res.Visual.name())
	}

	click := func(key string) error {
		if _, ok := info.At[key]; !ok {
			return fmt.Errorf("the %q control is not shown for this visual", key)
		}
		if !info.Can[key] {
			return fmt.Errorf("%s: the %q control is disabled here (%s)", res.Visual.name(), key, disabledWhy(key))
		}
		// A click goes to whatever is on top at that point. If the chart covers the header, move
		// the pointer onto the header (which brings it forward) and look again; never click blind,
		// because a click that lands on the plot would select a data point and filter the page.
		for try := 0; try < 6 && !info.Hit[key]; try++ {
			// The header appears a moment after the pointer rests on the visual: wait for it, and
			// alternate between resting on the data point and moving onto the button.
			target := pbiPoint{hx, hy}
			if try%2 == 1 {
				target = info.At[key]
			}
			if err := b.Mouse(sid, target.X, target.Y, ""); err != nil {
				return err
			}
			b.Tick(sid, time.Duration(500+300*try)*time.Millisecond)
			if err := b.pbiCall(sid, fmt.Sprintf("dInfo(%d)", idx), &info); err != nil {
				return err
			}
		}
		if !info.Hit[key] {
			return fmt.Errorf("%s: the %q control is covered, so it was not clicked: %w", res.Visual.name(), key, errCovered)
		}
		p := info.At[key]
		return b.Mouse(sid, p.X, p.Y, "left")
	}
	reread := func() error {
		b.Tick(sid, 700*time.Millisecond)
		if _, e := b.pbiSettle(sid, true, 4, 40*time.Second); e != nil {
			return e
		}
		var e error
		info, e = b.pbiDrillRead(sid, idx, hx, hy, true)
		return e
	}

	switch action {
	case "up", "next", "expand":
		err = click(action)
		if errors.Is(err, errCovered) {
			// The header is under another visual (reports often overlap them): use the data
			// point's context menu, which offers the same drill commands.
			res.Warnings = append(res.Warnings, "the header control is covered by another element, so the data point's right-click menu was used")
			err = b.pbiDrillMenu(sid, idx, hx, hy, nil, action)
		}
		if err != nil {
			return nil, err
		}
		if err = reread(); err != nil {
			return nil, err
		}
	case "mode":
		want := args[0]
		if info.Mode != want {
			if err = click("mode"); err != nil {
				return nil, err
			}
			if err = reread(); err != nil {
				return nil, err
			}
			if info.Mode != want {
				res.Warnings = append(res.Warnings, "Drill down is still "+info.Mode+": the toggle did not change")
			}
		} else {
			res.Warnings = append(res.Warnings, "Drill down was already "+want)
		}
	case "down":
		var raw []struct {
			Index         int
			Series, Label string
			X, Y          float64
			Hit           bool
		}
		if err = b.pbiCall(sid, fmt.Sprintf("dData(%d)", idx), &raw); err != nil {
			return nil, err
		}
		var pts []PBIDrillPoint
		for _, r := range raw {
			pts = append(pts, PBIDrillPoint{r.Index, r.Series, r.Label, r.X, r.Y, r.Hit})
		}
		p, perr := selectDrillPoint(pts, o, args)
		if perr != nil {
			return nil, perr
		}
		if !p.Hit {
			return nil, fmt.Errorf("data point %q is covered by something else (a tooltip or another visual), so it was not clicked (nothing changed)", p.Label)
		}
		// Right-click the point and choose Drill down: unlike a left click it never selects the
		// point, so no other visual gets filtered, and Drill down mode need not be switched on.
		if err = b.pbiDrillMenu(sid, idx, hx, hy, &p, "down"); err != nil {
			return nil, err
		}
		if err = reread(); err != nil {
			return nil, err
		}
	}
	after := viewOf(info)
	res.After = &after
	res.Visual = info.visual()
	if action != "mode" && before.same(after) {
		res.Warnings = append(res.Warnings, "the visual looks unchanged: the click may not have taken, or there is no further level (check `edgeai screenshot`)")
	}
	res.Warnings = append(res.Warnings, "this changes the view only; nothing is saved to the report")
	res.Next = "`powerbi read` shows the page with the drilled visual; `powerbi drill " + strconv.Itoa(idx) + " up` goes back"
	return res, nil
}

func disabledWhy(key string) string {
	switch key {
	case "up":
		return "already at the top level"
	case "next", "expand":
		return "already at the lowest level"
	}
	return "not available"
}


// errCovered marks a header control that another element covers (nothing was clicked).
var errCovered = errors.New("covered by another element")

// pbiDismissOverlay closes a popup or context menu left open: its transparent backdrop would
// otherwise take every click.
func (b *Client) pbiDismissOverlay(sid string) {
	for i := 0; i < 3; i++ {
		var open bool
		if b.pbiCall(sid, "overlayOpen()", &open) != nil || !open {
			return
		}
		_ = b.PressOn(sid, "Escape")
		b.Tick(sid, 400*time.Millisecond)
	}
}

// pbiDrillMenuLabels are the only context-menu items ever clicked, by exact name. The menu also
// holds Include and Exclude (they filter the page), which are never touched.
var pbiDrillMenuLabels = map[string][]string{
	"up":     {"Drill up"},
	"down":   {"Drill down"},
	"expand": {"Expand to next level", "Expand all down one level"},
	"next":   {"Show next level", "Go to the next level"},
}

// pbiDrillMenu right-clicks a data point (p, or the first one under the pointer when nil) and
// chooses the drill command for action from the menu that opens.
func (b *Client) pbiDrillMenu(sid string, idx int, hx, hy float64, p *PBIDrillPoint, action string) error {
	x, y := hx, hy
	if p != nil {
		x, y = p.X, p.Y
	}
	b.pbiDismissOverlay(sid)
	if err := b.Mouse(sid, x, y, ""); err != nil {
		return err
	}
	b.Tick(sid, 400*time.Millisecond)
	if err := b.Mouse(sid, x, y, "right"); err != nil {
		return err
	}
	var items []struct {
		Text string
		X, Y float64
	}
	for i := 0; i < 10 && len(items) == 0; i++ {
		b.Tick(sid, 300*time.Millisecond)
		if err := b.pbiCall(sid, "menuItems()", &items); err != nil {
			return err
		}
	}
	var texts []string
	for _, it := range items {
		texts = append(texts, it.Text)
		for _, want := range pbiDrillMenuLabels[action] {
			if strings.EqualFold(it.Text, want) {
				if err := b.Mouse(sid, it.X, it.Y, "left"); err != nil {
					return err
				}
				b.Tick(sid, 500*time.Millisecond)
				b.pbiDismissOverlay(sid)
				return nil
			}
		}
	}
	b.pbiDismissOverlay(sid)
	if len(items) == 0 {
		return errors.New("the data point's right-click menu did not open (check `edgeai screenshot`); nothing was changed")
	}
	return fmt.Errorf("the right-click menu has no %q (it offers: %s), so nothing was changed. The visual may be at its top or lowest level", strings.Join(pbiDrillMenuLabels[action], "/"), strings.Join(texts, ", "))
}
