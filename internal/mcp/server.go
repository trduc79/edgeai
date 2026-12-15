// Package mcp is a dependency-free Model Context Protocol server (JSON-RPC 2.0
// over newline-delimited stdio) exposing the browser package as tools.
package mcp

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"edgeai/internal/cmds"
)

const protocolVersion = "2025-06-18"

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(a args) (any, error)
}

type args map[string]any

func (a args) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%d", int(v))
	}
	return ""
}
func (a args) boolean(k string) bool { v, _ := a[k].(bool); return v }
func (a args) num(k string, def float64) float64 {
	if v, ok := a[k].(float64); ok {
		return v
	}
	return def
}

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var (
	pTab    = map[string]any{"type": "string", "description": "Tab index or id from edge_tabs. Omit for the selected tab."}
	pTarget = map[string]any{"type": "string", "description": `Element: snapshot ref number ("12"), "text=Sign in", or a CSS selector ("#email").`}
	pStr    = map[string]any{"type": "string"}
	pNum    = map[string]any{"type": "number"}
	pBool   = map[string]any{"type": "boolean"}
)

func desc(base map[string]any, d string) map[string]any {
	m := map[string]any{}
	for k, v := range base {
		m[k] = v
	}
	m["description"] = d
	return m
}

func strs(a args, k string) []string {
	var out []string
	if l, ok := a[k].([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func tools(run cmds.Runner, allowEval bool) []tool {
	do := func(build func(a args) cmds.Request) func(a args) (any, error) {
		return func(a args) (any, error) {
			r := build(a)
			if r.Tab == "" {
				r.Tab = a.str("tab")
			}
			return run.Run(r)
		}
	}
	simple := func(cmd string, argKeys ...string) func(a args) (any, error) {
		return do(func(a args) cmds.Request {
			r := cmds.Request{Cmd: cmd}
			for _, k := range argKeys {
				if v := a.str(k); v != "" {
					r.Args = append(r.Args, v)
				}
			}
			return r
		})
	}
	ts := []tool{
		{"edge_status", "Connect to Edge and show version, mode and endpoint.", schema(nil), simple("status")},
		{"edge_tabs", "List open tabs.", schema(nil), simple("tabs")},
		{"edge_select_tab", "Make a tab the default target and bring it to front.", schema(map[string]any{"tab": pTab}, "tab"),
			do(func(a args) cmds.Request { return cmds.Request{Cmd: "select", Args: []string{a.str("tab")}} })},
		{"edge_new_tab", "Open a new tab, optionally at a URL, and select it.", schema(map[string]any{"url": pStr}), simple("open", "url")},
		{"edge_close_tab", "Close a tab.", schema(map[string]any{"tab": pTab}), simple("close")},
		{"edge_navigate", "Load a URL in a tab.", schema(map[string]any{"url": pStr, "tab": pTab}, "url"), simple("goto", "url")},
		{"edge_back", "Go back in history.", schema(map[string]any{"tab": pTab}), simple("back")},
		{"edge_snapshot", "List headings and interactive elements with [ref] numbers; flags pop-ups and covered elements. Call before click/type; refs reset when the page changes.",
			schema(map[string]any{"tab": pTab, "limit": desc(pNum, "Max elements (default 400)")}),
			do(func(a args) cmds.Request { return cmds.Request{Cmd: "snapshot", Limit: int(a.num("limit", 400))} })},
		{"edge_text", "Visible text of the page. selector = only those elements (e.g. an open email body); main=true keeps only the main content (article/main).",
			schema(map[string]any{"tab": pTab, "selector": desc(pStr, `CSS selector, e.g. "div[role=main] .a3s" for an open Gmail message`),
				"main": pBool, "maxChars": desc(pNum, "Default 20000; -1 = everything")}),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "text", Selector: a.str("selector"), Main: a.boolean("main"), Max: int(a.num("maxChars", 20000))}
			})},
		{"edge_query", "Read-only data extraction: elements matching a CSS selector with tag, text, href/src/value, id and any extra attributes. " +
			"Fast way to gather lists (search results, table rows, links) without running code.",
			schema(map[string]any{"selector": desc(pStr, `CSS selector, e.g. "#b_results li.b_algo h2 a", "table tr"`),
				"attrs": map[string]any{"type": "array", "items": pStr, "description": `Extra attributes, e.g. ["aria-label"]; "html" = outerHTML`},
				"limit": desc(pNum, "Max elements (default 50)"), "chars": desc(pNum, "Max text chars per element (default 300)"), "tab": pTab}, "selector"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "query", Args: append([]string{a.str("selector")}, strs(a, "attrs")...),
					Limit: int(a.num("limit", 50)), Chars: int(a.num("chars", 300))}
			})},
		{"edge_click", "Real mouse click. Refuses (and lists the blocker's buttons as refs) if a pop-up covers the target, unless force=true. " +
			"Reports navigation, HTTP status, new tab (auto-selected), dialogs and page errors.",
			schema(map[string]any{"target": pTarget, "force": desc(pBool, "Click even if covered"), "tab": pTab}, "target"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "click", Args: []string{a.str("target")}, Force: a.boolean("force")}
			})},
		{"edge_type", "Type into an input (replaces content unless append=true). Reports the field's resulting value (passwords masked).",
			schema(map[string]any{"target": pTarget, "text": pStr, "submit": desc(pBool, "Press Enter afterwards"), "append": pBool, "tab": pTab}, "target", "text"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "type", Args: []string{a.str("target"), a.str("text")}, Submit: a.boolean("submit"), Append: a.boolean("append")}
			})},
		{"edge_press", `Press a key or chord, e.g. "Enter", "Escape", "Control+A".`, schema(map[string]any{"key": pStr, "tab": pTab}, "key"), simple("press", "key")},
		{"edge_scroll", "Scroll by dy pixels (negative = up).", schema(map[string]any{"dy": pNum, "tab": pTab}),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "scroll", Args: []string{fmt.Sprint(a.num("dy", 600))}}
			})},
		{"edge_wait_for", "Wait until an element exists.", schema(map[string]any{"target": pTarget, "timeoutMs": pNum, "tab": pTab}, "target"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "wait", Args: []string{a.str("target"), fmt.Sprint(int(a.num("timeoutMs", 15000)))}}
			})},
		{"edge_dialog", "Accept or dismiss a blocking alert/confirm/prompt.", schema(map[string]any{"accept": pBool, "promptText": pStr, "tab": pTab}, "accept"),
			do(func(a args) cmds.Request {
				v := "dismiss"
				if a.boolean("accept") {
					v = "accept"
				}
				r := cmds.Request{Cmd: "dialog", Args: []string{v}}
				if p := a.str("promptText"); p != "" {
					r.Args = append(r.Args, p)
				}
				return r
			})},
		{"edge_screenshot", "PNG screenshot of a tab (brings it to front).", schema(map[string]any{"tab": pTab, "fullPage": pBool}),
			do(func(a args) cmds.Request { return cmds.Request{Cmd: "screenshot", Full: a.boolean("fullPage")} })},
	}
	if allowEval {
		ts = append(ts, tool{"edge_evaluate", "Run JavaScript in the page to gather information quickly. Accepts an expression " +
			"(document.title) or statements with return; await works. Returns {ok, type, value, console, error}. " +
			"DOM elements are described, console.log output is captured, errors give your code's line numbers. " +
			"Prefer read-only code; do not change page state or read credentials/cookies unless the user asked.",
			schema(map[string]any{"expression": pStr, "maxChars": desc(pNum, "Max JSON chars of value (default 20000)"), "tab": pTab}, "expression"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "eval", Args: []string{a.str("expression")}, Max: int(a.num("maxChars", 20000))}
			})})
	}
	return ts
}

