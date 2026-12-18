package teams

// teamsLib is an in-page helper library for Microsoft Teams web (new Teams,
// "v2"): personal (teams.live.com/v2) and work/school (teams.cloud.microsoft,
// teams.microsoft.com). Both share the same front end, so one parser serves
// both. Everything here only reads the DOM, except the small navigation helpers
// (showChats, open, older, searchTab, searchNext), which click or scroll the
// way a user would.
//
// It is an expression: Go evaluates `(teamsLib).method(args)`.
//
// Hooks it relies on (stable data-tid attributes and id patterns):
//
//	chat list   [role=treeitem] > [id^="title-chat-list-item_<conversationId>"],
//	            time-chat-list-item_<id>, message-preview-chat-list-item_<id>
//	            channels: title-channel-list-item-<id>, title-team-list-item-<id>
//	messages    #message-body-<mid> (chat messages, channel posts and replies),
//	            #content-<mid>, #author-<mid>, #timestamp-<mid>, #edited-<mid>,
//	            [data-reply-chain-id] (thread root), #response-summary-<mid>
//	open conv.  #chat-header-<id>, or [data-track-thread-id] in channel views
//	search      [data-tid=search-card], [id^=serp-message-card-content-<mid>],
//	            [data-tid=<kind>-tab], [data-tid=search-no-results]
const teamsLib = `(() => {
  const $ = (s, r) => (r || document).querySelector(s);
  const $$ = (s, r) => [...(r || document).querySelectorAll(s)];
  const sleep = ms => new Promise(r => setTimeout(r, ms));
  // Case- and accent-insensitive form, so "cam on" matches "cám ơn".
  const norm = s => (s || '').normalize('NFD').replace(/[̀-ͯ]/g, '')
    .replace(/đ/g, 'd').replace(/Đ/g, 'D').toLowerCase().replace(/\s+/g, ' ').trim();
  const flavor = () => /(^|\.)teams\.live\.com$/.test(location.hostname) ? 'personal' : 'work';
  const clean = s => (s || '').replace(/ /g, ' ').replace(/[ \t]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim();

  // Text of rich content: emoji images become their alt text, blocks become
  // lines, links keep their URL, other images become [image].
  function richText(el, skip) {
    let out = '';
    const walk = n => {
      if (n.nodeType === 3) { out += n.nodeValue; return; }
      if (n.nodeType !== 1) return;
      if (skip && skip(n)) return;
      const tag = n.tagName;
      if (tag === 'IMG') {
        const a = n.getAttribute('alt');
        if (a) out += a;
        else if (n.getAttribute('role') !== 'presentation') out += '[image]';
        return;
      }
      if (tag === 'BR') { out += '\n'; return; }
      if (/^(svg|STYLE|SCRIPT|BUTTON|TEMPLATE)$/.test(tag) || n.getAttribute('aria-hidden') === 'true') return;
      const block = /^(P|DIV|LI|TR|H[1-6]|BLOCKQUOTE|PRE|UL|OL|TABLE)$/.test(tag);
      if (block && out && !out.endsWith('\n')) out += '\n';
      if (tag === 'LI') out += '• ';
      if (tag === 'TD' || tag === 'TH') out += ' | ';
      const start = out.length;
      n.childNodes.forEach(walk);
      if (tag === 'A') {
        const h = n.getAttribute('href') || '';
        const t = out.slice(start).trim();
        if (/^https?:/.test(h) && t !== h && !t.includes(h) && !h.includes('teams.') ) out += ' <' + h + '>';
      }
      if (block && !out.endsWith('\n')) out += '\n';
    };
    walk(el);
    return clean(out);
  }

  // Conversation id of the chat or channel open in the main pane: a chat's
  // header carries it; channel views carry it on their toolbar buttons.
  const openId = () => {
    const h = $('[id^="chat-header-"]');
    if (h) return h.id.slice('chat-header-'.length);
    const b = $('[data-tid=app-layout-area--main] [data-track-thread-id], [data-tid=app-layout-area--header] [data-track-thread-id]');
    return b ? b.getAttribute('data-track-thread-id') : '';
  };
  const pane = () => $('[data-tid=message-pane-layout]') || $('[data-tid=app-layout-area--main]') || document;
  const threadView = () => !!$('[data-tid=channel-replies-viewport]');
  const TITLE = '[id^="title-chat-list-item_"], [id^="title-channel-list-item-"]';
  const after = (el, prefix) => el.id.slice(prefix.length);
  // Attachment previews (video players, file cards) add noise to the text; files are listed separately.
  const isAttachment = n => n.dataset && /^(file-attachment-grid|video-attachment-root|file-preview-root)$/.test(n.dataset.tid || '');

  function scrollerOf(el) {
    for (let p = el; p; p = p.parentElement) {
      const oy = getComputedStyle(p).overflowY;
      if ((oy === 'auto' || oy === 'scroll') && p.scrollHeight > p.clientHeight + 5) return p;
    }
    return null;
  }

  // Chat list entries in list order (most recent first within each folder).
  function chatItems() {
    const seen = new Set(), out = [];
    for (const it of $$('[role=treeitem]')) {
      if (it.dataset.conversationFolder === 'true') continue;
      const t = $(TITLE, it);
      if (!t || t.closest('[role=treeitem]') !== it) continue;
      const channel = t.id.startsWith('title-channel-list-item-');
      const id = channel ? after(t, 'title-channel-list-item-') : after(t, 'title-chat-list-item_');
      if (seen.has(id)) continue;
      seen.add(id);
      const v = it.getAttribute('data-fui-tree-item-value') || '';
      const k = v.match(/OneGQL_(\w+?)(?:Conversation)?\|[^\/]*$/);
      const folderEl = it.parentElement && it.parentElement.closest('[role=treeitem][data-conversation-folder=true]');
      const head = folderEl && $('[data-testid=conversation-folder-header]', folderEl);
      const prev = $('[id^="message-preview-chat-list-item_"], [id^="preview-channel-list-item-"]', it);
      const teamEl = channel && it.parentElement && it.parentElement.closest('[role=treeitem][data-item-type=team]');
      const teamTitle = teamEl && $('[id^="title-team-list-item-"]', teamEl);
      out.push({
        index: out.length, id, title: clean(t.innerText),
        team: teamTitle ? clean(teamTitle.innerText) : undefined,
        time: clean(($('[id^="time-chat-list-item_"], [id^="time-channel-list-item-"]', it) || {}).innerText),
        preview: prev ? richText(prev) : '',
        kind: k ? k[1].replace(/^(OneOnOne|Group|Meeting|SelfChat|Self)Chat$/, '$1') : (it.dataset.itemType || ''),
        folder: head ? clean(head.innerText).split('\n')[0] : '',
        muted: /muted/.test(it.dataset.itemType || '') || undefined,
        unread: (+getComputedStyle(t).fontWeight >= 600 || /unread/i.test(it.getAttribute('aria-labelledby') || '')) || undefined,
        el: it,
        // Items of collapsed folders/teams have no box: keep them after the visible ones.
        top: it.getBoundingClientRect().height ? it.getBoundingClientRect().top : 1e9 + out.length,
      });
    }
    // On-screen order (DOM order can lag while the list re-renders).
    out.sort((a, b) => a.top - b.top);
    out.forEach((x, i) => { x.index = i; delete x.top; });
    return out;
  }
  const strip = ({ el, ...r }) => r;

  // Messages in the open pane: chat messages, channel posts, their replies,
  // and the thread view. Each has #message-body-<id> (ids are epoch ms).
  function messageList() {
    const out = [], seen = new Set();
    for (const el of $$('[id^="message-body-"]', pane())) {
      const mid = el.id.slice('message-body-'.length);
      if (!/^\d+$/.test(mid) || seen.has(mid)) continue;
      seen.add(mid);
      // System events: "X added Y", "Meeting started", ...
      if (el.dataset.tid === 'control-message-renderer') {
        const c = document.getElementById('content-control-message-' + mid) || el;
        out.push({ id: mid, time: '', author: '', event: true, text: richText(c) });
        continue;
      }
      const content = document.getElementById('content-' + mid);
      const qc = content && $('[data-tid=quoted-reply-card]', content);
      let quote = null;
      if (qc) {
        const sp = $$('span[dir=auto]', qc);
        quote = {
          author: clean((sp[0] || {}).innerText),
          time: clean(($('[data-tid=quoted-reply-timestamp]', qc) || {}).innerText),
          text: clean(($('[data-tid=quoted-reply-preview-content]', qc) || {}).innerText),
        };
      }
      const skip = n => isAttachment(n) || (n.dataset && (n.dataset.messageObject === 'quoted-reply' || n.dataset.tid === 'quoted-reply-card'));
      const t = document.getElementById('timestamp-' + mid);
      const a = document.getElementById('author-' + mid);
      const subj = document.getElementById('subject-line-' + mid);
      const chain = $('[data-reply-chain-id]', el);
      const root = chain ? chain.dataset.replyChainId : '';
      const summary = document.getElementById('response-summary-' + mid);
      const files = $$('[data-tid^="file-chiclet-"]', el).map(e => e.dataset.tid.slice('file-chiclet-'.length));
      const reactions = $$('[data-tid=diverse-reaction-pill-button]', el)
        .map(e => clean(e.innerText).replace(/\s+/g, ' ').replace(/ reactions?\.?$/i, '')).filter(Boolean);
      const card = document.getElementById('adaptive-card-' + mid);
      let text = content ? richText(content, skip) : '';
      if (!text && card) text = '[card] ' + richText(card);
      out.push({
        id: mid,
        time: t ? (t.getAttribute('datetime') || '') : '',
        author: a ? clean(a.innerText) : '',
        subject: subj ? clean(subj.innerText) || undefined : undefined,
        text,
        replyTo: quote || undefined,
        thread: root && root !== mid ? root : undefined,
        post: (root && root === mid) || undefined,
        replies: summary ? clean(summary.innerText) || undefined : undefined,
        edited: !!document.getElementById('edited-' + mid) || undefined,
        files: files.length ? files : undefined,
        reactions: reactions.length ? reactions : undefined,
      });
    }
    return out;
  }

  function viewport() {
    const v = $('[data-tid=channel-replies-viewport]') || $('[data-tid=message-pane-list-viewport]') || $('[data-tid=channel-pane-viewport]');
    if (v) return v;
    const m = $('[id^="message-body-"]', pane());
    return m && scrollerOf(m);
  }

  function searchCards() {
    const out = [];
    for (const c of $$('[data-tid=search-card]')) {
      const body = $('[id^="serp-message-card-content-"]', c);
      if (body) {
        const cells = $$('[role=gridcell]', c);
        // Header: the chat or channel name (and for channels, its team).
        const head = [...new Set($$('[data-tid=message-app-card-header] [title]', c)
          .filter(e => !e.closest('button') && !e.closest('[data-tid=presence-badge]'))
          .map(e => clean(e.getAttribute('title'))).filter(Boolean))];
        const meta = $$('span[dir=auto]', body).map(e => clean(e.innerText)).filter(Boolean);
        const textCell = cells.find(x => !x.contains(body) && clean(x.innerText));
        out.push({
          type: 'message', id: body.id.slice('serp-message-card-content-'.length),
          chat: head.join(' · '),
          author: meta[0] || '', time: meta[meta.length - 1] || '',
          text: textCell ? richText(textCell) : '',
          label: (($('[role=row]', c) || c).getAttribute('aria-label') || '').replace(/\. Press Enter.*$/, ''),
        });
      } else {
        const lines = clean(c.innerText).split('\n').map(s => s.trim()).filter(Boolean);
        const mri = $('[data-person-mri]', c);
        out.push({ type: 'card', text: [...new Set(lines)].join(' · '), mri: mri ? mri.dataset.personMri : undefined });
      }
    }
    return out;
  }

  return {
    state() {
      const nav = !!$('[data-tid=app-layout-area--nav], [data-tid=app-bar-wrapper]');
      return {
        flavor: flavor(), host: location.hostname, url: location.href,
        signedIn: nav, login: /login\.|microsoftonline|login\.live/.test(location.hostname),
        view: document.title.split('|')[0].trim(), pageTitle: document.title,
        open: clean(($('[data-tid=chat-title]') || {}).innerText),
        openId: openId(),
        user: ($('[data-tid=me-control-avatar-trigger]') || { getAttribute: () => '' }).getAttribute('aria-label') || '',
        chatList: !!$(TITLE),
        search: !!$('[data-tid=search-content]'),
      };
    },

    // Switch the left rail to Chat if the chat list is not shown.
    showChats() {
      if ($(TITLE)) return { clicked: false };
      const btn = document.getElementById('86fcd49b-61a2-4701-b771-54728cd291fb') ||
        $$('[data-tid=app-bar-wrapper] button, [data-tid=app-layout-area--nav] button')
          .find(b => /^chat\b/i.test(b.getAttribute('aria-label') || b.innerText || ''));
      if (!btn) return { clicked: false, error: 'Chat button not found in the left rail' };
      btn.click();
      return { clicked: true };
    },

    // Scroll the chat list to its end, which makes Teams load more chats.
    // Work Teams ends the Chats folder with a "See more" entry instead.
    growChats() {
      const first = $(TITLE);
      const sc = first && scrollerOf(first);
      if (sc) sc.scrollTop = sc.scrollHeight;
      const folder = $('[role=treeitem][data-item-type=chats]');
      const more = folder && $$('[role=treeitem], button', folder)
        .find(e => !$(TITLE, e) && /^(see|show) more$/i.test(clean(e.innerText)));
      if (more) more.click();
      return { scrolled: !!sc, more: !!more };
    },

    chats(limit, filter) {
      let items = chatItems();
      const total = items.length;
      if (filter) {
        const f = norm(filter);
        items = items.filter(i => norm(i.title + ' ' + i.preview).includes(f));
      }
      return { total, items: items.slice(0, limit > 0 ? limit : 1e9).map(strip) };
    },

    // Open a chat by {id}, {index} or {name}. Name: exact title first, then substring.
    open(spec) {
      const items = chatItems();
      let hit = null, matches = [];
      if (spec.id) hit = items.find(i => i.id === spec.id);
      else if (spec.index !== undefined && spec.index !== null) hit = items[spec.index];
      else {
        const f = norm(spec.name);
        const exact = items.filter(i => norm(i.title) === f);
        matches = exact.length ? exact : items.filter(i => norm(i.title).includes(f));
        hit = matches[0];
      }
      if (!hit) return { found: false, total: items.length };
      hit.el.scrollIntoView({ block: 'center' });
      // Click also when a thread of this channel is open, to get back to its posts.
      if (openId() !== hit.id || threadView()) hit.el.click();
      return {
        found: true, chat: strip(hit),
        others: matches.slice(1, 8).map(i => ({ index: i.index, id: i.id, title: i.title, time: i.time })),
      };
    },

    // Mark a chat unread again through its list entry's context menu ("Mark as unread").
    async markUnread(id) {
      const hit = chatItems().find(i => i.id === id);
      if (!hit) return { ok: false, error: 'the chat is not in the list' };
      hit.el.scrollIntoView({ block: 'center' });
      await sleep(200);
      const r = hit.el.getBoundingClientRect();
      hit.el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 40, clientY: r.top + r.height / 2, button: 2 }));
      // "Mark as unread" or, when the chat is already unread, "Mark as read" (different data-tid, same slot).
      const find = () => $$('[role=menuitem]').find(i => /^mark as (un)?read$/i.test(clean(i.innerText)));
      let mi = null;
      for (let i = 0; i < 20 && !mi; i++) { await sleep(150); mi = find(); }
      if (!mi) return { ok: false, error: 'the chat menu has no read/unread item' };
      const label = clean(mi.innerText);
      if (/unread/i.test(label)) { mi.click(); return { ok: true, clicked: true }; }
      const menu = mi.closest('[role=menu]') || mi;
      menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', keyCode: 27, bubbles: true }));
      await sleep(200);
      if (document.contains(menu)) document.body.click();
      return { ok: true, clicked: false, already: true, label };
    },

    isUnread(id) {
      const hit = chatItems().find(i => i.id === id);
      return { found: !!hit, unread: !!(hit && hit.unread) };
    },

    messages() {
      const vp = viewport();
      return {
        title: clean(($('[data-tid=chat-title]') || {}).innerText) || document.title.split('|').slice(1, -1).map(s => s.trim()).join(' > '),
        openId: openId(),
        thread: threadView(),
        messages: messageList(),
        atTop: vp ? vp.scrollTop < 5 : true,
        hasPane: !!vp,
        // Teams shows a progress bar in the pane while it fetches older messages.
        loading: !!$('[data-tid=message-pane-layout] [role=progressbar], [data-tid=message-pane-list-viewport] [role=progressbar]'),
      };
    },

    // Scroll the message pane to its top, which makes Teams load older messages.
    older() {
      const vp = viewport();
      if (!vp) return { ok: false };
      vp.scrollTop = 0;
      const first = $('[id^="message-body-"]', vp);
      if (first) first.scrollIntoView({ block: 'start' });
      vp.scrollTop = 0;
      return { ok: true };
    },

    // Open the thread (all replies) of a channel post.
    openThread(mid) {
      if (threadView() && $('[id="message-body-' + mid + '"]')) return { ok: true, already: true };
      const b = document.getElementById('response-summary-' + mid);
      if (b) { b.click(); return { ok: true }; }
      const post = document.getElementById('message-body-' + mid);
      return { ok: false, found: !!post };
    },

    searchState() {
      const tabs = $$('[role=tab][data-tid$="-tab"]').map(t => ({
        kind: t.dataset.tid.replace(/-tab$/, ''), label: clean(t.innerText),
        selected: t.getAttribute('aria-selected') === 'true',
      }));
      const input = $('[data-tid=AUTOSUGGEST_INPUT], #ms-searchux-input');
      const next = $$('[data-tid=search-pagination-previous-next] button')
        .find(b => /next/i.test((b.getAttribute('aria-label') || '') + ' ' + b.innerText));
      return {
        inSearch: !!$('[data-tid=search-content]'), query: input ? input.value : '', tabs,
        cards: $$('[data-tid=search-card]').length,
        noResults: !!$('[data-tid=search-no-results]'),
        busy: !!$('[data-tid=search-content] [role=progressbar], [data-tid=search-content] .fui-Spinner, [data-tid=search-content] [aria-busy=true]'),
        hasNext: !!(next && !next.disabled && next.getAttribute('aria-disabled') !== 'true'),
        firstCard: clean(($('[data-tid=search-card]') || {}).innerText).slice(0, 120),
      };
    },

    searchTab(kind) {
      const t = $('[role=tab][data-tid="' + kind + '-tab"]') || $('[data-tid="' + kind + '-tab"]');
      if (!t) return { ok: false, tabs: $$('[data-tid$="-tab"]').map(x => x.dataset.tid) };
      if (t.getAttribute('aria-selected') === 'true') return { ok: true, already: true };
      t.click();
      return { ok: true };
    },

    searchResults() { return searchCards(); },

    searchNext() {
      const b = $$('[data-tid=search-pagination-previous-next] button')
        .find(b => /next/i.test((b.getAttribute('aria-label') || '') + ' ' + b.innerText));
      if (!b || b.disabled) return { ok: false };
      b.click();
      return { ok: true };
    },
  };
})()`
