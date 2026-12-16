package powerbi

// Refreshing the semantic model's data, and reading its refresh schedule and history.
//
// All three start in the model's Model view (the same page `powerbi model` reads): its Home
// ribbon has a Refresh button with a dropdown holding "Schema and data", "Schema", "Data",
// "Schedule refresh", "Refresh history" and "Create advanced refresh". Only these are used:
//
//	Data              refreshes the model's data (a write: it needs `--yes` / confirm, or it only previews).
//	                  "Schema and data" and "Schema" are never clicked.
//	Schedule refresh  opens the model's refresh settings; they are read, never changed.
//	Refresh history   opens the list of past refreshes; each one's Show link gives its details,
//	                  among them the refresh's request id (a UUID).
//
// A finished refresh never changes, and it has a UUID, so what the history showed for it is
// cached per model (kind "refresh"): the next read opens the details of the new and the running
// refreshes only, not of those it already knows. The schedule changes, so it is never cached.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// PBIRefreshRun is one refresh of the history.
type PBIRefreshRun struct {
	ID      string            `json:"id,omitempty"` // the refresh's request id (UUID)
	Type    string            `json:"type,omitempty"`
	Start   string            `json:"start,omitempty"`
	End     string            `json:"end,omitempty"`
	Status  string            `json:"status,omitempty"`
	Message string            `json:"message,omitempty"`
	Details map[string]string `json:"details,omitempty"` // every "label: value" of the details
	Cached  bool              `json:"cached,omitempty"`  // taken from the cache: its details were not opened
}

// PBIRefreshHistory is what PowerBIRefreshHistory returns.
type PBIRefreshHistory struct {
	Model     string          `json:"model"`
	ModelID   string          `json:"modelId,omitempty"`
	Runs      []PBIRefreshRun `json:"runs"`
	FromCache int             `json:"fromCache"` // runs whose details came from the cache
	Warnings  []string        `json:"warnings,omitempty"`
}

// PBIKV is a labelled value of the schedule settings.
type PBIKV struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// PBIRefreshSchedule is what PowerBIRefreshSchedule returns.
type PBIRefreshSchedule struct {
	Model    string   `json:"model"`
	ModelID  string   `json:"modelId,omitempty"`
	Settings []PBIKV  `json:"settings"`
	Lines    []string `json:"lines"` // the text of the settings section, as shown
	Warnings []string `json:"warnings,omitempty"`
}

