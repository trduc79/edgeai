package powerbi

// pbiLib is an in-page helper library for Power BI on the web (app.powerbi.com,
// app.fabric.microsoft.com): published apps and reports. It only reads the DOM,
// except openNav, which clicks a page or report in the navigation pane the way a
// user would. It never touches slicers, filters, exports or report settings.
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
  const pageTabs = () => $$('[role=tablist][aria-label=Pages] [role=tab]').filter(e => e.getBoundingClientRect().width > 0);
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
    const more = $$('*', v).some(e => e.scrollHeight > e.clientHeight + 4 && /(auto|scroll)/.test(getComputedStyle(e).overflowY));
    return { columns: hasHdr ? rows[0] : undefined, rows: hasHdr ? rows.slice(1) : rows, more: more || undefined };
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
    const raw = visuals().map(v => {
      const r = v.getBoundingClientRect();
      return { v, type: typeOf(v), x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) };
    }).filter(o => o.type && o.w > 0 && o.h > 0);
    const labels = raw.filter(o => o.type === 'textbox' && flat(o.v.innerText).length <= 40);
    const out = [], used = new Set();
    raw.sort((a, b) => Math.round(a.y / 24) - Math.round(b.y / 24) || a.x - b.x);
    for (const o of raw) {
      const v = o.v, t = o.type, e = { type: t, title: titleOf(v), x: o.x, y: o.y, w: o.w, h: o.h };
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

  return { state, sig, nav, openNav, snapshot, mode, modeMenu, pickMode, ribbonTab, selectionPane, toggleSelection,
    selItems, expandOne, selectItem, wells };
})()`