// Serve runs the MCP server until stdin closes.
func Serve(run cmds.Runner, in io.Reader, out io.Writer, allowEval bool) error {
	ts := tools(run, allowEval)
	byName := map[string]tool{}
	for _, t := range ts {
		byName[t.Name] = t
	}
	var wmu sync.Mutex
	send := func(id json.RawMessage, result any, rpcErr map[string]any) {
		m := map[string]any{"jsonrpc": "2.0", "id": id}
		if rpcErr != nil {
			m["error"] = rpcErr
		} else {
			m["result"] = result
		}
		bs, _ := json.Marshal(m)
		wmu.Lock()
		out.Write(append(bs, '\n'))
		wmu.Unlock()
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m rpcMsg
		if err := json.Unmarshal(line, &m); err != nil {
			send(json.RawMessage("null"), nil, map[string]any{"code": -32700, "message": "parse error"})
			continue
		}
		if len(m.ID) == 0 { // notification
			continue
		}
		switch m.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(m.Params, &p)
			v := p.ProtocolVersion
			if v == "" {
				v = protocolVersion
			}
			send(m.ID, map[string]any{
				"protocolVersion": v,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "edgeai", "version": Version},
				"instructions": "Controls the user's own Microsoft Edge (real profile, real logins). " +
					"Typical loop: edge_tabs -> edge_snapshot -> edge_click/edge_type by [ref] -> read the returned feedback -> edge_snapshot again. " +
					"Every action returns feedback: url/title, navigated, HTTP status, newTab (auto-selected), dialog, pageErrors, warnings, next. " +
					"If a click is blocked by a pop-up, the error lists the pop-up's buttons as refs: dismiss it, then retry. " +
					"Ask the user before submitting forms, purchases, messages or anything irreversible.",
			}, nil)
		case "ping":
			send(m.ID, map[string]any{}, nil)
		case "tools/list":
			send(m.ID, map[string]any{"tools": ts}, nil)
		case "tools/call":
			var p struct {
				Name      string `json:"name"`
				Arguments args   `json:"arguments"`
			}
			_ = json.Unmarshal(m.Params, &p)
			t, ok := byName[p.Name]
			if !ok {
				send(m.ID, nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name})
				continue
			}
			if p.Arguments == nil {
				p.Arguments = args{}
			}
			res, err := t.run(p.Arguments)
			send(m.ID, toResult(res, err), nil)
		default:
			send(m.ID, nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method})
		}
	}
	return sc.Err()
}

func toResult(res any, err error) map[string]any {
	if err != nil {
		return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}
	}
	switch v := res.(type) {
	case cmds.Image:
		return map[string]any{"content": []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(v.PNG)}}}
	case string:
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": v}}}
	default:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.TrimRight(buf.String(), "\n")}}}
	}
}

// Version is set by main.
var Version = "dev"

// Log writes to stderr (stdout is the protocol channel).
func Log(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }
