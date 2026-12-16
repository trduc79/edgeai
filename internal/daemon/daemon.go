// Package daemon implements the long-running session (edgeai serve): one CDP
// connection to Edge, so Edge's "allow remote debugging" prompt appears once per
// session instead of once per command. Commands reach it over a local HTTP API.
//
// Security model:
//   - listens on 127.0.0.1 only, on a random port;
//   - every request needs a random 256-bit bearer token, kept in a state file in
//     the user's own profile (%LOCALAPPDATA%\edgeai on Windows);
//   - requests carrying an Origin header (i.e. from a web page) or a foreign Host
//     header are refused, which blocks CSRF and DNS-rebinding from the browser;
//   - it exits after an idle timeout (default 30 min) or on `edgeai stop`.
package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"edgeai/internal/cdp"
	"edgeai/internal/cmds"
)

// State is written by a running session so clients can find it.
type State struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Token     string    `json:"token"`
	Started   time.Time `json:"started"`
	Target    string    `json:"target"` // human-readable: which Edge it is bound to
	Idle      string    `json:"idle"`
	Version   string    `json:"version"`
	stateFile string
}

// Key identifies which Edge a session is bound to (attach vs a clone dir vs an endpoint),
// so separate sessions can run side by side.
func Key(o cdp.Options) (key, desc string) {
	o = o.FromEnv()
	switch {
	case o.Endpoint != "":
		desc = "endpoint " + o.Endpoint
	case o.UserDataDir != "":
		desc = "user-data-dir " + filepath.Clean(o.UserDataDir)
	default:
		ch := o.Channel
		if ch == "" {
			ch = "stable"
		}
		desc = "default profile (" + ch + ")"
	}
	h := sha256.Sum256([]byte(strings.ToLower(desc)))
	return hex.EncodeToString(h[:])[:10], desc
}

// Dir is where state and log files live.
func Dir() string {
	if d := os.Getenv("EDGEAI_STATE_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "edgeai")
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "edgeai")
	}
	return filepath.Join(os.TempDir(), "edgeai")
}

func statePath(key string) string { return filepath.Join(Dir(), "session-"+key+".json") }
func LogPath(key string) string   { return filepath.Join(Dir(), "session-"+key+".log") }

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------------------------------------------------------------- server

// Response is the wire format of /run.
type Response struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Image  string          `json:"image,omitempty"` // base64 PNG
	Error  string          `json:"error,omitempty"`
}

// Server serves one Runner over HTTP.
type Server struct {
	Runner  cmds.Runner
	Idle    time.Duration // 0 = never
	Key     string
	Target  string
	Version string

	token    string
	mu       sync.Mutex
	last     time.Time
	requests int
	stop     chan struct{}
	once     sync.Once
}

func (s *Server) touch() {
	s.mu.Lock()
	s.last = time.Now()
	s.requests++
	s.mu.Unlock()
}

func (s *Server) shutdown() { s.once.Do(func() { close(s.stop) }) }

// Handler returns the HTTP handler (exported for tests).
func (s *Server) Handler(port int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, map[string]any{"pid": os.Getpid(), "target": s.Target, "requests": s.requests,
			"idleFor": time.Since(s.last).Round(time.Second).String(), "idleTimeout": s.Idle.String(), "version": s.Version})
	})
	mux.HandleFunc("/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		s.touch()
		var req cmds.Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
			writeJSON(w, Response{Error: "bad request: " + err.Error()})
			return
		}
		res, err := s.Runner.Run(req)
		s.touch()
		writeJSON(w, encode(res, err))
	})
	mux.HandleFunc("/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{"stopping": true})
		go func() { time.Sleep(100 * time.Millisecond); s.shutdown() }()
	})
	return s.guard(port, mux)
}

