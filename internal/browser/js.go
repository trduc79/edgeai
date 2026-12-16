package browser

// In-page helpers. Refs are stored as data-edgeai-ref attributes, so they stay
// valid until the page re-renders those elements; take a fresh snapshot after
// navigation or big DOM changes.

// helpersJS is prepended (inside an IIFE) to every script below.
const helpersJS = `
const INTERACTIVE = 'a[href],button,input:not([type=hidden]),select,textarea,summary,[contenteditable=""],[contenteditable=true],' +
  '[role=button],[role=link],[role=checkbox],[role=radio],[role=tab],[role=menuitem],[role=option],[role=switch],[role=combobox],[role=textbox],[role=searchbox],[tabindex]:not([tabindex="-1"])';
const clean = (s) => (s || '').replace(/\s+/g, ' ').trim().slice(0, 100);
const isVisible = (e) => {
  const r = e.getBoundingClientRect();
  if (r.width < 1 || r.height < 1) return false;
  const s = getComputedStyle(e);
  return s.visibility !== 'hidden' && s.display !== 'none' && s.opacity !== '0';
};
const nameOf = (e) => {
  const lb = e.getAttribute('aria-labelledby');
  if (lb) { const t = lb.split(/\s+/).map(id => document.getElementById(id)?.innerText || '').join(' '); if (clean(t)) return clean(t); }
  return clean(e.getAttribute('aria-label')) ||
    (e.labels && e.labels.length ? clean([...e.labels].map(l => l.innerText).join(' ')) : '') ||
    clean(e.getAttribute('placeholder')) || clean(e.getAttribute('alt')) ||
    clean(e.innerText) || clean(e.getAttribute('title')) ||
    (e.tagName === 'INPUT' && ['submit','button','reset'].includes(e.type) ? clean(e.value) : '') ||
    clean(e.querySelector && e.querySelector('img[alt]')?.alt);
};
const roleOf = (e) => {
  const r = e.getAttribute('role'); if (r) return r;
  const t = e.tagName.toLowerCase();
  if (/^h[1-6]$/.test(t)) return 'heading' + t[1];
  if (t === 'a') return 'link';
  if (t === 'select') return 'combobox';
  if (t === 'textarea') return 'textbox';
  if (t === 'input') {
    const ty = (e.type || 'text').toLowerCase();
    if (['checkbox','radio'].includes(ty)) return ty;
    if (['submit','button','reset','image'].includes(ty)) return 'button';
    return 'textbox[' + ty + ']';
  }
  if (e.isContentEditable) return 'textbox';
  return t;
};
const descOf = (e) => {
  if (!e) return 'nothing';
  const cls = typeof e.className === 'string' && e.className.trim() ? '.' + e.className.trim().split(/\s+/).slice(0, 2).join('.') : '';
  const n = nameOf(e);
  return e.tagName.toLowerCase() + (e.id ? '#' + e.id : '') + cls + (n ? ' "' + n.slice(0, 60) + '"' : '');
};
const maxRef = () => Math.max(0, ...[...document.querySelectorAll('[data-edgeai-ref]')].map(e => +e.getAttribute('data-edgeai-ref') || 0));
const refLine = (e, ref) => '[' + ref + '] ' + roleOf(e) + ' "' + nameOf(e) + '"';
// Give refs to the visible interactive elements inside root that lack one; return their lines.
const refsInside = (root, limit) => {
  const out = []; let next = maxRef();
  for (const e of root.querySelectorAll(INTERACTIVE)) {
    if (!isVisible(e)) continue;
    let ref = e.getAttribute('data-edgeai-ref');
    if (!ref) { ref = String(++next); e.setAttribute('data-edgeai-ref', ref); }
    out.push(refLine(e, ref));
    if (out.length >= limit) break;
  }
  return out;
};
const isLayer = (e) => {
  if (e.tagName === 'DIALOG' && e.open) return true;
  const role = e.getAttribute('role');
  if (role === 'dialog' || role === 'alertdialog' || e.getAttribute('aria-modal') === 'true') return true;
  const p = getComputedStyle(e).position;
  return p === 'fixed' || p === 'sticky';
};
// Outermost positioned layer (below body) containing el, or null.
const layerOf = (el) => {
  let best = null;
  for (let n = el; n && n !== document.body && n !== document.documentElement; n = n.parentElement) if (isLayer(n)) best = n;
  return best;
};
// A pop-up/overlay that sits on top of the page: a dialog, or a fixed layer covering
// a big part of the viewport that does not hold most of the page's controls.
const findOverlay = () => {
  const W = innerWidth, H = innerHeight;
  const total = document.querySelectorAll(INTERACTIVE).length || 1;
  for (const [fx, fy] of [[.5,.5],[.3,.35],[.7,.35],[.3,.7],[.7,.7],[.5,.9]]) {
    const hit = document.elementFromPoint(W * fx, H * fy);
    if (!hit) continue;
    const layer = layerOf(hit);
    if (!layer) continue;
    const r = layer.getBoundingClientRect();
    const area = Math.max(0, Math.min(r.right, W) - Math.max(r.left, 0)) * Math.max(0, Math.min(r.bottom, H) - Math.max(r.top, 0));
    const modal = layer.tagName === 'DIALOG' || /dialog/.test(layer.getAttribute('role') || '') || layer.getAttribute('aria-modal') === 'true';
    const inside = layer.querySelectorAll(INTERACTIVE).length;
    if ((modal || area >= 0.2 * W * H) && inside / total < 0.5) return layer;
  }
  return null;
};
const isCovered = (e) => {
  const r = e.getBoundingClientRect();
  const x = r.left + r.width / 2, y = r.top + r.height / 2;
  if (x < 0 || y < 0 || x > innerWidth || y > innerHeight) return false; // off-screen: unknown
  const hit = document.elementFromPoint(x, y);
  return !!hit && !(hit === e || e.contains(hit) || hit.contains(e) || (e.labels && [...e.labels].some(l => l.contains(hit))));
};
// Target syntax: "12" or "@12" = ref; "text=Sign in" = element whose text/label contains that
// (clickable ones first); anything else = CSS selector. Returns {el, count}.
const findTarget = (target) => {
  const t = target.trim();
  const ref = t.match(/^@?(\d+)$/);
  if (ref) { const el = document.querySelector('[data-edgeai-ref="' + ref[1] + '"]'); return {el, count: el ? 1 : 0}; }
  if (t.startsWith('text=')) {
    const want = t.slice(5).trim().toLowerCase();
    const cands = [...document.querySelectorAll('a,button,input,select,textarea,[role],label,summary,span,div,li,td,p,h1,h2,h3,h4')]
      .filter(isVisible)
      .filter(e => [e.innerText, e.value, e.getAttribute('aria-label'), e.getAttribute('placeholder'), e.getAttribute('title'), e.getAttribute('alt')]
        .some(v => typeof v === 'string' && v.toLowerCase().includes(want)));
    const score = (e) => (e.matches('a,button,input,select,textarea,[role=button],[role=link]') ? 0 : 1000) + (e.innerText || '').length;
    cands.sort((a, b) => score(a) - score(b));
    // count distinct clickable matches (ignore wrappers of the best one)
    const count = cands.filter(e => !cands.some(o => o !== e && e.contains(o))).length;
    return {el: cands[0] || null, count};
  }
  let all = [];
  try { all = [...document.querySelectorAll(t)]; } catch (_) { return {el: null, count: 0, bad: true}; }
  const vis = all.filter(isVisible);
  return {el: vis[0] || all[0] || null, count: all.length};
};
`

