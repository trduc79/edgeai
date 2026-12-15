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
	"time"

	"edgeai/internal/browser"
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

type image struct{ png []byte }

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
)

func tools(b *browser.Browser, allowEval bool) []tool {
	ts := []tool{
		{"edge_status", "Connect to Edge and show version and endpoint.", schema(nil), func(a args) (any, error) {
			v, err := b.Version()
			if err != nil {
				return nil, err
			}
			tabs, _ := b.Tabs()
			return map[string]any{"connected": true, "version": v, "mode": b.Mode(), "tabs": len(tabs), "endpoint": b.Endpoint, "source": b.Source}, nil
		}},
		{"edge_tabs", "List open tabs.", schema(nil), func(a args) (any, error) { return b.Tabs() }},
		{"edge_select_tab", "Make a tab the default target and bring it to front.", schema(map[string]any{"tab": pTab}, "tab"),
			func(a args) (any, error) { return b.Select(a.str("tab")) }},
		{"edge_new_tab", "Open a new tab, optionally at a URL, and select it.", schema(map[string]any{"url": map[string]any{"type": "string"}}),
			func(a args) (any, error) { return b.NewTab(a.str("url")) }},
		{"edge_close_tab", "Close a tab.", schema(map[string]any{"tab": pTab}),
			func(a args) (any, error) {
				id, err := b.CloseTab(a.str("tab"))
				return map[string]string{"closed": id}, err
			}},
		{"edge_navigate", "Load a URL in a tab.", schema(map[string]any{"url": map[string]any{"type": "string"}, "tab": pTab}, "url"),
			func(a args) (any, error) { return b.Navigate(a.str("tab"), a.str("url")) }},
		{"edge_back", "Go back in history.", schema(map[string]any{"tab": pTab}),
			func(a args) (any, error) { return b.Back(a.str("tab")) }},
		{"edge_snapshot", "List headings and interactive elements with [ref] numbers. Call before click/type; refs reset when the page changes.",
			schema(map[string]any{"tab": pTab, "limit": map[string]any{"type": "number", "description": "Max elements (default 400)"}}),
			func(a args) (any, error) { return b.Snapshot(a.str("tab"), int(a.num("limit", 400))) }},
		{"edge_text", "Visible text of the page. main=true keeps only the main content (article/main), dropping menus, footers and ads.",
			schema(map[string]any{"tab": pTab, "maxChars": map[string]any{"type": "number", "description": "Default 20000"}, "main": map[string]any{"type": "boolean"}}),
			func(a args) (any, error) {
				return b.Text(a.str("tab"), int(a.num("maxChars", 20000)), a.boolean("main"))
			}},
		{"edge_click", "Real mouse click. Refuses (and lists the blocker's buttons as refs) if a pop-up covers the target, unless force=true. " +
			"Reports navigation, HTTP status, new tab (auto-selected), dialogs and page errors.",
			schema(map[string]any{"target": pTarget, "force": map[string]any{"type": "boolean", "description": "Click even if covered"}, "tab": pTab}, "target"),
			func(a args) (any, error) { return b.Click(a.str("tab"), a.str("target"), a.boolean("force")) }},
		{"edge_type", "Type into an input (replaces content unless append=true). Reports the field's resulting value (passwords masked).",
			schema(map[string]any{"target": pTarget, "text": map[string]any{"type": "string"},
				"submit": map[string]any{"type": "boolean", "description": "Press Enter afterwards"},
				"append": map[string]any{"type": "boolean"}, "tab": pTab}, "target", "text"),
			func(a args) (any, error) {
				return b.Type(a.str("tab"), a.str("target"), a.str("text"), a.boolean("submit"), a.boolean("append"))
			}},
		{"edge_press", `Press a key or chord, e.g. "Enter", "Escape", "Control+A".`, schema(map[string]any{"key": map[string]any{"type": "string"}, "tab": pTab}, "key"),
			func(a args) (any, error) { return b.Press(a.str("tab"), a.str("key")) }},
		{"edge_scroll", "Scroll by dy pixels (negative = up).", schema(map[string]any{"dy": map[string]any{"type": "number"}, "tab": pTab}),
			func(a args) (any, error) { return "ok", b.Scroll(a.str("tab"), a.num("dy", 600)) }},
		{"edge_wait_for", "Wait until an element exists.", schema(map[string]any{"target": pTarget, "timeoutMs": map[string]any{"type": "number"}, "tab": pTab}, "target"),
			func(a args) (any, error) {
				return "found", b.WaitFor(a.str("tab"), a.str("target"), time.Duration(a.num("timeoutMs", 15000))*time.Millisecond)
			}},
		{"edge_dialog", "Accept or dismiss a blocking alert/confirm/prompt.", schema(map[string]any{"accept": map[string]any{"type": "boolean"}, "promptText": map[string]any{"type": "string"}, "tab": pTab}, "accept"),
			func(a args) (any, error) {
				return b.Dialog(a.str("tab"), a.boolean("accept"), a.str("promptText"))
			}},
		{"edge_query", "Read-only data extraction: elements matching a CSS selector with tag, text, href/src/value, id and any extra attributes. " +
			"Fast way to gather lists (search results, table rows, links) without running code.",
			schema(map[string]any{"selector": map[string]any{"type": "string", "description": `CSS selector, e.g. "#b_results li.b_algo h2 a", "table tr", "a[href*=invoice]"`},
				"attrs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": `Extra attributes to return, e.g. ["aria-label","data-id"]; "html" = outerHTML`},
				"limit": map[string]any{"type": "number", "description": "Max elements (default 50)"}, "tab": pTab}, "selector"),
			func(a args) (any, error) {
				var attrs []string
				if l, ok := a["attrs"].([]any); ok {
					for _, x := range l {
						if s, ok := x.(string); ok {
							attrs = append(attrs, s)
						}
					}
				}
				return b.Query(a.str("tab"), a.str("selector"), attrs, int(a.num("limit", 50)))
			}},
		{"edge_screenshot", "PNG screenshot of a tab (brings it to front).", schema(map[string]any{"tab": pTab, "fullPage": map[string]any{"type": "boolean"}}),
			func(a args) (any, error) {
				p, err := b.Screenshot(a.str("tab"), a.boolean("fullPage"))
				return image{p}, err
			}},
	}
	if allowEval {
		ts = append(ts, tool{"edge_evaluate", "Run JavaScript in the page to gather information quickly. Accepts an expression " +
			"(document.title) or statements with return; await works. Returns {ok, type, value, console, error}. " +
			"DOM elements are described, console.log output is captured, errors give your code's line numbers. " +
			"Prefer read-only code; do not change page state or read credentials/cookies unless the user asked.",
			schema(map[string]any{"expression": map[string]any{"type": "string"}, "maxChars": map[string]any{"type": "number", "description": "Max JSON chars of value (default 20000)"}, "tab": pTab}, "expression"),
			func(a args) (any, error) {
				return b.Eval(a.str("tab"), a.str("expression"), int(a.num("maxChars", 20000)))
			}})
	}
	return ts
}

// Serve runs the MCP server until stdin closes.
func Serve(b *browser.Browser, in io.Reader, out io.Writer, allowEval bool) error {
	ts := tools(b, allowEval)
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
	case image:
		return map[string]any{"content": []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(v.png)}}}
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
