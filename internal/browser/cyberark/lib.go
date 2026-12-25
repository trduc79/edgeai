package cyberark

const cyberarkLib = `(() => {
  const $ = (s, r) => (r || document).querySelector(s);
  const pageRoots = () => {
    const out = [], seen = new Set();
    const add = root => {
      if (!root || seen.has(root)) return;
      seen.add(root); out.push(root);
      for (const element of [...root.querySelectorAll('*')]) {
        if (element.shadowRoot) add(element.shadowRoot);
      }
      for (const frame of [...root.querySelectorAll('iframe')]) {
        try { add(frame.contentDocument); } catch (_) {}
      }
    };
    add(document);
    return out;
  };
  const $all = (s) => pageRoots().flatMap(root => [...root.querySelectorAll(s)]);
  const $$ = (s, r) => r ? [...r.querySelectorAll(s)] : $all(s);
  const clean = s => (s || '').replace(/\u00a0/g, ' ').replace(/\s+/g, ' ').trim();
  const visible = e => {
    const r = e.getBoundingClientRect();
    return r.width > 0 && r.height > 0 &&
      getComputedStyle(e).visibility !== 'hidden' && getComputedStyle(e).display !== 'none';
  };
  const actionKind = e => {
    const label = clean(e.innerText || e.getAttribute('aria-label') || e.value);
    if (/^Connect$/i.test(label)) return 'connect';
    if (/^Request(?: (?:Access|Connection))?$/i.test(label)) return 'request';
    return '';
  };
  const actionButtons = () => $all('button, [role=button]').filter(visible)
    .map(element => ({ element, action: actionKind(element) }))
    .filter(item => item.action);
  const rowOf = button => button.closest('[role=row]') || button.parentElement;
  const rowParts = row => {
    if (!row || !row.getAttribute('row-index')) return row ? [row] : [];
    return $all('[role=row][row-index="' + row.getAttribute('row-index') + '"]');
  };
  const rowText = row => {
    const parts = rowParts(row);
    const cells = parts.flatMap(part => $$('td, th, [role=gridcell], [role=rowheader], [data-cell]', part));
    const values = (cells.length ? cells : parts).map(e => clean(e.innerText || e.getAttribute('aria-label')))
      .filter(Boolean).map(v => v.replace(/\s*(?:Connect|Request(?: (?:Access|Connection))?)\s*/ig, ' ').replace(/\s+/g, ' ').trim())
      .filter(Boolean);
    return { account: values.join(' | '), cells: values };
  };
  function state() {
    return { host: location.host, hostname: location.hostname, path: location.pathname,
      url: location.href, title: document.title, body: clean(document.body ? document.body.innerText : '') };
  }
  function rows() {
    const seen = new Set();
    return actionButtons().map(item => {
      const button = item.element;
      const row = rowOf(button);
      if (!row) return null;
      const key = row.getAttribute('row-index') || row;
      if (seen.has(key)) return null;
      seen.add(key);
      const info = rowText(row);
      return { action: item.action, account: info.account, cells: info.cells, rowText: clean(row.innerText) };
    }).filter(Boolean).filter(row => row.cells.length).map((row, index) => ({ index, ...row }));
  }
  function prepareLogin(email, submitAllowed) {
    const want = clean(email).toLowerCase();
    if (!want) return { found: false };
    const emailInput = $all('input').filter(visible).find(e =>
      /^(email|text)$/i.test(e.type || '') &&
      (/loginfmt|i0116/i.test((e.id || '') + ' ' + (e.name || '')) ||
       /username|email/i.test(e.autocomplete || '')));
    if (emailInput && submitAllowed) {
      emailInput.focus();
      emailInput.select && emailInput.select();
      const point = pointFor(emailInput);
      return point ? { found: true, kind: 'email', ...point } : { found: false };
    }
    const controls = $all('button, [role=button], [data-test-id], .table-row, .tile').filter(visible);
    const passkey = controls.find(e => {
      const label = clean(e.innerText || e.getAttribute('aria-label') || e.value).toLowerCase();
      return /^(use (a |your )?passkey|sign in with (a |your )?(passkey|security key)|continue with (a |your )?(passkey|security key))$/i.test(label);
    });
    if (passkey) {
      const point = pointFor(passkey);
      return point ? { found: true, kind: 'passkey', ...point } : { found: false };
    }
    const tiles = controls;
    const tile = tiles.find(e => clean(e.innerText || '').toLowerCase().includes(want) &&
      !/use another account/i.test(e.innerText || ''));
    if (tile && submitAllowed) {
      const point = pointFor(tile);
      return point ? { found: true, kind: 'account', ...point } : { found: false };
    }
    return { found: false };
  }
  function loginNext() {
    const button = $all('button, input[type=submit], [role=button]').filter(visible).find(e => {
      const label = clean(e.innerText || e.value || e.getAttribute('aria-label'));
      return /^(next|continue|sign in)$/i.test(label) && !e.disabled && e.getAttribute('aria-disabled') !== 'true';
    });
    const point = button && pointFor(button);
    return point ? { found: true, ...point } : { found: false };
  }
  const pointFor = element => {
    element.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' });
    const r = element.getBoundingClientRect();
    let left = r.left + r.width / 2, top = r.top + r.height / 2;
    let win = element.ownerDocument.defaultView;
    while (win && win.frameElement) {
      const frame = win.frameElement.getBoundingClientRect();
      const style = win.frameElement.ownerDocument.defaultView.getComputedStyle(win.frameElement);
      const borderLeft = parseFloat(style.borderLeftWidth) || 0;
      const borderTop = parseFloat(style.borderTopWidth) || 0;
      left += frame.left + borderLeft;
      top += frame.top + borderTop;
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
  const textOf = e => clean(e.innerText || e.getAttribute('aria-label') || e.value || '');
  const dialogRoots = () => $all('[role=dialog], [role=alertdialog], [aria-modal=true], .cdk-overlay-pane, .p-dialog')
    .filter(visible);
  function chooser() {
    const roots = dialogRoots();
    const dialog = roots.find(r => $('[role=combobox]', r));
    const choices = $all('[role=option],[role=listitem],[role=radio]')
      .filter(visible).filter(e => !e.classList.contains('p-select-option-group') && textOf(e));
    const root = dialog && choices.length ? { r: dialog, choices } : null;
    const selectedControl = dialog && $('[role=combobox]', dialog);
    const selected = selectedControl && clean(selectedControl.innerText || selectedControl.value || selectedControl.getAttribute('aria-label'));
    if (!root) {
      return dialog ? { open: true, title: clean(dialog.getAttribute('aria-label') || ''), selected: selected || '', machines: [] } : { open: false };
    }
    const seen = new Set();
    const machines = root.choices.map(e => ({ element: e, name: clean(e.getAttribute('aria-label') || textOf(e)) }))
      .filter(x => x.name && x.name !== clean(root.r.getAttribute('aria-label')) && !seen.has(x.name) && seen.add(x.name))
      .map((x, index) => ({ index, name: x.name }));
    return { open: machines.length > 0, title: clean(root.r.getAttribute('aria-label') || $('h1,h2,h3,h4', root.r)?.innerText || ''), machines };
  }
  function chooseVM(want) {
    const norm = value => String(value || '').normalize('NFKC').replace(/\s+/g, ' ').trim().toLowerCase();
    const current = chooser();
    if (!current.open) return { ok: false, open: false };
    const needle = norm(want);
    if (!current.machines.length && current.selected) {
      return norm(current.selected) === needle
        ? { ok: true, open: true, alreadySelected: true, name: current.selected }
        : { ok: false, open: true, error: 'CyberArk preselected a different VM; refusing to replace it', machines: [], selected: current.selected };
    }
    if (!current.machines.length) {
      const dialog = dialogRoots().find(r => $('[role=combobox]', r));
      const trigger = dialog && (dialog.querySelector('[aria-label="dropdown trigger"]') || $('[role=combobox]', dialog));
      const point = trigger && pointFor(trigger);
      if (point) return { ok: false, open: true, needsOpen: true, ...point };
      return { ok: false, open: true, error: 'VM dropdown is not available' };
    }
    const root = dialogRoots().find(r => $('[role=combobox]', r));
    if (!root) return { ok: false, open: true, error: 'configured VM was not offered', machines: current.machines };
    const matches = $all('[role=option],[role=listitem],[role=radio]')
      .filter(visible).filter(e => !e.classList.contains('p-select-option-group'))
      .filter(e => norm(e.getAttribute('aria-label') || textOf(e)) === needle);
    if (matches.length !== 1) return { ok: false, open: true, error: 'configured VM matched more than one choice', machines: current.machines };
    const point = pointFor(matches[0]);
    if (!point) return { ok: false, open: true, error: 'VM choice is outside the visible page', machines: current.machines };
    const confirm = [...root.querySelectorAll('button,[role=button]')].filter(visible)
      .find(e => /^(connect|continue|ok|select|use)$/i.test(textOf(e)) && !matches.includes(e));
    const confirmPoint = confirm ? pointFor(confirm) : null;
    return { ok: true, open: true, name: clean(matches[0].getAttribute('aria-label') || textOf(matches[0])), ...point, confirm: confirmPoint };
  }
  function openVM() {
    const dialog = dialogRoots().find(r => $('[role=combobox]', r));
    const trigger = dialog && (dialog.querySelector('[aria-label="dropdown trigger"]') || $('[role=combobox]', dialog));
    if (!trigger) return { ok: false };
    trigger.click();
    return { ok: true };
  }
  function pickVM(want) {
    const norm = value => String(value || '').normalize('NFKC').replace(/\s+/g, ' ').trim().toLowerCase();
    const needle = norm(want);
    const matches = $all('[role=option],[role=listitem],[role=radio]').filter(visible)
      .filter(e => !e.classList.contains('p-select-option-group'))
      .filter(e => norm(e.getAttribute('aria-label') || textOf(e)) === needle);
    if (matches.length !== 1) return { ok: false, count: matches.length };
    matches[0].click();
    return { ok: true, name: clean(matches[0].getAttribute('aria-label') || textOf(matches[0])) };
  }
  function actionLabel(action) {
    return action === 'request' ? /^(Request Connection|Request Access)$/i : /^Connect$/i;
  }
  function confirmVM(action) {
    const label = actionLabel(action);
    const hosts = $all('[data-testid="AccPConnectDialogConnectBtn"]');
    const exact = hosts.flatMap(host => [
      ...host.querySelectorAll('button, [role=button]'),
      ...(host.shadowRoot ? host.shadowRoot.querySelectorAll('button, [role=button]') : [])
    ]).filter(visible).find(e =>
      label.test(textOf(e)) && !e.disabled && e.getAttribute('aria-disabled') !== 'true');
    if (exact) {
      const point = pointFor(exact);
      return point ? { ok: true, open: true, exact: true, ...point } : { ok: false, open: true };
    }
    const root = dialogRoots().find(r => $all('button,[role=button]').some(e =>
      (r === e.getRootNode().host || r.contains(e)) &&
      (label.test(textOf(e)) || /^(continue|ok|select|use)$/i.test(textOf(e)))));
    if (!root) return { ok: false };
    const button = $all('button,[role=button]').filter(e => rContains(root, e)).filter(visible)
      .find(e => (label.test(textOf(e)) || /^(continue|ok|select|use)$/i.test(textOf(e))) && !e.disabled && e.getAttribute('aria-disabled') !== 'true');
    if (!button) return { ok: false, open: true };
    const point = pointFor(button);
    return point ? { ok: true, open: true, ...point } : { ok: false, open: true };
  }
  function vmDialog() {
    const exact = $all('[data-testid="AccPConnectDialogConnectBtn"]');
    const details = $all('*').find(e => /^Remote Connection Details$/i.test(clean(e.innerText)));
    return { open: exact.some(visible) || !!details && visible(details) };
  }
  function connectFailure() {
    const overlay = $all('.feedback-modal, [role=alertdialog], [role=dialog]').filter(visible)
      .find(e => /failed to connect|could not be established|EPVWA\d+/i.test(textOf(e)));
    if (!overlay) return { found: false };
    const button = $$('button, [role=button]', overlay).filter(visible)
      .find(e => /^(close|ok|dismiss)$/i.test(textOf(e)));
    const point = button && pointFor(button);
    return { found: true, message: textOf(overlay), ...(point ? point : {}) };
  }
  function selectedVM(want) {
    const needle = clean(want).toLowerCase();
    const fields = $all('[role=combobox]').filter(visible);
    const selected = fields.map(e => clean(e.innerText || e.value || e.getAttribute('aria-label')))
      .find(text => text && text.toLowerCase() !== 'remote machine' &&
        !/^(select key|custom filter|safe name)/i.test(text));
    return { name: selected || '', matches: !!selected && selected.toLowerCase() === needle };
  }
  function focusAction(action) {
    const label = actionLabel(action);
    const hosts = $all('[data-testid="AccPConnectDialogConnectBtn"]');
    const button = hosts.flatMap(host => [
      ...host.querySelectorAll('button, [role=button]'),
      ...(host.shadowRoot ? host.shadowRoot.querySelectorAll('button, [role=button]') : [])
    ]).filter(visible).find(e => label.test(textOf(e)) && !e.disabled && e.getAttribute('aria-disabled') !== 'true');
    if (!button) return { ok: false };
    button.focus();
    return { ok: document.activeElement === button || button.contains(document.activeElement) };
  }
  function activateAction(action) {
    const label = actionLabel(action);
    const hosts = $all('[data-testid="AccPConnectDialogConnectBtn"]');
    const button = hosts.flatMap(host => [
      ...host.querySelectorAll('button, [role=button]'),
      ...(host.shadowRoot ? host.shadowRoot.querySelectorAll('button, [role=button]') : [])
    ]).filter(visible).find(e => label.test(textOf(e)) && !e.disabled && e.getAttribute('aria-disabled') !== 'true');
    if (!button) return { ok: false };
    button.click();
    return { ok: true };
  }
  function setValue(field, value) {
    const prototype = field instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set;
    if (setter) setter.call(field, value);
    else field.value = value;
    field.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: value }));
    field.dispatchEvent(new Event('change', { bubbles: true }));
    field.dispatchEvent(new Event('blur', { bubbles: true }));
  }
  function prepareRequestForm(reason, fromDate, toDate) {
    const reasonField = $all('[data-testid="input-wrapper-ReasonFreeText"]').find(visible);
    const remote = $all('[data-testid="input-wrapper-PSMRemoteMachine"]').find(e => e.closest('p-multiselect'));
    const fromField = $all('#from-calendar-inputId').find(visible);
    const toField = $all('#to-calendar-inputId').find(visible);
    if (!reasonField || !remote || !fromField || !toField) return { ok: false, error: 'CyberArk Create request form is not stable' };
    setValue(reasonField, reason);
    setValue(fromField, fromDate);
    setValue(toField, toDate);
    const root = remote.closest('p-multiselect');
    const selectAll = $all('input[type=checkbox]', root.getRootNode()).filter(visible)
      .find(e => /all items/i.test(e.getAttribute('aria-label') || e.value || ''));
    if (!selectAll) {
      const trigger = root.querySelector('.p-multiselect-dropdown');
      if (trigger && root.querySelector('input[role=combobox]')?.getAttribute('aria-expanded') !== 'true') trigger.click();
      return { ok: false, waiting: true };
    }
    if (!selectAll.checked) selectAll.click();
    const choices = $all('[role=option]', root.getRootNode()).filter(visible);
    return choices.length && choices.every(e => e.getAttribute('aria-selected') === 'true')
      ? { ok: true }
      : { ok: false, waiting: true };
  }
  function selectRequestTime(kind, label) {
    const select = $all('[data-testid="' + kind + '-timepicker"]').find(visible);
    if (!select) return { ok: false };
    if (clean(select.getAttribute('title')) === clean(label)) return { ok: true };
    const option = $all('[role=option]').filter(visible).find(e => clean(textOf(e)) === clean(label));
    if (option) {
      option.click();
      return { ok: true };
    }
    const trigger = select.querySelector('.p-select-dropdown');
    if (trigger && select.getAttribute('aria-expanded') !== 'true') trigger.click();
    return { ok: false, waiting: true };
  }
  function requestSubmit() {
    const button = $all('[data-testid="form-button-accPSendRequestBtn"]').filter(visible).find(e =>
      !e.disabled && e.getAttribute('aria-disabled') !== 'true');
    const point = button && pointFor(button);
    return point ? { ok: true, ...point } : { ok: false };
  }
  function rContains(root, element) {
    if (root.contains(element)) return true;
    let top = element;
    while (top && top.getRootNode && top.getRootNode() !== top) {
      const host = top.getRootNode().host;
      if (!host) break;
      if (root === host || root.contains(host)) return true;
      top = host;
    }
    return false;
  }
  function prepare(index, action) {
    $all('[data-edgeai-cyberark-target]').forEach(e => e.removeAttribute('data-edgeai-cyberark-target'));
    const current = rows();
    const hit = current.find(r => r.index === index);
    if (!hit) return { ok: false, error: 'account row is no longer available; list accounts again' };
    if (hit.action !== action) {
      return { ok: false, error: 'account action changed from ' + hit.action + '; list accounts again' };
    }
    const button = actionButtons().find(item => item.action === action && (() => {
      const b = item.element;
      const row = rowOf(b);
      return row && rowText(row).account === hit.account;
    })())?.element;
    if (!button) return { ok: false, error: action + ' button is no longer available; list accounts again' };
    button.setAttribute('data-edgeai-cyberark-target', 'yes');
    const point = pointFor(button);
    if (!point) {
      return { ok: false, error: 'Connect button is outside the visible page after scrolling' };
    }
    return { ok: true, account: hit.account, cells: hit.cells, ...point };
  }
  return { state, rows, prepareLogin, loginNext, resume, chooser, chooseVM, openVM, pickVM, confirmVM, vmDialog, connectFailure, selectedVM, focusAction, activateAction, prepareRequestForm, selectRequestTime, requestSubmit, prepare };
})()`
