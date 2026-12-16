package powerbi

// Lineage of the semantic model: the Lineage dropdown of the Model view's Home ribbon.
//
//	Item lineage       a dialog with the model in the middle, the items that use it (reports) to its right
//	                   and what feeds it to its left. Closed with Cancel.
//	Workspace lineage  the workspace's lineage page (this tab navigates to /groups/<ws>/lineage): the
//	                   data sources (Snowflake, Excel on SharePoint, ...) and the semantic models, with
//	                   the arrows between them. The tab is sent back afterwards.
//
// Both are read only. The nodes are cards in an SVG (all of them are in the DOM) and the arrows are
// paths without ids, so an arrow is tied to its two cards by where its ends are. Nothing is clicked in
// the lineage view itself: not the card actions, not "Notify contacts".

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// PBILineageNode is one card of the lineage view.
type PBILineageNode struct {
	Key       string `json:"key"`            // the card's id: an item's UUID, or the page's own id of a data source
	Name      string `json:"name"`           // item name, or the connection of a data source
	Type      string `json:"type"`           // Report, Semantic model, Snowflake, Excel workbook, ...
	Kind      string `json:"kind"`           // item | datasource
	Selected  bool   `json:"selected,omitempty"` // the model the view was opened from
	Workspace string `json:"workspace,omitempty"`
	Refreshed string `json:"refreshed,omitempty"`
	Role      string `json:"role,omitempty"` // "Source. Sends data to X", "Final destination. Receives data from 4 sources: ..."
}

// PBILineageEdge is an arrow: data flows from From to To (card names).
type PBILineageEdge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	FromKey string `json:"fromKey"` // the cards' keys: two cards can have the same name
	ToKey   string `json:"toKey"`
}

// PBILineage is what PowerBILineage returns.
type PBILineage struct {
	Scope     string           `json:"scope"` // item | workspace
	Model     string           `json:"model"`
	ModelID   string           `json:"modelId,omitempty"`
	Workspace string           `json:"workspace,omitempty"` // workspace scope: its name
	Nodes     []PBILineageNode `json:"nodes"`
	Edges     []PBILineageEdge `json:"edges"`
	Warnings  []string         `json:"warnings,omitempty"`
}

// ---- pure helpers (tested) ---------------------------------------------------------------------

// buildLineageNode turns the text lines of a card into a node. An item card reads
// name / type / (workspace) / (Refreshed: ...) / (role); a data source card type / connection / role.
func buildLineageNode(id, kind, aria string, main bool, lines []string) PBILineageNode {
	n := PBILineageNode{Key: strings.TrimPrefix(id, "NodeContainer"), Kind: kind, Selected: main, Name: aria}
	rest := lines
	if kind == "datasource" {
		if len(lines) > 0 {
			n.Type = lines[0]
		}
		if len(lines) > 1 {
			n.Name = lines[1]
			rest = lines[2:]
		} else {
			rest = nil
		}
	} else {
		if len(lines) > 0 && n.Name == "" {
			n.Name = lines[0]
		}
		if len(lines) > 1 {
			n.Type = lines[1]
			rest = lines[2:]
		} else {
			rest = nil
		}
	}
	for _, l := range rest {
		switch low := strings.ToLower(l); {
		case strings.HasPrefix(low, "refreshed:"):
			n.Refreshed = strings.TrimSpace(l[len("refreshed:"):])
		case strings.Contains(low, "data from") || strings.Contains(low, "data to") || strings.HasPrefix(low, "source.") ||
			strings.HasPrefix(low, "final destination"):
			n.Role = l
		case n.Workspace == "" && kind == "item":
			n.Workspace = l
		}
	}
	return n
}

