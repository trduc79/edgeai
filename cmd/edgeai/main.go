// edgeai: let an AI drive your existing Microsoft Edge profile over the Chrome
// DevTools Protocol. No browser extension, no Node, no third-party Go modules.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
	"edgeai/internal/mcp"
)

var version = "0.2.2"

const usage = `edgeai %s - drive your existing Edge (real profile) over CDP, no extension.

Usage: edgeai [global flags] <command> [args]

Commands:
  mcp                         run as an MCP stdio server (for Claude Desktop, VS Code, Cursor...)
  status                      connect and print Edge version / endpoint
  tabs                        list tabs (index, id, title, url)
  select <tab>                set the default tab and bring it to front
  open [url]                  open a new tab
  close [tab]                 close a tab
  goto <url>                  navigate
  back                        history back
  snapshot [limit]            headings + interactive elements with [ref] numbers
  text                        visible page text  (--main = main content only, --max N chars)
  click <target>              real mouse click  (target = ref "12" | "text=Next" | CSS selector)
                              refuses if a pop-up covers it and lists the pop-up's buttons (--force to click anyway)
  type <target> <text>        replace input content   (--submit to press Enter, --append to keep content)
  press <key>                 e.g. Enter, Escape, Control+A
  scroll [dy]                 wheel scroll (default 600, negative = up)
  wait <target> [ms]          wait for an element
  dialog accept|dismiss [txt] answer a blocking alert/confirm/prompt
  screenshot [file.png]       (--full for full page)
  query <css> [attr...]       read-only: matching elements' tag/text/href/value/id (+attrs; "html" = outerHTML)
                              (--limit N, default 50)
  eval <js> | --file x.js     run JavaScript (expression, or statements with return; await ok).
                              Prints {ok,type,value,console,error}; --max N caps the value size

Global flags (or env vars):
  --tab <index|id>            target tab (default: selected tab)
  --channel stable|beta|dev|canary   EDGE_CHANNEL
  --user-data-dir <dir>       EDGE_USER_DATA_DIR  (clone-mode profile copy)
  --endpoint <ws://...|http://127.0.0.1:9222>  EDGE_CDP_ENDPOINT
  --allow-eval                expose edge_evaluate in MCP mode (EDGE_ALLOW_EVAL=1)
  --on-dialog accept|dismiss|leave   answer JS dialogs that an action opens (CLI default: dismiss,
                              because a later command cannot see an older dialog; EDGEAI_ON_DIALOG)

Every action (goto, back, click, type, press) prints feedback: url, title, navigated,
HTTP status, newTab (auto-selected), dialog, pageErrors, warnings and a "next" hint.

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
	onDialog := fs.String("on-dialog", envOr("EDGEAI_ON_DIALOG", "dismiss"), "")
	showVersion := fs.Bool("version", false, "")

	// Allow flags anywhere: split argv into flags and positionals.
	var flagArgs, pos []string
	boolFlags := map[string]bool{"allow-eval": true, "submit": true, "append": true, "full": true, "force": true, "main": true, "version": true, "help": true, "h": true}
	argv := os.Args[1:]
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 {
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
	cmd, rest := pos[0], pos[1:]
	arg := func(i int) string {
		if i < len(rest) {
			return rest[i]
		}
		return ""
	}

	b := browser.New(cdp.Options{Endpoint: *endpoint, UserDataDir: *udd, Channel: *channel})
	switch *onDialog {
	case "accept", "dismiss":
		b.OnDialog = *onDialog
	case "leave", "":
	default:
		fmt.Fprintln(os.Stderr, "--on-dialog must be accept, dismiss or leave")
		os.Exit(2)
	}
	defer b.Close()

	print := func(v any, err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			b.Close()
			os.Exit(1)
		}
		if s, ok := v.(string); ok {
			fmt.Println(s)
			return
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
	}
	need := func(n int) {
		if len(rest) < n {
			fmt.Fprintf(os.Stderr, "%s: missing argument (see edgeai --help)\n", cmd)
			os.Exit(2)
		}
	}

	switch cmd {
	case "mcp":
		// The MCP connection persists, so dialogs can be left for the agent to answer
		// with edge_dialog. EDGEAI_ON_DIALOG=accept|dismiss auto-answers instead.
		b.OnDialog = os.Getenv("EDGEAI_ON_DIALOG")
		mcp.Version = version
		if err := mcp.Serve(b, os.Stdin, os.Stdout, *allowEval); err != nil {
			mcp.Log("mcp: %v", err)
			os.Exit(1)
		}
	case "status":
		v, err := b.Version()
		tabs, _ := b.Tabs()
		print(map[string]any{"connected": err == nil, "version": v, "mode": b.Mode(), "tabs": len(tabs), "endpoint": b.Endpoint, "source": b.Source}, err)
	case "tabs":
		print(b.Tabs())
	case "select":
		need(1)
		print(b.Select(arg(0)))
	case "open":
		print(b.NewTab(arg(0)))
	case "close":
		t := *tab
		if t == "" {
			t = arg(0)
		}
		id, err := b.CloseTab(t)
		print(map[string]string{"closed": id}, err)
	case "goto":
		need(1)
		print(b.Navigate(*tab, arg(0)))
	case "back":
		print(b.Back(*tab))
	case "snapshot":
		n, _ := strconv.Atoi(arg(0))
		print(b.Snapshot(*tab, n))
	case "text":
		print(b.Text(*tab, *maxChars, *mainOnly))
	case "click":
		need(1)
		print(b.Click(*tab, arg(0), *force))
	case "type":
		need(2)
		print(b.Type(*tab, arg(0), strings.Join(rest[1:], " "), *submit, *appendText))
	case "press":
		need(1)
		print(b.Press(*tab, arg(0)))
	case "scroll":
		dy := 600.0
		if v, err := strconv.ParseFloat(arg(0), 64); err == nil {
			dy = v
		}
		print("ok", b.Scroll(*tab, dy))
	case "wait":
		need(1)
		ms, _ := strconv.Atoi(arg(1))
		if ms == 0 {
			ms = 15000
		}
		print("found", b.WaitFor(*tab, arg(0), time.Duration(ms)*time.Millisecond))
	case "dialog":
		need(1)
		print(b.Dialog(*tab, arg(0) == "accept", strings.Join(rest[1:], " ")))
	case "screenshot":
		file := arg(0)
		if file == "" {
			file = "screenshot.png"
		}
		png, err := b.Screenshot(*tab, *full)
		if err == nil {
			err = os.WriteFile(file, png, 0o644)
		}
		print(map[string]any{"saved": file, "bytes": len(png)}, err)
	case "eval":
		code := strings.Join(rest, " ")
		if *file != "" {
			src, err := os.ReadFile(*file)
			if err != nil {
				print(nil, err)
			}
			code = string(src)
		}
		if strings.TrimSpace(code) == "" {
			fmt.Fprintln(os.Stderr, "eval: give JavaScript as an argument or with --file script.js")
			os.Exit(2)
		}
		r, err := b.Eval(*tab, code, *maxChars)
		print(r, err)
		if err == nil && !r.OK {
			os.Exit(1)
		}
	case "query":
		need(1)
		print(b.Query(*tab, arg(0), rest[1:], *limit))
	default:
		fs.Usage()
		os.Exit(2)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
