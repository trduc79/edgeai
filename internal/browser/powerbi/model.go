package powerbi

// Power BI semantic model: the tables, columns, measures, hierarchies and
// relationships ("linkages") of the model behind a report.
//
// How: the Home ribbon of a report in Editing has "View semantic model", which
// opens the model's web Model view in a new tab (/groups/<ws>/modeling/<id>/
// modelView, read-only: it says "Viewing mode, changes will not be saved"). That
// page is an iframe of app.powerbi.com itself, so its DOM is read from the
// outer page. The Data pane there is a tree of tables with their columns,
// measures and hierarchies; each relationship is a line of the diagram, and
// selecting one (a real click on the line) fills the Properties pane with its
// two ends, cardinality, filter direction and active flag. Nothing is edited:
// the Apply changes button is never touched. A model tab that is already open
// (from a bookmark, or from `powerbi open`) is read as it is.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// PBIModelColumn is one column of a model table.
type PBIModelColumn struct {
	Name       string `json:"name"`
	Calculated bool   `json:"calculated,omitempty"` // a DAX calculated column
	Key        bool   `json:"key,omitempty"`        // marked as the row identifier ("Identify Field")
}

// PBIModelHierarchy is a hierarchy of a table, top level first.
type PBIModelHierarchy struct {
	Name   string   `json:"name"`
	Levels []string `json:"levels,omitempty"`
}

// PBIModelTable is one table of the model.
type PBIModelTable struct {
	Name        string              `json:"name"`
	Calculated  bool                `json:"calculated,omitempty"` // a DAX calculated table
	Columns     []PBIModelColumn    `json:"columns"`
	Measures    []string            `json:"measures,omitempty"`
	Hierarchies []PBIModelHierarchy `json:"hierarchies,omitempty"`
}

// PBIRelEnd is one end of a relationship.
type PBIRelEnd struct {
	Table  string `json:"table"`
	Column string `json:"column"`
}

// PBIRelationship links two tables. From is the many side of a Many to one
// relationship (the fact table), To the one side (the dimension).
type PBIRelationship struct {
	From        PBIRelEnd `json:"from"`
	To          PBIRelEnd `json:"to"`
	Cardinality string    `json:"cardinality"` // Many to one (*:1), One to one (1:1), ...
	Active      bool      `json:"active"`
	CrossFilter string    `json:"crossFilter,omitempty"` // Single | Both
}

// PBIModel is what PowerBIModel returns.
type PBIModel struct {
	Model         string            `json:"model"`
	URL           string            `json:"url,omitempty"`
	ModelID       string            `json:"modelId,omitempty"`
	CachedAt      string            `json:"cachedAt,omitempty"` // set when this came from the cache
	Tables        []PBIModelTable   `json:"tables"`
	Relationships []PBIRelationship `json:"relationships"`
	Warnings      []string          `json:"warnings,omitempty"`
}

