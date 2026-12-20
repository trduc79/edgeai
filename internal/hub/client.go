package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/cmds"
)

// Find returns the running master, or an error when nobody answers. A leftover state file of a
// dead master is not removed: whoever is promoted overwrites it.
func Find() (*State, error) {
	raw, err := os.ReadFile(statePath())
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	c := &Client{St: &st, http: &http.Client{Timeout: 3 * time.Second}}
	if _, err := c.Health(); err != nil {
		return nil, fmt.Errorf("no orchestrator answers: %w", err)
	}
	return &st, nil
}

// SpawnNode starts one more process of the group in the background (it stands by, or becomes master
// when there is none). Output goes to ~/.edgeai/orchestrator.log.
func SpawnNode(idle time.Duration, size, port int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(LogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	args := []string{"serve", "--foreground", "--idle", idle.String(), "--nodes", fmt.Sprint(size)}
	if port > 0 {
		args = append(args, "--port", fmt.Sprint(port))
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = os.Environ()
	if err := startDetached(cmd, log); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// Options controls how a client starts the group when none runs.
type Options struct {
	Idle  time.Duration // idle timeout the group is started with (0 = never)
	Size  int
	Force bool          // with Port: stop a running orchestrator that listens elsewhere and start one on Port
	Port  int           // port the master's API should listen on (0 = any free one); see ResolvePort
	Wait  time.Duration // how long to wait for a master (default 30s)
}

// PortEnv overrides the --port flag.
const PortEnv = "EDGEAI_PORT"

// ResolvePort returns the master's wanted port: EDGEAI_PORT when set, else the flag value
// (0 = pick any free port).
func ResolvePort(flagPort int) (int, error) {
	port := flagPort
	src := "--port"
	if v := strings.TrimSpace(os.Getenv(PortEnv)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Errorf("%s=%q is not a port number", PortEnv, v)
		}
		port, src = n, PortEnv
	}
	if port < 0 || port > 65535 {
		return 0, fmt.Errorf("%s %d is out of range (1-65535)", src, port)
	}
	return port, nil
}

// Ensure returns a client for the master. If none answers it waits for a standby to be promoted (the
// master just died), and if there is no group at all it starts one.
func Ensure(o Options) (*Client, error) {
	if o.Wait <= 0 {
		o.Wait = 30 * time.Second
	}
	if o.Size <= 0 {
		o.Size = GroupSize
	}
	if p, err := ResolvePort(o.Port); err != nil {
		return nil, err
	} else {
		o.Port = p
	}
	deadline := time.Now().Add(o.Wait)
	started := false
	for {
		if st, err := Find(); err == nil {
			// A master already runs: use it. Never start a second one on another port.
			if o.Port > 0 && st.Port != o.Port && o.Force {
				logf("orchestrator (pid %d) listens on port %d; --force: stopping it to restart on port %d", st.PID, st.Port, o.Port)
				if err := ClientFor(st).Stop(); err != nil {
					return nil, fmt.Errorf("could not stop the running orchestrator: %w", err)
				}
				continue
			}
			if o.Port > 0 && st.Port != o.Port {
				return nil, fmt.Errorf("an edgeai orchestrator (pid %d) is already running on port %d, not the requested port %d. "+
					"Drop --port / %s to use it, or add --force to stop it and restart on port %d", st.PID, st.Port, o.Port, PortEnv, o.Port)
			}
			// Long timeout: a command may wait for page loads, an Allow prompt, or a Power BI model read of minutes.
			return &Client{St: st, http: &http.Client{Timeout: 20 * time.Minute}}, nil
		}
		if !started && LiveNodes() == 0 {
			if o.Port > 0 && !portFree(o.Port) {
				return nil, fmt.Errorf("port %d is already in use by another program; choose another with --port or %s", o.Port, PortEnv)
			}
			if err := SpawnNode(o.Idle, o.Size, o.Port); err != nil {
				return nil, err
			}
			started = true
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("no edgeai orchestrator became ready within %s; see %s", o.Wait, LogPath())
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Client talks to the master. It implements cmds.Runner, for the profile it was told to use.
type Client struct {
	St   *State
	http *http.Client

	// Profile and Spec say which Edge this client's requests are for (see RunRequest). Opts is used to
	// find the master again when it is replaced.
	Profile string
	Spec    *Spec
	Opts    Options
}

type transportError struct{ err error }

func (e transportError) Error() string { return e.err.Error() }
func (e transportError) Unwrap() error { return e.err }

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
		var oe *net.OpError
		if errors.As(err, &oe) && oe.Op == "dial" {
			return transportError{err} // never reached the master: safe to retry on its successor
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("orchestrator answered HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// call retries once on the master's successor when the master could not be reached.
func (c *Client) call(method, path string, body any, out any) error {
	err := c.do(method, path, body, out)
	var te transportError
	if errors.As(err, &te) {
		nc, e := Ensure(c.Opts)
		if e != nil {
			return fmt.Errorf("the orchestrator is gone and no standby took over: %w", e)
		}
		c.St, c.http = nc.St, nc.http
		err = c.do(method, path, body, out)
	}
	return err
}

// Health returns the master's /health info.
func (c *Client) Health() (map[string]any, error) {
	var h map[string]any
	err := c.do("GET", "/health", nil, &h)
	return h, err
}

// Profiles lists what is running and what can be started.
func (c *Client) Profiles() (*Listing, error) {
	var l Listing
	if err := c.call("GET", "/profiles", nil, &l); err != nil {
		return nil, err
	}
	return &l, nil
}

// Open brings a profile up in the master and makes it this client's profile.
func (c *Client) Open(spec Spec, create bool) (any, error) {
	var resp Response
	if err := c.call("POST", "/open", OpenRequest{Spec: spec, Create: create}, &resp); err != nil {
		return nil, err
	}
	v, err := decode(resp)
	if err == nil {
		if m, ok := v.(map[string]any); ok {
			if n, _ := m["profile"].(string); n != "" {
				c.Profile, c.Spec = n, nil
			}
		}
	}
	return v, err
}

func decode(resp Response) (any, error) {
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

// Run executes a request in the profile of this client (implements cmds.Runner). Two commands are
// about the profiles themselves: "profiles" lists them, "profile-open" brings one up.
func (c *Client) Run(r cmds.Request) (any, error) {
	switch r.Cmd {
	case "profiles":
		return c.Profiles()
	case "profile-open":
		return c.openFromRequest(r)
	}
	var resp Response
	if err := c.call("POST", "/run", RunRequest{Profile: c.Profile, Spec: c.Spec, Req: r}, &resp); err != nil {
		return nil, fmt.Errorf("edgeai orchestrator: %w", err)
	}
	return decode(resp)
}

// openFromRequest: profile-open <attach | clone | name> [--profile folder] [--text name] [--yes].
func (c *Client) openFromRequest(r cmds.Request) (any, error) {
	what := strings.TrimSpace(strings.Join(r.Args, " "))
	if what == "" {
		return nil, errors.New("say what to open: attach, clone (with the Edge profile folder), or the name of a listed profile")
	}
	switch strings.ToLower(what) {
	case "attach":
		return c.Open(Spec{Name: AttachName, Mode: ModeAttach}, false)
	case "clone":
		if r.Profile == "" {
			return nil, errors.New("clone needs the Edge profile folder to copy (profile=\"Profile 1\"); list them with profiles")
		}
		name := r.Text
		if name == "" {
			name = strings.ReplaceAll(r.Profile, " ", "")
		}
		return c.Open(Spec{Name: name, Mode: ModeClone, ProfileName: r.Profile}, r.Yes)
	}
	return c.Open(Spec{Name: what}, r.Yes)
}

func (c *Client) Close() {}

// Stop asks the whole group to stop (Edge and its tabs stay open).
func (c *Client) Stop() error {
	var out map[string]any
	if err := c.do("POST", "/shutdown", nil, &out); err != nil {
		return err
	}
	for i := 0; i < 50; i++ {
		if _, err := Find(); err != nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

// ClientFor returns a client for a master found with Find.
func ClientFor(st *State) *Client {
	return &Client{St: st, http: &http.Client{Timeout: 20 * time.Minute}}
}

// PortalURL is the address that logs a browser in to the portal (it sets a cookie and redirects, so
// the code does not stay in the address bar).
func (s *State) PortalURL() string {
	if s.Portal == 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/login?t=%s", s.Portal, s.PortalCode)
}

// OpenURL opens a URL in the user's default browser.
func OpenURL(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}