// guard enforces token, loopback Host, and no browser Origin.
func (s *Server) guard(port int, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "requests from web pages are not allowed", http.StatusForbidden)
			return
		}
		host := r.Host
		if host != fmt.Sprintf("127.0.0.1:%d", port) && host != fmt.Sprintf("localhost:%d", port) {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func encode(res any, err error) Response {
	if err != nil {
		return Response{Error: err.Error()}
	}
	if img, ok := res.(cmds.Image); ok {
		return Response{OK: true, Image: base64.StdEncoding.EncodeToString(img.PNG)}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(res); e != nil {
		return Response{Error: "encode result: " + e.Error()}
	}
	return Response{OK: true, Result: json.RawMessage(bytes.TrimSpace(buf.Bytes()))}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// Serve connects first (so the Allow prompt appears now, not on the first
// command), then publishes its state file and serves until stopped or idle.
func (s *Server) Serve(connect func() error) error {
	if existing, err := Find(s.Key); err == nil {
		return fmt.Errorf("a session for %s is already running (pid %d); use `edgeai stop` first", existing.Target, existing.PID)
	}
	if err := connect(); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	s.token = newToken()
	s.stop = make(chan struct{})
	s.last = time.Now()

	st := State{PID: os.Getpid(), Port: port, Token: s.token, Started: time.Now(), Target: s.Target, Idle: s.Idle.String(), Version: s.Version}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(st, "", "  ")
	path := statePath(s.Key)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	defer os.Remove(path)

	srv := &http.Server{Handler: s.Handler(port), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	fmt.Fprintf(os.Stderr, "edgeai session ready: %s, pid %d, 127.0.0.1:%d, idle timeout %s\n", s.Target, st.PID, port, s.Idle)

	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			fmt.Fprintln(os.Stderr, "edgeai session stopping (stop requested)")
			goto done
		case <-tick.C:
			s.mu.Lock()
			idle := time.Since(s.last)
			s.mu.Unlock()
			if s.Idle > 0 && idle > s.Idle {
				fmt.Fprintf(os.Stderr, "edgeai session stopping (idle for %s)\n", idle.Round(time.Second))
				goto done
			}
		}
	}
done:
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	s.Runner.Close() // detaches; Edge and its tabs stay open
	return nil
}

// ---------------------------------------------------------------- client

// Find returns the running session for key, cleaning up a stale state file.
func Find(key string) (*State, error) {
	path := statePath(key)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	st.stateFile = path
	c := &Client{St: &st, http: &http.Client{Timeout: 3 * time.Second}}
	if _, err := c.Health(); err != nil {
		_ = os.Remove(path) // stale: process gone or port reused
		return nil, fmt.Errorf("stale session file removed: %w", err)
	}
	return &st, nil
}

// Client talks to a running session.
type Client struct {
	St   *State
	http *http.Client
}

// Connect returns a client for the session bound to opts, or an error if none runs.
func Connect(o cdp.Options) (*Client, error) {
	key, _ := Key(o)
	st, err := Find(key)
	if err != nil {
		return nil, err
	}
	// Long timeout: a command may wait for page loads (or an Allow prompt after a reconnect), and a Power BI model or whole-report read takes minutes.
	return &Client{St: st, http: &http.Client{Timeout: 20 * time.Minute}}, nil
}

// FindAny returns a client for any running, healthy session by scanning the
// state dir. If preferDesc is non-empty, a session whose Target matches it is
// returned in preference to the others. Stale state files are cleaned by Find.
func FindAny(preferDesc string) (*Client, error) {
	entries, err := os.ReadDir(Dir())
	if err != nil {
		return nil, errors.New("no running edgeai session found")
	}
	var fallback *Client
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "session-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		key := strings.TrimSuffix(strings.TrimPrefix(name, "session-"), ".json")
		st, err := Find(key) // health-checks and removes stale files
		if err != nil {
			continue
		}
		c := &Client{St: st, http: &http.Client{Timeout: 20 * time.Minute}}
		if preferDesc != "" && st.Target == preferDesc {
			return c, nil
		}
		if fallback == nil {
			fallback = c
		}
	}
	if fallback != nil {
		return fallback, nil
	}
	return nil, errors.New("no running edgeai session found")
}

func (c *Client) do(method, path string, body any, out any) error {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", c.St.Port, path), rd)
	req.Header.Set("Authorization", "Bearer "+c.St.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("session answered HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Health returns the session's /health info.
func (c *Client) Health() (map[string]any, error) {
	var h map[string]any
	err := c.do("GET", "/health", nil, &h)
	return h, err
}

// Run executes a request in the session (implements cmds.Runner).
func (c *Client) Run(r cmds.Request) (any, error) {
	var resp Response
	if err := c.do("POST", "/run", r, &resp); err != nil {
		return nil, fmt.Errorf("edgeai session (pid %d): %w", c.St.PID, err)
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	if resp.Image != "" {
		png, err := base64.StdEncoding.DecodeString(resp.Image)
		return cmds.Image{PNG: png}, err
	}
	var v any
	if len(resp.Result) > 0 {
		d := json.NewDecoder(bytes.NewReader(resp.Result))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func (c *Client) Close() {}

// Stop asks the session to exit and waits briefly for its state file to go.
func (c *Client) Stop() error {
	var out map[string]any
	if err := c.do("POST", "/shutdown", nil, &out); err != nil {
		return err
	}
	for i := 0; i < 30; i++ {
		if _, err := os.Stat(c.St.stateFile); os.IsNotExist(err) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

// ---------------------------------------------------------------- spawning

// Spawn starts `<self> serve --foreground <args...>` in the background and waits
// until it has connected to Edge (the Allow prompt is answered) and published
// its state, or failed. On failure the end of its log is returned.
func Spawn(key string, args []string, wait time.Duration) (*State, error) {
	if st, err := Find(key); err == nil {
		return st, fmt.Errorf("already running (pid %d)", st.PID)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return nil, err
	}
	logPath := LogPath(key)
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd := exec.Command(exe, append([]string{"serve", "--foreground"}, args...)...)
	cmd.Env = os.Environ()
	if err := startDetached(cmd, log); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if st, err := Find(key); err == nil {
			return st, nil
		}
		select {
		case <-exited:
			return nil, fmt.Errorf("session exited during startup:\n%s", tail(logPath, 1500))
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil, fmt.Errorf("session did not become ready within %s (is Edge waiting for you to click Allow?). Log:\n%s", wait, tail(logPath, 1500))
}

func tail(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "(no log)"
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return strings.TrimSpace(string(b))
}
