"use strict";

// Name of the native-messaging host registered by
// scripts\Install-EdgeAIExtensionHost.ps1.
const HOST = "com.edgeai.host";

const $ = (id) => document.getElementById(id);
const out = $("out");

// Send one request to the native host and resolve with its reply. The host is
// launched fresh per call (chrome.runtime.sendNativeMessage), which suits a
// monitor: each click reflects the current session state.
function call(msg) {
  return new Promise((resolve) => {
    try {
      chrome.runtime.sendNativeMessage(HOST, msg, (resp) => {
        if (chrome.runtime.lastError) {
          resolve({ ok: false, error: chrome.runtime.lastError.message, _hostError: true });
        } else {
          resolve(resp || { ok: false, error: "empty reply from host" });
        }
      });
    } catch (e) {
      resolve({ ok: false, error: String(e), _hostError: true });
    }
  });
}

function show(resp) {
  const body = resp.result !== undefined ? resp.result : resp.health !== undefined ? resp.health : resp;
  out.textContent = typeof body === "string" ? body : JSON.stringify(body, null, 2);
}

function setStatus(resp) {
  const dot = $("dot"), text = $("statusText"), meta = $("meta");
  if (resp && resp.connected && resp.health) {
    dot.className = "dot up";
    text.textContent = "connected";
    const h = resp.health;
    meta.textContent = `${h.target || ""}\npid ${h.pid} · ${h.requests} reqs`;
  } else {
    dot.className = "dot down";
    text.textContent = resp && resp._hostError ? "host not reachable" : "not connected";
    meta.textContent = "";
  }
}

async function refresh() {
  const resp = await call({ op: "health" });
  setStatus(resp);
  if (resp._hostError) {
    out.textContent =
      "Could not reach the native host '" + HOST + "'.\n\n" +
      "Run scripts\\Install-EdgeAIExtensionHost.ps1 with this extension's ID, " +
      "then reopen this popup.\n\n" + (resp.error || "");
  }
  return resp;
}

async function run(msg, label) {
  out.textContent = (label || msg.cmd) + "…";
  const resp = await call(msg);
  setStatus(await (msg.op === "health" ? Promise.resolve(resp) : call({ op: "health" })));
  if (!resp.ok) {
    out.textContent = "Error: " + (resp.error || "unknown");
    return;
  }
  show(resp);
}

// Wire up the simple command buttons (status, tabs, snapshot).
document.querySelectorAll("button[data-cmd]").forEach((b) => {
  b.addEventListener("click", () => {
    const msg = { op: "run", cmd: b.dataset.cmd };
    if (b.dataset.limit) msg.limit = Number(b.dataset.limit);
    run(msg, b.dataset.cmd);
  });
});

$("reconnect").addEventListener("click", refresh);

// Normalize what the user typed into a loadable URL: add https:// when no
// scheme is given, so "bing.com" doesn't open a blank tab.
function normalizeUrl(u) {
  if (/^[a-z][a-z0-9+.-]*:/i.test(u)) return u; // already has a scheme (http:, about:, edge:…)
  return "https://" + u;
}

$("open").addEventListener("click", () => {
  const raw = $("url").value.trim();
  if (!raw) { out.textContent = "Enter a URL to open."; return; }
  const url = normalizeUrl(raw);
  run({ op: "run", cmd: "open", args: [url] }, "open " + url);
});

// Reload the active tab: find the selected tab and navigate it to its own URL.
$("reload").addEventListener("click", async () => {
  out.textContent = "reload…";
  const t = await call({ op: "run", cmd: "tabs" });
  if (!t.ok) { out.textContent = "Error: " + (t.error || "unknown"); return; }
  const tabs = t.result || [];
  const sel = tabs.find((x) => x.selected) || tabs[0];
  if (!sel) { out.textContent = "No active tab to reload."; return; }
  run({ op: "run", cmd: "goto", args: [sel.url] }, "reload " + sel.url);
});

$("query").addEventListener("click", () => {
  const css = $("css").value.trim();
  if (!css) { out.textContent = "Enter a CSS selector to query."; return; }
  run({ op: "run", cmd: "query", args: [css], limit: 20 }, "query " + css);
});

// Initial connection check when the popup opens.
refresh();
