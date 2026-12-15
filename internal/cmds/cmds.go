// Package cmds is the single command layer shared by the CLI, the MCP server
// and the long-running session (edgeai serve). A Request is plain data so it
// can be run locally or sent to the session over its local HTTP API.
package cmds

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"edgeai/internal/browser"
)

// Request is one command with its options.
type Request struct {
	Cmd      string   `json:"cmd"`
	Args     []string `json:"args,omitempty"`
	Tab      string   `json:"tab,omitempty"`
	Force    bool     `json:"force,omitempty"`
	Submit   bool     `json:"submit,omitempty"`
	Append   bool     `json:"append,omitempty"`
	Full     bool     `json:"full,omitempty"`
	Main     bool     `json:"main,omitempty"`
	Selector string   `json:"selector,omitempty"` // text --selector
	Max      int      `json:"max,omitempty"`      // text/eval size cap
	Limit    int      `json:"limit,omitempty"`    // snapshot/query element cap
	Chars    int      `json:"chars,omitempty"`    // query: text chars per element
	OnDialog string   `json:"onDialog,omitempty"` // accept | dismiss | leave
}

// Image is a binary (PNG) result.
type Image struct{ PNG []byte }

// Runner executes requests: locally (Local) or through a session (daemon client).
type Runner interface {
	Run(Request) (any, error)
	Close()
}

// Local runs requests against a Browser in this process. It serialises
// requests, because one CDP connection serves them all.
type Local struct {
	B  *browser.Browser
	mu sync.Mutex
	// DefaultOnDialog applies when a request does not say (CLI: dismiss; session/MCP: leave).
	DefaultOnDialog string
}

func (l *Local) Close() { l.B.Close() }

func (l *Local) Run(r Request) (any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	od := r.OnDialog
	if od == "" {
		od = l.DefaultOnDialog
	}
	if od == "leave" {
		od = ""
	}
	l.B.OnDialog = od
	return Run(l.B, r)
}

func arg(r Request, i int) string {
	if i < len(r.Args) {
		return r.Args[i]
	}
	return ""
}

func need(r Request, n int) error {
	if len(r.Args) < n {
		return fmt.Errorf("%s: missing argument (see edgeai --help)", r.Cmd)
	}
	return nil
}

// Run executes one request on b.
func Run(b *browser.Browser, r Request) (any, error) {
	switch r.Cmd {
	case "status":
		v, err := b.Version()
		if err != nil {
			return nil, err
		}
		tabs, _ := b.Tabs()
		return map[string]any{"connected": true, "version": v, "mode": b.Mode(), "tabs": len(tabs), "endpoint": b.Endpoint, "source": b.Source}, nil
	case "tabs":
		return b.Tabs()
	case "select":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Select(arg(r, 0))
	case "open":
		return b.NewTab(arg(r, 0))
	case "close":
		t := r.Tab
		if t == "" {
			t = arg(r, 0)
		}
		id, err := b.CloseTab(t)
		return map[string]string{"closed": id}, err
	case "goto":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Navigate(r.Tab, arg(r, 0))
	case "back":
		return b.Back(r.Tab)
	case "snapshot":
		n := r.Limit
		if n == 0 {
			n, _ = strconv.Atoi(arg(r, 0))
		}
		return b.Snapshot(r.Tab, n)
	case "text":
		return b.Text(r.Tab, r.Max, r.Main, r.Selector)
	case "query":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Query(r.Tab, arg(r, 0), r.Args[1:], r.Limit, r.Chars)
	case "click":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Click(r.Tab, arg(r, 0), r.Force)
	case "type":
		if err := need(r, 2); err != nil {
			return nil, err
		}
		return b.Type(r.Tab, arg(r, 0), strings.Join(r.Args[1:], " "), r.Submit, r.Append)
	case "press":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Press(r.Tab, arg(r, 0))
	case "scroll":
		dy := 600.0
		if v, err := strconv.ParseFloat(arg(r, 0), 64); err == nil {
			dy = v
		}
		return "ok", b.Scroll(r.Tab, dy)
	case "wait":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		ms, _ := strconv.Atoi(arg(r, 1))
		if ms == 0 {
			ms = 15000
		}
		return "found", b.WaitFor(r.Tab, arg(r, 0), time.Duration(ms)*time.Millisecond)
	case "dialog":
		if err := need(r, 1); err != nil {
			return nil, err
		}
		return b.Dialog(r.Tab, arg(r, 0) == "accept", strings.Join(r.Args[1:], " "))
	case "screenshot":
		png, err := b.Screenshot(r.Tab, r.Full)
		if err != nil {
			return nil, err
		}
		return Image{png}, nil
	case "eval":
		code := strings.Join(r.Args, " ")
		if strings.TrimSpace(code) == "" {
			return nil, errors.New("eval: give JavaScript as an argument or with --file script.js")
		}
		return b.Eval(r.Tab, code, r.Max)
	}
	return nil, fmt.Errorf("unknown command %q", r.Cmd)
}