func js(body string) string { return "(() => {" + helpersJS + "\nreturn (" + body + ");\n})()" }

var snapshotJS = js(`(limit) => {
  const out = [];
  document.querySelectorAll('[data-edgeai-ref]').forEach(e => e.removeAttribute('data-edgeai-ref'));
  const overlay = findOverlay();
  let ref = 0, n = 0;
  if (overlay) {
    out.push('!! A pop-up/overlay is on top of the page: ' + descOf(overlay));
    out.push('!! Deal with it first (accept/close); elements marked (covered) cannot be clicked until then.');
    out.push('## Overlay');
    const r = overlay.innerText ? clean(overlay.innerText).slice(0, 300) : '';
    if (r) out.push('text: ' + JSON.stringify(r));
    for (const e of overlay.querySelectorAll(INTERACTIVE)) {
      if (!isVisible(e)) continue;
      e.setAttribute('data-edgeai-ref', String(++ref));
      out.push(refLine(e, ref));
    }
    out.push('## Page');
  }
  for (const e of document.querySelectorAll('h1,h2,h3,h4,h5,h6,' + INTERACTIVE)) {
    if (overlay && overlay.contains(e)) continue;
    if (!isVisible(e)) continue;
    if (++n > limit) { out.push('… more elements omitted (raise limit)'); break; }
    const r = roleOf(e);
    const extra = [];
    if ('value' in e && e.value && r.startsWith('textbox')) extra.push('value=' + JSON.stringify(e.type === 'password' ? '•'.repeat(String(e.value).length) : String(e.value).slice(0, 60)));
    if (e.tagName === 'SELECT') extra.push('selected=' + JSON.stringify(e.options[e.selectedIndex]?.text || ''));
    if (e.checked) extra.push('checked');
    if (e.disabled || e.getAttribute('aria-disabled') === 'true') extra.push('disabled');
    if (r === 'link') { const h = e.getAttribute('href'); if (h && !h.startsWith('javascript')) extra.push('-> ' + h.slice(0, 80)); if (e.target === '_blank') extra.push('(opens new tab)'); }
    if (isCovered(e)) extra.push('(covered)');
    if (r.startsWith('heading')) { out.push('# ' + r + ' "' + nameOf(e) + '"'); continue; }
    e.setAttribute('data-edgeai-ref', String(++ref));
    out.push(refLine(e, ref) + (extra.length ? ' ' + extra.join(' ') : ''));
  }
  return out;
}`)

