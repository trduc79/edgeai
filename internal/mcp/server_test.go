package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
	"edgeai/internal/cmds"
)

// isolateEdgeEnv clears the variables that point discovery at a real browser, so these tests
// give the same answer whether or not an Edge (or a clone) is running or EDGE_* is set.
func isolateEdgeEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"EDGE_CDP_ENDPOINT", "EDGE_USER_DATA_DIR", "EDGE_CHANNEL"} {
		t.Setenv(k, "")
	}
}

// Protocol-level test: no browser needed.
func TestProtocol(t *testing.T) {
	isolateEdgeEnv(t)
	// Point discovery at an empty dir so tool calls fail cleanly instead of finding a real Edge.
	empty := t.TempDir()
	t.Setenv("LOCALAPPDATA", empty)
	t.Setenv("HOME", empty)
	b := browser.New(cdp.Options{UserDataDir: filepath.Join(empty, "nope")})

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"edge_tabs","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"nope"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := Serve(&cmds.Local{B: b, DefaultOnDialog: "leave"}, strings.NewReader(in), &out, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 { // notification gets no reply
		t.Fatalf("want 4 replies, got %d:\n%s", len(lines), out.String())
	}
	var r [4]map[string]any
	for i, l := range lines {
		if err := json.Unmarshal([]byte(l), &r[i]); err != nil {
			t.Fatal(err)
		}
	}
	if v := r[0]["result"].(map[string]any)["protocolVersion"]; v != "2025-03-26" {
		t.Errorf("protocol version not echoed: %v", v)
	}
	tools := r[1]["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	var cyberarkRun map[string]any
	for _, tl := range tools {
		item := tl.(map[string]any)
		name, _ := item["name"].(string)
		names[name] = true
		if name == "cyberark_run" {
			cyberarkRun = item
		}
		if name == "edge_evaluate" {
			t.Error("edge_evaluate must be off by default")
		}
	}
	for _, name := range []string{"cyberark_run", "edge_downloads", "edge_download_keep"} {
		if !names[name] {
			t.Errorf("MCP tool %s is missing", name)
		}
	}
	for _, name := range []string{"cyberark_open", "cyberark_accounts", "cyberark_connect", "cyberark_request"} {
		if names[name] {
			t.Errorf("primitive CyberArk MCP tool %s must not be exposed", name)
		}
	}
	if cyberarkRun == nil {
		t.Fatal("cyberark_run tool is missing")
	}
	required := cyberarkRun["inputSchema"].(map[string]any)["required"].([]any)
	if len(required) != 1 || required[0] != "account" {
		t.Errorf("cyberark_run must require only account for preview/confirm flow: %v", required)
	}
	if len(tools) < 10 {
		t.Errorf("too few tools: %d", len(tools))
	}
	if r[2]["result"].(map[string]any)["isError"] != true {
		t.Error("expected isError when no Edge is reachable")
	}
	if r[3]["error"] == nil {
		t.Error("expected method-not-found error")
	}
}

func TestActivePortParsing(t *testing.T) {
	isolateEdgeEnv(t)
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "DevToolsActivePort"), []byte("9333\r\n/devtools/browser/abc\r\n"), 0o644)
	ws, src, err := cdp.Resolve(cdp.Options{UserDataDir: d})
	if err != nil {
		t.Fatal(err)
	}
	if ws != "ws://127.0.0.1:9333/devtools/browser/abc" || !strings.HasSuffix(src, "DevToolsActivePort") {
		t.Fatalf("got %s from %s", ws, src)
	}
}
