package slack

// slackLib is an in-page helper library for Slack on the web (app.slack.com/client/<team>/<channel>).
// It only reads the DOM, except the small navigation helpers (openChannel, older, openThread,
// closeThread), which click or scroll the way a user would. It never reads tokens or calls Slack's APIs.
//
// It is an expression: Go evaluates `(slackLib).method(args)`.
//
// Hooks it relies on (data-qa attributes and id patterns):
//
//	sidebar     [role=treeitem]#<channelId> > [data-qa=channel-sidebar-channel] (attributes data-qa-channel-sidebar-
//	            channel-type / -is-muted / -is-starred / -section-id), name in [data-qa^=channel_sidebar_name_],
//	            sections are #sectionHeading-<id>. The list is virtual: scroll it to see every row
//	messages    [data-qa=message_pane] [data-qa=message_container][data-msg-ts], [data-qa=message_sender_name],
//	            [data-qa=message-text], [data-qa=reactji], [data-qa=reply_bar_count], day-divider-label
//	thread      [data-qa=threads_flexpane] (same message markup), close_flexpane
//	search      [data-qa=top_nav_search], [data-qa=search_result] with a[data-ts] and
//	            [data-qa=search_result_channel_name]
const slackLib = `(() => {
  const $ = (s, r) => (r || document).querySelector(s);
  const $$ = (s, r) => [...(r || document).querySelectorAll(s)];
  const sleep = ms => new Promise(r => setTimeout(r, ms));
  const norm = s => (s || '').normalize('NFD').replace(/[̀-ͯ]/g, '').toLowerCase().replace(/\s+/g, ' ').trim();
  const clean = s => (s || '').replace(/ /g, ' ').replace(/[ \t]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim();

  function richText(el) {
    let out = '';
    const walk = n => {
      if (n.nodeType === 3) { out += n.nodeValue; return; }
      if (n.nodeType !== 1) return;
      const tag = n.tagName;
      if (tag === 'IMG') { const a = n.getAttribute('alt'); if (a) out += a; return; }
      if (tag === 'BR') { out += '\n'; return; }
      if (/^(svg|STYLE|SCRIPT|BUTTON|TEMPLATE)$/.test(tag) || n.getAttribute('aria-hidden') === 'true' || n.hasAttribute('hidden')) return;
      const block = /^(P|DIV|LI|TR|H[1-6]|BLOCKQUOTE|PRE|UL|OL)$/.test(tag);
      if (block && out && !out.endsWith('\n')) out += '\n';
      if (tag === 'LI') out += '• ';
      const start = out.length;
      n.childNodes.forEach(walk);
      if (tag === 'A') {
        const h = n.getAttribute('href') || '', t = out.slice(start).trim();
        if (/^https?:/.test(h) && t !== h && !t.includes(h) && !/\.slack\.com\/(team|archives)\//.test(h)) out += ' <' + h + '>';
      }
    };
    walk(el);
    return clean(out);
  }

  const pathIds = () => { const m = location.pathname.match(/\/client\/([A-Z0-9]+)(?:\/([A-Za-z0-9]+))?/); return { team: m ? m[1] : '', view: m ? m[2] || '' : '' }; };
  const sidebarScroller = () => $('[data-qa=channel-sidebar] [data-qa=slack_kit_scrollbar]') || $('[data-qa=slack_kit_scrollbar]');

  function state() {
    const p = pathIds();
    const signin = /workspace-signin|\/signin|ssb\/redirect|\/sign_in/.test(location.href);
    const signed = !!$('[data-qa=channel-sidebar], [data-qa=top-nav], [data-qa=tab_rail_desktop]') && !signin;
    const cur = $('[data-qa=channel-sidebar-channel][data-qa-channel-sidebar-channel-is-selected=true]');
    const title = document.title.replace(/ - Slack$/, '');
    const m = title.match(/^(.*?)(?: \((?:Channel|DM)\))? - (.*)$/);
    return { host: location.hostname, url: location.href, team: p.team, view: p.view, signedIn: signed, login: signin,
      workspace: m ? m[2] : title, open: m ? m[1] : '', openId: cur ? cur.getAttribute('data-qa-channel-sidebar-channel-id') : '',
      redirectUrl: (location.pathname === '/ssb/redirect' || /\.slack\.com$/.test(location.hostname) && /ssb\/redirect/.test(location.pathname)) ? location.origin + '/' : '',
      signedInWorkspace: (() => { const a = $('[data-qa^=signedin_workspace_link]'); try { return a ? new URL(a.href).origin + '/' : ''; } catch (e) { return ''; } })() };
  }

  // The sidebar only exists in the Home view; leave Search, Activity, DMs ... for it.
  async function ensureHome() {
    if ($('[data-qa=channel-sidebar]')) return;
    const h = $('[data-qa=tab_rail_home_button]');
    if (h) h.click();
    for (let i = 0; i < 30 && !$('[data-qa=channel-sidebar]'); i++) await sleep(150);
    await sleep(300);
  }

  // Every sidebar row, scrolling the virtual list from top to bottom.
  async function channels() {
    await ensureHome();
    const sc = sidebarScroller();
    if (!sc) return { items: [] };
    const seen = new Map(), heads = new Map();
    const grab = () => {
      for (const e of $$('[data-qa=virtual-list-item]', sc)) {
        const id = e.id || '';
        if (id.startsWith('sectionHeading-')) { heads.set(id.slice(15), clean(e.innerText).split('\n')[0]); continue; }
        const c = $('[data-qa=channel-sidebar-channel]', e);
        if (!c) continue;
        const cid = c.getAttribute('data-qa-channel-sidebar-channel-id');
        if (!cid || seen.has(cid)) continue;
        const nm = $('[data-qa^=channel_sidebar_name_]', c);
        seen.set(cid, { id: cid, name: nm ? clean(nm.innerText) : clean(c.innerText).split('\n')[0],
          kind: c.getAttribute('data-qa-channel-sidebar-channel-type') || '', section: c.getAttribute('data-qa-channel-sidebar-channel-section-id') || '',
          starred: c.getAttribute('data-qa-channel-sidebar-is-starred') === 'true', muted: c.getAttribute('data-qa-channel-sidebar-channel-is-muted') === 'true',
          unread: /unread/.test(c.className + ' ' + (c.firstElementChild ? c.firstElementChild.className : '')) || /unread/.test(e.className) });
      }
    };
    sc.scrollTop = 0; await sleep(250); grab();
    for (let i = 0; i < 60; i++) {
      const before = sc.scrollTop;
      sc.scrollTop = before + Math.max(200, sc.clientHeight - 80);
      await sleep(180); grab();
      if (sc.scrollTop === before) break;
    }
    sc.scrollTop = 0;
    const items = [...seen.values()].map(c => (c.section = heads.get(c.section) || (c.starred ? 'Starred' : c.kind === 'im' || c.kind === 'mpim' ? 'Direct messages' : 'Channels'), c));
    return { items };
  }

  // Select a channel by id or name (exact, then substring), through its sidebar row.
  async function openChannel(spec) {
    const want = norm(spec).replace(/^#/, '');
    await ensureHome();
    const sc = sidebarScroller();
    if (!sc) return { ok: false, error: 'no sidebar' };
    const find = () => {
      const rows = $$('[data-qa=channel-sidebar-channel]', sc).map(c => {
        const nm = $('[data-qa^=channel_sidebar_name_]', c);
        return { c, id: c.getAttribute('data-qa-channel-sidebar-channel-id'), name: nm ? clean(nm.innerText) : '' };
      });
      return rows.find(r => r.id === spec) || rows.find(r => norm(r.name) === want) || null;
    };
    let hit = null, loose = null;
    sc.scrollTop = 0; await sleep(200);
    for (let i = 0; i < 60 && !hit; i++) {
      hit = find();
      if (!hit && !loose) {
        loose = $$('[data-qa=channel-sidebar-channel]', sc).map(c => { const nm = $('[data-qa^=channel_sidebar_name_]', c); return { c, id: c.getAttribute('data-qa-channel-sidebar-channel-id'), name: nm ? clean(nm.innerText) : '' }; })
          .find(r => norm(r.name).includes(want)) || null;
      }
      if (hit) break;
      const before = sc.scrollTop;
      sc.scrollTop = before + Math.max(200, sc.clientHeight - 80);
      await sleep(180);
      if (sc.scrollTop === before) break;
    }
    hit = hit || loose;
    if (!hit) return { ok: false };
    const wasUnread = /unread/.test(hit.c.className);
    // A channel that is already open keeps its scroll position (maybe far up), and Slack only loads a
    // little newer history per scroll: the caller reloads the page to land on the newest messages.
    if (hit.c.getAttribute('data-qa-channel-sidebar-channel-is-selected') === 'true') return { ok: true, id: hit.id, name: hit.name, already: true, wasUnread };
    hit.c.click();
    await sleep(900);
    return { ok: true, id: hit.id, name: hit.name, wasUnread };
  }

  const pane = scope => scope === 'thread' ? $('[data-qa=threads_flexpane] [data-qa=flexpane_body]') : $('[data-qa=message_pane]');
  const scroller = scope => { const p = pane(scope); return p && ($('[data-qa=slack_kit_scrollbar]', p) || p); };
  const dayOf = ts => new Date(ts * 1000);

  function messages(scope) {
    const p = pane(scope);
    if (!p) return { hasPane: false, messages: [] };
    const title = (document.title.replace(/ - Slack$/, '').split(' - ')[0].replace(/ \((?:Channel|DM)\)$/, ''));
    const out = [];
    let prevAuthor = '';
    for (const mc of $$('[data-qa=message_container]', p)) {
      const ts = mc.getAttribute('data-msg-ts') || (($('a[data-ts]', mc) || {}).getAttribute ? $('a[data-ts]', mc).getAttribute('data-ts') : '');
      const txt = $('[data-qa=message-text]', mc);
      const sn = $('[data-qa=message_sender_name]', mc);
      const author = sn ? clean(sn.innerText) : '';
      const atts = $$('[data-qa=message_attachment_default]', mc).map(a => clean(richText(a))).filter(Boolean);
      const files = $$('[data-qa=file_name]', mc).map(f => clean(f.innerText)).filter(Boolean);
      const reacts = $$('[data-qa=reactji]', mc).map(r => (r.getAttribute('aria-label') || '').replace(/, react with .* emoji$/, '').replace(/ reactions?$/, '')
        + ' ' + $$('img', r).map(i => i.getAttribute('alt') || '').join('')).map(s => s.trim()).filter(Boolean);
      const rb = $('[data-qa=reply_bar_count]', mc);
      let text = txt ? richText(txt) : '';
      if (!ts && !text && !atts.length) continue;
      const id = ts || '';
      out.push({ id, author, text, attachments: atts, files, reactions: reacts, replies: rb ? clean(rb.innerText) : '',
        time: id ? dayOf(parseFloat(id)).toISOString() : '', ts: id });
    }
    return { hasPane: true, title, messages: out, loading: !!$('[data-qa=loading_spinner],[data-qa=message_pane] [aria-busy=true]', p) };
  }

  // Scroll a pane up so Slack loads older messages.
  async function older(scope) {
    const s = scroller(scope);
    if (!s) return { ok: false };
    s.scrollTop = 0;
    await sleep(150);
    return { ok: true };
  }

  // The first unread message of the open channel: the one right after Slack's "New" line.
  async function unreadMarker() {
    for (let i = 0; i < 12; i++) {
      const items = $$('[data-qa=virtual-list-item]', pane('main'));
      const d = items.findIndex(e => e.id === 'message-list_unreadDivider');
      if (d >= 0) {
        const nx = items.slice(d + 1).find(e => /^message-list_\d+\.\d+$/.test(e.id));
        return { found: !!nx, ts: nx ? nx.id.slice(13) : '' };
      }
      await sleep(250);
    }
    return { found: false, ts: '' };
  }

  // Scroll message ts into view; returns a point on its text for a real click.
  async function locate(ts) {
    const li = document.getElementById('message-list_' + ts);
    if (!li) return { found: false };
    li.scrollIntoView({ block: 'center' });
    await sleep(400);
    const el = $('[data-qa=message-text]', li) || $('[data-qa=message_content]', li) || li;
    const r = el.getBoundingClientRect();
    return { found: true, x: r.left + 6, y: r.top + Math.min(r.height / 2, 12) };
  }

  function rowUnread(id) {
    const c = $('[data-qa=channel-sidebar-channel][data-qa-channel-sidebar-channel-id="' + id + '"]');
    return { found: !!c, unread: !!c && /unread/.test(c.className) };
  }

  // Back to the newest messages (a re-selected channel keeps its scroll position).
  async function newest() {
    for (let i = 0; i < 3; i++) { const s = scroller('main'); if (s) s.scrollTop = s.scrollHeight; await sleep(200); }
    return { ok: true };
  }

  // Open the thread of message ts (its reply bar), in the side pane.
  async function openThread(ts) {
    const p = pane('main');
    if (!p) return { ok: false, found: false };
    const mc = $$('[data-qa=message_container]', p).find(m => m.getAttribute('data-msg-ts') === ts);
    if (!mc) return { ok: false, found: false };
    const rb = $('[data-qa=reply_bar_count]', mc);
    if (!rb) return { ok: false, found: true, error: 'that message has no replies' };
    rb.click();
    for (let i = 0; i < 30; i++) { await sleep(150); if ($('[data-qa=threads_flexpane] [data-qa=message_container]')) return { ok: true, found: true }; }
    return { ok: false, found: true, error: 'the thread did not open' };
  }

  function closeThread() { const b = $('[data-qa=close_flexpane]'); if (b) b.click(); return { ok: !!b }; }

  function searchResults() {
    const items = $$('[data-qa=search_result]').map(r => {
      const a = $('a[data-ts]', r), ch = $('[data-qa=inline_channel_entity]', r), cn = $('[data-qa=inline_channel_entity__name]', r);
      const sn = $('[data-qa=message_sender_name]', r), tx = $('[data-qa=message-text]', r);
      const href = a ? a.getAttribute('href') : '';
      return { id: a ? a.getAttribute('data-ts') : '', channelId: ch ? ch.getAttribute('data-channel-id') : '', channel: cn ? clean(cn.innerText) : '',
        author: sn ? clean(sn.innerText) : '', time: a && a.getAttribute('data-ts') ? dayOf(parseFloat(a.getAttribute('data-ts'))).toISOString() : '',
        text: tx ? richText(tx) : clean(r.innerText).slice(0, 400), url: href, replies: ($('[data-qa=search_replies_count]', r) || {}).innerText || '' };
    });
    return { inSearch: !!$('[data-qa=search_view]'), n: items.length, first: items.length ? items[0].id + items[0].channelId : '',
      noResults: /No results|didn.t match any/i.test(($('[data-qa=search_view]') || {}).innerText || '') && !items.length, items };
  }
  return { state, channels, openChannel, newest, unreadMarker, locate, rowUnread, messages, older, openThread, closeThread, searchResults };
})()`
