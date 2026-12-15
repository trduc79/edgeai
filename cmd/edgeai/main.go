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

var version = "0.1.0"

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
  text                        visible page text
  click <target>              real mouse click  (target = ref "12" | "text=Next" | CSS selector)
  type <target> <text>        replace input content   (--submit to press Enter, --append to keep content)
  press <key>                 e.g. Enter, Escape, Control+A
  scroll [dy]                 wheel scroll (default 600, negative = up)
  wait <target> [ms]          wait for an element
  dialog accept|dismiss [txt] answer a blocking alert/confirm/prompt
  screenshot [file.png]       (--full for full page)
  eval <js>                   run JavaScript, print JSON result

Global flags (or env vars):
  --tab <index|id>            target tab (default: selected tab)
  --channel stable|beta|dev|canary   EDGE_CHANNEL
  --user-data-dir <dir>       EDGE_USER_DATA_DIR  (clone-mode profile copy)
  --endpoint <ws://...|http://127.0.0.1:9222>  EDGE_CDP_ENDPOINT
  --allow-eval                expose edge_evaluate in MCP mode (EDGE_ALLOW_EVAL=1)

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
	showVersion := fs.Bool("version", false, "")

	// Allow flags anywhere: split argv into flags and positionals.
	var flagArgs, pos []string
	boolFlags := map[string]bool{"allow-eval": true, "submit": true, "append": true, "full": true, "version": true, "help": true, "h": true}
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
		out, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(out))
	}
	need := func(n int) {
		if len(rest) < n {
			fmt.Fprintf(os.Stderr, "%s: missing argument (see edgeai --help)\n", cmd)
			os.Exit(2)
		}
	}

	switch cmd {
	case "mcp":
		mcp.Version = version
		if err := mcp.Serve(b, os.Stdin, os.Stdout, *allowEval); err != nil {
			mcp.Log("mcp: %v", err)
			os.Exit(1)
		}
	case "status":
		v, err := b.Version()
		print(map[string]any{"connected": err == nil, "version": v, "endpoint": b.Endpoint, "source": b.Source}, err)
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
		print(b.Text(*tab, 0))
	case "click":
		need(1)
		print(b.Click(*tab, arg(0)))
	case "type":
		need(2)
		print(b.Type(*tab, arg(0), strings.Join(rest[1:], " "), *submit, *appendText))
	case "press":
		need(1)
		print("ok", b.Press(*tab, arg(0)))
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
		print("ok", b.Dialog(*tab, arg(0) == "accept", strings.Join(rest[1:], " ")))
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
		need(1)
		print(b.Eval(*tab, strings.Join(rest, " ")))
	default:
		fs.Usage()
		os.Exit(2)
	}
}
