// edgeai: let an AI drive your existing Microsoft Edge profile over the Chrome
// DevTools Protocol. No browser extension, no Node, no third-party Go modules.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
	"edgeai/internal/cmds"
	"edgeai/internal/daemon"
	"edgeai/internal/mcp"
)

var version = "0.3.0"

const usage = `edgeai %s - drive your existing Edge (real profile) over CDP, no extension.

Usage: edgeai [global flags] <command> [args]

Session (one "Allow" prompt per session instead of one per command):
  serve                       start a background session connected to Edge; every later
                              command (and edgeai mcp) runs through it automatically
                              (--idle 30m = stop after inactivity, 0 = never; --foreground)
  stop                        end the session (Edge and its tabs stay open)
  session                     show whether a session is running

Commands:
  mcp                         run as an MCP stdio server (for Claude Desktop, VS Code, Cursor...)
  status                      connect and print Edge version / mode / endpoint
  tabs                        list tabs (index, id, title, url)
  select <tab>                set the default tab and bring it to front
  open [url]                  open a new tab
  close [tab]                 close a tab
  goto <url>                  navigate
  back                        history back
  snapshot [limit]            headings + interactive elements with [ref] numbers; flags pop-ups
  text                        visible page text  (--selector CSS = only those elements,
                              --main = main content only, --max N chars, -1 = all)
  query <css> [attr...]       read-only: matching elements' tag/text/href/value/id (+attrs; "html" = outerHTML)
                              (--limit N elements, default 50; --chars N text per element, default 300)
  click <target>              real mouse click  (target = ref "12" | "text=Next" | CSS selector)
                              refuses if a pop-up covers it and lists the pop-up's buttons (--force to click anyway)
  type <target> <text>        replace input content   (--submit to press Enter, --append to keep content)
  press <key>                 e.g. Enter, Escape, Control+A
  scroll [dy]                 wheel scroll (default 600, negative = up)
  wait <target> [ms]          wait for an element
  dialog accept|dismiss [txt] answer a blocking alert/confirm/prompt
  screenshot [file.png]       (--full for full page)
  eval <js> | --file x.js     run JavaScript (expression, or statements with return; await ok).
                              Prints {ok,type,value,console,error}; --max N caps the value size

Every action (goto, back, click, type, press) prints feedback: url, title, navigated,
HTTP status, newTab (auto-selected), dialog, pageErrors, warnings and a "next" hint.

Global flags (or env vars):
  --tab <index|id>            target tab (default: selected tab)
  --channel stable|beta|dev|canary   EDGE_CHANNEL
  --user-data-dir <dir>       EDGE_USER_DATA_DIR  (clone-mode profile copy)
  --endpoint <ws://...|http://127.0.0.1:9222>  EDGE_CDP_ENDPOINT
  --no-session                connect directly even if a session is running
  --allow-eval                expose edge_evaluate in MCP mode (EDGE_ALLOW_EVAL=1)
  --on-dialog accept|dismiss|leave   answer JS dialogs that an action opens (EDGEAI_ON_DIALOG).
                              Default: leave when a session is running (answer later with
                              'dialog'), dismiss otherwise (a new connection cannot see an older dialog)

How Edge must be running (pick one):
  ATTACH: in your normal Edge open edge://inspect/#remote-debugging and tick
          "Allow remote debugging for this browser instance".
  CLONE:  scripts\Start-EdgeClone.ps1 (copies your profile, starts it with a debug port).
`

func main() {
	fs := flag.NewFlagSet("edgeai", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprintf(os.Stderr, usage, version) }
	tab := fs.String("tab", "", "")
	channel := fs.String("channel", "", "")
	udd := fs.String("user-data-dir", "", "")
	endpoint := fs.String("endpoint", "", "")
	allowEval := fs.Bool("allow-eval", os.Getenv("EDGE_ALLOW_EVAL") == "1", "")
	submit := fs.Bool("submit", false, "")
	appendText := fs.Bool("append", false, "")
	full := fs.Bool("full", false, "")
	force := fs.Bool("force", false, "")
	mainOnly := fs.Bool("main", false, "")
	maxChars := fs.Int("max", 0, "")
	file := fs.String("file", "", "")
	limit := fs.Int("limit", 0, "")
	chars := fs.Int("chars", 0, "")
	selector := fs.String("selector", "", "")
	onDialog := fs.String("on-dialog", os.Getenv("EDGEAI_ON_DIALOG"), "")
	noSession := fs.Bool("no-session", false, "")
	idle := fs.Duration("idle", 30*time.Minute, "")
	foreground := fs.Bool("foreground", false, "")
	showVersion := fs.Bool("version", false, "")

	// Allow flags anywhere: split argv into flags and positionals.
	var flagArgs, pos []string
	boolFlags := map[string]bool{"allow-eval": true, "submit": true, "append": true, "full": true, "force": true,
		"main": true, "no-session": true, "foreground": true, "version": true, "help": true, "h": true}
	argv := os.Args[1:]
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 && !isNumber(a) {
			flagArgs = append(flagArgs, a)
			name := strings.TrimLeft(strings.SplitN(a, "=", 2)[0], "-")
			if !strings.Contains(a, "=") && !boolFlags[name] && i+1 < len(argv) {
				flagArgs = append(flagArgs, argv[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	_ = fs.Parse(flagArgs)
	if *showVersion {
		fmt.Println(version)
		return
	}
	if len(pos) == 0 {
		fs.Usage()
		os.Exit(2)
	}
	switch *onDialog {
	case "", "accept", "dismiss", "leave":
	default:
		fmt.Fprintln(os.Stderr, "--on-dialog must be accept, dismiss or leave")
		os.Exit(2)
	}
	cmd, rest := pos[0], pos[1:]
	opts := cdp.Options{Endpoint: *endpoint, UserDataDir: *udd, Channel: *channel}
	key, target := daemon.Key(opts)

	// Flags that select the Edge instance, passed on to a background session.
	var targetArgs []string
	for _, kv := range [][2]string{{"channel", *channel}, {"user-data-dir", *udd}, {"endpoint", *endpoint}} {
		if kv[1] != "" {
			targetArgs = append(targetArgs, "--"+kv[0], kv[1])
		}
	}

	switch cmd {
	case "serve":
		if *foreground {
			b := browser.New(opts)
			local := &cmds.Local{B: b, DefaultOnDialog: "leave"}
			srv := &daemon.Server{Runner: local, Idle: *idle, Key: key, Target: target, Version: version}
			err := srv.Serve(func() error {
				_, err := b.Version() // connect now: Edge shows its Allow prompt at this point
				return err
			})
			if err != nil {
				fmt.Fprintln(os.Stderr, "Error:", err)
				os.Exit(1)
			}
			return
		}
		fmt.Fprintf(os.Stderr, "Starting session for %s... (if Edge asks to allow remote debugging, click Allow)\n", target)
		st, err := daemon.Spawn(key, append(targetArgs, "--idle", idle.String()), 90*time.Second)
		if err != nil && st == nil {
			fail(err)
		}
		out(map[string]any{"session": "running", "pid": st.PID, "target": st.Target, "idleTimeout": st.Idle,
			"note": map[bool]string{true: "a session was already running", false: "started"}[err != nil]})
		return
	case "stop":
		c, err := daemon.Connect(opts)
		if err != nil {
			out(map[string]any{"session": "none running", "target": target})
			return
		}
		if err := c.Stop(); err != nil {
			fail(err)
		}
		out(map[string]any{"session": "stopped", "pid": c.St.PID, "target": c.St.Target})
		return
	case "session":
		c, err := daemon.Connect(opts)
		if err != nil {
			out(map[string]any{"session": "none running", "target": target, "start": "edgeai serve"})
			return
		}
		h, _ := c.Health()
		h["session"] = "running"
		h["started"] = c.St.Started.Format(time.RFC3339)
		out(h)
		return
	}

	// Choose how to run: through a running session, or directly.
	var run cmds.Runner
	via := "direct connection"
	if !*noSession {
		if c, err := daemon.Connect(opts); err == nil {
			run = c
			via = fmt.Sprintf("session pid %d", c.St.PID)
		}
	}
	if run == nil {
		def := "dismiss"
		if cmd == "mcp" {
			def = "leave" // the MCP connection persists
		}
		run = &cmds.Local{B: browser.New(opts), DefaultOnDialog: def}
	}
	defer run.Close()

	if cmd == "mcp" {
		mcp.Version = version
		mcp.Log("edgeai mcp: using %s", via)
		if err := mcp.Serve(run, os.Stdin, os.Stdout, *allowEval); err != nil {
			mcp.Log("mcp: %v", err)
			os.Exit(1)
		}
		return
	}

	req := cmds.Request{Cmd: cmd, Args: rest, Tab: *tab, Force: *force, Submit: *submit, Append: *appendText,
		Full: *full, Main: *mainOnly, Selector: *selector, Max: *maxChars, Limit: *limit, Chars: *chars, OnDialog: *onDialog}
	switch cmd {
	case "eval":
		if *file != "" {
			src, err := os.ReadFile(*file)
			if err != nil {
				fail(err)
			}
			req.Args = []string{string(src)}
		}
	case "screenshot":
		req.Args = nil // the file path is local to this process
	case "close":
		if req.Tab == "" && len(rest) > 0 {
			req.Tab = rest[0]
		}
	}

	res, err := run.Run(req)
	if err != nil {
		run.Close()
		fail(err)
	}
	switch v := res.(type) {
	case cmds.Image:
		file := "screenshot.png"
		if len(rest) > 0 {
			file = rest[0]
		}
		if err := os.WriteFile(file, v.PNG, 0o644); err != nil {
			fail(err)
		}
		out(map[string]any{"saved": file, "bytes": len(v.PNG)})
	case string:
		fmt.Println(v)
	default:
		if cmd == "status" {
			if m, ok := v.(map[string]any); ok {
				m["via"] = via
			}
		}
		out(v)
		if cmd == "eval" {
			if ok := evalOK(v); !ok {
				run.Close()
				os.Exit(1)
			}
		}
	}
}

func isNumber(s string) bool {
	_, err := fmt.Sscanf(s, "%g", new(float64))
	return err == nil
}

func evalOK(v any) bool {
	switch r := v.(type) {
	case *browser.EvalResult:
		return r.OK
	case map[string]any:
		ok, _ := r["ok"].(bool)
		return ok
	}
	return true
}

func out(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "Error:", err)
	os.Exit(1)
}