// lineageOrder sorts data sources first, then the items by name.
func lineageOrder(nodes []PBILineageNode) {
	sort.SliceStable(nodes, func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		if a.Kind != b.Kind {
			return a.Kind == "datasource"
		}
		if a.Selected != b.Selected {
			return a.Selected
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
}

func (l *PBILineage) Transcript() string {
	var sb strings.Builder
	if l.Scope == "workspace" {
		fmt.Fprintf(&sb, "Workspace lineage of %s (opened from semantic model %s)\n", orDash(l.Workspace), l.Model)
	} else {
		fmt.Fprintf(&sb, "Item lineage of semantic model %s\n", l.Model)
	}
	to := map[string][]string{}
	from := map[string][]string{}
	for _, e := range l.Edges {
		to[e.FromKey] = append(to[e.FromKey], e.To)
		from[e.ToKey] = append(from[e.ToKey], e.From)
	}
	fmt.Fprintf(&sb, "%d card(s), %d arrow(s); data flows left to right\n", len(l.Nodes), len(l.Edges))
	for _, n := range l.Nodes {
		mark := ""
		if n.Selected {
			mark = "  <- this model"
		}
		extra := ""
		if n.Workspace != "" {
			extra += "  [" + n.Workspace + "]"
		}
		if n.Refreshed != "" {
			extra += "  refreshed " + n.Refreshed
		}
		fmt.Fprintf(&sb, "\n%s  (%s)%s%s\n", n.Name, orDash(n.Type), extra, mark)
		if len(from[n.Key]) > 0 {
			fmt.Fprintf(&sb, "  from  %s\n", strings.Join(from[n.Key], "; "))
		}
		if len(to[n.Key]) > 0 {
			fmt.Fprintf(&sb, "  to    %s\n", strings.Join(to[n.Key], "; "))
		}
		if n.Role != "" && len(from[n.Key])+len(to[n.Key]) == 0 {
			fmt.Fprintf(&sb, "  %s\n", n.Role)
		}
	}
	for _, w := range l.Warnings {
		sb.WriteString("\nNote: " + w)
	}
	return strings.TrimRight(sb.String(), "\n")
}

// ---- in-page helper ----------------------------------------------------------------------------

// pbiLineageLib locates the Lineage dropdown and reads the cards and arrows of a lineage view.
// It clicks nothing; Go clicks at the points it returns.
const pbiLineageLib = `(() => {
  const clean = s => (s || '').replace(/[  \t]+/g, ' ').replace(/ ?\n ?/g, '\n').replace(/\n{2,}/g, '\n').trim();
  const flat = s => clean(s).replace(/\n/g, ' ');
  const frame = () => [...document.querySelectorAll('iframe')].find(f => /extensionName=modeling/.test(f.src) && /__iframeType=page/.test(f.src));
  const docs = () => {
    const r = [{ doc: document, ox: 0, oy: 0 }], f = frame();
    try { if (f && f.contentDocument) { const b = f.getBoundingClientRect(); r.unshift({ doc: f.contentDocument, ox: b.x, oy: b.y }); } } catch (e) {}
    return r;
  };
  const shown = e => {
    const r = e.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return false;
    const cs = e.ownerDocument.defaultView.getComputedStyle(e);
    return cs.visibility !== 'hidden' && cs.display !== 'none';
  };
  const centre = (e, d) => { const r = e.getBoundingClientRect(); return { x: Math.round(r.x + r.width / 2 + d.ox), y: Math.round(r.y + r.height / 2 + d.oy) }; };

  // The chevron of the Lineage split button (its popup button).
  function lineageBtn() {
    for (const d of docs()) {
      const b = [...d.doc.querySelectorAll('#lineageViewSplit button[aria-haspopup],[id*=ineageViewSplit] button[aria-haspopup]')].find(shown);
      if (b) return Object.assign({ found: true }, centre(b, d));
    }
    return { found: false };
  }
  // An item of the open dropdown by its text.
  function lineageItem(label) {
    for (const d of docs()) {
      const its = [...d.doc.querySelectorAll('[role=menuitem]')].filter(shown);
      const it = its.find(e => flat(e.innerText) === label) || its.find(e => flat(e.innerText).startsWith(label));
      if (it) {
        const dis = it.getAttribute('aria-disabled') === 'true' || it.hasAttribute('disabled') || /disabled/i.test(String(it.className));
        return Object.assign({ found: true, disabled: dis }, centre(it, d));
      }
    }
    return { found: false };
  }

  // The cards and the arrows. An arrow runs from its first point to its last: each end is tied to the nearest card.
  function lineageRead() {
    for (const d of docs()) {
      const ns = [...d.doc.querySelectorAll('.nodeContainer[role=treeitem]')].filter(shown);
      if (!ns.length) continue;
      const rects = ns.map(n => n.getBoundingClientRect());
      const nodes = ns.map(n => ({
        id: n.id, aria: n.getAttribute('aria-label') || '', main: /mainNode|highlightSelectedNode/.test(String(n.className)),
        kind: /datasourceNodeContainer/.test(String(n.className)) ? 'datasource' : 'item',
        lines: clean(n.innerText).split('\n').map(s => s.trim()).filter(Boolean) }));
      const near = (x, y) => {
        let best = -1, bd = 1e9;
        rects.forEach((r, i) => {
          const dx = Math.max(r.left - x, 0, x - r.right), dy = Math.max(r.top - y, 0, y - r.bottom), dd = Math.hypot(dx, dy);
          if (dd < bd) { bd = dd; best = i; }
        });
        return bd <= 40 ? best : -1;
      };
      const edges = [];
      for (const p of d.doc.querySelectorAll('g.edge path, [data-testid=lineage-graph-edges] path')) {
        let L, m;
        try { L = p.getTotalLength(); m = p.getScreenCTM(); } catch (e) { continue; }
        if (!L || !m) continue;
        const at = s => { const q = p.getPointAtLength(s); return { x: m.a * q.x + m.c * q.y + m.e, y: m.b * q.x + m.d * q.y + m.f }; };
        const a = at(0), b = at(L), i = near(a.x, a.y), j = near(b.x, b.y);
        if (i >= 0 && j >= 0 && i !== j && !edges.some(e => e[0] === i && e[1] === j)) edges.push([i, j]);
      }
      return { found: true, title: d.doc.title, nodes, edges };
    }
    return { found: false };
  }
  return { lineageBtn, lineageItem, lineageRead };
})()`

// ---- driving the page ----------------------------------------------------------------------------

type lineagePt struct {
	Found, Disabled bool
	X, Y            float64
}

func (b *Client) lineageCall(sid, call string, out any) error {
	return b.EvalIn(sid, "("+pbiLineageLib+")."+call, out)
}

// pbiLineageItem opens the Lineage dropdown and locates one of its items.
func (b *Client) pbiLineageItem(sid, label string) (it lineagePt, err error) {
	if err = b.lineageCall(sid, "lineageItem("+browser.JSArg(label)+")", &it); err != nil || it.Found {
		return
	}
	var btn lineagePt
	if err = b.lineageCall(sid, "lineageBtn()", &btn); err != nil {
		return
	}
	if !btn.Found {
		err = errors.New("the Lineage button was not found in the Model view's Home ribbon (check `edgeai screenshot`)")
		return
	}
	if err = b.Mouse(sid, btn.X, btn.Y, "left"); err != nil {
		return
	}
	for i := 0; i < 10 && !it.Found; i++ {
		b.Tick(sid, 300*time.Millisecond)
		if err = b.lineageCall(sid, "lineageItem("+browser.JSArg(label)+")", &it); err != nil {
			return
		}
	}
	if !it.Found {
		err = fmt.Errorf("the Lineage dropdown has no %q item (check `edgeai screenshot`)", label)
	}
	return
}

type lineageRaw struct {
	Found bool
	Title string
	Nodes []struct {
		ID, Aria, Kind string
		Main           bool
		Lines          []string
	}
	Edges [][2]int
}

// PowerBILineage reads the item lineage (scope "item", the default) or the workspace lineage
// (scope "workspace") of the semantic model.
func (b *Client) PowerBILineage(o PBIOpts, scope string) (*PBILineage, error) {
	label := "Item lineage"
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", "item":
		scope = "item"
	case "workspace":
		label = "Workspace lineage"
	default:
		return nil, fmt.Errorf("powerbi lineage: scope %q is not item or workspace", scope)
	}
	res := &PBILineage{Scope: scope, Nodes: []PBILineageNode{}, Edges: []PBILineageEdge{}}
	warns, err := b.pbiWithModelTab(o, func(sid string) error {
		res.Model, res.ModelID = b.refreshModelInfo(sid)
		urlBefore := ""
		var st pbiState
		if b.pbiCall(sid, "state()", &st) == nil {
			urlBefore = st.URL
		}
		it, err := b.pbiLineageItem(sid, label)
		if err != nil {
			return err
		}
		if it.Disabled {
			return fmt.Errorf("%s is disabled for you on this model", label)
		}
		if err := b.Mouse(sid, it.X, it.Y, "left"); err != nil {
			return err
		}
		// Wait until the cards are there and their number stops changing.
		var raw, prev lineageRaw
		for end := time.Now().Add(45 * time.Second); time.Now().Before(end); b.Tick(sid, 800*time.Millisecond) {
			raw = lineageRaw{}
			if err := b.lineageCall(sid, "lineageRead()", &raw); err != nil {
				if scope == "workspace" { // the page is navigating
					continue
				}
				return err
			}
			if raw.Found && len(raw.Nodes) > 0 && len(raw.Nodes) == len(prev.Nodes) && len(raw.Edges) == len(prev.Edges) {
				break
			}
			prev = raw
		}
		defer func() { // leave the tab as it was
			if scope == "item" {
				b.closeDialog(sid)
				return
			}
			var now pbiState
			if b.pbiCall(sid, "state()", &now) == nil && now.URL != urlBefore {
				_ = b.EvalIn(sid, "history.back()", nil)
				res.Warnings = append(res.Warnings, "the Model view tab went to the workspace lineage page and was sent back")
			}
		}()
		if !raw.Found || len(raw.Nodes) == 0 {
			return fmt.Errorf("%s showed no cards in 45s (check `edgeai screenshot`)", label)
		}
		if scope == "workspace" {
			res.Workspace = strings.TrimSuffix(strings.TrimSuffix(raw.Title, " — Power BI"), " - Workspace")
		}
		built := make([]PBILineageNode, len(raw.Nodes))
		for i, n := range raw.Nodes {
			built[i] = buildLineageNode(n.ID, n.Kind, n.Aria, n.Main, n.Lines)
			res.Nodes = append(res.Nodes, built[i])
		}
		for _, e := range raw.Edges {
			if e[0] >= 0 && e[1] >= 0 && e[0] < len(built) && e[1] < len(built) {
				a, c := built[e[0]], built[e[1]]
				res.Edges = append(res.Edges, PBILineageEdge{From: a.Name, To: c.Name, FromKey: a.Key, ToKey: c.Key})
			}
		}
		if len(res.Edges) == 0 && len(res.Nodes) > 1 {
			res.Warnings = append(res.Warnings, "the arrows could not be tied to their cards; only the cards (and their role text) are listed")
		}
		lineageOrder(res.Nodes)
		return nil
	})
	res.Warnings = append(res.Warnings, warns...)
	if err != nil {
		return res, err
	}
	return res, nil
}
