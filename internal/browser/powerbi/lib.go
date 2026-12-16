package powerbi

// pbiLib is an in-page helper library for Power BI on the web (app.powerbi.com,
// app.fabric.microsoft.com): published apps and reports. It only reads the DOM,
// except openNav, which clicks a page or report in the navigation pane the way a
// user would. The slicer functions (slicers, sResolve, sState, sFind, sScroll,
// sInput) and the drill functions (dList, dPick, dInfo, dData, overlayOpen,
// menuItems) only locate things; Go does the clicking and typing. It never touches
// exports, report settings or the filter pane.
//
// It is an expression: Go evaluates `(pbiLib).method(args)`.
//
// Hooks it relies on (checked against a live app; generated class names are not
// used for data):
//
//	visuals      visual-container > .visual.visual-<type> (textbox, slicer,
//	             advancedSlicerVisual, cardVisual, card, pivotTable, tableEx,
//	             *Chart, ...). Only visuals that are on screen are rendered.
//	tables       [role=grid] with [role=row] of columnheader / rowheader / gridcell
//	slicers      .slicer-header-title (the field name), input = date range,
//	             [role=combobox] = dropdown, button slicers carry aria-checked
//	charts       axis and legend text, plus aria-label on the data points
//	navigation   app-navigation-list .itemRow: role=button = report,
//	             role=link = page (aria-current marks the open one)
//	filter pane  [class*=filterCard]
const pbiLib = `(() => {
  const $ = (s, r) => (r || document).querySelector(s);
  const $$ = (s, r) => [...(r || document).querySelectorAll(s)];
  const norm = s => (s || '').normalize('NFD').replace(/[̀-ͯ]/g, '')
    .replace(/đ/g, 'd').replace(/Đ/g, 'D').toLowerCase().replace(/\s+/g, ' ').trim();
  const clean = s => (s || '').replace(/ /g, ' ').replace(/[ \t]+/g, ' ').replace(/ ?\n ?/g, '\n').replace(/\n{2,}/g, '\n').trim();
  const flat = s => clean(s).replace(/\n/g, ' ');
  const typeOf = v => { const m = /(?:^|\s)visual-(\w+)/.exec(String(v.className)); return m ? m[1] : ''; };
  const NUMLIKE = /^[-+(]?[€$£]?\s?\d[\d,.]*\s?[%KMBkmb]?\)?$/;
  const CURRENT = /^(page|true)$/;

  const itemName = e => flat(e.innerText) || e.getAttribute('aria-label') || '';

  function loading() {
    const t = document.body ? document.body.innerText : '';
    if (/Loading your report|Loading report|Loading\.\.\./i.test(t.slice(0, 20000))) return true;
    // A visual that is still fetching its data shows a spinner (hidden ones are display:none).
    return $$('visual-container .powerbi-spinner').some(e => getComputedStyle(e).display !== 'none');
  }

  function visuals() { return $$('visual-container').map(c => $('.visual', c)).filter(Boolean); }

  function state() {
    const body = document.body ? document.body.innerText : '';
    const vs = visuals();
    const up = /Data updated\s+([^\n]+)/i.exec(body);
    const cur = $$('app-navigation-list .itemRow[role=link]').find(e => CURRENT.test(e.getAttribute('aria-current') || ''));
    const onPbi = /(^|\.)(powerbi\.com|fabric\.microsoft\.com)$/.test(location.hostname);
    return { host: location.host, path: location.pathname, url: location.href, title: document.title,
      loading: loading(), visuals: vs.length,
      signedIn: onPbi && !/singleSignOn|\/signin/i.test(location.pathname) && body.length > 0,
      page: cur ? itemName(cur) : (pageTabs().filter(e => e.getAttribute('aria-selected') === 'true').map(tabName)[0] || ''),
      updated: up ? up[1].trim() : '' };
  }

  // Cheap signature of what is on screen, to wait until rendering settles.
  function sig() {
    const vs = visuals();
    let n = 0;
    vs.forEach(v => { n += (v.innerText || '').length + $$('svg *', v).length; });
    return { sig: vs.length + ':' + n, visuals: vs.length, busy: loading() };
  }

  // A report opened from its workspace (not inside an app) lists its pages as
  // role=tab items of a tablist labelled "Pages" (view mode).
  // In the Edit view the page tabs sit in an unlabelled tablist at the bottom of the window.
  const pageTabs = () => {
    const l = $$('[role=tablist][aria-label=Pages] [role=tab]').filter(e => e.getBoundingClientRect().width > 0);
    if (l.length) return l;
    const bottom = $$('[role=tablist]').filter(t => !t.getAttribute('aria-label') && t.getBoundingClientRect().top > innerHeight * 0.8);
    return bottom.length ? $$('[role=tab]', bottom[bottom.length - 1]).filter(e => e.getBoundingClientRect().width > 0) : [];
  };
  const tabName = e => flat(e.innerText).replace(/\s+Selected$/, '');

  function nav() {
    const reports = [], pages = [];
    let group = null;
    if (!$('app-navigation-list')) {
      pageTabs().forEach((e, i) => pages.push({ index: i, name: tabName(e), report: '', current: e.getAttribute('aria-selected') === 'true' }));
      return { reports, pages };
    }
    $$('app-navigation-list .itemRow').forEach(e => {
      const name = itemName(e);
      const role = e.getAttribute('role');
      if (role === 'button') {
        group = { index: reports.length, name, expanded: e.getAttribute('aria-expanded') === 'true' };
        reports.push(group);
      } else if (role === 'link' && name && name !== 'Copilot') {
        pages.push({ index: pages.length, name, report: group ? group.name : '',
          current: CURRENT.test(e.getAttribute('aria-current') || '') });
      }
    });
    return { reports, pages };
  }

  // kind: "page" | "report"; index or text picks the item. Clicks like a user would.
  function openNav(a) {
    const n = nav();
    const list = a.kind === 'report' ? n.reports : n.pages;
    let hit = [];
    if (a.index != null) hit = list.filter(x => x.index === a.index);
    else {
      const t = norm(a.text);
      hit = list.filter(x => norm(x.name) === t);
      if (!hit.length) hit = list.filter(x => norm(x.name).includes(t));
    }
    if (hit.length !== 1) return { ok: false, error: hit.length ? 'ambiguous' : 'no match', candidates: (hit.length ? hit : list).map(x => x.index + '  ' + x.name) };
    if (!$('app-navigation-list')) {
      const tab = pageTabs()[hit[0].index];
      if (!tab || tabName(tab) !== hit[0].name) return { ok: false, error: 'page tab not found (switch pages in view mode)' };
      tab.click();
      return { ok: true, item: hit[0] };
    }
    const want = a.kind === 'report' ? 'button' : 'link';
    const rows = $$('app-navigation-list .itemRow').filter(e => e.getAttribute('role') === want);
    const el = rows[hit[0].index + (a.kind === 'report' ? 0 : rows.filter(e => itemName(e) === 'Copilot').length)];
    if (!el || itemName(el) !== hit[0].name) return { ok: false, error: 'item not found in the pane' };
    el.scrollIntoView({ block: 'center' });
    el.click();
    return { ok: true, item: hit[0] };
  }

  function titleOf(v) {
    const c = v.closest('visual-container') || v;
    const t = $('.slicer-header-title', v) || $('.visualTitle, [class*=visual-title], [aria-roledescription=title], h3', c);
    return t ? flat(t.innerText).replace(/\s*\(Not yet applied\)$/i, '') : '';
  }

  function table(v) {
    const g = $('[role=grid]', v) || v;
    const trs = $$('[role=row]', g);
    const rows = trs.map(r => $$('[role=columnheader],[role=rowheader],[role=gridcell]', r)
      .map(c => flat(c.innerText.replace(/\n?data bar \d+%/gi, '')))).filter(r => r.length);
    const hasHdr = trs[0] && $('[role=columnheader]', trs[0]);
    const sc = scrollers(v);
    const hm = hMetric(v);
    const more = sc.some(e => overflows(e, 'y')), moreX = sc.some(e => overflows(e, 'x')) || !!(hm && hm.max > 4);
    return { columns: hasHdr ? rows[0] : undefined, rows: hasHdr ? rows.slice(1) : rows, more: more || undefined, moreX: moreX || undefined };
  }

  // ---- tables and matrices that scroll ---------------------------------------
  // Power BI renders only the rows and columns in view. The elements that hold cells and overflow
  // (hidden counts: the scroll bars are custom) are the visual's scrollers. Go wheels the pointer
  // over the visual and calls tCells at each position; a cell's place is its position inside the
  // visual plus the scroll offset of its ancestors, so frozen headers keep a fixed place.
  const CELL = '[role=columnheader],[role=rowheader],[role=gridcell]';
  const overflows = (e, ax) => ax === 'y'
    ? e.scrollHeight > e.clientHeight + 4 && /(auto|scroll|hidden)/.test(getComputedStyle(e).overflowY)
    : e.scrollWidth > e.clientWidth + 4 && /(auto|scroll|hidden)/.test(getComputedStyle(e).overflowX);
  const scrollers = v => $$('*', v).filter(e => (overflows(e, 'y') || overflows(e, 'x')) && $(CELL, e));
  const metric = (sc, ax) => {
    const l = sc.filter(e => overflows(e, ax));
    if (!l.length) return { top: 0, max: 0, view: 0 };
    const e = l.sort((a, b) => (ax === 'y' ? b.scrollHeight - b.clientHeight - (a.scrollHeight - a.clientHeight) : b.scrollWidth - b.clientWidth - (a.scrollWidth - a.clientWidth)))[0];
    return ax === 'y' ? { top: Math.round(e.scrollTop), max: e.scrollHeight - e.clientHeight, view: e.clientHeight }
      : { top: Math.round(e.scrollLeft), max: e.scrollWidth - e.clientWidth, view: e.clientWidth };
  };

  // The cells rendered now, with their scroll-independent positions, plus the scroll state.
  function tCells(vi) {
    const v = visuals()[vi];
    if (!v) return { ok: false };
    v.scrollIntoView({ block: 'nearest' });
    const vr = v.getBoundingClientRect();
    // Reports are often scaled to fit the page: rects are scaled, scroll offsets are not.
    const k = v.offsetWidth ? vr.width / v.offsetWidth : 1;
    const cells = $$(CELL, v).map(c => {
      const r = c.getBoundingClientRect();
      if (r.width <= 0 && r.height <= 0) return null;
      let sx = 0, sy = 0;
      for (let p = c.parentElement; p && p !== v.parentElement; p = p.parentElement) {
        sx += p.scrollLeft - (p.classList.contains('scrollable-cells-container') ? parseFloat(p.style.left) || 0 : 0);
        sy += p.scrollTop;
      }
      return { x: Math.round((r.x - vr.x) / k + sx), y: Math.round((r.y - vr.y) / k + sy), hdr: c.getAttribute('role') === 'columnheader',
        t: flat(c.innerText.replace(/\n?data bar \d+%/gi, '')) };
    }).filter(Boolean);
    const sc = scrollers(v);
    const cx = Math.round(Math.max(0, vr.x) + (Math.min(innerWidth, vr.right) - Math.max(0, vr.x)) / 2);
    const cy = Math.round(Math.max(0, vr.y) + (Math.min(innerHeight, vr.bottom) - Math.max(0, vr.y)) / 2);
    return { ok: true, cells, sy: metric(sc, 'y'), sx: hMetric(v) || metric(sc, 'x'), cx, cy, k };
  }

  // Matrix columns sit in a container that Power BI moves with left, inside a viewport that is
  // overflow:clip (so scrollLeft stays 0). Columns beyond the viewport are not all rendered.
  function hMetric(v) {
    const e = $('.scrollable-cells-container', v);
    if (!e || !e.parentElement) return null;
    const view = e.parentElement.clientWidth, total = parseFloat(e.style.width) || e.scrollWidth;
    return { top: Math.round(-(parseFloat(e.style.left) || 0)), max: Math.max(0, Math.round(total - view)), view };
  }
  // One page sideways with the visual's own (visually hidden) scroll buttons.
  function tHPage(vi, dir) {
    const v = visuals()[vi];
    const b = v && $(dir > 0 ? 'button.scrollRight' : 'button.scrollLeft', v);
    if (!b) return false;
    b.click();
    return true;
  }

  function cards(v) {
    const lines = clean(v.innerText).split('\n').filter(Boolean);
    const items = [];
    let pending = null;
    for (const l of lines) {
      if (NUMLIKE.test(l)) { items.push({ label: pending || '', value: l }); pending = null; }
      else { if (pending) items.push({ label: pending, value: '' }); pending = l; }
    }
    if (pending) items.push({ label: pending, value: '' });
    return items;
  }

  function slicer(v, type) {
    const o = {};
    if (type === 'advancedSlicerVisual') {
      const b = $$('[role=button],[role=radio],[role=option]', v).filter(e => e.getAttribute('aria-checked') != null || e.getAttribute('aria-pressed') != null || e.getAttribute('aria-selected') != null);
      if (b.length) {
        const on = e => /true/.test(e.getAttribute('aria-checked') || e.getAttribute('aria-pressed') || e.getAttribute('aria-selected'));
        o.values = b.map(e => flat(e.innerText));
        o.selected = b.filter(on).map(e => flat(e.innerText));
        return o;
      }
    }
    const ins = $$('input', v).filter(i => i.value);
    if (ins.length) { o.selected = [ins.map(i => i.value).join(' – ')]; return o; }
    const cb = $('[role=combobox]', v);
    if (cb) { o.selected = [flat(cb.innerText)]; return o; }
    const items = $$('.slicerItemContainer, [role=option], [role=listitem]', v);
    if (items.length) {
      o.values = items.slice(0, 40).map(e => flat(e.innerText));
      o.selected = items.filter(e => e.getAttribute('aria-selected') === 'true' || e.getAttribute('aria-checked') === 'true' || /selected/.test(String(e.className))).map(e => flat(e.innerText));
      return o;
    }
    o.selected = [flat(v.innerText)];
    return o;
  }

  function snapshot() {
    const all = visuals();
    const raw = all.map(v => {
      const r = v.getBoundingClientRect();
      return { v, vi: all.indexOf(v), type: typeOf(v), x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) };
    }).filter(o => o.type && o.w > 0 && o.h > 0);
    const labels = raw.filter(o => o.type === 'textbox' && flat(o.v.innerText).length <= 40);
    const out = [], used = new Set();
    raw.sort((a, b) => Math.round(a.y / 24) - Math.round(b.y / 24) || a.x - b.x);
    for (const o of raw) {
      const v = o.v, t = o.type, e = { type: t, title: titleOf(v), x: o.x, y: o.y, w: o.w, h: o.h, vi: o.vi };
      if (t === 'shape' || t === 'image') continue;
      if (t === 'textbox') { e.text = clean(v.innerText); if (!e.text) continue; delete e.title; }
      else if (/slicer/i.test(t)) {
        Object.assign(e, slicer(v, t));
        const lab = labels.filter(l => l.x + l.w <= o.x + 30 && Math.abs((l.y + l.h / 2) - (o.y + o.h / 2)) < 26)
          .sort((a, b) => Math.abs(o.x - (a.x + a.w)) - Math.abs(o.x - (b.x + b.w)))[0];
        if (lab) { e.label = flat(lab.v.innerText); used.add(lab.v); }
      }
      else if (t === 'pivotTable' || t === 'tableEx' || $('[role=grid] [role=columnheader]', v)) Object.assign(e, table(v));
      else if (t === 'cardVisual' || t === 'card' || t === 'multiRowCard' || t === 'kpi') { e.items = cards(v); if (!e.items.length) continue; }
      else {
        e.text = clean(v.innerText);
        const pts = [...new Set($$('svg [aria-label]', v).map(x => x.getAttribute('aria-label')).filter(s => s && !/^(Plot area|Forecast area|Series labels)$/.test(s)))];
        if (pts.length) { e.points = pts.slice(0, 40); if (pts.length > 40) e.pointsMore = pts.length - 40; }
        if (!e.text && !e.points) continue;
      }
      e._v = v;
      out.push(e);
    }
    const shown = out.filter(e => !(e.type === 'textbox' && used.has(e._v))).map(e => { delete e._v; return e; });
    const filters = $$('[class*=filterCard], filter-card, .filter-card').map(f => flat(f.innerText)).filter(Boolean);
    const st = state(), n = nav();
    return { page: st.page, dataUpdated: st.updated, title: document.title, url: location.href,
      pages: n.pages.length, visuals: shown, filters };
  }

  // ---- inspecting which fields a visual uses (needs the Edit view) ----------
  // Switching to Editing changes nothing until someone saves; nothing here saves.
  // Visuals are selected through the Selection pane, never by clicking in the
  // visual, so no data point is clicked and no cross-filter is applied.
  const shown = e => e.getBoundingClientRect().width > 0;

  function mode() {
    const b = $('#viewModeFlyout');
    return { has: !!b, mode: b ? (/Edit/i.test(b.innerText) ? 'editing' : 'viewing') : '' };
  }
  function modeMenu() { const b = $('#viewModeFlyout'); if (b) b.click(); return !!b; }
  function pickMode(want) {
    const el = $$('button.ms-Button').filter(shown).find(e => want === 'editing' ? /Make any changes/.test(e.innerText) : /make no changes/i.test(e.innerText));
    if (el) el.click();
    return !!el;
  }
  function ribbonTab(name) {
    const el = $$('[role=tab]').filter(shown).find(e => flat(e.innerText) === name);
    if (el) el.click();
    return !!el;
  }
  const selList = () => $('.selection-pane-list');
  function selectionPane() { return { open: !!selList() && shown(selList()) }; }
  // The "View semantic model" button of the Home ribbon (Go clicks it: it opens the model's Model view in a new tab).
  function semModelBtn() {
    const b = $('#viewSemanticModel') || $$('button').filter(shown).find(e => /View semantic model/i.test(e.getAttribute('aria-label') || e.innerText));
    if (!b) return { found: false };
    b.scrollIntoView({ block: 'nearest' });
    return Object.assign({ found: true, disabled: !!b.disabled || b.getAttribute('aria-disabled') === 'true' }, centre(b));
  }
  function toggleSelection() {
    const b = $$('button').filter(shown).find(e => e.getAttribute('aria-label') === 'Selection' || flat(e.innerText) === 'Selection');
    if (b) b.click();
    return !!b;
  }
  function selItems() {
    return $$('.selection-pane-list [role=treeitem]').map((e, i) => ({ index: i, name: e.getAttribute('aria-label') || '',
      level: +e.getAttribute('aria-level') || 1, group: e.hasAttribute('aria-expanded'),
      expanded: e.getAttribute('aria-expanded') === 'true', selected: e.getAttribute('aria-selected') === 'true' }));
  }
  function expandOne() {
    const e = $$('.selection-pane-list [role=treeitem][aria-expanded=false]')[0];
    if (!e) return false;
    ($('[data-testid=data-expand-collapse]', e) || e).click();
    return true;
  }
  function selectItem(i) {
    const e = $$('.selection-pane-list [role=treeitem]')[i];
    if (!e) return false;
    e.scrollIntoView({ block: 'nearest' });
    e.click();
    return true;
  }
  // The field wells (Rows, Values, Axis, ...) and visual-level filters of the selected visual.
  function wells() {
    const pane = $('visualization-pane-modern');
    if (!pane) return { type: '', wells: [], filters: [] };
    const t = $$('.visual-icon-container', pane).find(e => e.getAttribute('aria-selected') === 'true');
    const ws = $$('field-well-bucket-modern', pane).map(b => ({
      well: flat(($('.bucket-header', b) || {}).innerText || ''),
      fields: $$('.fieldWellProperty', b).map(f => {
        const lab = $$('[aria-label]', f).map(x => x.getAttribute('aria-label')).find(l => /'\[/.test(l)) || '';
        const m = /^(.*?)\.\s+'(.*)'\[(.*)\]$/.exec(lab);
        const shownName = flat(($('.propertyText', f) || f).innerText);
        return m ? { name: m[1] || shownName, table: m[2], column: m[3] } : { name: shownName };
      }),
    })).filter(w => w.well);
    const heads = $$('*').filter(e => !e.children.length && /^Filters on (this visual|this page|all pages)$/.test(flat(e.innerText)));
    const filters = $$('[class*=filterCard], filter-card, .filter-card').filter(shown).filter(c => {
      let h = null;
      heads.forEach(x => { if (x.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING) h = x; });
      return h && /this visual/.test(h.innerText);
    }).map(c => flat(c.innerText));
    return { type: t ? t.getAttribute('aria-label') : '', wells: ws, filters };
  }

  // ---- slicers: list, dropdown, date/number range, button tiles -------------
  // These only locate things and report points; Go does the (trusted) clicking
  // and typing. A slicer change is view state: it is not saved with the report.
  const SEL_CLS = /(^|[\s_-])(selected|isSelected|checked)($|[\s_-])/;
  const popupEl = () => $$('.slicer-dropdown-popup, [class*=slicer-dropdown-popup]').filter(shown)[0] || null;
  const centre = e => { const r = e.getBoundingClientRect(); return { x: Math.round(r.x + r.width / 2), y: Math.round(r.y + r.height / 2) }; };

  // Microsoft's "would love your perspective" rating survey pops up over reports and blocks clicks.
  // This only locates its Cancel (or close) button; Go clicks it. Send is never touched.
  function survey() {
    const re = /would love your perspective|how likely are you to recommend|Microsoft Fabric \(including Power BI\)/i;
    const hit = $$('[id^="obf-Dx"], [id*=DxToast], [class*=surveyM], .ms-Modal, [role=dialog]').filter(shown)
      .filter(e => re.test(e.innerText || '')).sort((a, b) => (a.innerText || '').length - (b.innerText || '').length)[0];
    if (!hit) return { found: false };
    const isCancel = b => /^(cancel|not now|no thanks|dismiss)$/i.test(flat(b.innerText));
    const isClose = b => /close|dismiss|cancel/i.test((b.getAttribute('aria-label') || '') + ' ' + (b.getAttribute('title') || '')) || /closeButton/i.test(String(b.className));
    let root = hit;
    for (let i = 0; i < 8 && root; i++, root = root.parentElement) {
      const btns = $$('button, [role=button]', root).filter(shown);
      const pick = btns.find(isCancel) || btns.find(isClose);
      if (pick) return Object.assign({ found: true, label: flat(pick.innerText) || pick.getAttribute('aria-label') || '' }, centre(pick));
    }
    return { found: true };
  }

  function slicerKind(v, type) {
    if ($('[role=combobox], .slicer-dropdown-menu', v)) return 'dropdown';
    if (type === 'advancedSlicerVisual' && $$('[role=button],[role=radio],[role=option]', v).some(e => e.getAttribute('aria-checked') != null || e.getAttribute('aria-pressed') != null || e.getAttribute('aria-selected') != null)) return 'buttons';
    const ins = $$('input', v).filter(i => !/^(checkbox|radio|hidden)$/.test(i.type));
    if (ins.length && !$('.slicerItemContainer', v)) {
      return ins.some(i => /date/i.test(String(i.className) + (i.getAttribute('aria-label') || '')) || /\d+[\/.-]\d+[\/.-]\d+/.test(i.value)) ? 'date' : 'range';
    }
    return 'list';
  }

  // Slicers in reading order (the order "read" prints them), with the caption textbox beside each.
  function slicerRaw() {
    const raw = visuals().map(v => { const r = v.getBoundingClientRect();
      return { v, type: typeOf(v), x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) }; })
      .filter(o => o.type && o.w > 0 && o.h > 0);
    const labels = raw.filter(o => o.type === 'textbox' && flat(o.v.innerText).length <= 40);
    raw.sort((a, b) => Math.round(a.y / 24) - Math.round(b.y / 24) || a.x - b.x);
    return raw.filter(o => /slicer/i.test(o.type)).map((o, i) => {
      const lab = labels.filter(l => l.x + l.w <= o.x + 30 && Math.abs((l.y + l.h / 2) - (o.y + o.h / 2)) < 26)
        .sort((a, b) => Math.abs(o.x - (a.x + a.w)) - Math.abs(o.x - (b.x + b.w)))[0];
      const title = titleOf(o.v), label = lab ? flat(lab.v.innerText) : '';
      return Object.assign(o, { index: i, title, label, name: label || title || ('slicer ' + i), kind: slicerKind(o.v, o.type) });
    });
  }

  function itemsOf(s) {
    const root = s.kind === 'dropdown' ? popupEl() : s.v;
    if (!root) return [];
    let els = s.kind === 'buttons'
      ? $$('[role=button],[role=radio],[role=option]', root).filter(e => e.getAttribute('aria-checked') != null || e.getAttribute('aria-pressed') != null || e.getAttribute('aria-selected') != null)
      : $$('.slicerItemContainer', root);
    if (!els.length && s.kind !== 'buttons') els = $$('[role=option], [role=listitem]', root);
    return els.filter(shown).map(e => {
      const t = $('.slicerText', e);
      const text = flat((t && (t.getAttribute('title') || t.innerText)) || e.innerText || e.getAttribute('aria-label') || '');
      const on = ['aria-selected', 'aria-checked', 'aria-pressed'].some(a => e.getAttribute(a) === 'true') ||
        !!$('.slicerCheckbox.selected, .checkbox.selected, [aria-checked=true]', e) || SEL_CLS.test(String(e.className));
      return { e, text, selected: on, all: /^select all$/i.test(text), checkbox: !!$('.slicerCheckbox, .checkbox, input[type=checkbox]', e) };
    }).filter(x => x.text);
  }

  function slicerSelected(s) {
    if (s.kind === 'date' || s.kind === 'range') {
      const v = $$('input', s.v).filter(i => !/^(checkbox|radio|hidden)$/.test(i.type)).map(i => i.value).filter(Boolean);
      return v.length ? [v.join(' – ')] : [];
    }
    if (s.kind === 'dropdown') {
      const cb = $('[role=combobox]', s.v) || $('.slicer-dropdown-menu', s.v);
      const t = cb ? flat(cb.innerText) : '';
      return t && !/^select( all)?$/i.test(t) ? [t] : [];
    }
    return itemsOf(s).filter(x => x.selected && !x.all).map(x => x.text);
  }

  function slicers() {
    return slicerRaw().map(s => ({ index: s.index, name: s.name, title: s.title, label: s.label, kind: s.kind, type: s.type,
      selected: slicerSelected(s), x: s.x, y: s.y, w: s.w, h: s.h }));
  }

  // Pick one slicer: by index, or by words in its caption/title (exact first, then contains).
  function sPick(a) {
    const all = slicerRaw();
    let hit;
    if (a.index != null) hit = all.filter(s => s.index === a.index);
    else {
      const t = norm(a.text), names = s => [s.label, s.title, s.name].map(norm).filter(Boolean);
      hit = all.filter(s => names(s).includes(t));
      if (!hit.length) hit = all.filter(s => names(s).some(n => n.includes(t)));
    }
    return { all, hit };
  }
  function sResolve(a) {
    const { all, hit } = sPick(a);
    if (hit.length !== 1) return { ok: false, error: hit.length ? 'ambiguous' : 'no match', candidates: (hit.length ? hit : all).map(s => s.index + '  ' + s.name + ' [' + s.kind + ']') };
    const s = hit[0];
    return { ok: true, slicer: { index: s.index, name: s.name, kind: s.kind, selected: slicerSelected(s) } };
  }
  const sGet = i => slicerRaw().find(s => s.index === i);

  // The state of one slicer: dropdown popup open?, the header point to click to open it, and the
  // controls (clear, search) it currently shows. Visible items carry points; off-screen ones none.
  function sState(i) {
    const s = sGet(i);
    if (!s) return { ok: false };
    s.v.scrollIntoView({ block: 'nearest' });
    const head = $('[role=combobox], .slicer-dropdown-menu', s.v) || s.v;
    const root = s.kind === 'dropdown' ? popupEl() : s.v;
    const clear = $$('[aria-label="Clear selections"], [title="Clear selections"], .clear-filter, .clear-filters, [class*=clear-filter]', s.v.closest('visual-container') || s.v).find(shown);
    const search = root && $$('input[type=text], input.searchInput, input[class*=search]', root).filter(shown)[0];
    return { ok: true, kind: s.kind, open: s.kind !== 'dropdown' || !!root, head: centre(head), hover: centre(s.v),
      clear: clear ? centre(clear) : null, search: search ? centre(search) : null,
      items: itemsOf(s).map(x => Object.assign({ text: x.text, selected: x.selected, all: x.all, checkbox: x.checkbox }, centre(x.e))),
      selected: slicerSelected(s) };
  }

  // Find one option by text (exact, then contains) among the rendered items; scrolls it into view.
  function sFind(i, text) {
    const s = sGet(i);
    if (!s) return { ok: false, error: 'slicer not found' };
    const its = itemsOf(s), t = norm(text);
    let hit = its.filter(x => norm(x.text) === t);
    if (!hit.length) hit = its.filter(x => norm(x.text).includes(t));
    if (hit.length > 1) return { ok: false, ambiguous: true, candidates: hit.map(x => x.text) };
    if (!hit.length) return { ok: false, seen: its.map(x => x.text) };
    hit[0].e.scrollIntoView({ block: 'nearest' });
    return { ok: true, text: hit[0].text, selected: hit[0].selected, checkbox: hit[0].checkbox, all: hit[0].all, ...centre(hit[0].e) };
  }

  // Scroll the slicer's list: "top" or one page "down". Returns false when it did not move.
  function sScroll(i, how) {
    const s = sGet(i);
    if (!s) return false;
    const root = s.kind === 'dropdown' ? popupEl() : s.v;
    if (!root) return false;
    const sc = [root, ...$$('*', root)].find(e => e.scrollHeight > e.clientHeight + 4 && /(auto|scroll)/.test(getComputedStyle(e).overflowY));
    if (!sc) return false;
    const before = sc.scrollTop;
    sc.scrollTop = how === 'top' ? 0 : before + Math.max(40, sc.clientHeight - 20);
    return sc.scrollTop !== before;
  }

  // Focus a range slicer's input (k = 0 first, 1 second) and select its text so typing replaces it.
  function sInput(i, k) {
    const s = sGet(i);
    if (!s) return { ok: false };
    const ins = $$('input', s.v).filter(x => !/^(checkbox|radio|hidden)$/.test(x.type) && shown(x));
    const el = ins[k];
    if (!el) return { ok: false, count: ins.length };
    el.scrollIntoView({ block: 'nearest' });
    el.focus(); el.select();
    return { ok: true, count: ins.length, value: el.value, ...centre(el) };
  }

  // ---- drill up / down on visuals with a hierarchy ---------------------------
  // The header of a visual (shown while the pointer is over it) carries Drill up, the
  // Drill down on/off toggle, "Go to the next level" and "Expand all down one level" when the
  // visual has a hierarchy. This only locates those buttons and data points; Go clicks them.
  const DRILL = { up: /^drill up/i, mode: /drill down$|drill mode is on/i, next: /next level in the hierarchy/i, expand: /expand all down one level/i };
  const SKIP = /^(textbox|shape|image|actionButton|advancedSlicerVisual|slicer|card|cardVisual|multiRowCard|kpi)$/;

  // Visuals that could have a hierarchy, in reading order.
  function dRaw() {
    const raw = visuals().map(v => { const r = v.getBoundingClientRect();
      return { v, type: typeOf(v), x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) }; })
      .filter(o => o.type && !SKIP.test(o.type) && o.w > 5 && o.h > 5);
    raw.sort((a, b) => Math.round(a.y / 24) - Math.round(b.y / 24) || a.x - b.x);
    return raw.map((o, i) => Object.assign(o, { index: i, title: titleOf(o.v) }));
  }
  const dGet = i => dRaw().find(o => o.index === i);
  const dList = () => dRaw().map(o => ({ index: o.index, type: o.type, title: o.title, x: o.x, y: o.y, w: o.w, h: o.h,
    cx: o.x + Math.round(o.w / 2), cy: o.y + Math.round(o.h / 2) }));

  function dPick(a) {
    const all = dRaw();
    let hit;
    if (a.index != null) hit = all.filter(o => o.index === a.index);
    else {
      const t = norm(a.text);
      hit = all.filter(o => norm(o.title) === t);
      if (!hit.length) hit = all.filter(o => norm(o.title).includes(t) || norm(o.type).includes(t));
    }
    if (hit.length !== 1) return { ok: false, error: hit.length ? 'ambiguous' : 'no match', candidates: (hit.length ? hit : all).map(o => o.index + '  ' + o.type + (o.title ? ' "' + o.title + '"' : '') + ' at ' + o.x + ',' + o.y) };
    const o = hit[0];
    o.v.scrollIntoView({ block: 'nearest' });
    const r = o.v.getBoundingClientRect();
    return { ok: true, index: o.index, type: o.type, title: o.title, x: Math.round(r.x + r.width / 2), y: Math.round(r.y + r.height / 2) };
  }

  // Data points: the shapes (bars, markers) with a label such as "Blockfort: 568133.52"; the plot
  // area and the unlabelled axis items are not data points.
  const dPoints = o => $$('svg [role=option]', o.v).filter(e => e.getBoundingClientRect().width > 0)
    .filter(e => { const l = e.getAttribute('aria-label') || ''; return l && !/^(Plot area|Forecast area)/.test(l) && !/^(Plot area|Forecast area)/.test((e.closest('[role=listbox]') || e).getAttribute('aria-label') || ''); }).map((e, i) => {
    const g = e.closest('[role=listbox]');
    const r = e.getBoundingClientRect();
    return { index: i, series: g ? g.getAttribute('aria-label') || '' : '', label: e.getAttribute('aria-label') || '',
      x: Math.round(r.x + r.width / 2), y: Math.round(r.y + r.height / 2),
      hit: (() => { const t = document.elementFromPoint(Math.round(r.x + r.width / 2), Math.round(r.y + r.height / 2)); return !!t && (e === t || e.contains(t)); })() };
  });

  // A matrix has no data-point shapes: its drill targets are the row headers (2026, Q2, May ...),
  // whose right-click menu also offers Drill down / Expand / Drill up. The Total row is not one.
  const rowHeaders = o => $$('[role=rowheader]', o.v).filter(e => e.getBoundingClientRect().width > 0 && !/^total$/i.test(flat(e.innerText)))
    .map((e, i) => {
      const r = e.getBoundingClientRect(), x = Math.round(r.x + r.width / 2), y = Math.round(r.y + r.height / 2);
      const t = document.elementFromPoint(x, y);
      return { index: i, series: 'row', label: flat(e.innerText), x, y, hit: !!t && (e === t || e.contains(t)) };
    });
  const dTargets = o => o.type === 'pivotTable' ? rowHeaders(o) : dPoints(o);

  // What the visual shows (to compare before and after) and its header controls. Call it while
  // the pointer is over the visual: the header is not rendered otherwise.
  function dInfo(i) {
    const o = dGet(i);
    if (!o) return { ok: false };
    const c = o.v.closest('visual-container') || o.v;
    const btns = $$('.visualHeaderItemContainer button', c).map(b => ({ label: b.getAttribute('aria-label') || '', b }))
      .filter(x => Object.values(DRILL).some(re => re.test(x.label)));
    const can = {}, at = {}, hit = {};
    let mode = '';
    for (const k of Object.keys(DRILL)) {
      const x = btns.find(y => DRILL[k].test(y.label));
      if (x) {
        can[k] = !x.b.disabled && x.b.getAttribute('aria-disabled') !== 'true'; at[k] = centre(x.b);
        // A click goes to whatever is on top at that point: only trust the button if it is the top element.
        const top = document.elementFromPoint(at[k].x, at[k].y);
        hit[k] = !!top && x.b.contains(top);
      }
      if (x && k === 'mode') mode = /turn off|drill mode is on/i.test(x.label) ? 'on' : 'off';
    }
    const pts = dTargets(o);
    return { ok: true, index: o.index, type: o.type, title: o.title, drillable: btns.length > 0, mode, can, at, hit,
      text: clean(o.v.innerText).split('\n').slice(0, 40).join('\n'), points: pts.slice(0, 12).map(p => (p.series ? p.series + ': ' : '') + p.label), pointCount: pts.length };
  }
  function dData(i) { const o = dGet(i); return o ? dTargets(o) : []; }

  // A popup (context menu, dropdown) puts a transparent backdrop over the whole page; every click
  // would hit it. The context-menu items of a data point (Drill down, Drill up, ...) are listed
  // with their points; only the ones Go asks for by exact name are ever clicked.
  const overlayOpen = () => $$('.cdk-overlay-backdrop').some(shown);
  function menuItems() {
    return $$('.cdk-overlay-pane .pbi-menu-item-text-container').filter(shown).map(e => Object.assign({ text: flat(e.innerText) }, centre(e)));
  }

  return { state, sig, nav, openNav, snapshot, mode, modeMenu, pickMode, ribbonTab, selectionPane, toggleSelection,
    selItems, expandOne, selectItem, wells, semModelBtn, tCells, tHPage, survey, slicers, sResolve, sState, sFind, sScroll, sInput, dList, dPick, dInfo, dData, overlayOpen, menuItems };
})()`
