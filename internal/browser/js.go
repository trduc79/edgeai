package browser

// In-page helpers. Refs are stored as data-edgeai-ref attributes, so they stay
// valid until the page re-renders those elements; take a fresh snapshot after
// navigation or big DOM changes.

const snapshotJS = `(limit) => {
  const out = [];
  document.querySelectorAll('[data-edgeai-ref]').forEach(e => e.removeAttribute('data-edgeai-ref'));
  const interactive = 'a[href],button,input:not([type=hidden]),select,textarea,summary,[contenteditable=""],[contenteditable=true],' +
    '[role=button],[role=link],[role=checkbox],[role=radio],[role=tab],[role=menuitem],[role=option],[role=switch],[role=combobox],[role=textbox],[role=searchbox],[tabindex]:not([tabindex="-1"])';
  const sel = 'h1,h2,h3,h4,h5,h6,' + interactive;
  const visible = (e) => {
    const r = e.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) return false;
    const s = getComputedStyle(e);
    return s.visibility !== 'hidden' && s.display !== 'none' && s.opacity !== '0';
  };
  const clean = (s) => (s || '').replace(/\s+/g, ' ').trim().slice(0, 100);
  const name = (e) => {
    const lb = e.getAttribute('aria-labelledby');
    if (lb) { const t = lb.split(/\s+/).map(id => document.getElementById(id)?.innerText || '').join(' '); if (clean(t)) return clean(t); }
    return clean(e.getAttribute('aria-label')) ||
      (e.labels && e.labels.length ? clean([...e.labels].map(l => l.innerText).join(' ')) : '') ||
      clean(e.getAttribute('placeholder')) || clean(e.getAttribute('alt')) ||
      clean(e.innerText) || clean(e.getAttribute('title')) ||
      (e.tagName === 'INPUT' && ['submit','button','reset'].includes(e.type) ? clean(e.value) : '') ||
      clean(e.querySelector('img[alt]')?.alt);
  };
  const role = (e) => {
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
  let n = 0, ref = 0;
  for (const e of document.querySelectorAll(sel)) {
    if (!visible(e)) continue;
    if (++n > limit) { out.push('… more elements omitted (raise limit)'); break; }
    const r = role(e);
    const extra = [];
    if ('value' in e && e.value && r.startsWith('textbox')) extra.push('value=' + JSON.stringify(String(e.value).slice(0, 60)));
    if (e.tagName === 'SELECT') extra.push('selected=' + JSON.stringify(e.options[e.selectedIndex]?.text || ''));
    if (e.checked) extra.push('checked');
    if (e.disabled) extra.push('disabled');
    if (r === 'link') { const h = e.getAttribute('href'); if (h && !h.startsWith('javascript')) extra.push('-> ' + h.slice(0, 80)); }
    if (r.startsWith('heading')) { out.push('# ' + r + ' "' + name(e) + '"'); continue; }
    e.setAttribute('data-edgeai-ref', String(++ref));
    out.push('[' + ref + '] ' + r + ' "' + name(e) + '"' + (extra.length ? ' ' + extra.join(' ') : ''));
  }
  return out;
}`

// Target syntax: "12" or "@12" = snapshot ref; "text=Sign in" = element whose text
// contains that (prefers clickable ones); anything else = CSS selector.
const findJS = `(target) => {
  const t = target.trim();
  const ref = t.match(/^@?(\d+)$/);
  if (ref) return document.querySelector('[data-edgeai-ref="' + ref[1] + '"]');
  if (t.startsWith('text=')) {
    const want = t.slice(5).trim().toLowerCase();
    const cands = [...document.querySelectorAll('a,button,input,select,textarea,[role],label,summary,span,div,li,td,p,h1,h2,h3,h4')]
      .filter(e => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0; })
      .filter(e => [e.innerText, e.value, e.getAttribute('aria-label'), e.getAttribute('placeholder'), e.getAttribute('title'), e.getAttribute('alt')]
        .some(v => typeof v === 'string' && v.toLowerCase().includes(want)));
    const score = (e) => (e.matches('a,button,input,select,textarea,[role=button],[role=link]') ? 0 : 1000) + (e.innerText || '').length;
    cands.sort((a, b) => score(a) - score(b));
    return cands[0] || null;
  }
  try { return document.querySelector(t); } catch (_) { return null; }
}`

const locateJS = `(target, dry) => {
  const e = (` + findJS + `)(target);
  if (!e) return {Found: false};
  if (dry) return {Found: true};
  e.scrollIntoView({block: 'center', inline: 'center', behavior: 'instant'});
  const r = e.getBoundingClientRect();
  const label = (e.getAttribute('aria-label') || e.innerText || e.value || e.getAttribute('placeholder') || '').replace(/\s+/g, ' ').trim().slice(0, 60);
  return {Found: true, X: r.left + r.width / 2, Y: r.top + r.height / 2,
          Desc: e.tagName.toLowerCase() + (e.id ? '#' + e.id : '') + (label ? ' "' + label + '"' : '')};
}`

const focusJS = `(target, clear) => {
  const e = (` + findJS + `)(target);
  if (!e) throw new Error('element not found: ' + target);
  e.focus();
  if (clear) {
    if (typeof e.select === 'function' && 'value' in e) e.select();
    else if (e.isContentEditable) { const r = document.createRange(); r.selectNodeContents(e); const s = getSelection(); s.removeAllRanges(); s.addRange(r); }
  } else if ('value' in e && typeof e.setSelectionRange === 'function') {
    try { e.setSelectionRange(e.value.length, e.value.length); } catch (_) {}
  }
  return true;
}`
