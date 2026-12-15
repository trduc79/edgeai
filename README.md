# edgeai

Let an AI agent drive **your existing Microsoft Edge profile** (your tabs, bookmarks and sign-ins) **without installing any Edge extension**.

`edgeai.exe` is one small Go binary with **no third-party dependencies**. It talks to Edge over the Chrome DevTools Protocol (CDP), the same channel DevTools itself uses, and serves it to AI clients as an **MCP server**. It also works as a plain CLI.

```
AI client (Claude Desktop / VS Code / Cursor)
        │  MCP over stdio
        ▼
   edgeai.exe mcp  ──── CDP over WebSocket (127.0.0.1 only) ────►  your Edge
```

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
.\scripts\Start-EdgeClone.ps1            # copies "Default" profile once, launches with port 9222
.\scripts\Start-EdgeClone.ps1 -Refresh   # re-copy from your real profile
$env:EDGE_USER_DATA_DIR = "$env:LOCALAPPDATA\EdgeAIControl\User Data"
bin\edgeai.exe status
```

Diagnostics: `.\scripts\Test-EdgeDebug.ps1` checks the policy, the Edge version and both modes.

## Build
```powershell
winget install GoLang.Go     # once, if Go is not installed
.\build.ps1                  # -> bin\edgeai.exe (~6 MB, static)
```

## Use from an AI client (MCP)
- **Claude Desktop**: merge `config\claude_desktop_config.example.json` into `%APPDATA%\Claude\claude_desktop_config.json`.
- **VS Code (Copilot agent mode)**: copy `config\vscode-mcp.example.json` to `.vscode\mcp.json`.
- **Clone mode**: see `config\clone-mode.example.json`.

Tools: `edge_status, edge_tabs, edge_select_tab, edge_new_tab, edge_close_tab, edge_navigate, edge_back, edge_snapshot, edge_text, edge_click, edge_type, edge_press, edge_scroll, edge_wait_for, edge_dialog, edge_screenshot`. Running JavaScript (`edge_evaluate`) is **off** unless you start with `--allow-eval` or `EDGE_ALLOW_EVAL=1`.

The agent's usual loop is: `edge_snapshot` → choose a `[ref]` → `edge_click` / `edge_type` → snapshot again.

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
edgeai --tab 2 text
```
A target can be a snapshot ref (`12`), `text=Some label`, or a CSS selector (`#email`). Clicks and typing use real, trusted input events through CDP's `Input` domain.

## Security and compliance (read this)
- In ATTACH mode the agent acts **as you**, with every session you are signed in to: email, internal tools, admin consoles, banking. Use a dedicated Edge profile or CLONE mode for agent work, and **do not point it at systems that hold customer PII or financial data** unless that has been approved under OR Tech policy.
- The debug endpoint listens on `127.0.0.1` only. While it is enabled, any local process running as your user can connect to it, so turn it off when you are done.
- If IT manages Edge with the policy `RemoteDebuggingAllowed = 0`, neither mode will work. That is intended, and this tool does not try to get around it.
- MCP clients should confirm with you before submitting forms, sending messages or making purchases. The server's instructions tell the model to ask first.

## Layout
```
cmd/edgeai/          CLI + entry point
internal/cdp/        WebSocket client, CDP connection, endpoint discovery
internal/browser/    tabs, snapshot/refs, input, screenshots
internal/mcp/        MCP JSON-RPC stdio server (+ tests)
scripts/             Start-EdgeClone.ps1, Test-EdgeDebug.ps1
config/              MCP client config examples
```
