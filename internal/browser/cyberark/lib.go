package cyberark

const cyberarkLib = `(() => {
  const $ = (s, r) => (r || document).querySelector(s);
  const pageDocuments = () => {
    const out = [], seen = new Set();
    const add = doc => {
      if (!doc || seen.has(doc)) return;
      seen.add(doc); out.push(doc);
      for (const frame of [...doc.querySelectorAll('iframe')]) {
        try { add(frame.contentDocument); } catch (_) {}
      }
    };
    add(document);
    return out;
  };
  const $all = (s) => pageDocuments().flatMap(doc => [...doc.querySelectorAll(s)]);
  const $$ = (s, r) => r ? [...r.querySelectorAll(s)] : $all(s);
  const clean = s => (s || '').replace(/\u00a0/g, ' ').replace(/\s+/g, ' ').trim();
  const visible = e => {
    const r = e.getBoundingClientRect();
    return r.width > 0 && r.height > 0 &&
      getComputedStyle(e).visibility !== 'hidden' && getComputedStyle(e).display !== 'none';
  };
  const connectButtons = () => $all('button').filter(visible).filter(e => {
    const label = clean(e.innerText || e.value);
    return /^Connect$/i.test(label);
  });
  const rowOf = button => button.closest('[role=row]') || button.parentElement;
  const rowParts = row => {
    if (!row || !row.getAttribute('row-index')) return row ? [row] : [];
    return $all('[role=row][row-index="' + row.getAttribute('row-index') + '"]');
  };
  const rowText = row => {
    const parts = rowParts(row);
    const cells = parts.flatMap(part => $$('td, th, [role=gridcell], [role=rowheader], [data-cell]', part));
    const values = (cells.length ? cells : parts).map(e => clean(e.innerText || e.getAttribute('aria-label')))
      .filter(Boolean).map(v => v.replace(/\s*Connect\s*/ig, ' ').replace(/\s+/g, ' ').trim())
      .filter(Boolean);
    return { account: values.join(' | '), cells: values };
  };
  function state() {
    return { host: location.host, hostname: location.hostname, path: location.pathname,
      url: location.href, title: document.title, body: clean(document.body ? document.body.innerText : '') };
  }
  function rows() {
    const seen = new Set();
    return connectButtons().map(button => {
      const row = rowOf(button);
      if (!row) return null;
      const key = row.getAttribute('row-index') || row;
      if (seen.has(key)) return null;
      seen.add(key);
      const info = rowText(row);
      return { account: info.account, cells: info.cells, rowText: clean(row.innerText) };
    }).filter(Boolean).map((row, index) => ({ index, ...row }));
  }
  const pointFor = element => {
    element.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' });
    const r = element.getBoundingClientRect();
    let left = r.left + r.width / 2, top = r.top + r.height / 2;
    let win = element.ownerDocument.defaultView;
    while (win && win.frameElement) {
      const frame = win.frameElement.getBoundingClientRect();
      left += frame.left;
      top += frame.top;
      win = win.parent;
    }
    if (left < 0 || top < 0 || left >= innerWidth || top >= innerHeight) return null;
    return { x: left, y: top };
  };
  function resume() {
    const button = $all('button, [role=button]').filter(visible).find(e =>
      /^Continue working$/i.test(clean(e.innerText || e.getAttribute('aria-label') || e.value)));
    if (!button) return { found: false };
    const point = pointFor(button);
    return point ? { found: true, ...point } : { found: false, error: 'Continue working button is outside the visible page' };
  }
  function prepare(index) {
    $all('[data-edgeai-cyberark-target]').forEach(e => e.removeAttribute('data-edgeai-cyberark-target'));
    const current = rows();
    const hit = current.find(r => r.index === index);
    if (!hit) return { ok: false, error: 'account row is no longer available; list accounts again' };
    const button = connectButtons().find(b => {
      const row = rowOf(b);
      return row && rowText(row).account === hit.account;
    });
    if (!button) return { ok: false, error: 'Connect button is no longer available; list accounts again' };
    button.setAttribute('data-edgeai-cyberark-target', 'yes');
    const point = pointFor(button);
    if (!point) {
      return { ok: false, error: 'Connect button is outside the visible page after scrolling' };
    }
    return { ok: true, account: hit.account, cells: hit.cells, ...point };
  }
  return { state, rows, resume, prepare };
})()`