// locateJS scrolls the target into view and finds a point where a click really
// lands on it. If something covers it, it reports the covering layer and gives
// that layer's controls refs so the agent can dismiss it.
var locateJS = js(`(target, dry) => {
  const {el: e, count, bad} = findTarget(target);
  if (!e) return {Found: false, Count: 0, BadSelector: !!bad};
  if (dry) return {Found: true, Count: count};
  e.scrollIntoView({block: 'center', inline: 'center', behavior: 'instant'});
  const r = e.getBoundingClientRect();
  const res = {Found: true, Count: count, Desc: descOf(e), Disabled: !!(e.disabled || e.getAttribute('aria-disabled') === 'true'),
               Visible: isVisible(e), Tag: e.tagName.toLowerCase(), NewTab: e.closest('a[target=_blank]') !== null};
  const ok = (hit) => hit && (hit === e || e.contains(hit) || hit.contains(e) || (e.labels && [...e.labels].some(l => l.contains(hit))));
  for (const [fx, fy] of [[.5,.5],[.25,.5],[.75,.5],[.5,.25],[.5,.75],[.1,.5],[.9,.5]]) {
    const x = r.left + r.width * fx, y = r.top + r.height * fy;
    if (x < 0 || y < 0 || x >= innerWidth || y >= innerHeight) continue;
    if (ok(document.elementFromPoint(x, y))) return Object.assign(res, {X: x, Y: y});
  }
  res.X = r.left + r.width / 2; res.Y = r.top + r.height / 2;
  if (res.X < 0 || res.Y < 0 || res.X >= innerWidth || res.Y >= innerHeight || !res.Visible) { res.OffScreen = true; return res; }
  const hit = document.elementFromPoint(res.X, res.Y);
  const layer = (hit && layerOf(hit)) || hit;
  res.Covered = true;
  res.CoverDesc = descOf(layer);
  if (layer) {
    res.CoverText = clean(layer.innerText).slice(0, 200);
    res.CoverControls = refsInside(layer, 12);
  }
  return res;
}`)