// Transcript renders the model as readable text.
func (m *PBIModel) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Semantic model: %s\n", m.Model)
	if m.CachedAt != "" {
		fmt.Fprintf(&sb, "(from the cache, read %s: add --refresh to read it again)\n", m.CachedAt)
	}
	fmt.Fprintf(&sb, "%d tables, %d relationships\n", len(m.Tables), len(m.Relationships))
	sb.WriteString("\nRelationships (from -> to; for Many to one, from is the many side):\n")
	if len(m.Relationships) == 0 {
		sb.WriteString("  (none read)\n")
	}
	for _, r := range m.Relationships {
		flags := ""
		if !r.Active {
			flags += "  [inactive]"
		}
		if r.CrossFilter != "" {
			flags += "  filter: " + r.CrossFilter
		}
		fmt.Fprintf(&sb, "  '%s'[%s]  ->  '%s'[%s]   %s%s\n", r.From.Table, r.From.Column, r.To.Table, r.To.Column, r.Cardinality, flags)
	}
	sb.WriteString("\nTables:\n")
	for _, t := range m.Tables {
		kind := ""
		if t.Calculated {
			kind = "  [calculated table]"
		}
		fmt.Fprintf(&sb, "\n%s%s  (%d columns, %d measures)\n", t.Name, kind, len(t.Columns), len(t.Measures))
		var cols, calc []string
		for _, c := range t.Columns {
			name := c.Name
			if c.Key {
				name += " (key)"
			}
			if c.Calculated {
				calc = append(calc, name)
			} else {
				cols = append(cols, name)
			}
		}
		if len(cols) > 0 {
			fmt.Fprintf(&sb, "  columns     %s\n", strings.Join(cols, ", "))
		}
		if len(calc) > 0 {
			fmt.Fprintf(&sb, "  calculated  %s\n", strings.Join(calc, ", "))
		}
		if len(t.Measures) > 0 {
			fmt.Fprintf(&sb, "  measures    %s\n", strings.Join(t.Measures, ", "))
		}
		for _, h := range t.Hierarchies {
			fmt.Fprintf(&sb, "  hierarchy   %s", h.Name)
			if len(h.Levels) > 0 {
				sb.WriteString(": " + strings.Join(h.Levels, " > "))
			}
			sb.WriteString("\n")
		}
	}
	for _, w := range m.Warnings {
		sb.WriteString("\nNote: " + w + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// parseRelProps reads the lines of the Properties pane of a selected
// relationship: Table, Column, Cardinality, Table, Column, "Make this
// relationship active", Yes/No, "Cross-filter direction", Single/Both.
func parseRelProps(lines []string) (r PBIRelationship, ok bool) {
	next := func(i int) string {
		if i+1 < len(lines) {
			return lines[i+1]
		}
		return ""
	}
	tables, cols := 0, 0
	for i, l := range lines {
		switch {
		case l == "Table":
			if tables == 0 {
				r.From.Table = next(i)
			} else if tables == 1 {
				r.To.Table = next(i)
			}
			tables++
		case l == "Column":
			if cols == 0 {
				r.From.Column = next(i)
			} else if cols == 1 {
				r.To.Column = next(i)
			}
			cols++
		case l == "Cardinality":
			r.Cardinality = next(i)
			if strings.Contains(r.Cardinality, "Many-Many") { // the pane shows a warning sentence instead of the value
				r.Cardinality = "Many to many (*:*)"
			}
		case strings.HasPrefix(l, "Make this relationship active"):
			r.Active = !strings.EqualFold(next(i), "No")
		case l == "Cross-filter direction":
			r.CrossFilter = next(i)
		}
	}
	ok = tables >= 2 && cols >= 2 && r.From.Table != "" && r.To.Table != ""
	return
}

// buildTable turns the Data pane nodes under a table (document order) into a table.
// Names come from the node ids ("column_DATE_KEY"): the labels carry a type prefix
// ("Table X", "Calculated Table X", "Measure Field X", "Identify Field X").
func buildTable(n pbiTreeNode, kids []pbiTreeNode) PBIModelTable {
	t := PBIModelTable{Name: strings.TrimPrefix(n.ID, "table_"), Columns: []PBIModelColumn{},
		Calculated: strings.HasPrefix(strings.TrimSpace(n.Label), "Calculated Table") || strings.Contains(n.Icon, "brackets")}
	for _, k := range kids {
		switch {
		case strings.HasPrefix(k.ID, "hierarchy_level_"):
			if i := len(t.Hierarchies); i > 0 {
				t.Hierarchies[i-1].Levels = append(t.Hierarchies[i-1].Levels, strings.TrimPrefix(k.ID, "hierarchy_level_"))
			}
		case strings.HasPrefix(k.ID, "hierarchy_"):
			t.Hierarchies = append(t.Hierarchies, PBIModelHierarchy{Name: strings.TrimPrefix(k.ID, "hierarchy_")})
		case strings.HasPrefix(k.ID, "measure_"):
			t.Measures = append(t.Measures, strings.TrimPrefix(k.ID, "measure_"))
		case strings.HasPrefix(k.ID, "column_"):
			t.Columns = append(t.Columns, PBIModelColumn{Name: strings.TrimPrefix(k.ID, "column_"),
				Calculated: strings.Contains(k.Icon, "brackets"), Key: strings.HasPrefix(strings.TrimSpace(k.Label), "Identify Field")})
		}
	}
	return t
}

type pbiTreeNode struct {
	ID       string
	Level    int
	Label    string
	Icon     string
	Expanded string
}

func (b *Client) pbiModelCall(sid, call string, out any) error {
	return b.EvalIn(sid, "("+pbiModelLib+")."+call, out)
}

// PowerBIModel reads the semantic model behind the report in the tab (or the
// model's own Model view tab).
func (b *Client) PowerBIModel(o PBIOpts) (res *PBIModel, err error) {
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	var warns []string
	var modelTab string // the tab opened here for the model (closed afterwards)
	modelID := ModelID(st.URL)
	reportID := ReportID(st.URL)
	if modelID == "" {
		// A report: a model read before is found through the report's id, with no clicking at all.
		if !o.Refresh && reportID != "" {
			var link struct{ ModelID string }
			if _, ok := cacheGet("link", reportID, &link); ok {
				if m := loadCachedModel(link.ModelID); m != nil {
					return m, nil
				}
			}
		}
		msid, mid, w, e := b.pbiOpenModelTab(o, sid)
		warns = append(warns, w...)
		if mid != "" {
			defer func() {
				if _, e := b.CloseTab(mid); e != nil && res != nil {
					res.Warnings = append(res.Warnings, "could not close the model tab "+browser.ShortID(mid)+": "+e.Error())
				}
			}()
		}
		if e != nil {
			return nil, e
		}
		modelTab = browser.ShortID(mid)
		sid = msid
		var ms pbiState
		if b.pbiCall(sid, "state()", &ms) == nil {
			modelID = ModelID(ms.URL)
		}
		if modelID != "" && reportID != "" {
			_ = cachePut("link", reportID, strings.TrimSuffix(strings.TrimSuffix(st.Title, " — Power BI"), " - Report"),
				map[string]string{"modelId": modelID, "workspace": workspaceID(ms.URL)})
		}
	}
	if !o.Refresh && modelID != "" {
		if m := loadCachedModel(modelID); m != nil {
			m.Warnings = append(warns, m.Warnings...)
			return m, nil
		}
	}
	res, err = b.pbiReadModel(sid)
	if res != nil {
		res.ModelID = modelID
		if modelID != "" && len(res.Warnings) == 0 { // only a complete read is worth keeping
			if e := cachePut("model", modelID, res.Model, res); e != nil {
				res.Warnings = append(res.Warnings, "could not save the cache: "+e.Error())
			}
		}
		res.Warnings = append(warns, res.Warnings...)
		if modelTab != "" {
			res.Warnings = append(res.Warnings, "the model was opened in tab "+modelTab+" through View semantic model and that tab is closed again; nothing was changed")
		}
	}
	return res, err
}

func loadCachedModel(modelID string) *PBIModel {
	if modelID == "" {
		return nil
	}
	var m PBIModel
	t, ok := cacheGet("model", modelID, &m)
	if !ok {
		return nil
	}
	m.CachedAt = fmtSaved(t)
	return &m
}

// pbiOpenModelTab clicks "View semantic model" in the Home ribbon of the report
// (switching it to Editing first, which it undoes) and returns the new tab.
func (b *Client) pbiOpenModelTab(o PBIOpts, _ string) (msid, mid string, warns []string, err error) {
	sid, _, m, opened, err := b.pbiEditable(o, "semantic model")
	if err != nil {
		return
	}
	if opened != "" {
		warns = append(warns, "this was an app report (no Edit option there), so its workspace copy was opened in tab "+opened+" and left open")
	}
	switched, err := b.pbiEditing(sid, m)
	defer func() {
		if switched {
			b.pbiViewing(sid, &warns)
		}
	}()
	if err != nil {
		return
	}
	var ok bool
	_ = b.pbiCall(sid, "ribbonTab("+browser.JSArg("Home")+")", &ok)
	b.Tick(sid, 700*time.Millisecond)
	var btn struct {
		Found, Disabled bool
		X, Y            float64
	}
	if err = b.pbiCall(sid, "semModelBtn()", &btn); err != nil {
		return
	}
	if !btn.Found {
		err = errors.New("the View semantic model button was not found in the Home ribbon (this report may not allow it)")
		return
	}
	if btn.Disabled {
		err = errors.New("the View semantic model button is disabled for this report")
		return
	}
	before := map[string]bool{}
	tabs, e := b.Tabs()
	if e != nil {
		err = e
		return
	}
	for _, t := range tabs {
		before[t.TargetID()] = true
	}
	if err = b.Mouse(sid, btn.X, btn.Y, "left"); err != nil {
		return
	}
	// The model opens in a new tab, which may first go through the sign-in redirect.
	var nt *browser.Tab
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end) && nt == nil; b.Tick(sid, 600*time.Millisecond) {
		cur, e := b.Tabs()
		if e != nil {
			err = e
			return
		}
		for i, t := range cur {
			if !before[t.TargetID()] {
				nt = &cur[i]
				break
			}
		}
	}
	if nt == nil {
		err = errors.New("View semantic model did not open a tab in 40s (a prompt may be open; check `edgeai screenshot`)")
		return
	}
	mid = nt.TargetID()
	// pbiTab signs in on the way: it picks the configured (or the profile's) account on
	// Microsoft's "Pick an account" screen and never types credentials.
	if msid, _, _, err = b.pbiTab(PBIOpts{Tab: nt.ID, Email: o.Email}); err != nil {
		return
	}
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); b.Tick(msid, 500*time.Millisecond) {
		var s pbiState
		if b.pbiCall(msid, "state()", &s) == nil && strings.Contains(s.URL, "/modeling/") {
			return
		}
	}
	err = fmt.Errorf("the new tab (%s) did not reach the model view", browser.ShortID(mid))
	return
}

