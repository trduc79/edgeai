package cdp

// Finding a running Edge with remote debugging on.
//
// Edge writes "DevToolsActivePort" into its user-data-dir while debugging is
// active: line 1 = port, line 2 = browser WebSocket path. This works for:
//   - ATTACH mode: your normal Edge, default profile, after ticking
//     edge://inspect/#remote-debugging -> "Allow remote debugging for this browser instance"
//   - CLONE mode: Edge started with --user-data-dir=<copy> --remote-debugging-port=N
//
// Since Chromium 136, --remote-debugging-port is ignored for the DEFAULT
// user-data-dir, which is why those two modes exist.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var channelDirs = map[string]string{"stable": "Edge", "beta": "Edge Beta", "dev": "Edge Dev", "canary": "Edge SxS"}

// DefaultUserDataDir returns Edge's default profile root for a channel.
func DefaultUserDataDir(channel string) (string, error) {
	if channel == "" {
		channel = "stable"
	}
	folder, ok := channelDirs[channel]
	if !ok {
		return "", fmt.Errorf("unknown channel %q (stable, beta, dev, canary)", channel)
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(local, "Microsoft", folder, "User Data"), nil
	case "darwin":
		mac := map[string]string{"stable": "Microsoft Edge", "beta": "Microsoft Edge Beta", "dev": "Microsoft Edge Dev", "canary": "Microsoft Edge Canary"}
		return filepath.Join(home, "Library", "Application Support", mac[channel]), nil
	default:
		lin := map[string]string{"stable": "microsoft-edge", "beta": "microsoft-edge-beta", "dev": "microsoft-edge-dev", "canary": "microsoft-edge-canary"}
		return filepath.Join(home, ".config", lin[channel]), nil
	}
}

// ReadActivePort parses <userDataDir>/DevToolsActivePort.
func ReadActivePort(userDataDir string) (port int, wsPath string, err error) {
	b, err := os.ReadFile(filepath.Join(userDataDir, "DevToolsActivePort"))
	if err != nil {
		return 0, "", err
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n")
	port, err = strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil {
		return 0, "", fmt.Errorf("bad DevToolsActivePort: %w", err)
	}
	if len(lines) > 1 {
		wsPath = strings.TrimSpace(lines[1])
	}
	return port, wsPath, nil
}

// Options select which Edge to talk to.
type Options struct {
	Endpoint    string // ws://... or http://127.0.0.1:9222 (env EDGE_CDP_ENDPOINT)
	UserDataDir string // env EDGE_USER_DATA_DIR
	Channel     string // env EDGE_CHANNEL
}

// FromEnv fills empty fields from environment variables.
func (o Options) FromEnv() Options {
	if o.Endpoint == "" {
		o.Endpoint = os.Getenv("EDGE_CDP_ENDPOINT")
	}
	if o.UserDataDir == "" {
		o.UserDataDir = os.Getenv("EDGE_USER_DATA_DIR")
	}
	if o.Channel == "" {
		o.Channel = os.Getenv("EDGE_CHANNEL")
	}
	o.UserDataDir = expandWinVars(o.UserDataDir)
	return o
}

var winVar = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_()]*)%`)

// expandWinVars expands %VAR% (as written in MCP client JSON configs) and $VAR.
func expandWinVars(s string) string {
	s = winVar.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := os.LookupEnv(m[1 : len(m)-1]); ok {
			return v
		}
		return m
	})
	return os.ExpandEnv(s)
}

// Resolve returns a browser WebSocket URL and where it came from.
func Resolve(o Options) (wsURL, source string, err error) {
	o = o.FromEnv()
	if o.Endpoint != "" {
		if strings.HasPrefix(o.Endpoint, "ws://") {
			return o.Endpoint, "explicit", nil
		}
		u, err := versionWS(strings.TrimRight(o.Endpoint, "/"))
		return u, "explicit", err
	}
	var dirs []string
	if o.UserDataDir != "" {
		dirs = append(dirs, o.UserDataDir)
	}
	def, err := DefaultUserDataDir(o.Channel)
	if err != nil {
		return "", "", err
	}
	dirs = append(dirs, def)
	for _, d := range dirs {
		port, path, err := ReadActivePort(d)
		if err != nil {
			continue
		}
		src := filepath.Join(d, "DevToolsActivePort")
		// Prefer the exact ws path: the attach-mode (edge://inspect) server does
		// not serve the /json/* HTTP endpoints.
		if path != "" {
			return fmt.Sprintf("ws://127.0.0.1:%d%s", port, path), src, nil
		}
		u, err := versionWS(fmt.Sprintf("http://127.0.0.1:%d", port))
		return u, src, err
	}
	return "", "", errors.New("no debuggable Edge found. Either:\n" +
		"  ATTACH mode (your real profile): open edge://inspect/#remote-debugging in Edge and tick\n" +
		"    \"Allow remote debugging for this browser instance\", then retry.\n" +
		"  CLONE mode: run scripts\\Start-EdgeClone.ps1 (copies your profile, launches it with a debug port).\n" +
		"Looked for DevToolsActivePort in:\n    " + strings.Join(dirs, "\n    "))
}

func versionWS(httpBase string) (string, error) {
	cl := http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Get(httpBase + "/json/version")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || v.WS == "" {
		return "", fmt.Errorf("no webSocketDebuggerUrl at %s/json/version", httpBase)
	}
	return v.WS, nil
}
