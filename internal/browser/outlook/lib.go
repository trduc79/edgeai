package outlook

// mailLib is an in-page helper library for Outlook on the web ("new Outlook":
// outlook.cloud.microsoft/mail, outlook.office.com/mail, outlook.live.com/mail).
// It only reads the DOM, except the small navigation helpers (openFolder,
// openRow, growList, exitSearch), which click or scroll the way a user would,
// and moveRow, which moves one message through Outlook's own Move menu.
//
// It is an expression: Go evaluates `(mailLib).method(args)`.
//
// Hooks it relies on (checked against the live app; class names are generated
// and change between releases, so none are used for data):
//
//	folder tree  [role=tree] with [role=treeitem][data-folder-name]; level-1 items
//	             are Favorites (#favoritesRoot) and the mailboxes; the title attribute
//	             reads "Inbox - 1,329 items (600 unread)"; aria-selected marks the open one
//	message list [role=listbox] with [role=option][data-convid] rows (the list is
//	             virtualised: only ~12 rows exist at a time). The aria-label starts with
//	             flags: "Unread Has attachments <sender> <subject> ...". A row's text
//	             column has three children: sender (span[title] = address), subject +
//	             time (span[title] = full date), preview
//	reading pane [role=main]: subject = [role=heading][aria-level=3]; each message of
//	             the conversation = [data-itempart-id], with a sender button
//	             span[role=heading] [role=button][aria-label="From: Name"], recipients in
//	             [data-testid=RecipientWell] (rows "To:" / "Cc:"), the date in
//	             [data-testid=SentReceivedSavedTime], the body in [role=document] and
//	             attachments in a [role=listbox] of [role=option][aria-label]
//	search       input#topSearchInput; "Exit search" button inside [role=search]; no
//	             results = search active and no list
const mailLib = `(() => {
  const $ = (s, r) => (r || document).querySelector(s);
  const $$ = (s, r) => [...(r || document).querySelectorAll(s)];
  const sleep = ms => new Promise(r => setTimeout(r, ms));
  // Case- and accent-insensitive form, so "cam on" matches "cám ơn".
  const norm = s => (s || '').normalize('NFD').replace(/[̀-ͯ]/g, '')
    .replace(/đ/g, 'd').replace(/Đ/g, 'D').toLowerCase().replace(/\s+/g, ' ').trim();
  const clean = s => (s || '').replace(/\u00a0/g, ' ').replace(/[ \t]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim();
  const num = s => +String(s || '0').replace(/,/g, '');
  const FOLDER_TITLE = /^(.*) - ([\d,]+) items?(?: \(([\d,]+) unread\))?$/;
  const EMAIL = /[\w.+'-]+@[\w-]+(?:\.[\w-]+)+/;

  // Safe Links wraps every URL; show the real one.
  const unwrap = h => {
    try {
      const u = new URL(h);
      if (/(^|\.)safelinks\.protection\.outlook\.com$/i.test(u.hostname)) return u.searchParams.get('url') || h;
    } catch (e) {}
    return h;
  };

  // Text of rich content: blocks become lines, images their alt text, links keep their URL.
  function richText(el) {
    let out = '';
    const walk = n => {
      if (n.nodeType === 3) { out += n.nodeValue; return; }
      if (n.nodeType !== 1) return;
      const tag = n.tagName;
      if (tag === 'IMG') {
        const a = n.getAttribute('alt');
        if (a) out += a; else out += '[image]';
        return;
      }
      if (tag === 'BR') { out += '\n'; return; }
      if (/^(svg|STYLE|SCRIPT|BUTTON|TEMPLATE|HEAD)$/i.test(tag) || n.getAttribute('aria-hidden') === 'true') return;
      const block = /^(P|DIV|LI|TR|H[1-6]|BLOCKQUOTE|PRE|UL|OL|TABLE)$/.test(tag);
      if (block && out && !out.endsWith('\n')) out += '\n';
      if (tag === 'LI') out += '• ';
      if (tag === 'TD' || tag === 'TH') out += ' | ';
      const start = out.length;
      n.childNodes.forEach(walk);
      if (tag === 'A') {
        const h = unwrap(n.getAttribute('href') || '');
        const t = out.slice(start).trim();
        if (/^https?:/.test(h) && t !== h && !t.includes(h)) out += ' <' + h + '>';
      }
      if (block && !out.endsWith('\n')) out += '\n';
    };
    walk(el);
    return clean(out);
  }

  function scrollerOf(el) {
    for (let p = el; p; p = p.parentElement) {
      const oy = getComputedStyle(p).overflowY;
      if ((oy === 'auto' || oy === 'scroll') && p.scrollHeight > p.clientHeight + 5) return p;
    }
    return null;
  }

  const tree = () => $$('[role=tree]').find(t => $('[data-folder-name]', t)) || null;
  const rowsBox = () => $$('[role=listbox]').find(l => $('[role=option][data-convid]', l)) || null;
  // The list's scroll container sits inside the listbox (the rows are virtualised
// in it), so look at its descendants before its ancestors.
  const listScroller = () => {
    const lb = rowsBox();
    if (!lb) return null;
    return $$('*', lb).find(e => /auto|scroll/.test(getComputedStyle(e).overflowY) && e.scrollHeight > e.clientHeight + 5) || scrollerOf(lb);
  };
  const exitBtn = () => $$('[role=search] button').find(b => /exit search|close search/i.test((b.getAttribute('aria-label') || '') + ' ' + b.title));
  const searchInput = () => $('#topSearchInput') || $('[role=search] input');
  const searching = () => !!exitBtn();

  // Folders in tree order. Favorites repeat folders that also appear under their
  // mailbox; a favorite is kept only when it has no twin.
  function folderItems() {
    const t = tree();
    if (!t) return [];
    const all = [];
    let account = '', fav = false, stack = [];
    for (const it of $$('[role=treeitem]', t)) {
      const lvl = +it.getAttribute('aria-level') || 1;
      const title = it.getAttribute('title') || '';
      if (lvl === 1) {
        fav = it.id === 'favoritesRoot' || it.getAttribute('data-folder-name') === 'favorites';
        account = fav ? '' : (title || clean(it.innerText));
        stack = [];
        continue;
      }
      const m = title.match(FOLDER_TITLE);
      const name = m ? m[1] : (title || clean(it.innerText).split('\n')[0]);
      stack = stack.slice(0, lvl - 2);
      stack[lvl - 2] = name;
      all.push({
        name, path: stack.join('/'), id: it.getAttribute('data-folder-name') || '', account, favorite: fav,
        items: m ? num(m[2]) : undefined, unread: m && m[3] ? num(m[3]) : 0,
        selected: it.getAttribute('aria-selected') === 'true', level: lvl - 1, el: it,
      });
    }
    const real = new Set(all.filter(f => !f.favorite).map(f => norm(f.name)));
    const out = all.filter(f => !f.favorite || !real.has(norm(f.name)));
    out.forEach((f, i) => { f.index = i; });
    return out;
  }
  const strip = ({ el, ...r }) => r;

  // A list row. Sender, subject, time and preview come from the layout of the
  // text column (three children), never from class names.
  function parseRow(o) {
    const label = o.getAttribute('aria-label') || '';
    const sender = $('span[title]', o);
    // The label is "<status words> <sender> <subject> ...": the words before the
    // sender are the flags (Unread, Replied, Has attachments, Flagged...).
    const sname = sender ? clean(sender.textContent) : '';
    const at = sname ? label.indexOf(sname) : -1;
    const flags = at >= 0 ? label.slice(0, at) : label.slice(0, 40);
    let col = sender;
    // The sender line (badge, sender, hover buttons) also has three children;
    // it is recognisable by the action buttons, so skip it and go on up.
    const isHeader = e => !!e.querySelector(':scope > * > button, :scope > button');
    while (col && col !== o && (col.children.length < 3 || isHeader(col))) col = col.parentElement;
    const kids = col && col !== o ? [...col.children] : [];
    const spans = kids[1] ? $$('span', kids[1]) : [];
    const timeEl = spans.filter(s => s.title).pop();
    const subjEl = spans.find(s => !s.title && s.textContent.trim());
    const title = sender ? sender.getAttribute('title') || '' : '';
    return {
      id: o.getAttribute('data-convid') || '',
      from: sender ? clean(sender.textContent) : '',
      fromEmail: (title.match(EMAIL) || [''])[0] || undefined,
      subject: subjEl ? clean(subjEl.textContent) : '',
      time: timeEl ? (timeEl.getAttribute('title') || clean(timeEl.textContent)) : '',
      preview: kids[2] ? clean(kids[2].innerText) : '',
      unread: /unread/i.test(flags) || (subjEl ? +getComputedStyle(subjEl).fontWeight >= 600 : false) || undefined,
      attachments: /has attachments/i.test(flags) || undefined,
      flagged: /flagged/i.test(flags) || undefined,
      selected: o.getAttribute('aria-selected') === 'true' || undefined,
    };
  }

  // The pane is ready when its subject and a message body are shown. (Outlook
  // leaves a shimmer element in a loaded pane, so that is no loading signal.)
  // Items that are not ordinary email have no body: accept the subject alone
  // after a grace period.
  const paneHead = () => { const m = $('[role=main]'); return m && $('[role=heading][aria-level="3"]', m); };
  const paneDoc = () => { const m = $('[role=main]'); return m && $('[role=document]', m); };

  // Pick a folder from the pane. spec: {index} or {text}, optional {mailbox}.
  function pickFolder(spec) {
    let fs = folderItems();
    if (!fs.length) return { ok: false, error: 'the folder pane is not loaded' };
    if (spec.mailbox) {
      const mb = norm(spec.mailbox);
      fs = fs.filter(f => norm(f.account).includes(mb));
      if (!fs.length) return { ok: false, error: 'no mailbox in the folder pane matches "' + spec.mailbox + '" (collapsed mailboxes are not listed)' };
    }
    const where = f => f.index + ' ' + (f.account ? f.account + ': ' : '') + f.path;
    let pick = null;
    if (spec.index !== undefined) pick = fs.find(f => f.index === spec.index);
    else {
      const q = norm(spec.text);
      const tiers = [f => norm(f.id) === q, f => norm(f.name) === q, f => norm(f.path) === q,
        f => norm(f.name).startsWith(q), f => norm(f.name).includes(q)];
      for (const test of tiers) {
        const hit = fs.filter(test);
        if (hit.length === 1) { pick = hit[0]; break; }
        if (hit.length > 1) {
          const own = hit.filter(f => !f.account || f.account === hit[0].account);
          if (own.length === 1) { pick = own[0]; break; }
          return { ok: false, error: 'several folders match', candidates: hit.slice(0, 8).map(where) };
        }
      }
    }
    if (!pick) return { ok: false, error: 'no such folder', candidates: fs.slice(0, 12).map(where) };
    return { ok: true, pick };
  }

  // A list row by its data-convid, scrolling the virtualised list to it when needed.
  async function findRow(id) {
    const find = () => $$('[role=option][data-convid]').find(o => o.getAttribute('data-convid') === id);
    let o = find();
    if (o) return o;
    const sc = listScroller();
    if (!sc) return null;
    sc.scrollTop = 0;
    await sleep(500);
    for (let i = 0; i < 120 && !(o = find()); i++) {
      const before = sc.scrollTop;
      sc.scrollTop += Math.max(200, sc.clientHeight * 0.7);
      await sleep(350);
      if (sc.scrollTop === before) break;
    }
    return o || null;
  }

  const keyed = () => {
    const t = tree();
    let stack = [];
    return t ? $$('[role=treeitem]', t).map(el => {
      const lvl = +el.getAttribute('aria-level') || 1;
      const title = el.getAttribute('title') || '';
      const m = title.match(FOLDER_TITLE);
      stack = stack.slice(0, lvl - 1);
      stack[lvl - 1] = m ? m[1] : (title || clean(el.innerText).split('\n')[0]);
      return { el, key: stack.join('/'), lvl };
    }) : [];
  };
  return {
    state() {
      const t = tree();
      const sel = t && $('[role=treeitem][aria-selected=true]', t);
      const title = sel ? (sel.getAttribute('title') || '') : '';
      const m = title.match(FOLDER_TITLE);
      return {
        host: location.hostname, path: location.pathname, url: location.href,
        signedIn: !!t, searching: searching(),
        folder: sel ? (m ? m[1] : title) : '',
        folderItems: m ? num(m[2]) : 0, folderUnread: m && m[3] ? num(m[3]) : 0,
      };
    },

    folders() { return folderItems().map(strip); },

    // Every entry of the folder pane with its open/closed state and where its chevron is, so
    // Go can click it with a real mouse (Outlook ignores synthetic clicks there). key is the
    // path of names from the mailbox header down.
    paneItems() {
      return keyed().map(({ el, key, lvl }) => {
        const btn = $$('button', el).find(x => x.offsetWidth && x.offsetHeight);
        const r = (btn || el).getBoundingClientRect();
        const fav = el.id === 'favoritesRoot' || el.getAttribute('data-folder-name') === 'favorites';
        return { key, lvl, title: el.getAttribute('title') || '', expanded: el.getAttribute('aria-expanded'), fav,
          has: !!btn, x: r.left + r.width / 2, y: r.top + r.height / 2 };
      });
    },

    // spec: {index} or {text}, optional {mailbox}. Match order for text: id, name, path, name prefix, name substring.
    async openFolder(spec) {
      const r = pickFolder(spec);
      if (!r.ok) return r;
      const pick = r.pick;
      if (!(pick.selected && !searching())) pick.el.click();
      for (let i = 0; i < 40; i++) {
        await sleep(200);
        if (pick.el.getAttribute('aria-selected') === 'true') break;
      }
      return { ok: true, folder: strip(pick) };
    },

    // Where to aim a real (trusted) mouse event at a list row, without opening it.
    async rowPoint(id) {
      const o = await findRow(id);
      if (!o) return { ok: false, error: 'that message is no longer in the list' };
      o.scrollIntoView({ block: 'nearest' });
      await sleep(150);
      const r = o.getBoundingClientRect();
      return { ok: true, x: r.left + r.width * 0.6, y: r.top + r.height / 2, row: parseRow(o) };
    },

    // The select-checkbox of a list row (selecting does not open the message), after the
    // row was hovered: its {x, y} and whether it is ticked.
    rowCheck(id) {
      const o = $$('[role=option][data-convid]').find(r => r.getAttribute('data-convid') === id);
      if (!o) return { ok: false, error: 'that message is no longer in the list' };
      const cb = $('[role=checkbox]', o);
      if (!cb) return { ok: false, error: 'the row has no select checkbox' };
      const r = cb.getBoundingClientRect();
      return { ok: r.width > 0, x: r.left + r.width / 2, y: r.top + r.height / 2, checked: cb.getAttribute('aria-checked') === 'true' };
    },

    // The quick-action buttons of a row (read/unread, flag, pin, delete); they are only
    // laid out while the mouse is over the row.
    rowButtons(id) {
      const o = $$('[role=option][data-convid]').find(r => r.getAttribute('data-convid') === id);
      if (!o) return { ok: false, error: 'that message is no longer in the list' };
      return { ok: true, buttons: $$('button', o).map(b => {
        const r = b.getBoundingClientRect();
        return { label: clean(b.getAttribute('aria-label') || b.textContent), shown: r.width > 0 && r.height > 0, x: r.left + r.width / 2, y: r.top + r.height / 2 };
      }) };
    },

    // Ids of the rows that are ticked.
    checkedRows() {
      return $$('[role=option][data-convid]').filter(o => { const c = $('[role=checkbox]', o); return c && c.getAttribute('aria-checked') === 'true'; })
        .map(o => o.getAttribute('data-convid'));
    },

    // A ribbon (toolbar) button whose label matches src (a regex source, case-insensitive).
    ribbon(src) {
      const re = new RegExp(src, 'i');
      const lab = e => clean(e.getAttribute('aria-label') || e.textContent);
      const b = $$('[role=toolbar] button, [role=tabpanel] button').find(e => e.offsetWidth && re.test(lab(e)));
      if (!b) return { ok: false };
      const r = b.getBoundingClientRect();
      return { ok: true, label: lab(b), x: r.left + r.width / 2, y: r.top + r.height / 2,
        disabled: b.disabled || b.getAttribute('aria-disabled') === 'true' };
    },

    // Screen position of a folder-pane entry. spec: {index} | {text} (+{mailbox}) for a folder,
    // {root} (words of the mailbox name) for a mailbox header.
    folderPoint(spec) {
      let el = null, folder = {};
      if (spec.root !== undefined) {
        const q = norm(spec.root);
        const t = tree();
        el = t && $$('[role=treeitem][aria-level="1"]', t).find(i => norm(i.getAttribute('title') || i.textContent).includes(q)) || null;
        if (!el) return { ok: false, error: 'no mailbox header matches "' + spec.root + '"' };
      } else {
        const r = pickFolder(spec);
        if (!r.ok) return { ok: false, error: r.error, candidates: r.candidates };
        el = r.pick.el; folder = strip(r.pick);
      }
      el.scrollIntoView({ block: 'nearest' });
      const b = el.getBoundingClientRect();
      return { ok: true, x: b.left + Math.min(b.width / 2, 120), y: b.top + b.height / 2, folder };
    },

    // Search scope: the filter button's label reads "Search filters, All folders, ..." or
    // "..., Current folder, ...". The scope select exists only while the filter panel is open.
    scopeInfo() {
      const b = $('#filtersButtonId');
      const s = $('#FoldersDropdown');
      const r = b ? b.getBoundingClientRect() : null;
      return { label: b ? (b.getAttribute('aria-label') || '') : '', hasButton: !!b, x: r ? r.left + r.width / 2 : 0, y: r ? r.top + r.height / 2 : 0,
        hasSelect: !!s && s.offsetWidth > 0, value: s ? s.value : '' };
    },

    // Set the scope select (a plain native select) and report what it holds.
    scopeSet(value) {
      const s = $('#FoldersDropdown');
      if (!s || !s.offsetWidth) return { ok: false };
      s.value = value;
      s.dispatchEvent(new Event('input', { bubbles: true }));
      s.dispatchEvent(new Event('change', { bubbles: true }));
      return { ok: s.value === value, value: s.value, text: s.options[s.selectedIndex] ? s.options[s.selectedIndex].text : '' };
    },

    // The "Search" button of the filter panel (next to the scope select).
    panelSearchButton() {
      const s = $('#FoldersDropdown');
      let p = s;
      for (let i = 0; p && i < 10; i++, p = p.parentElement) {
        const b = $$('button', p).find(x => x.offsetWidth && clean(x.textContent) === 'Search');
        if (b) { const r = b.getBoundingClientRect(); return { ok: true, x: r.left + r.width / 2, y: r.top + r.height / 2 }; }
      }
      return { ok: false };
    },

    blurActive() { if (document.activeElement && document.activeElement.blur) document.activeElement.blur(); return true; },

    // The inline name box that "Create new folder" opens inside the folder pane.
    treeInput() {
      const t = tree();
      const i = t && $$('input', t).find(e => e.offsetWidth && e.offsetHeight);
      if (!i) return { ok: false };
      const r = i.getBoundingClientRect();
      return { ok: true, x: r.left + Math.min(r.width / 2, 80), y: r.top + r.height / 2 };
    },
    treeInputValue() { const t = tree(); const i = t && $$('input', t).find(e => e.offsetWidth); return { value: i ? i.value : '' }; },

    // The focused element and any visible text inputs (the inline "new folder" box).
    focusInfo() {
      const a = document.activeElement;
      const vis = e => e.offsetWidth && e.offsetHeight;
      const pos = e => { const r = e.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; };
      return {
        active: a ? { tag: a.tagName, label: a.getAttribute('aria-label') || '', value: a.value || '', role: a.getAttribute('role') || '', inTree: !!a.closest('[role=tree]') } : null,
        inputs: $$('input, [contenteditable=true]').filter(vis).filter(e => e.id !== 'topSearchInput').map(e => ({ tag: e.tagName, label: e.getAttribute('aria-label') || e.placeholder || '', value: e.value || '', inTree: !!e.closest('[role=tree]'), ...pos(e) })),
        dialog: this.dialog(),
      };
    },

    // What a dialog or popup currently shows: its title, inputs, buttons and list entries.
    dialog() {
      const vis = e => e.offsetWidth && e.offsetHeight && getComputedStyle(e).visibility !== 'hidden';
      const lab = e => clean(e.getAttribute('aria-label') || e.textContent).slice(0, 60);
      const d = $$('[role=dialog], [role=alertdialog]').filter(vis).pop();
      if (!d) return { ok: false };
      const pos = e => { const r = e.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; };
      return { ok: true, title: lab(d),
        inputs: $$('input, textarea, [contenteditable=true]', d).filter(vis).map(e => ({ label: e.getAttribute('aria-label') || e.placeholder || '', value: e.value || '', ...pos(e) })),
        buttons: $$('button', d).filter(vis).map(e => ({ label: lab(e), disabled: e.disabled || e.getAttribute('aria-disabled') === 'true', ...pos(e) })),
        entries: $$('[role=treeitem], [role=option], [role=listitem], [role=row]', d).filter(vis).map(e => ({ label: lab(e), role: e.getAttribute('role'), selected: e.getAttribute('aria-selected') === 'true', ...pos(e) })).slice(0, 60) };
    },

    // Visible menu items (any open menu or submenu) with their screen position.
    menuItems() {
      const lab = e => clean(e.getAttribute('aria-label') || e.textContent).slice(0, 80);
      return $$('[role=menuitem], [role=menuitemcheckbox], [role=menuitemradio]').filter(e => e.offsetWidth && e.offsetHeight && getComputedStyle(e).visibility !== 'hidden').map(e => {
        const r = e.getBoundingClientRect();
        return { label: lab(e), role: e.getAttribute('role'), x: r.left + r.width / 2, y: r.top + r.height / 2,
          popup: !!e.getAttribute('aria-haspopup') || e.getAttribute('aria-expanded') !== null,
          disabled: e.getAttribute('aria-disabled') === 'true', checked: e.getAttribute('aria-checked') === 'true' };
      });
    },

    // Resolve a folder without opening it (the move destination).
    resolveFolder(spec) {
      const r = pickFolder(spec);
      return r.ok ? { ok: true, folder: strip(r.pick) } : r;
    },

    // A list row by id, without opening it (so nothing is marked as read).
    async describeRow(id) {
      const o = await findRow(id);
      return o ? { ok: true, row: parseRow(o) } : { ok: false, error: 'that message is no longer in the list' };
    },

    // Move the message with list id to folder dest ({name, account}) through
    // Outlook's own "Move > Move to a different folder" menu. It never guesses: when
    // the picker offers several matches it stops and lists them.
    async moveRow(id, dest) {
      const o = await findRow(id);
      if (!o) return { ok: false, error: 'that message is no longer in the list' };
      const row = parseRow(o);
      const visible = e => !!(e.offsetWidth || e.offsetHeight || e.getClientRects().length);
      const label = e => clean(e.getAttribute('aria-label') || e.textContent);
      const waitFor = async (f, n) => { for (let i = 0; i < (n || 25); i++) { const v = f(); if (v) return v; await sleep(200); } return null; };
      const item = re => $$('[role=menuitem], [role=menuitemcheckbox], [role=menuitemradio]').find(e => visible(e) && re.test(label(e)));
      const bail = async error => {
        for (let i = 0; i < 3; i++) {
          document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', keyCode: 27, bubbles: true }));
          await sleep(150);
        }
        return { ok: false, error };
      };
      o.scrollIntoView({ block: 'nearest' });
      const rc = o.getBoundingClientRect();
      o.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, view: window, button: 2,
        clientX: rc.left + rc.width / 2, clientY: rc.top + rc.height / 2 }));
      const mv = await waitFor(() => item(/^move\b/i));
      if (!mv) return bail('the message context menu has no "Move" item (is Outlook in English?)');
      mv.click();
      mv.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      const other = await waitFor(() => item(/different folder|another folder/i));
      if (!other) return bail('the Move menu has no "Move to a different folder" item');
      other.click();
      const box = await waitFor(() => $$('input').find(i => visible(i) && i.id !== 'topSearchInput' && !i.closest('[role=search]')
        && (i.closest('[role=dialog], [role=listbox], [role=menu], [data-popper-placement]') || /folder|search/i.test((i.placeholder || '') + (i.getAttribute('aria-label') || '')))), 40);
      if (!box) return bail('the folder picker did not open');
      box.focus();
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(box, dest.name);
      box.dispatchEvent(new Event('input', { bubbles: true }));
      await sleep(1200);
      const root = box.closest('[role=dialog], [role=menu], [data-popper-placement]') || document.body;
      const cands = () => $$('[role=treeitem], [role=option], [role=menuitem]', root).filter(e => visible(e) && e !== box
        && norm(label(e)).includes(norm(dest.name)));
      await waitFor(() => cands().length, 15);
      let hit = cands();
      const exact = hit.filter(e => norm(label(e)).startsWith(norm(dest.name)));
      if (exact.length) hit = exact;
      if (hit.length > 1 && dest.account) {
        const mine = hit.filter(e => norm(label(e)).includes(norm(dest.account)));
        if (mine.length) hit = mine;
      }
      if (!hit.length) return bail('the folder picker shows no folder called "' + dest.name + '"');
      if (hit.length > 1) return bail('the folder picker shows several matches, not moving: ' + hit.slice(0, 6).map(label).join(' | '));
      hit[0].click();
      await sleep(400);
      const ok = root === document.body ? null : $$('button', root).find(b => visible(b) && /^(move|ok|select)$/i.test(label(b)));
      if (ok) ok.click();
      // Verified by the result: the row must leave the list.
      for (let i = 0; i < 30; i++) {
        await sleep(300);
        if (!$$('[role=option][data-convid]').some(r => r.getAttribute('data-convid') === id)) return { ok: true, moved: true, subject: row.subject, from: row.from };
      }
      return bail('the move was not confirmed: the message is still in the list');
    },

    // Rows; in search results Outlook tags each row with the folder it lives in (a chip
    // with the folder name), which is added as folder when it can be found.
    rows() {
      const names = new Set(folderItems().map(f => norm(f.name)));
      return $$('[role=option][data-convid]', rowsBox() || document.body).map(o => {
        const r = parseRow(o);
        const chip = $$('span, div, button', o).filter(e => e.children.length === 0 && names.has(norm(e.textContent))).pop();
        if (chip) r.folder = clean(chip.textContent);
        return r;
      });
    },

    // Cheap fingerprint of the list, to tell when it stopped changing.
    listSig() {
      const rs = $$('[role=option][data-convid]', rowsBox() || document.body);
      const region = $('[role=complementary]') || document;
      return {
        sig: rs.map(r => r.getAttribute('data-convid').slice(-12)).join(','), rows: rs.length,
        busy: !!$('[role=progressbar], [aria-busy=true]', region), searching: searching(),
        hasList: !!rowsBox(),
      };
    },

    listTop() { const sc = listScroller(); if (sc) sc.scrollTop = 0; return !!sc; },

    growList() {
      const sc = listScroller();
      if (!sc) return { ok: false };
      const before = sc.scrollTop;
      sc.scrollTop += Math.max(200, sc.clientHeight * 0.7);
      return { ok: true, moved: sc.scrollTop !== before };
    },

    // Open a message by its list id (data-convid), scrolling the list to it when needed.
    async openRow(id) {
      const o = await findRow(id);
      if (!o) return { ok: false, error: 'that message is no longer in the list' };
      const row = parseRow(o);
      if (o.getAttribute('aria-selected') !== 'true') o.click();
      // The pane must show the message just clicked, not the previous one.
      const same = () => {
        const h = paneHead();
        if (!h) return false;
        const a = norm(h.getAttribute('title') || h.textContent), b = norm(row.subject);
        return !b || a.includes(b) || b.includes(a);
      };
      for (let i = 0; i < 60; i++) {
        await sleep(250);
        if (o.getAttribute('aria-selected') === 'true' && same() && (paneDoc() || i >= 16)) { await sleep(300); break; }
      }
      return { ok: true, wasUnread: !!row.unread, subject: row.subject, from: row.from, ready: !!paneHead() };
    },

    // The conversation shown in the reading pane.
    message() {
      const main = $('[role=main]');
      if (!main) return { ok: false };
      const head = $('[role=heading][aria-level="3"]', main);
      const items = $$('[data-itempart-id]', main);
      const msgs = [];
      let collapsed = 0;
      for (const it of items) {
        const doc = $('[role=document]', it);
        if (!doc) { collapsed++; continue; }
        const from = $('span[role=heading] [role=button][aria-label]', it);
        const rec = {};
        for (const lab of $$('[data-testid=RecipientWell] label', it)) {
          const row = lab.closest('[role=presentation]') || lab.parentElement.parentElement;
          const kind = norm(lab.textContent).replace(/:$/, '');
          const people = $$('[role=button][aria-label]', row).map(b => clean(b.getAttribute('aria-label')));
          if (people.length) rec[kind] = people;
        }
        const att = $$('[role=listbox] [role=option][aria-label]', it).map(a => clean(a.getAttribute('aria-label')));
        const t = $('[data-testid=SentReceivedSavedTime]', it);
        msgs.push({
          from: from ? clean(from.getAttribute('aria-label')).replace(/^[^:]{1,30}:\s*/, '') : '',
          to: rec.to, cc: rec.cc, time: t ? clean(t.textContent) : '',
          text: richText(doc), attachments: att.length ? att : undefined,
        });
      }
      let fallback = '';
      if (!msgs.length) {
        // Not an ordinary email (a Viva Engage thread, a calendar notice...): give the pane's text.
        const sc = $('.customScrollBar', main) || main;
        fallback = richText(sc);
      }
      return {
        ok: true, subject: head ? clean(head.getAttribute('title') || head.textContent) : '',
        messages: msgs, collapsed, fallback,
      };
    },

    // Search state: tells when results (or "nothing found") have appeared.
    searchState() {
      const input = searchInput();
      const rs = $$('[role=option][data-convid]', rowsBox() || document.body).length;
      return {
        searching: searching(), query: input ? input.value : '', rows: rs, hasList: !!rowsBox(),
        busy: !!$('[role=progressbar], [aria-busy=true]', $('[role=complementary]') || document),
      };
    },

    exitSearch() {
      const b = exitBtn();
      if (!b) return { ok: true, already: true };
      b.click();
      return { ok: true };
    },
  };
})()`