type pbiModelReady struct {
	OK    bool
	Cards int
	Tree  int
	Rels  int
}

type pbiRelItem struct {
	Index    int
	Label    string
	Inactive bool
}

// pbiReadModel reads tables and relationships from a Model view tab.
func (b *Client) pbiReadModel(sid string) (*PBIModel, error) {
	var rd pbiModelReady
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); b.Tick(sid, 700*time.Millisecond) {
		if err := b.pbiModelCall(sid, "ready()", &rd); err != nil {
			return nil, err
		}
		if rd.OK {
			break
		}
	}
	if !rd.OK {
		return nil, errors.New("the Model view did not load in 60s (check `edgeai screenshot`)")
	}
	b.Tick(sid, time.Second)
	var st pbiState
	if err := b.pbiCall(sid, "state()", &st); err != nil {
		return nil, err
	}
	res := &PBIModel{
		Model: strings.TrimSuffix(strings.TrimSuffix(st.Title, " — Power BI"), " - Semantic model"),
		URL:   st.URL, Tables: []PBIModelTable{}, Relationships: []PBIRelationship{},
	}

	// Tables: one at a time, expanded, read and collapsed again (the tree is virtualised).
	var names []pbiTreeNode
	if err := b.pbiModelCall(sid, "listTables()", &names); err != nil {
		return nil, err
	}
	end := time.Now().Add(6 * time.Minute)
	for i, n := range names {
		if time.Now().After(end) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("stopped reading tables after the time limit: %d of %d tables are included (the rest: %s ...). Run it again for the others", i, len(names), strings.TrimPrefix(n.ID, "table_")))
			break
		}
		var tr struct {
			OK   bool
			Icon string
			Kids []pbiTreeNode
		}
		if err := b.pbiModelCall(sid, "readTable("+browser.JSArg(n.ID)+")", &tr); err != nil {
			return nil, err
		}
		if !tr.OK {
			res.Warnings = append(res.Warnings, "table "+strings.TrimPrefix(n.ID, "table_")+" was not found in the Data pane")
			continue
		}
		res.Tables = append(res.Tables, buildTable(n, tr.Kids))
	}

	// Relationships: select each line with a real click and read the Properties pane.
	var rels []pbiRelItem
	if err := b.pbiModelCall(sid, "rels()", &rels); err != nil {
		return nil, err
	}
	rend := time.Now().Add(4 * time.Minute)
	for i, rl := range rels {
		if time.Now().After(rend) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("stopped reading relationships after the time limit: %d of %d are included. Run it again", i, len(rels)))
			break
		}
		var pt struct {
			OK   bool
			X, Y float64
		}
		if err := b.pbiModelCall(sid, fmt.Sprintf("relReveal(%d)", rl.Index), &pt); err != nil {
			return nil, err
		}
		if !pt.OK {
			res.Warnings = append(res.Warnings, "relationship "+rl.Label+": its line could not be reached in the diagram; ends unknown")
			continue
		}
		if err := b.Mouse(sid, pt.X, pt.Y, "left"); err != nil {
			return nil, err
		}
		var got PBIRelationship
		okp := false
		for k := 0; k < 8 && !okp; k++ {
			b.Tick(sid, 350*time.Millisecond)
			var lines []string
			if err := b.pbiModelCall(sid, "relProps()", &lines); err != nil {
				return nil, err
			}
			got, okp = parseRelProps(lines)
			// the pane must show the relationship that was clicked, not the previous one
			if okp && !strings.Contains(rl.Label, got.From.Table) {
				okp = false
			}
		}
		if !okp {
			res.Warnings = append(res.Warnings, "relationship "+rl.Label+": the Properties pane did not show it; ends unknown")
			continue
		}
		if rl.Inactive {
			got.Active = false
		}
		res.Relationships = append(res.Relationships, got)
	}
	return res, nil
}

