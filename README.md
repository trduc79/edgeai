# edgeai

Let an AI agent drive **your existing Microsoft Edge profile** (your tabs, bookmarks and sign-ins) **without installing any Edge extension**.

`edgeai.exe` is one small Go binary with **no third-party dependencies**. It talks to Edge over the Chrome DevTools Protocol (CDP), the same channel DevTools itself uses, and serves it to AI clients as an **MCP server**. It also works as a plain CLI.

```
AI client (Claude Desktop / VS Code / Cursor)
        │  MCP over stdio
        ▼
   edgeai.exe mcp  ──── CDP over WebSocket (127.0.0.1 only) ────►  your Edge
```

## What it supports

Everything below works from the CLI (`edgeai <command>`) and, where an MCP tool is named, from an AI client. Details and examples are in the section named in the last column.

| Area | What you can do | CLI commands | MCP tools | Changes anything? | Details |
|---|---|---|---|---|---|
| **Browser control** | List, open, close, select tabs; navigate; read a page as text or a numbered snapshot; read elements by CSS selector; click, type, press keys, scroll, wait; answer dialogs; screenshot | `status` `tabs` `select` `open` `close` `goto` `back` `snapshot` `text` `query` `click` `type` `press` `scroll` `wait` `dialog` `screenshot` | `edge_status` `edge_tabs` `edge_select_tab` `edge_new_tab` `edge_close_tab` `edge_navigate` `edge_back` `edge_snapshot` `edge_text` `edge_query` `edge_click` `edge_type` `edge_press` `edge_scroll` `edge_wait_for` `edge_dialog` `edge_screenshot` | Yes: clicks and typing act as you. A pop-up over the target refuses the click unless forced | *Feedback after every action*, *Use from the command line* |
| **Run JavaScript** | Evaluate an expression or statements in the page | `eval` | `edge_evaluate` (opt-in) | Can do anything the page can | *Gathering information quickly* |
| **Bookmarks** | List the profile's favorites (works with Edge closed); open one | `bookmarks` `bookmarks open` | `edge_bookmarks` `edge_open_bookmark` | Opening only navigates | *Bookmarks* |
| **Microsoft Teams** (personal and work) | Open Teams; list chats and channels; read a chat, channel or whole thread; search; scan recent chats for text | `teams` `teams open` `teams chats` `teams read` `teams search` `teams find` | `teams_chats` `teams_read` `teams_search` `teams_find` | No, read-only | *Microsoft Teams* |
| **Slack** (web, app.slack.com) | Open Slack in the browser; list channels and DMs; read a channel, DM or thread; search; scan recent conversations for text | `slack` `slack open` `slack channels` `slack read` `slack search` `slack find` | `slack_channels` `slack_read` `slack_search` `slack_find` | No, read-only | *Slack on the web* |
| **Outlook mail** (work and personal) | Open Outlook; list folders and messages; read a message with its conversation; search; mark read/unread; flag/unflag; create a folder; move a message | `mail` `mail open` `mail folders` `mail list` `mail read` `mail search` `mail markread` `mail markunread` `mail flag` `mail unflag` `mail mkfolder` `mail move` | `mail_folders` `mail_list` `mail_read` `mail_search` `mail_mark` `mail_flag` `mail_create_folder` `mail_move` | Marking, flagging, creating a folder and moving only act with `--yes` (MCP: `confirm`); otherwise they preview. Never sends, deletes or renames | *Outlook mail* |
| **Power BI** | Find and open bookmarked reports; list reports and pages; read a page; list slicers and change them; drill up and down; show the fields behind each visual | `powerbi` `powerbi bookmarks` `powerbi open` `powerbi pages` `powerbi read` `powerbi slicers` `powerbi slicer` `powerbi drill` `powerbi fields` | `powerbi_bookmarks` `powerbi_open` `powerbi_pages` `powerbi_read` `powerbi_slicers` `powerbi_slicer` `powerbi_drill` `powerbi_fields` | Slicers and drilling change the view only, never the saved report. No exports, no saving, no settings | *Power BI* (table below) |
| **Session and monitor** | One "Allow" prompt per session; keep it attached across restarts; watch it from an Edge extension; diagnose a broken setup | `serve` `stop` `session` `portal` `profiles` `profile-open` `doctor` `mcp` | `edge_profiles` `edge_open_profile` | No | *One "Allow" per session*, *Monitor from an Edge extension*, *Diagnosing with `edgeai doctor`* |

### Power BI at a glance