var focusJS = js(`(target, clear) => {
  const {el: e} = findTarget(target);
  if (!e) throw new Error('element not found: ' + target);
  e.focus();
  if (clear) {
    if (typeof e.select === 'function' && 'value' in e) e.select();
    else if (e.isContentEditable) { const r = document.createRange(); r.selectNodeContents(e); const s = getSelection(); s.removeAllRanges(); s.addRange(r); }
  } else if ('value' in e && typeof e.setSelectionRange === 'function') {
    try { e.setSelectionRange(e.value.length, e.value.length); } catch (_) {}
  }
  return {Focused: document.activeElement === e || e.contains(document.activeElement), Editable: 'value' in e || e.isContentEditable};
}`)

// activeJS works on the focused element (no target given): 'clear' selects its content so typing replaces it,
// 'append' puts the caret at the end, 'read' reports its value. Editable is true for text fields, textareas
// and contenteditable elements that are neither disabled nor read-only; otherwise Tag/Type/Desc say what it is.
var activeJS = js(`(op) => {
  let e = document.activeElement;
  for (let i = 0; i < 10 && e; i++) {
    if (e.shadowRoot && e.shadowRoot.activeElement) e = e.shadowRoot.activeElement;
    else if (e.tagName === 'IFRAME') { let d = null; try { d = e.contentDocument; } catch (_) {} if (d && d.activeElement) e = d.activeElement; else break; }
    else break;
  }
  if (!e) return {Found: false, Tag: 'none', Desc: 'nothing'};
  const tag = e.tagName.toLowerCase();
  const textTypes = ['text', 'search', 'url', 'tel', 'email', 'password', 'number'];
  const res = {Found: true, Tag: tag, Type: tag === 'input' ? (e.type || 'text') : '', Desc: descOf(e), Password: e.type === 'password'};
  res.Editable = (tag === 'textarea') || (tag === 'input' && textTypes.includes(res.Type)) || !!e.isContentEditable;
  res.Locked = !!(e.disabled || e.readOnly || e.getAttribute('aria-disabled') === 'true' || e.getAttribute('aria-readonly') === 'true');
  res.Body = (e === document.body || e === document.documentElement);
  if (op === 'read') { res.Value = 'value' in e ? String(e.value) : (e.innerText || ''); return res; }
  if (!res.Editable || res.Locked) return res;
  if (op === 'clear') {
    if (typeof e.select === 'function' && 'value' in e) e.select();
    else { const r = document.createRange(); r.selectNodeContents(e); const s = getSelection(); s.removeAllRanges(); s.addRange(r); }
  } else if ('value' in e && typeof e.setSelectionRange === 'function') {
    try { e.setSelectionRange(e.value.length, e.value.length); } catch (_) {}
  }
  return res;
}`)

var readValueJS = js(`(target) => {
  const {el: e} = findTarget(target);
  if (!e) return {Found: false};
  const v = 'value' in e ? String(e.value) : (e.innerText || '');
  return {Found: true, Value: v, Password: e.type === 'password'};
}`)

// mainTextJS returns the main content text: <article>/<main>/[role=main], else body.
var mainTextJS = js(`() => {
  const cands = [...document.querySelectorAll('article, main, [role=main]')].filter(isVisible);
  cands.sort((a, b) => (b.innerText || '').length - (a.innerText || '').length);
  const root = cands[0] || document.body;
  return {Root: root === document.body ? 'body' : descOf(root), Text: root ? root.innerText : ''};
}`)

// queryJS: read-only structured extraction for a CSS selector.
var queryJS = js(`(sel, attrs, limit, chars) => {
  let all;
  try { all = [...document.querySelectorAll(sel)]; } catch (e) { return {error: 'invalid CSS selector: ' + sel}; }
  const items = all.slice(0, limit).map((e, i) => {
    const o = {i, tag: e.tagName.toLowerCase()};
    const t = clean(e.innerText || e.textContent); if (t) o.text = (e.innerText || e.textContent || '').replace(/\s+/g, ' ').trim().slice(0, chars);
    if (e.href) o.href = e.href;
    if (e.src) o.src = e.src;
    if ('value' in e && e.value !== '' && e.value !== undefined) o.value = e.type === 'password' ? '•••' : String(e.value).slice(0, 200);
    if (e.id) o.id = e.id;
    if (!isVisible(e)) o.hidden = true;
    for (const a of attrs) { const v = a === 'html' ? e.outerHTML.slice(0, 500) : e.getAttribute(a); if (v !== null) o[a] = v; }
    return o;
  });
  return {count: all.length, shown: items.length, items};
}`)