// pbiModelLib is the in-page helper for the Model view. The model editor lives in
// an iframe of the same origin, so it reaches into that document. It only reads
// and scrolls; Go does the (trusted) click that selects a relationship.
const pbiModelLib = `(() => {
  const clean = s => (s || '').replace(/[ \s]+/g, ' ').trim();
  const sleep = ms => new Promise(r => setTimeout(r, ms));
  const frame = () => [...document.querySelectorAll('iframe')].find(f => /extensionName=modeling/.test(f.src) && /__iframeType=page/.test(f.src));
  const D = () => { const f = frame(); try { return f && f.contentDocument; } catch (e) { return null; } };
  const shown = e => e.getBoundingClientRect().width > 0;

  // ---- Data pane: tables > columns, measures, hierarchies -------------------
  const nodeEls = () => { const d = D(); return d ? [...d.querySelectorAll('cdk-tree-node')].filter(shown) : []; };
  const viewport = () => { const d = D(); return d ? [...d.querySelectorAll('cdk-virtual-scroll-viewport')].filter(shown)[0] || null : null; };
  const info = n => {
    const p = n.querySelector('pbi-tree-node'), u = n.querySelector('.icon use');
    return { id: p ? p.getAttribute('data-unique-id') || '' : '', level: +n.getAttribute('aria-level') || 1,
      label: clean(n.getAttribute('aria-label')), icon: u ? (u.getAttribute('href') || '').replace('#', '') : '',
      expanded: n.getAttribute('aria-expanded') || '' };
  };
  const toggle = n => { const b = n.querySelector('[data-testid=data-expand-collapse]'); if (b) b.click(); return !!b; };

  function ready() {
    const d = D();
    if (!d) return { ok: false };
    const cards = d.querySelectorAll('.mdc-table-name').length, tree = nodeEls().length, rels = d.querySelectorAll('g.relationship-element').length;
    return { ok: cards > 0 && tree > 0, cards, tree, rels };
  }

  // Every table of the Data pane (scrolls through it: only the rows in view are in the DOM).
  async function listTables() {
    const vp = viewport(), seen = [], ids = new Set();
    if (vp) { vp.scrollTop = 0; await sleep(150); }
    for (let i = 0; i < 300; i++) {
      nodeEls().map(info).forEach(o => { if (o.level === 1 && o.id && !ids.has(o.id)) { ids.add(o.id); seen.push(o); } });
      if (!vp) break;
      const before = vp.scrollTop;
      vp.scrollTop += Math.max(80, vp.clientHeight - 40);
      await sleep(100);
      if (vp.scrollTop === before) break;
    }
    if (vp) vp.scrollTop = 0;
    return seen;
  }

  // Expand one table, read the nodes under it (scrolling), collapse it again.
  async function readTable(id) {
    const vp = viewport();
    const find = () => nodeEls().find(n => info(n).id === id);
    let t = find();
    if (!t && vp) {
      vp.scrollTop = 0; await sleep(120);
      for (let i = 0; i < 300 && !t; i++) {
        const before = vp.scrollTop;
        vp.scrollTop += Math.max(80, vp.clientHeight - 40); await sleep(100);
        t = find();
        if (vp.scrollTop === before) break;
      }
    }
    if (!t) return { ok: false };
    t.scrollIntoView({ block: 'start' }); await sleep(100);
    t = find() || t;
    const icon = info(t).icon;
    if (info(t).expanded !== 'true') { toggle(t); await sleep(450); }
    const kids = [], seen = new Set();
    let opened = 0;
    for (let i = 0; i < 200; i++) {
      const els = nodeEls(), idx = els.findIndex(n => info(n).id === id);
      // A collapsed hierarchy hides its levels: open it first.
      const from = idx >= 0 ? idx + 1 : 0, stop = els.findIndex((n, j) => j >= from && info(n).level === 1);
      const hc = els.slice(from, stop < 0 ? els.length : stop).find(n => { const o = info(n); return /^hierarchy_/.test(o.id) && !/^hierarchy_level_/.test(o.id) && o.expanded === 'false'; });
      if (hc && opened++ < 20) { toggle(hc); await sleep(250); continue; }
      let done = false;
      for (let j = idx >= 0 ? idx + 1 : 0; j < els.length; j++) {
        const o = info(els[j]);
        if (o.level === 1) { done = true; break; }
        if (!seen.has(o.id)) { seen.add(o.id); kids.push(o); }
      }
      if (done || !vp) break;
      const before = vp.scrollTop;
      vp.scrollTop += Math.max(80, vp.clientHeight - 60); await sleep(120);
      if (vp.scrollTop === before) break;
    }
    const t2 = find();
    if (t2 && info(t2).expanded === 'true') { toggle(t2); await sleep(150); }
    return { ok: true, icon, kids };
  }

  // ---- diagram: relationship lines -------------------------------------------
  const relEls = () => { const d = D(); return d ? [...d.querySelectorAll('g.relationship-element')] : []; };
  function rels() {
    return relEls().map((g, i) => ({ index: i, label: g.getAttribute('aria-label') || '', inactive: !!g.querySelector('.mdc-inactive-rel') }));
  }
  const scroller = el => {
    for (let p = el.parentElement; p; p = p.parentElement) {
      const cs = p.ownerDocument.defaultView.getComputedStyle(p);
      if ((p.scrollHeight > p.clientHeight + 4 || p.scrollWidth > p.clientWidth + 4) && /(auto|scroll)/.test(cs.overflowX + cs.overflowY)) return p;
    }
    return null;
  };
  // A point on the line that is inside the diagram viewport and not covered by a card, in
  // page coordinates. Scrolls the diagram towards the line when there is none.
  async function relReveal(i) {
    const d = D(), f = frame(), g = relEls()[i];
    if (!g) return { ok: false };
    const p = g.querySelector('path.mdc-rel-line'), sc = scroller(g);
    if (!p) return { ok: false };
    const fr = f.getBoundingClientRect();
    const at = s => { const L = p.getTotalLength(), pt = p.getPointAtLength(L * s), m = p.getScreenCTM(); return { x: m.a * pt.x + m.c * pt.y + m.e, y: m.b * pt.x + m.d * pt.y + m.f }; };
    const pick = () => {
      const R = sc ? sc.getBoundingClientRect() : { left: 0, top: 0, right: fr.width, bottom: fr.height };
      for (let s = 0.04; s <= 0.96; s += 0.02) {
        const q = at(s);
        if (q.x < R.left + 10 || q.x > R.right - 24 || q.y < R.top + 10 || q.y > R.bottom - 24) continue;
        const t = d.elementFromPoint(q.x, q.y);
        if (t && g.contains(t)) return { ok: true, x: Math.round(q.x + fr.x), y: Math.round(q.y + fr.y) };
      }
      return null;
    };
    let r = pick();
    for (const s of [0.5, 0.15, 0.85, 0.3, 0.7]) {
      if (r || !sc) break;
      const R = sc.getBoundingClientRect(), q = at(s);
      sc.scrollLeft += q.x - (R.left + R.width / 2);
      sc.scrollTop += q.y - (R.top + R.height / 2);
      await sleep(250);
      r = pick();
    }
    return r || { ok: false };
  }

  // The lines of the Properties pane of the selected relationship.
  function relProps() {
    const d = D();
    if (!d) return [];
    const h = [...d.querySelectorAll('*')].find(e => e.children.length < 3 && clean(e.innerText) === 'Cross-filter direction');
    if (!h) return [];
    let p = h;
    for (let i = 0; i < 8 && p.parentElement; i++) { p = p.parentElement; if (/Cardinality/.test(p.innerText)) break; }
    return p.innerText.split('\n').map(clean).filter(Boolean);
  }

  // ---- measures: select each one in the Data pane; the formula bar shows its DAX --------------
  // The formula bar is a Monaco editor (read-only in Viewing mode): its text model holds the whole
  // expression, line breaks included, even when the bar shows only the first line.
  async function daxOf(el, name) {
    const w = frame().contentWindow;
    const val = () => {
      try {
        const m = w.monaco.editor.getModels().find(m => { const v = m.getValue(); return v.startsWith(name) && /^\s*=/.test(v.slice(name.length)); });
        return m ? m.getValue() : null;
      } catch (e) { return null; }
    };
    const pn = el.querySelector('pbi-tree-node');
    if (!pn) return null;
    pn.click();
    for (let i = 0; i < 40; i++) {
      await sleep(100);
      const v = val();
      if (v !== null) return v.slice(name.length).replace(/^\s*=\s*/, '').replace(/\s+$/, '');
    }
    return null;
  }

  // The DAX of the given measures (ids measure_<name>) of one table (id table_<name>).
  async function readDax(id, wanted) {
    const vp = viewport(), want = new Set(wanted), got = {};
    const find = () => nodeEls().find(n => info(n).id === id);
    let t = find();
    if (!t && vp) {
      vp.scrollTop = 0; await sleep(120);
      for (let i = 0; i < 300 && !t; i++) {
        const before = vp.scrollTop;
        vp.scrollTop += Math.max(80, vp.clientHeight - 40); await sleep(100);
        t = find();
        if (vp.scrollTop === before) break;
      }
    }
    if (!t) return { ok: false, dax: got };
    t.scrollIntoView({ block: 'start' }); await sleep(100);
    t = find() || t;
    if (info(t).expanded !== 'true') { toggle(t); await sleep(450); }
    for (let i = 0; i < 200 && Object.keys(got).length < want.size; i++) {
      const els = nodeEls(), idx = els.findIndex(n => info(n).id === id);
      let done = false;
      for (let j = idx >= 0 ? idx + 1 : 0; j < els.length; j++) {
        const o = info(els[j]);
        if (o.level === 1) { done = true; break; }
        if (want.has(o.id) && !(o.id in got)) { const v = await daxOf(els[j], o.id.slice('measure_'.length)); if (v !== null) got[o.id] = v; else got[o.id] = null; }
      }
      if (done || !vp || Object.keys(got).length >= want.size) break;
      const before = vp.scrollTop;
      vp.scrollTop += Math.max(80, vp.clientHeight - 60); await sleep(120);
      if (vp.scrollTop === before) break;
    }
    const t2 = find();
    if (t2 && info(t2).expanded === 'true') { toggle(t2); await sleep(150); }
    return { ok: true, dax: got };
  }

  return { ready, listTables, readTable, readDax, rels, relReveal, relProps };
})()`