| You want to | Command | Notes |
|---|---|---|
| Find a report | `powerbi bookmarks [words]` | Reads the Edge bookmarks file |
| Open it | `powerbi open <index\|words\|URL>` | New tab (or `--tab X`); waits for the report to render |
| See reports and pages | `powerbi pages` | Works for published apps and for reports opened from a workspace |
| Read the page | `powerbi read [page]` (`--report` to switch report, `--json`) | Slicer selections, KPI cards, tables, chart axes and labels, filter pane |
| List slicers | `powerbi slicers` | Index, caption, kind (`list`, `dropdown`, `buttons`, `date`, `range`), current selection |
| See a slicer's options | `powerbi slicer <slicer> values` | Scrolls long, lazily loaded lists |
| Change a slicer | `powerbi slicer <slicer> set\|add\|remove <value>...` or `clear` | List, dropdown and button slicers; values match by text; shows selection before and after |
| Set a date or number range | `powerbi slicer <slicer> range <from> <to>` | Type it in the format the slicer shows; `-` keeps one side |
| See drillable visuals | `powerbi drill` | Charts and matrices, and whether each has a hierarchy |
| Drill up / down | `powerbi drill <visual> up\|next\|expand` and `down <words>` or `down --index <n>` | One level per `up`; a matrix drills by its row headers; shows the visual before and after |
| Drill down toggle | `powerbi drill <visual> mode on\|off` | The header's Drill down button |
| Data points | `powerbi drill <visual> points` | Chart points, or a matrix's row headers |
| Fields behind a visual | `powerbi fields [page]` | Needs the Edit view (opens the workspace copy of an app report); switches to Editing and back, never saves |
| Fields behind every chart of the report | `powerbi fields --all` | Every page, then a "fields by table" summary: which visuals use which table and column. Saved in the cache by report id |
| Semantic model | `powerbi model` | Every table with its columns, measures and hierarchies, and the relationships (from column to column, cardinality, filter direction, active). Clicks View semantic model (report switched to Editing and back; an app report uses its workspace copy), reads the read-only Model view in a new tab, closes it. Picks the configured account if Microsoft asks. Saved in the cache by model id |
| Refresh | `powerbi refresh [--yes]` · `powerbi refresh schedule` · `powerbi refresh history [--limit N]` | Works in the model's Model view, Home > Refresh dropdown. `refresh` only checks that **Data** is available; `--yes` (MCP `confirm`) clicks it. Schema and "Schema and data" are never used. `schedule` reads the refresh settings, `history` the past refreshes with their ids (UUID); details of finished refreshes are cached per model by id (`--refresh` reads again) |
| Lineage | `powerbi lineage [item\|workspace]` | The model's Lineage dropdown, read-only. `item`: the model, the reports that use it and what feeds it. `workspace`: the workspace's lineage page with the data sources and the arrows between sources, models and reports (each arrow is tied to its two cards by its end points) |
| Measures | `powerbi measures [table]` · `powerbi measures --dax` (`-A`) · `powerbi measure <name> [--table X]` | every measure of the semantic model grouped by table, with the DAX expression when asked (read from the formula bar of the model's Model view, read-only). Names come from the cached model read, DAX is cached per model id (`--refresh` reads again). Power BI keeps every measure in a home table; tables that hold only measures are named |
| Cache | `powerbi cache` · `powerbi cache clear <all\|id>` · `--refresh` (`-Z`) | `model` and `fields` are slow and rarely change, so a complete read is saved under `%LOCALAPPDATA%\edgeai\cache\powerbi` (names only, no data values). The next run answers from the file with no browser steps; `--refresh` reads again and overwrites |

Not supported: the filter pane (it is read, not changed), relative-date and relative-time slicers, exports, saving a report, and changing report settings.

### Global flags

A flag can go before or after the command. A value goes in the next argument, or `-t=3`. Every flag has a one-letter form, and `-h` is help.

| Flag | Short | Env var | Meaning |
|---|---|---|---|
| `--tab <index\|id>` | `-t` | | Target tab (default: the selected tab) |
| `--channel stable\|beta\|dev\|canary` | `-c` | `EDGE_CHANNEL` | Which Edge to attach to |
| `--user-data-dir <dir>` | `-d` | `EDGE_USER_DATA_DIR` | Clone-mode profile copy |
| `--endpoint <ws://...\|http://127.0.0.1:9222>` | `-e` | `EDGE_CDP_ENDPOINT` | Connect to this debug endpoint |
| `--no-session` | `-O` | | Connect directly even if a session is running |
| `--allow-eval` | `-E` | `EDGE_ALLOW_EVAL=1` | Expose `edge_evaluate` over MCP |
| `--on-dialog accept\|dismiss\|leave` | `-D` | `EDGEAI_ON_DIALOG` | How to answer JavaScript dialogs an action opens |
| `--foreground` | `-g` | | `serve`: run in this window instead of in the background |
| `--port <n>` | | `EDGEAI_PORT` | `serve`: port of the master's API (default: any free port). The env var overrides the flag. A running orchestrator is reused; if it listens on another port the command fails instead of starting a second one (add `--force` to stop it and restart on the new port) |
| `--idle <duration>` | `-I` | | `serve`: stop after this long idle (default `0` = never, e.g. `30m`) |
| `--version` | `-v` | | Print the version |
| `--json` | `-j` | | Structured output instead of a transcript (Teams, Outlook, Power BI) |
| `--full` | `-w` | | `screenshot`: the whole page |
| `--max <n>` | `-N` | | `text` / `eval`: cap the result size in characters (`-1` = everything) |
| `--limit <n>` | `-L` | | Cap the number of items returned |
| `--chars <n>` | `-C` | | `query`: text characters per element |
| `--selector <css>` | `-q` | | `text`: only these elements |
| `--main` | `-M` | | `text`: main content only |
| `--file <path>` | `-F` | | `eval`: run a script file |
| `--submit` | `-s` | | `type`: press Enter afterwards |
| `--append` | `-P` | | `type`: keep the existing content |
| `--force` | `-x` | | `click`: click even if a pop-up covers the target |
| `--account personal\|work` | `-W` | | Teams: which Teams tab |
| `--since <date\|7d\|12h>` | `-S` | | Teams / mail: only items since then |
| `--pages <n>` | `-G` | | Teams: extra loads of older history |
| `--kind <kind>` | `-k` | | Teams search: `messages`, `people`, `files`... |
| `--chats <n>` | `-n` | | Teams `find`: how many recent chats to scan |
| `--thread <postId>` | `-H` | | Teams `read`: a channel post's whole thread |
| `--folder <name>` | `-f` | | Mail: folder to open first (also the source folder of a change) |
| `--unread` | `-u` | | Mail: only unread messages |
| `--mailbox <email words>` | `-m` | | Mail: which mailbox section to open |
| `--parent <folder>` | `-R` | | `mail mkfolder`: create under this folder |
| `--to <folder>` | `-o` | | `mail move`: destination folder |
| `--to-mailbox <email words>` | `-B` | | `mail move` / `mkfolder`: destination mailbox |
| `--all` | `-a` | | `mail folders`: expand collapsed folders first |
| `--yes` | `-y` | | Mail: really make the change (without it, preview only) |
| `--profile <folder>` | `-p` | `EDGE_PROFILE` | Bookmarks and Power BI: Edge profile folder (`Default`, `Profile 1`) |
| `--new-tab` | `-T` | | `bookmarks open`: open in a new tab |
| `--report <index\|name>` | `-r` | | `powerbi read`: switch to this report first |
| `--login-email <email>` | `-l` | `EDGE_LOGIN_EMAIL` | Teams, Outlook, Power BI: account to pick on Microsoft's "Pick an account" screen |
| `--index <n>` | `-i` | | `powerbi drill ... down`: choose the data point by index |
| `--text <words>` | `-X` | | `powerbi drill ... down`: choose the data point by words (this is also what a bare word means) |

### Limits worth knowing

- **Read what is on screen.** Teams, Outlook and Power BI are read from the page, so only what the app has rendered is returned (a scrolling table, an off-screen visual). The output says when it is partial.
- **Sign in once.** The profile must already be signed in to Teams, Outlook and Power BI. Edge's Microsoft "Pick an account" screen is handled; any other sign-in step stops with `SIGN-IN NEEDED` for you to finish.
- **Changes are explicit.** Mail changes need `--yes` and otherwise preview. Slicer and drill changes affect the view only: nothing is saved to the report. (Power BI itself may remember a user's own filter state, a setting of the report, so check a slicer with `powerbi slicers` rather than assuming it resets.)
- **The Edge monitor extension** runs the basic browser commands (`status` through `wait`), `teams` and `slack`. It cannot run `eval`, `screenshot`, `dialog`, `mail`, `powerbi` or `bookmarks`.

## Why two modes?

Starting with Chromium/Edge **136**, `--remote-debugging-port` is **ignored for the default profile folder**. This blocks cookie-stealing malware. That leaves two supported ways in:

| | **ATTACH** (recommended) | **CLONE** |
|---|---|---|
| Profile | Your real, running Edge | A copy of your profile in a separate folder |
| Setup | Tick one box in `edge://inspect` | Run `scripts\Start-EdgeClone.ps1` |
| Sign-ins | All present | Bookmarks, history and extensions carry over. Cookies and passwords may not decrypt in the copy, so expect to sign in once |
| Restart Edge? | No | Opens a second, separate Edge window |
| Consent | Edge may ask you to allow each new connection | Implied by the launch flag |

### ATTACH mode (your real profile)
1. In Edge, open `edge://inspect/#remote-debugging`.
2. Tick **Allow remote debugging for this browser instance**.
3. Run `bin\edgeai.exe status`. If Edge shows an "allow" prompt, accept it.

Edge then writes a `DevToolsActivePort` file into `%LOCALAPPDATA%\Microsoft\Edge\User Data`, and `edgeai` finds it automatically. Untick the box to revoke access.

### CLONE mode
```powershell
.\scripts\Start-EdgeClone.ps1            # copies "Default" profile once, launches with port 9333
.\scripts\Start-EdgeClone.ps1 -Refresh   # re-copy from your real profile
$env:EDGE_USER_DATA_DIR = "$HOME\.edgeai\profiles\User Data"
bin\edgeai.exe status
```

Diagnostics: `.\scripts\Test-EdgeDebug.ps1` checks the policy, the Edge version and both modes.

### Diagnosing with `edgeai doctor`
`edgeai doctor` checks, without starting or changing anything, what usually breaks a setup: Edge's `RemoteDebuggingAllowed` policy, the Edge executable, the profile folder, the ATTACH and CLONE debug ports (a stale `DevToolsActivePort` is named as such), the orchestrator group, the portal and the remembered profiles (a folder that no longer exists). `--channel`, `--endpoint` and `--user-data-dir` pick what to check.

```powershell
edgeai doctor
edgeai doctor --channel beta
```

Every check is one JSON object with a `status` (`ok`, `info`, `warn`, `fail`), a `detail` and, when something is wrong, a `fix`. The summary counts them and the command exits 1 only when a check fails (for example the policy blocks debugging, or Edge is not installed), so a script can test it.

## One orchestrator for every edgeai: `~/.edgeai`
Every `edgeai` of a user (CLI, MCP servers for several AI clients, the extension host) shares the folder `~/.edgeai` and talks to **one orchestrator** that owns the connections to Edge. In ATTACH mode Edge asks you to **Allow** every new debugging connection; the orchestrator makes one and everything else goes through it.

```
~/.edgeai/orchestrator.lock   held by the master (OS file lock: released by the OS if it dies)
~/.edgeai/orchestrator.json   the master's port and token (0600)
~/.edgeai/profiles.json       profiles attached or cloned before
~/.edgeai/nodes/              heartbeat of each of the 3 processes
~/.edgeai/orchestrator.log    log of the group
```

**Three processes, one master.** The orchestrator is a group of three `edgeai` processes. One holds the lock and is the master; the other two stand by. If the master is killed or dies in any way but a clean stop, a standby takes the lock within about a second and becomes master, reconnects the clones the old master had open, and starts a replacement so there are three again. (Your own Edge, in attach mode, is not re-attached by itself: that would pop an Allow prompt nobody asked for; the next request that needs it does.) `edgeai stop` and the idle timeout are clean stops: the group leaves a marker and all three end.

**What happens when an edgeai starts.** It reads `orchestrator.json`; if the master answers it hands the work over. If nobody answers and no group is alive, it starts the group. It then needs a profile to drive:

| Situation | What edgeai does |
|---|---|
| A profile is already running in the orchestrator (the only one) | Uses it |
| Named profile (`--use work`, `EDGEAI_PROFILE`, `edge_open_profile name=work`) was cloned before | Starts its Edge if it is not running, then uses it. Never copies again |
| `--user-data-dir`, `--endpoint`, `--channel` or the `EDGE_*` variables | Opens that clone folder, endpoint or channel in the orchestrator |
| Nothing selected and nothing running, and only one profile exists (usually just `attach`) | Uses that one; there is nothing to choose |
| Nothing selected and nothing running, and two or more profiles exist | Answers **NO PROFILE SELECTED** with the choices: attach (your own Edge, needs the `edge://inspect` tick and one Allow) or clone one of your Edge profiles (first copy takes minutes, you sign in once; it only copies after `--yes` / `confirm=true`) |

```powershell
edgeai serve                          # start the group now (also: edgeai serve --endpoint http://127.0.0.1:9334)
edgeai profiles                       # running profiles, known clones, your Edge profiles you could clone
edgeai profile-open work               # start/reuse a clone made before
edgeai profile-open attach            # your own Edge (one Allow prompt)
edgeai profile-open clone --profile "Profile 1" --text work --yes   # copy it once, start it
edgeai tabs                           # these all go through the orchestrator
edgeai session                        # master pid, nodes alive, profiles, requests
edgeai stop                           # clean stop of all three (Edge and your tabs stay open)
```

MCP tools: `edge_profiles`, `edge_open_profile`. Each MCP session remembers its profile; if the master is replaced it finds the new one and carries on.

- **Applies everywhere:** every command, including `edgeai mcp`, uses the orchestrator automatically. `--no-session` bypasses it and connects directly.
- **Runs until stopped** (`edgeai stop`) by default; `serve --idle 2h` stops it after that long without requests. `edgeai serve --foreground` runs one process of the group in the console. `--nodes N` changes the group size (default 3).
- **Several profiles at once:** the orchestrator can hold your own Edge and several clones side by side; a request goes to the profile its edgeai selected.
- **Dialogs survive between commands:** an alert opened by `click` stays open, and a later `edgeai dialog accept` answers it.
- **Moved:** state, leases and the Power BI cache now live in `~/.edgeai` (`EDGEAI_STATE_DIR` overrides). An existing cache in `%LOCALAPPDATA%\edgeai\cache` is moved there once. Every clone lives in `~/.edgeai/profiles/<name>` (the default of `Start-EdgeClone.ps1` too). Clones in the old `%LOCALAPPDATA%\EdgeAIControl` are still found; `edgeai profiles-migrate` shows what it would move, and `edgeai profiles-migrate --yes` closes their Edge (its own close, never killed) and moves them.

**Security:**
- The master listens on **127.0.0.1 only**, on a random port.
- Every request needs a random 256-bit token, stored in `~/.edgeai/orchestrator.json` in your own profile.
- Requests from web pages are refused: an `Origin` header or a foreign `Host` header gets a 403, which blocks CSRF and DNS rebinding.
- Like the debug port itself, it gives control of Edge to programs **running as you**. Stop it when you're done, and untick remote debugging in `edge://inspect`.

### Web portal: `edgeai portal`
A page served by the master (loopback, its own port) that opens in your default browser:

- **Overview:** the master (pid, version, uptime, requests, idle), the three processes with their heartbeat and role, profiles (running, cloned before, attach) with a Start/Attach button, and which session holds which tab.
- **Caches:** the Power BI cache (`~/.edgeai/cache/powerbi`): kind, name, key, saved, size. **Read** shows an entry, **Purge** removes one, **Purge all** empties it (both ask first).
- **Playground:** pick a running profile, see its tabs (with who holds a busy one), Select or target a tab, and run `tabs`, `open`, `goto`, `snapshot`, `text`, `query`, `click`, `type`, `press`, `scroll`, `wait`, `dialog`, `screenshot`, `status`, `bookmarks`, and the `teams`, `mail` and `powerbi` commands. The result (or the screenshot) shows below. The playground acts like the CLI: it respects other sessions' tab leases and takes none. `eval` is not available there; mail changes still need the `yes` box.

`edgeai portal --no-open` only prints the link. The link carries a login code that is swapped for an HttpOnly, SameSite=Strict cookie, so keep it to yourself like the orchestrator token. The portal refuses foreign `Host` headers and any change (POST) that does not come from its own page.

### Keep the session attached across restarts
`scripts\Start-EdgeAISession.ps1` keeps a session (`serve --idle 0`) attached and reconnects after a reboot or an Edge restart. Every minute it checks the session *through the session*, so a check never opens a new connection. Log: `%LOCALAPPDATA%\edgeai\keepalive.log`.

**`-Mode Clone` (default, unattended).** For environments with no human present. It launches Edge from a dedicated profile copy with `--remote-debugging-port` (via `Start-EdgeClone.ps1`). Edge shows **no Allow prompt** for a non-default profile, so nothing has to be clicked. If the clone or the session dies, it relaunches both. You sign that dedicated profile in to each target site **once**; those sign-ins then live in the clone and survive restarts.

**`-Mode Attach` (your real, signed-in Edge).** Needs a person: Edge asks you to tick remote debugging and click **Allow**. The script shows pop-ups to walk you through it; Cancel snoozes for `-SnoozeMinutes` (default 30). Not for unattended use.

```powershell
.\scripts\Register-EdgeAISessionTask.ps1                    # Clone mode, at every logon (as you, no admin), start now
.\scripts\Register-EdgeAISessionTask.ps1 -Mode Attach
.\scripts\Register-EdgeAISessionTask.ps1 -Unregister        # remove the task
```

While it runs, any program running as you can drive the attached Edge at any time. Use a dedicated profile signed in only to the sites the automation needs, and nothing holding customer PII or financial data without approval (see *Security and compliance*).

## Selenium / WebDriver endpoint

Off by default. Set `EDGEAI_WEBDRIVER=1` (or a port) before the orchestrator starts and it also serves the W3C WebDriver
protocol on `http://127.0.0.1:4444` (and `/wd/hub`), so a Selenium script can drive tabs of one of your Edge profiles:

```python
from selenium import webdriver
opts = webdriver.EdgeOptions()
opts.set_capability("edgeai:profile", "work")      # which edgeai profile (omit if only one is running)
driver = webdriver.Remote("http://127.0.0.1:4444", options=opts)
driver.get("https://example.com")
driver.find_element("css selector", "a").click()
driver.quit()                                       # closes the tabs this session opened
```

Each session gets its own tab (a window of its own with `edgeai:isolate: true`) and never touches your other tabs.
It covers sessions, navigation, finding elements (css, xpath, link text, tag name), click, clear, send keys, element
state, scripts (sync and async), windows and tabs, cookies, screenshots, timeouts and `/status`. It is not a full
WebDriver: frames, shadow roots, file uploads, alert text and page-opened popups are not there yet.
The Actions API is there for mouse (left, middle, right), keyboard and wheel (not pen or touch). Downloads work
the Selenium Grid way: a session asking for `se:downloadsEnabled` lists, fetches and deletes its finished downloads
(`GET`/`POST`/`DELETE /session/{id}/se/files`).

- **Where files go.** By default each session gets its own folder, `<Downloads>\<session id>` (the Windows Downloads
  folder, the one Edge uses). Set `edgeai:downloadDir` (an absolute path) to choose another. Edge's own download
  setting is not changed: a download lands in the browser's folder first, and when it completes edgeai moves it into
  the session's folder. Files of your other tabs are not touched.
- **Names.** `edgeai:downloadPrefix` (no `/ \ : * ? " < > |`) is put in front of each file name, and a name that is
  already taken gets a suffix such as (1), so files do not collide.
- **Status.** `GET /session/{id}/edgeai/downloads` lists every download with its `state` (`inProgress`, `finished`,
  `canceled` or `failed`), its bytes so far and, once finished, its `path`.
- **Lifetime.** The folder is kept when the session ends (files you downloaded are yours to keep); an empty default
  folder is removed. Only a tab of the session counts: a download from a popup the session did not open is not followed.
  Download events are switched on while a session holds downloads and off again after the last one ends.
Beyond the standard: a click that is blocked for a moment (an overlay fading out) is retried for `edgeai:autoWait`
ms (default 2000), and an error says what is in the way. `GET /edgeai/sessions` lists the open sessions.

Security: it can drive a signed-in browser, so it listens on 127.0.0.1 only, refuses requests that carry an `Origin`
(web pages) or a foreign `Host`, and `EDGEAI_WEBDRIVER_TOKEN` makes it require that token as the HTTP basic-auth
password (`http://user:TOKEN@127.0.0.1:4444`). Sessions end after 5 idle minutes. A **Reload app** ends the open sessions.

## Monitor from an Edge extension
`extension\` is an unpacked Edge extension that shows whether an edgeai session is connected and runs a few basic commands (`status`, `tabs`, `snapshot`, `open <url>`, `query <css>`) from its popup.

An extension **can't call the session's HTTP API directly** — the guard refuses any request with an `Origin`/`Sec-Fetch-Site` header (403) and needs the on-disk bearer token. So it uses **native messaging**: the extension launches `edgeai.exe` as a host, and edgeai (running as you) reads the token and calls the session over loopback. The host is **read/navigate only** — it refuses `eval` and `screenshot`.

**With the Clone keepalive, setup is automatic.** `Start-EdgeAISession.ps1 -Mode Clone` loads `extension\` *and* registers the native-messaging host for you on first run — it computes the extension's stable ID from its folder path (Chromium's own `SHA-256(UTF-16LE path)` scheme) and writes the manifest + `HKCU` key if missing (idempotent). So you just run the keepalive and open the popup.

Manual setup (if you aren't using the keepalive):

1. `edge://extensions` → turn on **Developer mode** → **Load unpacked** → pick the repo's `extension\` folder. Copy the **ID** shown on its card.
2. Register the host with that ID:
   ```powershell
   .\scripts\Install-EdgeAIExtensionHost.ps1 -ExtensionId <paste-the-32-letter-id>
   ```
3. Make sure a session is running (`edgeai serve`, or the Clone keepalive), then open the extension popup. The dot turns **green** when connected.

Unregister either way with `.\scripts\Install-EdgeAIExtensionHost.ps1 -Unregister`.

**The Clone keepalive loads this extension by default** — `Start-EdgeAISession.ps1 -Mode Clone` loads the repo's `extension\` on every (re)launch, so you don't re-do step 1 after a restart. Opt out with `-LoadExtension @()`, or point it elsewhere. For a one-off clone, pass it explicitly:

```powershell
.\scripts\Start-EdgeClone.ps1 -LoadExtension .\extension
.\scripts\Start-EdgeAISession.ps1 -Mode Clone                   # loads extension\ by default
.\scripts\Start-EdgeAISession.ps1 -Mode Clone -LoadExtension @() # load none
```

An unpacked extension keeps a **stable ID** as long as its folder path doesn't move, so you register the host (step 2) once. `-LoadExtension` adds `--disable-features=DisableLoadExtensionCommandLineSwitch`, which relaxes Edge's anti-sideloading guard — use it only on the dedicated clone profile.

## Build
```powershell
.\build.ps1                  # -> bin\edgeai.exe (~6 MB, static)
```

No Go install needed: `build.ps1` downloads a portable Go into `.tools\` on first run (checksum-verified, no admin, nothing installed system-wide) and reuses it afterwards. Use `-GoVersion 1.22.12` to pin a version, or `-SystemGo` to build with a Go already on your PATH instead. To run `go` commands yourself with the portable toolchain, dot-source it into your shell:

```powershell
. .\scripts\Use-PortableGo.ps1   # sets GOROOT/GOPATH/GOCACHE under .tools\ and PATH, this session only
go test ./...
```

Delete `.tools\` to remove it completely.

## Use from an AI client (MCP)
- **Claude Desktop**: merge `config\claude_desktop_config.example.json` into `%APPDATA%\Claude\claude_desktop_config.json`.
- **VS Code (Copilot agent mode)**: copy `config\vscode-mcp.example.json` to `.vscode\mcp.json`.
- **Clone mode**: see `config\clone-mode.example.json`.
- **Load the endpoint from `.env`**: `.vscode\mcp.json` runs `scripts\Start-EdgeAIMCP.ps1`, which loads the repo's `.env` (e.g. `EDGE_CDP_ENDPOINT=http://127.0.0.1:9333`) and then starts `edgeai mcp`. Variables already set in the client's `env` block or shell take precedence. Use `-EnvFile <path>` or `-AllowEval` as extra args after the script path.

Tools: `edge_status, edge_tabs, edge_select_tab, edge_new_tab, edge_close_tab, edge_navigate, edge_back, edge_snapshot, edge_text, edge_query, edge_click, edge_type, edge_press, edge_scroll, edge_wait_for, edge_dialog, edge_screenshot`, the Microsoft Teams readers `teams_chats, teams_read, teams_search, teams_find` (see *Microsoft Teams*), the Slack readers `slack_channels, slack_read, slack_search, slack_find` (see *Slack on the web*), the Outlook tools `mail_folders, mail_list, mail_search, mail_read` plus the ones that change mail only on confirmation `mail_mark, mail_flag, mail_create_folder, mail_move` (see *Outlook mail*), the Power BI tools `powerbi_bookmarks, powerbi_open, powerbi_pages, powerbi_read, powerbi_fields, powerbi_slicers, powerbi_slicer, powerbi_drill` (see *Power BI*), the bookmark tools `edge_bookmarks, edge_open_bookmark`, plus `edge_evaluate` when enabled (see below). The full list by area is in *What it supports*.

The agent's usual loop is: `edge_snapshot` → choose a `[ref]` → `edge_click` / `edge_type` → read the feedback → snapshot again.

## Feedback after every action
`goto`, `back`, `click`, `type` and `press` all return a report of what happened, so the agent never has to guess:

```json
{
  "action": "click",
  "detail": "clicked a#first \"First result\"",
  "url": "https://www.boredpanda.com/...", "title": "...",
  "newTab": { "id": "47423DF2", "title": "...", "url": "..." },
  "status": 200,
  "pageErrors": ["uncaught: TypeError: ..."],
  "warnings": ["target matched 2 elements; used the first ..."],
  "next": "the action opened a new tab; it is now the selected tab"
}
```

| Situation | What you get |
|---|---|
| A cookie banner or modal covers the target | The click is **refused**. The error names the covering layer, shows its text, and lists its buttons as refs you can click right away. `--force` / `force:true` clicks anyway. `snapshot` also flags the pop-up at the top and marks the elements behind it `(covered)`. |
| The click opens a new tab (`target=_blank`, `window.open`) | `newTab` is reported and **automatically selected**, so the next command acts on it. |
| The click navigates | `navigated`, `fromUrl`, the final `url`, and the HTTP `status`. A 4xx/5xx status adds a warning. |
| The page throws or logs errors | `pageErrors` (uncaught exceptions, `console.error`, failed resources). |
| An alert/confirm/prompt opens | See *Dialogs* below. |
| Typing | `value` shows what is actually in the field afterwards (passwords masked). There's a warning if the page changed or limited the input. |
| Ambiguous or disabled targets | A warning that the target matched several elements, or an error saying the element is disabled. |
| A tab that stopped responding | A clear error within about 3 seconds, instead of hanging. |
| A page that cannot be reached (no network, DNS failure, connection refused/timeout, proxy or certificate error) | `goto`, `open`, `back`, `forward` and `reload` fail at once with `could not load <url>: net::ERR_…` and a plain-language hint (for example "this machine has no network connection"), instead of waiting for a timeout. Other actions still return their feedback with `loadError` and a warning. |
| Stale `DevToolsActivePort`, declined consent | A connection error with a hint about the cause. |

### Dialogs (alert / confirm / prompt)
A dialog opened during one connection **cannot be seen by a later connection**, and the tab stays frozen until it's answered. So:
- **CLI with a session running** (`edgeai serve`): the dialog is left open and reported. Answer it with a later `edgeai dialog accept|dismiss`.
- **CLI without a session**: a dialog an action opens is answered within the same command. The default is **dismiss** (Cancel, the safe choice); use `--on-dialog accept` or `--on-dialog leave` to change it, or set `EDGEAI_ON_DIALOG`. The answer is reported in `dialogsAnswered`.
- **MCP**: the connection persists, so the dialog is left open and reported in `dialog`. The agent answers it with `edge_dialog`. Set `EDGEAI_ON_DIALOG` to auto-answer instead.

## Gathering information quickly
**`query` (always on, read-only):** structured data for a CSS selector, no code needed.
```powershell
edgeai query "#b_results li.b_algo h2 a"            # text + href of each search result
edgeai query "table tr" --limit 100
edgeai query "input" aria-label name html            # extra attributes; "html" = outerHTML
edgeai query "div[role=main] .a3s" --chars 5000      # longer text per element (default 300)
```

**`eval` (run JavaScript in the page):**
```powershell
edgeai eval "document.title"
edgeai eval "const rows = [...document.querySelectorAll('tr')]; console.log(rows.length); return rows.map(r => r.innerText)"
edgeai eval "await fetch('/api/me').then(r => r.status)"
edgeai eval --file .\scripts\collect.js --max 50000
```
- Pass an expression, or statements with `return`. `await` works.
- The result is `{ok, type, value, console, error, url, navigatedTo}`:
  - DOM elements and NodeLists are described as readable text.
  - Circular objects are handled.
  - `console.log` output is captured.
  - Errors point at **your code's** line numbers.
  - The value is capped at `--max` characters (default 20,000).
- `eval` is always available in the CLI. For an **AI agent** over MCP it's **opt-in**: start the server with `mcp --allow-eval` (see `config\claude_desktop_config.with-eval.example.json`) or set `EDGE_ALLOW_EVAL=1`. In your real profile, page scripts can read session data, so keep it off unless you need it.

## Slack on the web

Read-only. It drives a Slack tab the way a person would (click a sidebar row, scroll up for older messages, use
the search box) and parses the page; it never reads tokens or calls Slack's API. Sign in once in the profile you
use (for example `--use work`); the session stays in that profile.

```
edgeai slack open                              # open Slack in the browser client; sign in once if asked
edgeai slack                                   # status: workspace, open channel, signed in
edgeai slack channels [filter]                 # sidebar: channels and DMs with id, kind, section, unread, muted
edgeai slack read data-engineering             # newest 50 messages as a transcript (name or id: C..., D...)
edgeai slack read data-engineering --since 2d  # back to a date or age; --limit N, --pages N, --json
edgeai slack read data-engineering --thread 1797495911.857039   # one thread: the id is shown on messages with replies
edgeai slack search "from:me in:#data-incidents nuvei"          # Slack's search box (from:, in:, before:, after:)
edgeai slack find nuvei --chats 10 --since 3d  # scan the latest messages of recent sidebar conversations
```

- **Never launches the desktop app.** Slack's "Opening Slack..." pages are skipped; the browser client at
  `app.slack.com/client/<workspace>` is used.
- **Opening a conversation marks it read** in Slack, as it does for a person. Nothing is posted, reacted to or edited.
  `--preserve-read-status` (MCP `preserveReadStatus`) on `slack read` and `slack find` notes which conversations were unread
  before and marks them unread again afterwards, from their first unread message (the one after Slack's "New" line), by
  Alt+clicking it. It warns when it could not. Threads you open have their own read state, which is not restored.
- Only what is in your sidebar can be named; use `slack search` (hits carry `channelId` and `id`) for the rest.

## Keeping things unread (`--preserve-read-status`)

Opening a conversation or message marks it read in Slack, Teams and Outlook. With `--preserve-read-status` (MCP
`preserveReadStatus`) the read commands note what was unread before and mark it unread again afterwards. It only
does something for items that were unread, and it warns when it could not restore one.

| App | Commands | How it is restored |
|---|---|---|
| Slack | `slack read`, `slack find` | Alt+click on the first unread message (the one after Slack's "New" line), so the "New" line comes back where it was |
| Teams | `teams read`, `teams find` | the chat's context menu: *Mark as unread* |
| Outlook | `mail read` | the row's *Mark as unread* button |

Teams and Outlook only mark an item read while their window is focused (and Outlook follows its own "mark as read" setting), so in a window
that is not focused there is often nothing to restore. Threads you open have their own read state, which is not restored.

## Microsoft Teams
Read Teams chats, channels and search results from a Teams tab that is already signed in. Both kinds of Teams run the same web app, so one set of commands covers both:

| | URL | Typical profile |
|---|---|---|
| **personal** | `https://teams.live.com/v2/` | your Microsoft account (the default profile) |
| **work** | `https://teams.cloud.microsoft/` (or `teams.microsoft.com`) | a work or school account |

```powershell
edgeai teams                                  # which Teams tab is used: account type, view, open chat
edgeai teams open personal                    # open a Teams tab (open work = teams.cloud.microsoft); sign in once if asked
edgeai teams chats                            # chats, most recent first: index, stable id, title, preview, time, unread
edgeai teams chats "data team" --limit 100    # filter by title/last message (case- and accent-insensitive)
edgeai teams read "An Vo"                     # newest 50 messages as a transcript
edgeai teams read 4 --limit 200               # by index from `teams chats`...
edgeai teams read "19:abc...@thread.v2" --since 2025-01-01   # ...or by id (stable), loading back to a date (or 7d, 12h, 2w)
edgeai teams read                             # the chat or channel that is open now
edgeai teams read <channel> --thread 1794461723692   # one channel post with all of its replies
edgeai teams search "invoice" --limit 50      # the Teams search box: messages tab (chat, author, time, text)
edgeai teams search "nguyen" --kind people    # another results tab (people, files, ... as the page offers)
edgeai teams find "cam on" --chats 20         # scan the 20 most recent chats' history in the page for text
```

**What you get**
- **`read`** prints a compact transcript: one line per message with time, author and text. Under each message come the quoted reply, files and reactions, and system events show as `* ...`. `--json` gives the same data structured.
- **Channels** (work Teams) appear in `teams chats` with `kind: "Channel"` and their `team`. `read` shows each post with the replies Teams displays under it. When replies are collapsed, it names the post id so you can read the whole thread with `--thread <id>`.
- **History** loads the way you would load it yourself, by scrolling the pane up. `read` keeps going until it has `--limit` messages or reaches `--since`, or until the conversation starts ("start of the conversation reached"), all within about 2.5 minutes.
- **Search vs. find:**
  - `search` uses Teams' own server index. It is fast, but in personal Teams it misses many messages.
  - `find` opens each recent chat, loads its history and matches text itself, ignoring case and accents ("cam on" finds "cảm ơn"). It is slower, roughly 3 to 10 s per chat.
- **Choosing the tab:** the Teams tab is found by URL. With both kinds open, pick one with `--account personal|work`, or name a tab with `--tab`.
- **MCP:** `teams_chats`, `teams_read` (`chat`, `limit`, `since`, `pages`, `thread`, `json`), `teams_search` (`query`, `kind`, `limit`) and `teams_find` (`text`, `chats`, `since`, `limit`).

**How it works.** It drives the open Teams tab the way a user would: clicking a chat, scrolling up, using the search box. It reads what Teams renders through Teams' stable `data-tid` attributes and element ids. It never reads tokens or calls Teams' APIs. It reads only and never posts messages, but it does change what that tab shows, such as the open chat and the search page.

**Hidden windows.** Teams does not update a page while its window is hidden, for example when the window is minimized or covered by other windows. Before each Teams command, `edgeai` brings the tab to the front and restores a minimized window. If the window is still covered, `edgeai` forces rendering while it waits, using tiny 1×1 screenshots. `Start-EdgeClone.ps1` launches clones with Edge's background and occlusion throttling turned off, so an unattended clone keeps rendering anyway.

**One clone per account.** A work account usually lives in a different Edge profile. Clone it into its own folder on its own port, and sign in there once:
```powershell
.\scripts\Start-EdgeClone.ps1 -ProfileName "<work profile>" -CloneDir "$HOME\.edgeai\profiles\<name>" -Port 9334
edgeai --endpoint http://127.0.0.1:9334 teams open work
edgeai --endpoint http://127.0.0.1:9334 teams chats
```
(`edge://version` → *Profile path* shows a profile's folder name.)

Work chats can hold confidential company and customer data. Point this only at accounts and conversations you are allowed to process this way; see *Security and compliance*.

## Outlook mail

Read mail from Outlook on the web, in a tab that is already signed in. It supports the new Outlook at `https://outlook.cloud.microsoft/mail/` (also `outlook.office.com` and `outlook.office365.com`), which is what Microsoft 365 work and school accounts use, and `https://outlook.live.com/mail/` for personal accounts. The work app was tested live; personal Outlook shares the app but has not been tested.

```powershell
edgeai mail                                   # which Outlook tab is used, signed in, open folder
edgeai mail open                              # open an Outlook tab (open personal = outlook.live.com); sign in once if asked
edgeai mail folders                           # folder pane: index, name, path, items, unread
edgeai mail folders --all                     # expand collapsed mailboxes/folders first, list everything, collapse them again
edgeai mail list                              # the open folder, newest first (first 25)
edgeai mail list "Sent Items" --limit 100     # another folder: index, id, name or Parent/Child
edgeai mail list inbox --unread --since 3d    # only unread, only recent (2025-01-31, 7d, 12h, 2w)
edgeai mail read 3                            # message 3 of the list, with its conversation, as a transcript
edgeai mail read "weekly huddle"              # or words from the sender or subject (the newest match)
edgeai mail read                              # the message that is open now (--json for structured data)
edgeai mail search "from:anna invoice" --folder inbox    # Outlook's search box; hasattachments:yes etc. work
edgeai mail move 3 --folder inbox --to Archive          # PREVIEW only: shows the message and destination, moves nothing
edgeai mail move 3 --folder inbox --to Archive --yes    # really moves it (--to-mailbox X picks another mailbox of the folder pane)
```

**What you get**
- **`list` and `search`** return one row per message: `index`, stable `id`, `from` and `fromEmail`, `subject`, `time` (as Outlook shows it) and `date` (RFC 3339, when the time could be parsed), `preview`, `unread`, `attachments`, `flagged`. Indexes count from the top of the list and do not change when you filter with `--unread` or `--since`.
- **`read`** prints each message of the conversation Outlook shows expanded: from, to, cc, date, attachments (type, name, size) and the text. Safe Links wrappers in links are replaced by the real URL. Older messages that Outlook shows folded are not read; the transcript says how many.
- **Conversations:** Outlook groups messages into conversations, so a folder can show fewer rows than its item count; the output says so when the list ends early.
- **Search scope** is one folder: the open one, or `--folder`. This is Outlook's own default; there is no all-folders search yet.
- **MCP:** `mail_folders`, `mail_list`, `mail_search` and `mail_read` (`message`, `folder`, `json`), and `mail_move` (`message`, `to`, `toMailbox`, `confirm`; without `confirm=true` it only previews).
- **Mark and flag:** `mail markread`, `markunread`, `flag` and `unflag` change one message in place through the quick-action buttons Outlook shows on a hovered row, so the message is not opened (nothing is marked read by accident). Without `--yes` they only preview; they refuse the Drafts folder, where touching a draft would open it for editing. MCP: `mail_mark` (`state`) and `mail_flag`, both with `confirm`. Tested live on a personal account (toggle and restore).
- **Create folder:** `mail mkfolder <name> [--parent X] [--to-mailbox Y] [--yes]` creates a top-level folder or a subfolder through the folder pane's own context menu (right-click, Create new folder / subfolder). It first expands every collapsed folder and lists them all, and refuses when the name already exists anywhere in that mailbox (case and accents ignored). Without `--yes` it only checks. Rename and delete are not offered and the code refuses to click them. MCP: `mail_create_folder`.
- **Move:** `mail move` is the only command that changes mail. It moves one message through Outlook's own Move > Move to a different folder menu, to a folder of the same or another mailbox listed in the folder pane. Without `--yes` it moves nothing and shows what it would do; it stops instead of guessing when the destination is ambiguous, and checks that the message left the list. Untested so far against a live account.

**Collapsed mailbox section.** When Outlook has the mailbox section of the folder pane collapsed (no folders show), every mail command opens it first with a real click on its chevron: the one named by `--mailbox <email words>` (MCP: `mailbox`), or by default the first mailbox below Favorites. It stays open. `mail folders --all` additionally opens collapsed folders and closes again what it opened.

**What it never does.** Apart from `mail move` (with `--yes`), it reads only. It never sends, replies, deletes, flags or marks mail. It drives the tab the way a user would (click a folder, scroll the list, use the search box) and reads what Outlook renders; it does not read tokens or call the Graph or OWA APIs.

**One side effect you should know about.** Opening an *unread* message in Outlook can mark it as read, depending on your own Outlook setting for that. `read` warns when the message was unread. `list`, `search` and `folders` never open a message, so use them (the `preview` is in the row) when that matters. The tab's view changes too: the open folder, the search box and the selected message.

**Not available in the Edge extension.** The monitor extension's allow-list does not include `mail`, so only the CLI and MCP can read mail.

**Layout notes.** Outlook's class names are generated and change, so none are used. The parser relies on roles and attributes (`data-folder-name`, `data-convid`, `role=document`, `data-testid=RecipientWell`) and on the position of items within a row. Some labels it reads are in English ("Unread", "Has attachments", "Exit search"); a differently localised Outlook may need adjustments.

**Two accounts.** Use one clone per account, as described under *Microsoft Teams* (`Start-EdgeClone.ps1 -ProfileName ... -CloneDir ... -Port ...`, then `edgeai --endpoint http://127.0.0.1:<port> mail ...`).

Mail holds confidential company and customer data. Point this only at mailboxes and messages you are allowed to process this way; see *Security and compliance*.

## Power BI

Reads the bookmarked Power BI reports (published apps and reports on `app.powerbi.com` or `app.fabric.microsoft.com`) from the open tab. It never reads tokens and never calls the Power BI REST API. Besides the clicks on the navigation pane (another page or report), it can change **slicers** (list, dropdown, button tiles, date/number range) with real clicks and typing; that is view state only, it is not saved with the report, and it never touches exports, settings or the filter pane.

```powershell
edgeai powerbi bookmarks              # your bookmarked Power BI pages: index, title, kind, folder
edgeai powerbi open "mid recon"       # open one (index or words, or a Power BI URL) in a new tab, wait until it renders
edgeai powerbi pages                  # reports of the app and pages of the open report
edgeai powerbi read                   # the open page as text (--json for structure)
edgeai powerbi read "Rolling Weeks"   # open a page (index or name) and read it
edgeai powerbi read --report 6 2      # switch report (index or name from `pages`), then page 2
edgeai powerbi status                 # which tab, signed in, report, page, data updated
edgeai powerbi fields                 # which fields (table + column/measure) each visual uses
edgeai powerbi fields --all           # every page, plus which visuals use which table and column
edgeai powerbi model                  # the semantic model: tables, columns, measures, relationships
edgeai powerbi model --refresh        # ignore the cache and read it again (also: fields --refresh)
edgeai powerbi cache                  # what is cached, and when it was read
edgeai powerbi cache clear all        # or a model/report id
edgeai powerbi slicers                # the page's slicers: index, caption, kind, current selection
edgeai powerbi slicer 2 values        # options of slicer 2 (* = selected); scrolls long lists
edgeai powerbi slicer Gateway set Nuvei Stripe   # select exactly these (text match: exact, then contains)
edgeai powerbi slicer Gateway add Adyen          # add to the selection (Ctrl+click)
edgeai powerbi slicer Gateway remove Stripe
edgeai powerbi slicer Gateway clear              # needs the slicer's "Clear selections" button
edgeai powerbi slicer Date range 5/12/2026 5/15/2026   # date/number range; "-" keeps one side
edgeai powerbi drill                  # charts/tables of the page: which have a hierarchy and which drill controls work
edgeai powerbi drill 4 points         # the chart's clickable data points
edgeai powerbi drill 4 down Nuvei           # drill into a data point named by words in its series/label (text is the default)
edgeai powerbi drill 4 down 2026            # a number is text too: this is the year 2026, not index 2026
edgeai powerbi drill 4 down --index 1       # by index from `points`; -i 1 is the same
edgeai powerbi drill 4 up             # Drill up one level (also: next, expand, mode on|off)
```

`drill` works on charts and matrices that have a hierarchy (for example Year > Quarter > Month). `up`, `next` and `expand` click the controls in the visual's header, but only after checking that the control really is the top element at that point (reports often overlap visuals); if it is covered, they use the data point's right-click menu instead (Drill up, Expand to next level). `down <point>` always uses that menu, so it never left-clicks a data point and cannot cross-filter the page. Only the drill commands are ever clicked from the menu, never Include or Exclude. Each `up` pops one level (a matrix expanded to three levels and then drilled once needs several `up`s, and a drill-down filter such as "Year is 2026" goes away when the drill level is popped). Each call shows the visual's axes and data before and after, and warns when nothing changed.

`read` returns the report notes, the **slicer selections** (date range, currency, filters, each with its caption), KPI cards, tables (the rows Power BI has rendered), chart axes and data labels, and the filter pane. It waits for the report to render (a big report can take a minute) and says so if it timed out. Charts are best-effort: you get the labels Power BI exposes, so use `screenshot --tab <id>` to see the page itself. Only visuals rendered on screen are read, so a long page or a scrolling table can be partial; the output says when a table scrolls.

**Which fields a visual uses (`fields`).** Power BI shows the field wells (Rows, Values, X-axis, ...) only in the Edit view, and a report opened *inside an app* has no Edit button. Open the same report from its workspace instead: `groups/<workspace>/reports/<id>/<page>` rather than `groups/<workspace>/apps/<app>/reports/<id>/<page>`. Give `powerbi fields` an app report and it derives that workspace URL itself and opens it in a new tab (left open), so you can keep working from the app URL. On a workspace report it switches to Editing, opens the Selection pane, selects each visual from that pane (never by clicking in the visual, so no data point is clicked and no cross-filter applied), reads its wells, then closes the pane and switches back to Viewing. Output per visual: its Selection-pane name, group, visual type, and each field as `'TABLE'[COLUMN]` (with the name shown in the well when it was renamed), plus filters set on that visual (`is (All)` ones and empty wells are left out of the text; `--json` has them). It never saves; Editing changes nothing until someone saves. A page takes about a minute. Needs edit rights on the report. To read another page, pass its name in view mode (`powerbi fields "Rolling Weeks"`).

**Sign-in.** The profile must be signed in to Power BI. The work clone (`Profile 1`, see below) already is when its work account is. Use the *work* profile, not a personal one.

**Microsoft sign-in screen (Teams, Outlook and Power BI share it).** A signed-in profile passes through `login.microsoftonline.com` without stopping, and once an account is chosen Microsoft does not ask again for hours, so this only matters after the session lapses. Then:

- If a login email is known, and the page is the "Pick an account" list, the tile of **that account only** is clicked. The email is, in order: `--login-email`, `EDGE_LOGIN_EMAIL`, or the email the browser profile is signed in with (from Edge's `Local State`, for `--profile` / the last-used profile). "Use another account" is never touched, and if the account is not in the list the command stops and says so.
- If Microsoft then asks for a **password**, a verification (MFA, approval, code) or anything else, the command stops at once with a `SIGN-IN NEEDED` error that names the tab and the step; you complete it in that tab and run the command again. Nothing is ever typed or entered for you.
- With no usable email, any sign-in page that stays up for more than a few seconds gives the same `SIGN-IN NEEDED` error.

**Which profile.** `Start-EdgeClone.ps1` clones `Default` unless you pass `-ProfileName`; for Power BI, Teams or Outlook at work run `.\scripts\Start-EdgeClone.ps1 -ProfileName "<work profile>" -CloneDir "$HOME\.edgeai\profiles\<name>" -Port 9334`. `Start-EdgeAISession.ps1` takes the same `-ProfileName` (default `Default`). Check `edge://version` ("Profile path") to find which profile is the work one. `powerbi bookmarks` reads the bookmarks of `--profile` / `EDGE_PROFILE`, else the profile Edge used last.

**Layout notes.** Parsing uses the visual type class (`visual-pivotTable`, `visual-slicer`, ...) and ARIA roles, not generated class names, and the app navigation pane (`app-navigation-list`). Reports opened from their workspace list their pages in a `Pages` tab list; both layouts are supported by `pages` and `read`. MCP tools: `powerbi_bookmarks`, `powerbi_open`, `powerbi_pages`, `powerbi_read`, `powerbi_fields`, `powerbi_slicers`, `powerbi_slicer`, `powerbi_drill`. The Edge monitor extension cannot run these commands.

Reports hold confidential company data. Point this only at reports you are allowed to process this way; see *Security and compliance*.

## Long jobs, queue, tabs and windows (MCP)

- `powerbi_model` and `powerbi_fields` can take minutes, so over MCP they run as **background jobs**. A call waits ~50 s (with progress notifications), then answers "NOT FINISHED YET" with a job id; the AI collects the result with `powerbi_job`. Asking again with the same arguments attaches to the running job.
- **Queue:** at most `--jobs N` (env `EDGE_JOBS`, default 2) jobs run at once, counted across every edgeai process of the user. Others wait up to `--job-queue-timeout D` (env `EDGE_JOB_QUEUE_TIMEOUT`, default 10m), then fail without having started.
- **Tab ownership:** a job holds each tab it uses (a lease file with a heartbeat, stale after 45 s); another session or job that tries the same tab is refused with who holds it. `edge_tabs` shows a `busy` field.
- **Windows:** each MCP session and job opens its tabs in a window of its own. Idle extra windows close after `EDGEAI_WINDOW_IDLE` (default 5m) and one window always stays. `EDGEAI_SHARED_WINDOW=1` turns this off. Edge tab groups cannot be controlled over CDP, so separate windows are used instead.

## Bookmarks (favorites)

Bookmarks are read straight from the profile's `Bookmarks` file, so listing them needs no page and works even when Edge is closed. Only opening one goes through the browser.

```powershell
edgeai bookmarks                      # all (first 50): index, title, url, folder, added
edgeai bookmarks grafana ops          # every word must appear in title, url or folder
edgeai bookmarks open 12              # open by index in the selected tab
edgeai bookmarks open "Jira board" --new-tab   # by text that matches one bookmark
```

The profile is the one Edge used last (from `Local State`), or `--profile "Profile 1"` / `EDGE_PROFILE`. With `--user-data-dir` (clone mode) the clone's copy is read, which is only as recent as its last `-Refresh`. MCP tools: `edge_bookmarks` and `edge_open_bookmark`. The Edge monitor extension cannot run these commands.

## Use from the command line
```powershell
edgeai tabs
edgeai open https://www.bing.com
edgeai snapshot
#   [1] textbox[search] "Search the web"
#   [2] button "Search"
edgeai type 1 "edge cdp" --submit
edgeai click "text=Images"
edgeai screenshot page.png --full
edgeai --tab 2 text --main          # main content only (article/main), --max N to cap
edgeai text --selector "div[role=main] .a3s"   # just these elements, e.g. the open Gmail message
edgeai query "#b_results li.b_algo h2 a"
```
A target can be a snapshot ref (`12`), `text=Some label`, or a CSS selector (`#email`). Clicks and typing use real, trusted input events through CDP's `Input` domain.

## Security and compliance (read this)
- In ATTACH mode the agent acts **as you**, with every session you are signed in to: email, internal tools, admin consoles, banking. Use a dedicated Edge profile or CLONE mode for agent work, and **do not point it at systems that hold customer PII or financial data** unless that has been approved under company policy.
- The debug endpoint listens on `127.0.0.1` only. While it is enabled, any local process running as your user can connect to it, so turn it off when you are done.
- If IT manages Edge with the policy `RemoteDebuggingAllowed = 0`, neither mode will work. That is intended, and this tool does not try to get around it.
- MCP clients should confirm with you before submitting forms, sending messages or making purchases. The server's instructions tell the model to ask first.

## Roadmap: portable profiles and Edge nodes
[docs/PLAN.md](docs/PLAN.md) is the proposal (not implemented yet) for secret-free, portable profile templates, profiles edgeai creates itself, and running Edge + edgeai as a node in a container or Kubernetes pod. Its rule: edgeai never copies or moves cookies, passwords, site storage or encryption keys; every target signs in by itself.

## Layout
```
cmd/edgeai/          CLI + entry point
internal/cdp/        WebSocket client, CDP connection, endpoint discovery
internal/browser/    core driver: tabs, snapshot/refs, input, screenshots, feedback/events, query/eval,
                     bookmarks.go (Edge bookmarks), mslogin.go (shared Microsoft sign-in),
                     input.go + util.go (helpers the app packages build on) (+ tests)
  outlook/           Outlook on the web: folders/list/read/search/move/mark/flag (lib.go = in-page JS)
  teams/             Microsoft Teams: chats/channels/read/search/find (lib.go = in-page JS)
  powerbi/           Power BI on the web: bookmarks/open/pages/read/fields, slicers.go (slicer actions),
                     drill.go (drill up/down) (lib.go = in-page JS)
                     each app package wraps *browser.Browser in a Client: outlook.New(b)
internal/cmds/       command layer shared by CLI, MCP and the session
internal/hub/        orchestrator group (3 processes, lock, failover), profiles and clones, doctor, client (+ tests)
internal/mcp/        MCP JSON-RPC stdio server (+ tests)
internal/nativemsg/  native-messaging stdio framing (for the Edge extension)
extension/           unpacked Edge extension: monitor the session, run basic commands
scripts/             Start-EdgeClone.ps1, Test-EdgeDebug.ps1, Use-PortableGo.ps1,
                     Start-EdgeAISession.ps1 + Register-EdgeAISessionTask.ps1 (keep-alive at logon),
                     Install-EdgeAIExtensionHost.ps1 (register the native-messaging host)
config/              MCP client config examples
docs/                design notes and plans (PLAN.md: portable profiles, Edge nodes)
```