// evalWrap builds the script for Eval. User code starts on line 2 so error line
// numbers can be mapped back (see fixLines). console.* output during the run is captured.
func evalWrap(code string, asExpr bool) string {
	body := "return (" + code + "\n);"
	if !asExpr {
		body = code
	}
	return `(async () => { const __logs = [], __orig = {}; for (const k of ['log','info','warn','error','debug']) { __orig[k] = console[k]; console[k] = (...a) => { __logs.push(k + ': ' + a.map(x => { try { return typeof x === 'string' ? x : JSON.stringify(x); } catch (_) { return String(x); } }).join(' ')); return __orig[k].apply(console, a); }; } const __ser = (v, d = 0, seen = new WeakSet()) => { if (v === undefined) return {$undefined: true}; if (v === null || typeof v === 'number' || typeof v === 'boolean' || typeof v === 'string') return v; if (typeof v === 'bigint') return v.toString() + 'n'; if (typeof v === 'function') return '[function ' + (v.name || 'anonymous') + ']'; if (typeof v === 'symbol') return v.toString(); if (v instanceof Element) { const t = (v.innerText || '').replace(/\s+/g, ' ').trim().slice(0, 120); return '<' + v.tagName.toLowerCase() + (v.id ? '#' + v.id : '') + (typeof v.className === 'string' && v.className ? '.' + v.className.trim().split(/\s+/).join('.') : '') + '>' + (t ? ' "' + t + '"' : ''); } if (v instanceof Node) return '[' + v.nodeName + ']'; if (d > 6) return '[…]'; if (typeof v === 'object') { if (seen.has(v)) return '[circular]'; seen.add(v); } if (v instanceof Map) return {$map: [...v].slice(0, 200).map(([k, x]) => [__ser(k, d + 1, seen), __ser(x, d + 1, seen)])}; if (v instanceof Set || v instanceof NodeList || v instanceof HTMLCollection || Array.isArray(v)) return [...v].slice(0, 500).map(x => __ser(x, d + 1, seen)); if (v instanceof Date) return v.toISOString(); if (v instanceof Error) return {$error: String(v)}; const o = {}; let n = 0; for (const k in v) { if (++n > 200) { o['…'] = 'truncated'; break; } try { o[k] = __ser(v[k], d + 1, seen); } catch (_) { o[k] = '[unreadable]'; } } return o; }; try { const __v = await (async () => {
` + body + `
})(); return {ok: true, type: __v === null ? 'null' : Array.isArray(__v) ? 'array' : (__v instanceof NodeList || __v instanceof HTMLCollection) ? 'list' : (__v instanceof Element ? 'element' : typeof __v), value: __ser(__v), console: __logs}; } catch (e) { return {ok: false, error: String(e && e.stack || e), console: __logs}; } finally { for (const k in __orig) console[k] = __orig[k]; } })()
//# sourceURL=edgeai-eval.js`
}

// selectorTextJS returns the innerText of every visible element matching sel.
var selectorTextJS = js(`(sel) => {
  let all;
  try { all = [...document.querySelectorAll(sel)]; } catch (e) { return {Error: 'invalid CSS selector: ' + sel}; }
  const vis = all.filter(isVisible);
  const use = vis.length ? vis : all;
  return {Count: all.length, Visible: vis.length,
          Root: use.length ? descOf(use[0]) + (use.length > 1 ? ' (+' + (use.length - 1) + ' more)' : '') : '',
          Text: use.map(e => (e.innerText || e.textContent || '').replace(/\n{3,}/g, '\n\n').trim()).join('\n\n---\n\n')};
}`)