// PBIRefreshStart is what PowerBIRefresh returns.
type PBIRefreshStart struct {
	Model     string   `json:"model"`
	ModelID   string   `json:"modelId,omitempty"`
	Available bool     `json:"available"` // the Data item of the Refresh menu is enabled
	Started   bool     `json:"started"`   // Data was clicked (a refresh was requested)
	Notice    []string `json:"notice,omitempty"`
	Menu      []string `json:"menu,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

// ---- text --------------------------------------------------------------------------------

func (r *PBIRefreshStart) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Semantic model: %s\n", r.Model)
	switch {
	case r.Started:
		sb.WriteString("Refresh > Data was clicked: a data refresh of the model was requested.\n")
		for _, n := range r.Notice {
			fmt.Fprintf(&sb, "  Power BI says: %s\n", n)
		}
		sb.WriteString("Follow it with `powerbi refresh history` (the new run shows as In progress).")
	case !r.Available:
		sb.WriteString("Refresh > Data is disabled for you on this model (no refresh permission, or one is already running). Nothing was started.")
	default:
		sb.WriteString("Refresh > Data is available. NOTHING was started: this was a check only.\n")
		sb.WriteString("To refresh the model's data, run again with --yes (MCP: confirm=true) after the owner agrees. Schema is never refreshed.")
	}
	for _, w := range r.Warnings {
		sb.WriteString("\nNote: " + w)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (s *PBIRefreshSchedule) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Refresh schedule of semantic model: %s\n", s.Model)
	if len(s.Settings) > 0 {
		for _, kv := range s.Settings {
			fmt.Fprintf(&sb, "  %-52s %s\n", kv.Label, kv.Value)
		}
	} else {
		sb.WriteString("  (no known setting was recognised; the text of the section follows)\n")
	}
	if len(s.Lines) > 0 {
		sb.WriteString("\nAs shown:\n")
		for _, l := range s.Lines {
			sb.WriteString("  " + l + "\n")
		}
	}
	for _, w := range s.Warnings {
		sb.WriteString("\nNote: " + w)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (h *PBIRefreshHistory) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Refresh history of semantic model: %s\n%d refresh(es)", h.Model, len(h.Runs))
	if h.FromCache > 0 {
		fmt.Fprintf(&sb, ", %d with details from the cache (finished refreshes do not change; --refresh reads them again)", h.FromCache)
	}
	sb.WriteString("\n")
	for _, r := range h.Runs {
		fmt.Fprintf(&sb, "\n%-12s %-22s %s -> %s\n", orDash(r.Status), orDash(r.Type), orDash(r.Start), orDash(r.End))
		if r.ID != "" {
			fmt.Fprintf(&sb, "  id       %s\n", r.ID)
		}
		if r.Message != "" {
			fmt.Fprintf(&sb, "  message  %s\n", strings.ReplaceAll(r.Message, "\n", " "))
		}
	}
	for _, w := range h.Warnings {
		sb.WriteString("\nNote: " + w)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// ---- pure helpers (tested) ----------------------------------------------------------------

var refreshUUID = regexp.MustCompile(`(?i)\b` + uuidRe + `\b`)

// cellMap maps the cells of a history row to the run's fields by the column headers.
func runFromCells(headers, cells []string) PBIRefreshRun {
	var r PBIRefreshRun
	for i, c := range cells {
		if i >= len(headers) {
			break
		}
		c = strings.TrimSpace(c)
		switch h := strings.ToLower(headers[i]); {
		case strings.Contains(h, "type"):
			r.Type = c
		case strings.Contains(h, "start"):
			r.Start = c
		case strings.Contains(h, "end"):
			r.End = c
		case strings.Contains(h, "status"):
			r.Status = c
		case strings.Contains(h, "message"):
			r.Message = c
		}
	}
	return r
}

// rowKey identifies a history row before its id is known.
func (r PBIRefreshRun) rowKey() string {
	return strings.ToLower(strings.Join([]string{r.Type, r.Start, r.End}, "|"))
}

// terminalStatus: the refresh is over, so what is known about it will not change.
func terminalStatus(s string) bool {
	s = strings.ToLower(s)
	for _, w := range []string{"progress", "running", "unknown", "queued", "pending", "refreshing", "not started"} {
		if strings.Contains(s, w) {
			return false
		}
	}
	for _, w := range []string{"complet", "success", "fail", "cancel", "disabled", "error", "timeout", "timed out"} {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

var detailLabels = []string{"type", "status", "start", "end", "message", "error message", "error code", "duration", "request id",
	"activity id", "refresh id", "correlation id", "operation id", "tracking id", "details", "refresh type"}

func isDetailLabel(s string) bool {
	s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), ":"))
	for _, l := range detailLabels {
		if s == l {
			return true
		}
	}
	return false
}

// parseRefreshDetails reads the lines of a refresh's details: "Label: value" lines, or a
// label line followed by its value. The refresh id is the UUID of Request ID (else
// Refresh ID, Activity ID, else the first UUID anywhere).
func parseRefreshDetails(lines []string) (id string, kv map[string]string) {
	kv = map[string]string{}
	for i := 0; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if strings.EqualFold(strings.TrimSuffix(l, ":"), "details") { // the header of the table of steps, not a value
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok && len(k) <= 40 && strings.TrimSpace(v) != "" && !strings.Contains(k, "/") && !strings.Contains(k, "http") {
			if isDetailLabel(k) || !strings.ContainsAny(k, "0123456789") {
				if _, dup := kv[strings.TrimSpace(k)]; !dup {
					kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
				continue
			}
		}
		if isDetailLabel(l) && i+1 < len(lines) && !isDetailLabel(lines[i+1]) {
			k := strings.TrimSuffix(l, ":")
			if _, dup := kv[k]; !dup {
				kv[k] = strings.TrimSpace(lines[i+1])
			}
			i++
		}
	}
	for _, want := range []string{"request id", "refresh id", "activity id", "correlation id", "operation id", "tracking id"} {
		for k, v := range kv {
			if strings.EqualFold(k, want) {
				if m := refreshUUID.FindString(v); m != "" {
					return strings.ToLower(m), kv
				}
			}
		}
	}
	if m := refreshUUID.FindString(strings.Join(lines, "\n")); m != "" {
		id = strings.ToLower(m)
	}
	return id, kv
}

// addedLines are the lines of after that were not in before (counting repeats).
func addedLines(before, after []string) []string {
	have := map[string]int{}
	for _, l := range before {
		have[l]++
	}
	var out []string
	for _, l := range after {
		if have[l] > 0 {
			have[l]--
			continue
		}
		out = append(out, l)
	}
	return out
}

var scheduleLabels = []string{
	"Configure a refresh schedule", "Refresh frequency", "Time zone", "Time", "Add another time",
	"Send refresh failure notification emails to the semantic model owner", "Send refresh failure notification emails to the dataset owner",
	"Send refresh failure notifications to", "Send refresh failure notifications to these contacts", "Last refresh succeeded", "Next refresh",
	"Scheduled refresh", "Days", "Next scheduled refresh",
}

var settingsEnd = map[string]bool{"parameters": true, "gateway and cloud connections": true, "gateway connection": true, "data source credentials": true,
	"endorsement and discovery": true, "endorsement": true, "sensitivity label": true, "request access": true, "q&a": true, "featured q&a": true,
	"query caching": true, "server settings": true, "data connections": true, "applydiscard": true, "large semantic model storage format": true, "large dataset storage format": true, "dataflow": true}

// refreshSection cuts the text of a settings page down to its refresh section.
func refreshSection(lines []string) []string {
	start := -1
	for i, l := range lines {
		if strings.EqualFold(l, "Refresh") || strings.EqualFold(l, "Scheduled refresh") {
			start = i
			break
		}
	}
	if start < 0 {
		for i, l := range lines {
			if strings.Contains(strings.ToLower(l), "refresh") {
				start = i
				break
			}
		}
	}
	if start < 0 {
		return lines
	}
	out := []string{}
	for _, l := range lines[start:] {
		if len(out) > 0 && settingsEnd[strings.ToLower(l)] {
			break
		}
		out = append(out, l)
		if len(out) >= 80 {
			break
		}
	}
	return out
}

// parseSchedule pairs the known setting labels with the lines that follow them.
func parseSchedule(lines []string) []PBIKV {
	label := func(l string) string {
		for _, k := range scheduleLabels {
			if strings.EqualFold(l, k) {
				return k
			}
		}
		return ""
	}
	var out []PBIKV
	for i := 0; i < len(lines); i++ {
		k := label(lines[i])
		if k == "" {
			continue
		}
		var vals []string
		for j := i + 1; j < len(lines) && len(vals) < 4; j++ {
			if label(lines[j]) != "" {
				break
			}
			vals = append(vals, lines[j])
		}
		out = append(out, PBIKV{Label: k, Value: strings.Join(vals, "; ")})
	}
	return out
}

// ---- cache ----------------------------------------------------------------------------------

type refreshCache struct {
	Runs  map[string]PBIRefreshRun `json:"runs"`  // finished refreshes by id
	Index map[string]string        `json:"index"` // history row (type|start|end) -> id
}

func loadRefreshCache(modelID string) *refreshCache {
	c := &refreshCache{Runs: map[string]PBIRefreshRun{}, Index: map[string]string{}}
	if modelID != "" {
		var f refreshCache
		if _, ok := cacheGet("refresh", modelID, &f); ok {
			if f.Runs != nil {
				c.Runs = f.Runs
			}
			if f.Index != nil {
				c.Index = f.Index
			}
		}
	}
	return c
}

// remember keeps a finished run; a running one is never kept.
func (c *refreshCache) remember(r PBIRefreshRun) bool {
	if r.ID == "" || r.End == "" || !terminalStatus(r.Status) {
		return false
	}
	r.Cached = false
	c.Runs[r.ID] = r
	c.Index[r.rowKey()] = r.ID
	return true
}

// lookup returns the cached run of a history row.
func (c *refreshCache) lookup(r PBIRefreshRun) (PBIRefreshRun, bool) {
	id, ok := c.Index[r.rowKey()]
	if !ok {
		return r, false
	}
	got, ok := c.Runs[id]
	if !ok {
		return r, false
	}
	got.Cached = true
	return got, true
}

// ---- in-page helper -------------------------------------------------------------------------

// pbiRefreshLib finds things in the Model view and in what opens from it, and reads text. It
// clicks nothing except expandSection (a collapsed settings section); Go does the clicks, with
// real mouse events, at the points it returns. The Model view is an iframe of the same origin,
// so both documents are searched (the iframe first). Text is matched, not class names, which
// are generated.
const pbiRefreshLib = `(() => {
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
  const linesOf = d => clean(d.body ? d.body.innerText : '').split('\n').map(s => s.trim()).filter(Boolean);
  const allLines = () => docs().flatMap(d => linesOf(d.doc));
  const centre = (e, d) => { const r = e.getBoundingClientRect(); return { x: Math.round(r.x + r.width / 2 + d.ox), y: Math.round(r.y + r.height / 2 + d.oy) }; };

  // Where to click to open the Refresh dropdown, best guess first. Never the main Refresh button:
  // a click on it would refresh, so a point that lands inside it is dropped.
  function refreshBtns() {
    const out = [];
    for (const d of docs()) {
      const doc = d.doc;
      // The ribbon item is a split button (#refreshButtonSplit): its popup button is the chevron.
      const split = doc.querySelector('#refreshButtonSplit,[id*=efreshButtonSplit]');
      if (split) {
        const mb = [...split.querySelectorAll('button[aria-haspopup]')].find(shown);
        if (mb) { const p = centre(mb, d); out.push({ x: p.x, y: p.y, why: 'split-menu-button' }); continue; }
      }
      const lbl =[...doc.querySelectorAll('span,div,button,label,p')].filter(shown)
        .find(e => e.children.length === 0 && flat(e.innerText) === 'Refresh' && e.getBoundingClientRect().top < 220 && e.getBoundingClientRect().width > 4);
      if (!lbl) continue;
      const main = lbl.closest('button,[role=button],[role=menuitem]') || lbl;
      const bad = (x, y) => { const t = doc.elementFromPoint(x - d.ox, y - d.oy); return !t || main.contains(t); };
      const add = (e, why) => { const p = centre(e, d); if (!bad(p.x, p.y)) out.push({ x: p.x, y: p.y, why }); };
      [...doc.querySelectorAll('button,[role=button]')].filter(shown).forEach(e => {
        if (e !== main && !main.contains(e) && !e.contains(main) && (e.hasAttribute('aria-haspopup') || e.hasAttribute('aria-expanded')) &&
            /refresh/i.test((e.getAttribute('aria-label') || '') + ' ' + (e.title || '') + ' ' + (e.innerText || ''))) add(e, 'popup-button');
      });
      let c = main.parentElement;
      for (let i = 0; i < 3 && c; i++, c = c.parentElement) {
        const cr = c.getBoundingClientRect();
        if (cr.width > 130 || cr.height > 150) break;
        const bs = [...c.querySelectorAll('button,[role=button]')].filter(e => shown(e) && e !== main && !main.contains(e) && !e.contains(main) &&
          e.getAttribute('aria-disabled') !== 'true');
        if (bs.length) { bs.forEach(e => add(e, 'sibling-button')); break; }
      }
      const r = lbl.getBoundingClientRect();
      for (const dy of [9, 13, 17]) {
        const x = Math.round(r.x + r.width / 2 + d.ox), y = Math.round(r.bottom + dy + d.oy);
        if (!bad(x, y)) { out.push({ x, y, why: 'under-label' }); break; }
      }
    }
    return out;
  }

  // The open Refresh dropdown: the smallest element that holds both "Schedule refresh" and "Refresh history".
  function findMenu() {
    for (const d of docs()) {
      let best = null;
      const ok = e => { const t = e.textContent || ''; return t.length < 1500 && /Schedule refresh/.test(t) && /Refresh history/.test(t); };
      const pick = list => { for (const e of list) if (shown(e) && ok(e) && (!best || e.textContent.length < best.textContent.length)) best = e; };
      pick(d.doc.querySelectorAll('[role=menu],[role=listbox],.cdk-overlay-pane,[class*=enu],[class*=opup],[class*=lyout],[class*=allout],[class*=ropdown]'));
      if (!best) pick(d.doc.querySelectorAll('div,ul'));
      if (best) return { d, el: best };
    }
    return null;
  }
  const menuOpen = () => !!findMenu();

  // One item of the open dropdown, by its exact text: where it is and whether it is greyed out.
  function menuItem(label) {
    const m = findMenu();
    if (!m) return { menu: false };
    const labels = clean(m.el.innerText).split('\n').map(s => s.trim()).filter(Boolean);
    const els = [...m.el.querySelectorAll('*')].filter(e => shown(e) && flat(e.innerText) === label);
    const it = els.find(e => ![...e.children].some(c => els.includes(c)));
    if (!it) return { menu: true, found: false, labels };
    let dis = false;
    for (let p = it; p && p !== m.el.parentElement; p = p.parentElement) {
      if (p.getAttribute('aria-disabled') === 'true' || p.hasAttribute('disabled') || /disabled/i.test(String(p.className))) { dis = true; break; }
    }
    return Object.assign({ menu: true, found: true, disabled: dis, labels }, centre(it, m.d));
  }

  // The refresh-history table: headers, and per visible row its cells and the point of its Show link.
  // The history has its header and its body in two tables (the body scrolls), so the headers
  // come from the table that has them and the rows from the tables that have data cells.
  const gridsOf = doc => [...doc.querySelectorAll('table,[role=grid],[role=table],[role=treegrid]')].filter(shown);
  // Tables that are not inside another table (an opened refresh shows a table of its own inside the row).
  const topGrids = doc => gridsOf(doc).filter(t => !(t.parentElement && t.parentElement.closest('table,[role=grid],[role=table],[role=treegrid]')));
  const rowLink = r => [...r.querySelectorAll('a,button,[role=link],[role=button]')].filter(shown)
    .find(e => /^(show|hide|details|show details|view|view details)$/i.test(flat(e.innerText) || e.getAttribute('aria-label') || ''));
  const SEP = '\u001f';
  function histRows() {
    for (const d of docs()) {
      const grids = topGrids(d.doc);
      let hs = null;
      for (const t of grids) {
        const h = [...t.querySelectorAll('th,[role=columnheader]')].filter(shown).map(e => flat(e.innerText));
        if (h.some(x => /status/i.test(x)) && h.some(x => /start/i.test(x))) { hs = h; break; }
      }
      if (!hs) continue;
      const rows = [];
      for (const t of grids) {
        for (const r of t.querySelectorAll('tr,[role=row]')) {
          if (!shown(r) || r.closest('table,[role=grid],[role=table],[role=treegrid]') !== t) continue;
          const cells = [...r.querySelectorAll(':scope > td,:scope > [role=gridcell],:scope > [role=cell],:scope > [role=rowheader]')].filter(shown);
          if (cells.length < 3) continue;
          const l = rowLink(r);
          rows.push({ cells: cells.map(c => flat(c.innerText)), link: !!l, open: !!l && /^hide$/i.test(flat(l.innerText)) });
        }
      }
      return { found: true, headers: hs, rows };
    }
    return { found: false };
  }
  // Clicks the Show / Hide link of the history row whose cells are key (joined by U+001F). Show only
  // expands the row's details in place: it changes nothing in the model.
  function toggleRow(key) {
    for (const d of docs()) {
      for (const t of topGrids(d.doc)) {
        for (const r of t.querySelectorAll('tr,[role=row]')) {
          const cells = [...r.querySelectorAll(':scope > td,:scope > [role=gridcell],:scope > [role=cell],:scope > [role=rowheader]')].filter(shown);
          if (cells.length < 3 || cells.map(c => flat(c.innerText)).join(SEP) !== key) continue;
          const l = rowLink(r);
          if (!l) return { ok: false };
          l.scrollIntoView({ block: 'nearest' });
          l.click();
          return { ok: true };
        }
      }
    }
    return { ok: false };
  }
  // Scrolls the history table by one page; false when it did not move.
  function histScroll() {
    for (const d of docs()) {
      const t = topGrids(d.doc).find(t => t.querySelector('td,[role=gridcell]') && !t.querySelector('th'));
      if (!t) continue;
      for (let p = t.parentElement; p; p = p.parentElement) {
        const cs = p.ownerDocument.defaultView.getComputedStyle(p);
        if (p.scrollHeight > p.clientHeight + 4 && /(auto|scroll)/.test(cs.overflowY)) {
          const before = p.scrollTop;
          p.scrollTop += Math.max(60, p.clientHeight - 60);
          return p.scrollTop !== before;
        }
      }
    }
    return false;
  }

  // Buttons of the open dialogs (text and point).
  function overlayButtons() {
    const out = [];
    for (const d of docs()) {
      for (const o of d.doc.querySelectorAll('[role=dialog],[role=alertdialog],.cdk-overlay-pane,[class*=modal],[class*=Modal]')) {
        if (!shown(o)) continue;
        for (const b of o.querySelectorAll('button,[role=button]')) {
          if (!shown(b)) continue;
          const t = flat(b.innerText) || b.getAttribute('aria-label') || '';
          if (t && !out.some(x => x.text === t)) out.push(Object.assign({ text: t, disabled: b.disabled || b.getAttribute('aria-disabled') === 'true' }, centre(b, d)));
        }
      }
    }
    return out;
  }

  // The Close (or Cancel) button of the open dialog: the last visible button with exactly that text.
  function closeBtn() {
    let best = null;
    for (const d of docs()) {
      for (const b of d.doc.querySelectorAll('button,[role=button]')) {
        if (shown(b) && (/^(Close|Cancel)$/.test(flat(b.innerText)) || b.getAttribute('aria-label') === 'Close')) best = Object.assign({ found: true }, centre(b, d));
      }
    }
    return best || { found: false };
  }

  // The panel's "Open settings page" link (it navigates: nothing else).
  function openSettingsLink() {
    for (const d of docs()) {
      const e = [...d.doc.querySelectorAll('a,[role=link]')].filter(shown).find(e => /^(<< )?Open settings page/i.test(flat(e.innerText)));
      if (e) { e.click(); return true; }
    }
    return false;
  }

  // Expands a collapsed settings section (a real expander: aria-expanded=false).
  function expandSection(name) {
    for (const d of docs()) {
      const e = [...d.doc.querySelectorAll('button,[role=button],[aria-expanded]')].filter(shown)
        .find(e => (flat(e.innerText) === name || e.getAttribute('aria-label') === name) && e.getAttribute('aria-expanded') === 'false');
      if (e) { e.click(); return true; }
    }
    return false;
  }

  return { refreshBtns, menuOpen, menuItem, histRows, toggleRow, histScroll, overlayButtons, closeBtn, openSettingsLink, expandSection, allLines };
})()`

// ---- driving the page ------------------------------------------------------------------------

type refreshPt struct {
	Menu, Found, Disabled bool
	X, Y                  float64
	Labels                []string
}

func (b *Client) refreshCall(sid, call string, out any) error {
	return b.EvalIn(sid, "("+pbiRefreshLib+")."+call, out)
}

func (b *Client) refreshLines(sid string) []string {
	var l []string
	_ = b.refreshCall(sid, "allLines()", &l)
	return l
}

// closeDialog closes the open dialog: its Close button (Escape does not close Power BI's dialogs).
func (b *Client) closeDialog(sid string) {
	var c struct {
		Found bool
		X, Y  float64
	}
	if b.refreshCall(sid, "closeBtn()", &c) == nil && c.Found {
		_ = b.Mouse(sid, c.X, c.Y, "left")
	} else {
		_ = b.PressOn(sid, "Escape")
	}
	b.Tick(sid, 400*time.Millisecond)
}

// pbiRefreshItem opens the Refresh dropdown (if it is not open) and locates one item.
func (b *Client) pbiRefreshItem(sid, label string) (it refreshPt, err error) {
	var open bool
	if err = b.refreshCall(sid, "menuOpen()", &open); err != nil {
		return
	}
	if !open {
		var cands []struct {
			X, Y float64
			Why  string
		}
		if err = b.refreshCall(sid, "refreshBtns()", &cands); err != nil {
			return
		}
		if len(cands) == 0 {
			err = errors.New("the Refresh button was not found in the Model view's Home ribbon (check `edgeai screenshot`)")
			return
		}
		var tried []string
		for _, c := range cands {
			tried = append(tried, c.Why)
			if err = b.Mouse(sid, c.X, c.Y, "left"); err != nil {
				return
			}
			for i := 0; i < 8 && !open; i++ {
				b.Tick(sid, 250*time.Millisecond)
				if err = b.refreshCall(sid, "menuOpen()", &open); err != nil {
					return
				}
			}
			if open {
				break
			}
		}
		if !open {
			err = fmt.Errorf("the Refresh dropdown did not open (clicked: %s; check `edgeai screenshot`)", strings.Join(tried, ", "))
			return
		}
	}
	err = b.refreshCall(sid, "menuItem("+browser.JSArg(label)+")", &it)
	return
}

// modelInfo is the title and id of the Model view tab.
func (b *Client) refreshModelInfo(sid string) (name, id string) {
	var st pbiState
	if b.pbiCall(sid, "state()", &st) == nil {
		name = strings.TrimSuffix(strings.TrimSuffix(st.Title, " — Power BI"), " - Semantic model")
		id = ModelID(st.URL)
	}
	return
}

// PowerBIRefresh refreshes the model's Data (never Schema, never Schema and data). Without
// confirm it only checks that the item is available and starts nothing.
func (b *Client) PowerBIRefresh(o PBIOpts, confirm bool) (*PBIRefreshStart, error) {
	res := &PBIRefreshStart{}
	warns, err := b.pbiWithModelTab(o, func(sid string) error {
		res.Model, res.ModelID = b.refreshModelInfo(sid)
		it, err := b.pbiRefreshItem(sid, "Data")
		if err != nil {
			return err
		}
		res.Menu = it.Labels
		if !it.Found {
			return fmt.Errorf("the Refresh menu has no Data item (it shows: %s)", strings.Join(it.Labels, " | "))
		}
		res.Available = !it.Disabled
		if it.Disabled || !confirm {
			_ = b.PressOn(sid, "Escape")
			return nil
		}
		before := b.refreshLines(sid)
		if err := b.Mouse(sid, it.X, it.Y, "left"); err != nil {
			return err
		}
		res.Started = true
		seen := map[string]bool{}
		clickedConfirm := false
		for i := 0; i < 10; i++ { // toasts come and go: collect what shows up for ~5s
			b.Tick(sid, 500*time.Millisecond)
			for _, l := range addedLines(before, b.refreshLines(sid)) {
				if !seen[l] {
					seen[l] = true
					res.Notice = append(res.Notice, l)
				}
			}
			if clickedConfirm {
				continue
			}
			// A confirmation dialog the user has already agreed to (--yes): its plain confirm button.
			var btns []struct {
				Text     string
				Disabled bool
				X, Y     float64
			}
			if b.refreshCall(sid, "overlayButtons()", &btns) == nil && len(btns) > 0 {
				for _, bt := range btns {
					if !bt.Disabled && confirmWord.MatchString(bt.Text) {
						if err := b.Mouse(sid, bt.X, bt.Y, "left"); err != nil {
							return err
						}
						res.Warnings = append(res.Warnings, "a dialog asked to confirm; its "+bt.Text+" button was clicked")
						clickedConfirm = true
						break
					}
				}
			}
		}
		return nil
	})
	res.Warnings = append(res.Warnings, warns...)
	if err != nil {
		return res, err
	}
	return res, nil
}

var confirmWord = regexp.MustCompile(`(?i)^(refresh|yes|ok|confirm|continue|start)$`)

// PowerBIRefreshHistory reads the refresh history (newest first, up to limit runs), opening
// the details of each refresh the cache does not know yet.
func (b *Client) PowerBIRefreshHistory(o PBIOpts, limit int) (*PBIRefreshHistory, error) {
	if limit <= 0 {
		limit = 10
	}
	res := &PBIRefreshHistory{Runs: []PBIRefreshRun{}}
	warns, err := b.pbiWithModelTab(o, func(sid string) error {
		res.Model, res.ModelID = b.refreshModelInfo(sid)
		rc := loadRefreshCache(res.ModelID)
		it, err := b.pbiRefreshItem(sid, "Refresh history")
		if err != nil {
			return err
		}
		if !it.Found {
			return fmt.Errorf("the Refresh menu has no Refresh history item (it shows: %s)", strings.Join(it.Labels, " | "))
		}
		if it.Disabled {
			return errors.New("Refresh history is disabled for you on this model")
		}
		if err := b.Mouse(sid, it.X, it.Y, "left"); err != nil {
			return err
		}
		defer func() { // leave the Model view as it was: close the history dialog
			b.closeDialog(sid)
		}()
		type histRow struct {
			Cells []string
			Link  bool
			Open  bool
		}
		type hist struct {
			Found   bool
			Headers []string
			Rows    []histRow
		}
		var h hist
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); b.Tick(sid, 500*time.Millisecond) {
			if err := b.refreshCall(sid, "histRows()", &h); err != nil {
				return err
			}
			if h.Found && len(h.Rows) > 0 {
				break
			}
		}
		if !h.Found {
			return errors.New("the refresh history table did not show up in 30s (check `edgeai screenshot`)")
		}
		seen := map[string]bool{}
		for page := 0; page < 60 && len(res.Runs) < limit; page++ {
			fresh := 0
			for _, row := range h.Rows {
				run := runFromCells(h.Headers, row.Cells)
				key := run.rowKey()
				if key == "||" || seen[key] {
					continue
				}
				seen[key] = true
				fresh++
				if len(res.Runs) >= limit {
					break
				}
				if !o.Refresh {
					if c, ok := rc.lookup(run); ok {
						res.Runs = append(res.Runs, c)
						res.FromCache++
						continue
					}
				}
				if row.Link {
					lines, e := b.readRefreshDetails(sid, strings.Join(row.Cells, "\x1f"), row.Open)
					if e != nil {
						res.Warnings = append(res.Warnings, e.Error())
						res.Runs = append(res.Runs, run)
						return nil
					}
					id, kv := parseRefreshDetails(lines)
					run.ID, run.Details = id, kv
					for k, v := range kv {
						switch strings.ToLower(k) {
						case "message", "error message":
							if run.Message == "" {
								run.Message = v
							}
						}
					}
				}
				res.Runs = append(res.Runs, run)
			}
			if fresh == 0 && page > 0 {
				break
			}
			var moved bool
			if err := b.refreshCall(sid, "histScroll()", &moved); err != nil || !moved {
				break
			}
			b.Tick(sid, 500*time.Millisecond)
			if err := b.refreshCall(sid, "histRows()", &h); err != nil {
				return err
			}
		}
		return nil
	})
	res.Warnings = append(res.Warnings, warns...)
	if res.ModelID != "" && len(res.Runs) > 0 {
		rc := loadRefreshCache(res.ModelID)
		n := 0
		for _, r := range res.Runs {
			if !r.Cached && rc.remember(r) {
				n++
			}
		}
		if n > 0 {
			if e := cachePut("refresh", res.ModelID, res.Model, rc); e != nil {
				res.Warnings = append(res.Warnings, "could not save the cache: "+e.Error())
			}
		}
	}
	if err != nil {
		return res, err
	}
	return res, nil
}

// readRefreshDetails expands a history row (its Show link), returns the lines that appeared
// and collapses the row again (Hide).
func (b *Client) readRefreshDetails(sid, key string, open bool) ([]string, error) {
	toggle := func() (bool, error) {
		var t struct{ Ok bool }
		err := b.refreshCall(sid, "toggleRow("+browser.JSArg(key)+")", &t)
		return t.Ok, err
	}
	if open { // left open by someone: close it first, so that what opens is what is new
		if _, err := toggle(); err != nil {
			return nil, err
		}
		b.Tick(sid, 400*time.Millisecond)
	}
	before := b.refreshLines(sid)
	if ok, err := toggle(); err != nil || !ok {
		if err == nil {
			err = errors.New("a refresh's Show link was not found again; stopped there")
		}
		return nil, err
	}
	var added, prev []string
	for i := 0; i < 14; i++ {
		b.Tick(sid, 350*time.Millisecond)
		added = addedLines(before, b.refreshLines(sid))
		if len(added) > 0 && strings.Join(added, "\n") == strings.Join(prev, "\n") {
			break
		}
		prev = added
	}
	if len(added) == 0 {
		return nil, errors.New("a refresh's Show link opened nothing readable; stopped there")
	}
	if _, err := toggle(); err != nil { // Hide
		return added, err
	}
	b.Tick(sid, 300*time.Millisecond)
	return added, nil
}

// PowerBIRefreshSchedule reads the model's refresh schedule (never changes it).
func (b *Client) PowerBIRefreshSchedule(o PBIOpts) (*PBIRefreshSchedule, error) {
	res := &PBIRefreshSchedule{Settings: []PBIKV{}, Lines: []string{}}
	warns, err := b.pbiWithModelTab(o, func(sid string) error {
		res.Model, res.ModelID = b.refreshModelInfo(sid)
		it, err := b.pbiRefreshItem(sid, "Schedule refresh")
		if err != nil {
			return err
		}
		if !it.Found {
			return fmt.Errorf("the Refresh menu has no Schedule refresh item (it shows: %s)", strings.Join(it.Labels, " | "))
		}
		if it.Disabled {
			return errors.New("Schedule refresh is disabled for you on this model")
		}
		var st pbiState
		_ = b.pbiCall(sid, "state()", &st)
		urlBefore := st.URL
		tabs, e := b.Tabs()
		if e != nil {
			return e
		}
		known := map[string]bool{}
		for _, t := range tabs {
			known[t.TargetID()] = true
		}
		linesBefore := b.refreshLines(sid)
		if err := b.Mouse(sid, it.X, it.Y, "left"); err != nil {
			return err
		}

		// It opens as a new tab, as another page of this tab, or as a dialog over the Model view.
		readSid, mode := sid, ""
		var extraTab string
		for end := time.Now().Add(40 * time.Second); time.Now().Before(end) && mode == ""; b.Tick(sid, 600*time.Millisecond) {
			cur, e := b.Tabs()
			if e != nil {
				return e
			}
			for i, t := range cur {
				if !known[t.TargetID()] {
					extraTab = t.TargetID()
					s2, _, _, e := b.pbiTab(PBIOpts{Tab: cur[i].ID, Email: o.Email})
					if e != nil {
						return e
					}
					readSid, mode = s2, "tab"
					break
				}
			}
			if mode != "" {
				break
			}
			var now pbiState
			if b.pbiCall(sid, "state()", &now) == nil && now.URL != "" && now.URL != urlBefore {
				mode = "page"
				break
			}
			if len(scheduleHint.FindAllString(strings.Join(addedLines(linesBefore, b.refreshLines(sid)), "\n"), -1)) > 0 {
				mode = "dialog"
			}
		}
		if mode == "" {
			return errors.New("Schedule refresh opened nothing in 40s (check `edgeai screenshot`)")
		}
		defer func() {
			if extraTab != "" {
				if _, e := b.CloseTab(extraTab); e != nil {
					res.Warnings = append(res.Warnings, "could not close the settings tab "+browser.ShortID(extraTab)+": "+e.Error())
				}
			} else if mode == "page" {
				_ = b.EvalIn(sid, "history.back()", nil)
				res.Warnings = append(res.Warnings, "the Model view tab went to the settings page and was sent back")
			}
		}()
		// In the Model view it is a side panel with only the last refresh; the schedule itself is on the
		// settings page, behind the panel's "Open settings page" link (plain navigation).
		if mode == "dialog" {
			var linked bool
			_ = b.refreshCall(sid, "openSettingsLink()", &linked)
			if linked {
				for end := time.Now().Add(30 * time.Second); time.Now().Before(end) && mode == "dialog"; b.Tick(sid, 600*time.Millisecond) {
					cur, e := b.Tabs()
					if e != nil {
						return e
					}
					for i, t := range cur {
						if !known[t.TargetID()] {
							extraTab = t.TargetID()
							s2, _, _, e := b.pbiTab(PBIOpts{Tab: cur[i].ID, Email: o.Email})
							if e != nil {
								return e
							}
							readSid, mode = s2, "tab"
							break
						}
					}
					var now pbiState
					if mode == "dialog" && b.pbiCall(sid, "state()", &now) == nil && now.URL != "" && now.URL != urlBefore {
						mode = "page"
					}
				}
			} else {
				res.Warnings = append(res.Warnings, "the Schedule refresh panel has no Open settings page link; only what the panel shows was read")
			}
		}
		// Wait for the settings text; open the (collapsed) Refresh section, which only expands it.
		var lines []string
		hint := pageHint
		if mode == "dialog" {
			hint = scheduleHint
		}
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); b.Tick(readSid, 700*time.Millisecond) {
			lines = b.refreshLines(readSid)
			if mode == "dialog" {
				lines = addedLines(linesBefore, lines)
			}
			if hint.MatchString(strings.Join(lines, "\n")) {
				break
			}
		}
		if !hint.MatchString(strings.Join(lines, "\n")) {
			return errors.New("the refresh settings did not show up in 30s (check `edgeai screenshot`)")
		}
		if mode == "dialog" {
			res.Lines = lines
			b.closeDialog(sid)
		} else {
			var expanded bool
			_ = b.refreshCall(readSid, "expandSection('Refresh')", &expanded)
			if expanded {
				b.Tick(readSid, 1200*time.Millisecond)
				lines = b.refreshLines(readSid)
			}
			for _, l := range lines {
				if lastRefreshLine.MatchString(l) {
					res.Lines = append(res.Lines, l)
				}
				if strings.Contains(strings.ToLower(l), "take over the settings") {
					res.Warnings = append(res.Warnings, l+" The settings, the schedule included, are disabled for you until someone takes the model over. That changes who owns it and is never done here, so the schedule cannot be read.")
				}
			}
			res.Lines = append(res.Lines, refreshSection(lines)...)
		}
		res.Settings = parseSchedule(res.Lines)
		return nil
	})
	res.Warnings = append(res.Warnings, warns...)
	if err != nil {
		return res, err
	}
	return res, nil
}

var scheduleHint = regexp.MustCompile(`(?i)(refresh frequency|configure a refresh schedule|time zone|scheduled refresh|last refresh succeeded|open settings page)`)
var pageHint = regexp.MustCompile(`(?i)(settings for |refresh frequency|configure a refresh schedule)`)
var lastRefreshLine = regexp.MustCompile(`(?i)^last refresh (succeeded|failed)`)
