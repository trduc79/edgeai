// Package hub is how every edgeai of one user reaches Edge. They all share the folder ~/.edgeai:
//
//	orchestrator.lock   held (OS file lock) by the one process acting as master
//	orchestrator.json   the master's port and token, so any edgeai can find it
//	profiles.json       profiles that were attached or cloned before
//	nodes/              one heartbeat file per process of the group
//
// A group is three edgeai processes ("nodes"). The master holds the lock, owns the connections to
// Edge and answers over a loopback HTTP API. The other two wait on the lock. When the master ends,
// gracefully or not, the OS drops its lock and one standby takes it and becomes master; the new
// master starts a replacement so the group is three again. A graceful stop (`edgeai stop`, idle
// timeout) leaves a marker so the standbys leave too instead of promoting themselves.
//
// Any edgeai (the CLI, an MCP server, the extension host) is a client: it reads orchestrator.json,
// and if nobody answers it starts the group. The master, not the client, owns the Edge connections
// and the profiles: a client only says which profile it wants, or is told what to choose from.
//
// Security: loopback only, a random 256-bit bearer token in a 0600 file, and requests that carry
// an Origin header or a foreign Host are refused (no CSRF or DNS rebinding from a web page).
package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"edgeai/internal/webdriver"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/browser/cyberark"
	"edgeai/internal/cmds"
)

// GroupSize is how many processes make up the orchestrator group.
const GroupSize = 3

const (
	beatEvery   = 3 * time.Second
	beatStale   = 12 * time.Second
	standbyPoll = 500 * time.Millisecond
	topUpEvery  = 5 * time.Second
)

// State is what the master publishes in orchestrator.json.
type State struct {
	PID        int       `json:"pid"`
	Port       int       `json:"port"`
	Token      string    `json:"token"`
	Started    time.Time `json:"started"`
	Idle       string    `json:"idle"`
	Version    string    `json:"version"`
	Commit     string    `json:"commit,omitempty"`     // git commit the master was built from
	Portal     int       `json:"portal,omitempty"`     // port of the web portal
	PortalCode string    `json:"portalCode,omitempty"` // login code for it (not the API token)
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func logf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, time.Now().Format("15:04:05")+" "+format+"\n", a...)
}

// ---------------------------------------------------------------- wire format

// Response is the wire format of /run.
type Response struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Image  string          `json:"image,omitempty"` // base64 PNG
	Error  string          `json:"error,omitempty"`
}

// RunRequest is one command for one profile. Spec (when set) names and describes the profile and
// opens it if it is not running; else Profile names one the master knows; else the master uses the
// only running one, or answers with what to choose from.
type RunRequest struct {
	Profile string       `json:"profile,omitempty"`
	Spec    *Spec        `json:"spec,omitempty"`
	Req     cmds.Request `json:"req"`
}

// OpenRequest asks the master to bring a profile up. Create allows making a clone's copy.
type OpenRequest struct {
	Spec   Spec `json:"spec"`
	Create bool `json:"create,omitempty"`
}

// ProfileInfo is one line of the profile list.
type ProfileInfo struct {
	Name    string `json:"name"`
	Mode    string `json:"mode"`
	Where   string `json:"where"`
	Running bool   `json:"running"`
}

// Listing is the answer to /profiles.
type Listing struct {
	Profiles []ProfileInfo `json:"profiles"`
	Edge     []EdgeProfile `json:"edgeProfiles,omitempty"`
	Hint     string        `json:"hint"`
}

// ---------------------------------------------------------------- the node

// Node is one process of the group.
type Node struct {
	Idle    time.Duration // master: stop the whole group after this long without a request (0 = never)
	Version string
	Commit  string // git commit this process was built from (shown in the portal; differing ones are flagged)
	Size    int    // group size (default GroupSize)
	Port    int    // port the master's API listens on (0 = any free port)

	NoSpawn bool // tests: never start real processes
	ID      int  // identity in the group (default: the process id); tests give in-process nodes their own

	started  time.Time
	abortMu  sync.Mutex
	abortC   chan struct{}
	isMaster atomic.Bool
	demoteC  chan struct{}
	cur      atomic.Pointer[master] // the master this node is running, while it is one

	// watchdog state of a standby
	unhealthy time.Time
	sig       string
	checked   time.Time
}

func (n *Node) id() int {
	if n.ID != 0 {
		return n.ID
	}
	return os.Getpid()
}

func (n *Node) demoteCh() chan struct{} {
	n.abortMu.Lock()
	defer n.abortMu.Unlock()
	if n.demoteC == nil {
		n.demoteC = make(chan struct{}, 1)
	}
	return n.demoteC
}

// crash makes a master end the way a killed process does: no marker, no cleanup of the state file.
func (n *Node) crash() { close(n.abortCh()) }

func (n *Node) abortCh() chan struct{} {
	n.abortMu.Lock()
	defer n.abortMu.Unlock()
	if n.abortC == nil {
		n.abortC = make(chan struct{})
	}
	return n.abortC
}

func holderPath() string { return filepath.Join(Dir(), "orchestrator.pid") }

func nodesDir() string   { return filepath.Join(Dir(), "nodes") }
func stopMarker() string { return filepath.Join(Dir(), "stopped") }

func (n *Node) beat() {
	_ = os.MkdirAll(nodesDir(), 0o700)
	p := filepath.Join(nodesDir(), strconv.Itoa(n.id())+".json")
	raw, _ := json.Marshal(map[string]any{"pid": n.id(), "started": n.started, "version": n.Version, "commit": n.Commit})
	_ = os.WriteFile(p, raw, 0o600)
}

// beatInfo is what a node writes into its heartbeat file.
type beatInfo struct {
	Started time.Time `json:"started"`
	Version string    `json:"version"`
	Commit  string    `json:"commit"`
}

func readBeat(pid int) (b beatInfo) {
	raw, err := os.ReadFile(filepath.Join(nodesDir(), strconv.Itoa(pid)+".json"))
	if err == nil {
		_ = json.Unmarshal(raw, &b)
	}
	return b
}

func (n *Node) forget() { _ = os.Remove(filepath.Join(nodesDir(), strconv.Itoa(n.id())+".json")) }

// LiveNodes counts the processes of the group with a fresh heartbeat (and removes dead ones' files).
func LiveNodes() int {
	ents, _ := os.ReadDir(nodesDir())
	live := 0
	for _, e := range ents {
		p := filepath.Join(nodesDir(), e.Name())
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		age := time.Since(fi.ModTime())
		switch {
		case age < beatStale:
			live++
		case age > 10*beatStale:
			_ = os.Remove(p)
		}
	}
	return live
}

// hungAfter is how long the lock holder may stay silent before a standby kills it.
const hungAfter = 20 * time.Second

// watch is the standby's watchdog. An OS lock is released when its holder dies, however it dies, but
// a holder that is alive and stuck (deadlock, frozen process) keeps it and answers nothing. So a
// standby checks the master every few seconds; once the same holder has been silent for hungAfter, it
// is killed, the OS drops its lock, and the next tryLock succeeds.
func (n *Node) watch() {
	if time.Since(n.checked) < 3*time.Second {
		return
	}
	n.checked = time.Now()
	raw, err := os.ReadFile(holderPath())
	sig := string(raw)
	if fi, e := os.Stat(holderPath()); e == nil {
		sig += fi.ModTime().String()
	}
	if _, ferr := Find(); ferr == nil {
		n.unhealthy = time.Time{}
		return
	}
	if err != nil || sig != n.sig || n.unhealthy.IsZero() { // new holder, or first miss: start counting
		n.sig, n.unhealthy = sig, time.Now()
		return
	}
	if time.Since(n.unhealthy) < hungAfter {
		return
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	logf("node pid %d: the lock holder (pid %d) has been silent for %s; killing it", os.Getpid(), pid, hungAfter)
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
	n.unhealthy = time.Time{}
}

func (n *Node) stoppedSinceStart() bool {
	fi, err := os.Stat(stopMarker())
	return err == nil && fi.ModTime().After(n.started)
}

// Run runs this process as a member of the group until the group is stopped: first as a standby,
// and as master for as long as it holds the lock. It returns when the group is stopped.
func (n *Node) Run() error {
	if n.Size <= 0 {
		n.Size = GroupSize
	}
	n.started = time.Now()
	n.beat()
	defer n.forget()
	hb := time.NewTicker(beatEvery)
	defer hb.Stop()
	go func() {
		for range hb.C {
			n.beat()
		}
	}()
	logf("node %d: standing by", n.id())
	for {
		if n.stoppedSinceStart() {
			logf("node %d: group stopped, leaving", n.id())
			return nil
		}
		lk, err := tryLock(lockPath())
		if err != nil {
			n.watch()
			time.Sleep(standbyPoll)
			continue
		}
		if n.deferToChosen() { // a promote chose another node: leave the lock for it
			lk.Unlock()
			time.Sleep(standbyPoll)
			continue
		}
		n.unhealthy = time.Time{}
		logf("node %d: promoted to master", n.id())
		demoted, err := n.master(lk)
		lk.Unlock()
		if demoted { // stepped down on request: back to standing by, the chosen node takes over
			logf("node %d: stepped down, standing by", n.id())
			continue
		}
		return err
	}
}

func promotePath() string { return filepath.Join(Dir(), "promote.json") }

// choosePromote records which standby should take the lock when the master steps down.
func choosePromote(id int) {
	raw, _ := json.Marshal(map[string]any{"pid": id, "at": time.Now()})
	_ = os.WriteFile(promotePath(), raw, 0o600)
}

// deferToChosen is true while a fresh promote names another node: this one then does not take the lock.
func (n *Node) deferToChosen() bool {
	raw, err := os.ReadFile(promotePath())
	if err != nil {
		return false
	}
	var c struct {
		PID int       `json:"pid"`
		At  time.Time `json:"at"`
	}
	if json.Unmarshal(raw, &c) != nil || time.Since(c.At) > 10*time.Second {
		_ = os.Remove(promotePath()) // stale: the chosen node did not come
		return false
	}
	if c.PID == n.id() {
		_ = os.Remove(promotePath())
		return false
	}
	return true
}

// ---------------------------------------------------------------- the master

type liveProfile struct {
	spec  Spec
	local *cmds.Local
	since time.Time

	keepAliveAt      time.Time
	keepAliveRunning bool
}

type master struct {
	node  *Node
	token string
	reg   registry

	mu         sync.Mutex
	live       map[string]*liveProfile
	opening    map[string]*sync.Mutex
	last       time.Time
	requests   int
	stop       chan struct{}
	once       sync.Once
	spawned    time.Time
	reloading  atomic.Bool // a portal "reload" is rolling the group over
	started    time.Time
	portal     *http.Server
	portalStop chan struct{}     // closed with the portal, ends a background wait for the saved port
	wd         *webdriver.Server // the Selenium endpoint, if enabled (webdriver.go)
	wdHTTP     *http.Server
	wdStop     chan struct{}
}

func (n *Node) master(lk *fileLock) (demoted bool, err error) {
	n.isMaster.Store(true)
	defer n.isMaster.Store(false)
	m := &master{node: n, token: newToken(), live: map[string]*liveProfile{}, opening: map[string]*sync.Mutex{},
		last: time.Now(), started: time.Now(), stop: make(chan struct{})}
	n.cur.Store(m)
	defer n.cur.Store(nil)
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return false, err
	}
	// A holder file still there means the previous master ended without stepping down (a step down or a clean
	// stop removes it): that process is gone, so drop its heartbeat instead of showing it as alive.
	if raw, e := os.ReadFile(holderPath()); e == nil {
		if prev, e := strconv.Atoi(strings.TrimSpace(string(raw))); e == nil && prev > 0 && prev != os.Getpid() {
			_ = os.Remove(filepath.Join(nodesDir(), strconv.Itoa(prev)+".json"))
		}
	}
	_ = os.WriteFile(holderPath(), []byte(strconv.Itoa(os.Getpid())), 0o600) // who holds the lock (the lock file itself is unreadable)
	defer m.shutdown()                                                       // also stops the portal
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", n.Port))
	if err != nil {
		return false, fmt.Errorf("orchestrator cannot listen on port %d: %w", n.Port, err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	st := State{PID: os.Getpid(), Port: port, Token: m.token, Started: time.Now(), Idle: n.Idle.String(), Version: n.Version, Commit: n.Commit}
	if pp, code, err := m.startPortal(); err == nil {
		st.Portal, st.PortalCode = pp, code
	} else {
		logf("portal not started: %v", err)
	}
	defer m.closePortal() // free the portal's port before the lock goes, so the next master can use it
	m.startWebDriver()
	defer m.closeWebDriver()
	raw, _ := json.MarshalIndent(st, "", "  ")
	tmp := statePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, statePath()); err != nil {
		return false, err
	}
	srv := &http.Server{Handler: m.handler(port), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	logf("orchestrator ready: pid %d, 127.0.0.1:%d, idle timeout %s", st.PID, port, n.Idle)

	go m.reopenPrevious()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastTop := time.Time{}
	graceful := false
	misses := 0
loop:
	for {
		select {
		case <-m.stop:
			graceful = true
			break loop
		case <-n.abortCh():
			break loop
		case <-n.demoteCh():
			demoted = true
			break loop
		case <-tick.C:
			m.mu.Lock()
			idle := time.Since(m.last)
			m.mu.Unlock()
			if n.Idle > 0 && idle > n.Idle {
				logf("orchestrator stopping (idle for %s)", idle.Round(time.Second))
				graceful = true
				break loop
			}
			// self-check: a master whose own server stopped answering gives the lock up instead of holding it
			if !m.selfCheck(port) {
				misses++
				if misses >= 5 {
					logf("orchestrator: its own server stopped answering; giving up the lock")
					break loop
				}
			} else {
				misses = 0
			}
			m.keepCyberArkSessions()
			if time.Since(lastTop) >= topUpEvery {
				lastTop = time.Now()
				m.topUp()
			}
		}
	}
	if graceful {
		// tell the standbys this is on purpose, so they leave instead of taking over
		_ = os.WriteFile(stopMarker(), []byte(time.Now().Format(time.RFC3339)), 0o600)
		_ = os.Remove(livePath())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	m.mu.Lock()
	for _, lp := range m.live {
		lp.local.Close() // detaches; Edge and its tabs stay open
	}
	m.mu.Unlock()
	if graceful {
		_ = os.Remove(statePath())
		_ = os.Remove(portalFile()) // a clean stop ends the portal login too
	}
	if demoted || graceful {
		_ = os.Remove(holderPath())
	}
	return demoted, nil
}

// topUp starts standbys until the group is full again (the master that took over from a dead one
// does this, and so does the first master of a new group).
func (m *master) topUp() {
	if m.node.NoSpawn || time.Since(m.spawned) < 3*beatStale/2 {
		return // the last ones are still starting
	}
	missing := m.node.Size - LiveNodes()
	if missing <= 0 {
		return
	}
	m.spawned = time.Now()
	for i := 0; i < missing; i++ {
		if err := SpawnNode(m.node.Idle, m.node.Size, m.node.Port); err != nil {
			logf("could not start a standby: %v", err)
		}
	}
	logf("group was short of %d process(es); started them", missing)
}

func (m *master) selfCheck(port int) bool {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/health", port), nil)
	req.Header.Set("Authorization", "Bearer "+m.token)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (m *master) shutdown() { m.once.Do(func() { close(m.stop) }) }

func (m *master) touch() {
	m.mu.Lock()
	m.last = time.Now()
	m.requests++
	m.mu.Unlock()
}

func (m *master) handler(port int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		var names []string
		for n := range m.live {
			names = append(names, n)
		}
		writeJSON(w, map[string]any{"pid": os.Getpid(), "role": "master", "nodes": LiveNodes(), "groupSize": m.node.Size,
			"profiles": names, "requests": m.requests, "idleFor": time.Since(m.last).Round(time.Second).String(),
			"idleTimeout": m.node.Idle.String(), "version": m.node.Version, "commit": m.node.Commit})
	})
	mux.HandleFunc("/profiles", func(w http.ResponseWriter, r *http.Request) {
		m.touch()
		writeJSON(w, m.listing())
	})
	mux.HandleFunc("/open", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		m.touch()
		var req OpenRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, Response{Error: "bad request: " + err.Error()})
			return
		}
		lp, err := m.open(req.Spec, req.Create)
		if err != nil {
			writeJSON(w, Response{Error: err.Error()})
			return
		}
		writeJSON(w, encode(map[string]any{"profile": lp.spec.Name, "mode": lp.spec.Mode, "where": lp.spec.Desc(), "running": true}, nil))
	})
	mux.HandleFunc("/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		m.touch()
		var req RunRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
			writeJSON(w, Response{Error: "bad request: " + err.Error()})
			return
		}
		lp, err := m.pick(req)
		if err != nil {
			writeJSON(w, Response{Error: err.Error()})
			return
		}
		res, err := lp.local.Run(req.Req)
		m.touch()
		writeJSON(w, encode(res, err))
	})
	mux.HandleFunc("/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{"stopping": true})
		go func() { time.Sleep(100 * time.Millisecond); m.shutdown() }()
	})
	return m.guard(port, mux)
}

// guard enforces token, loopback Host, and no browser Origin.
func (m *master) guard(port int, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "requests from web pages are not allowed", http.StatusForbidden)
			return
		}
		if r.Host != fmt.Sprintf("127.0.0.1:%d", port) && r.Host != fmt.Sprintf("localhost:%d", port) {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(m.token)) != 1 {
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

// ---------------------------------------------------------------- profiles

func (m *master) runningNames() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for n := range m.live {
		out = append(out, n)
	}
	return out
}

// pick chooses the profile a request is for.
func (m *master) pick(req RunRequest) (*liveProfile, error) {
	if req.Spec != nil {
		return m.open(*req.Spec, false)
	}
	m.mu.Lock()
	if req.Profile != "" {
		for n, lp := range m.live {
			if strings.EqualFold(n, req.Profile) {
				m.mu.Unlock()
				return lp, nil
			}
		}
	} else if len(m.live) == 1 {
		for _, lp := range m.live {
			m.mu.Unlock()
			return lp, nil
		}
	}
	m.mu.Unlock()
	if req.Profile != "" {
		if s, ok := m.reg.Lookup(req.Profile); ok {
			return m.open(s, false)
		}
		if strings.EqualFold(req.Profile, AttachName) {
			return m.open(Spec{Name: AttachName, Mode: ModeAttach}, false)
		}
		return nil, fmt.Errorf("unknown profile %q.\n%s", req.Profile, m.listing().Hint)
	}
	// Only one profile exists (running or known): there is nothing to choose, so
	// use it. With two or more the caller must say which.
	if l := m.listing(); len(l.Profiles) == 1 {
		req.Profile = l.Profiles[0].Name
		return m.pick(req)
	}
	return nil, fmt.Errorf("NO PROFILE SELECTED.\n%s", m.listing().Hint)
}

// listing describes what is running and what can be started, and how to choose.
func (m *master) listing() Listing {
	var l Listing
	running := map[string]bool{}
	for _, n := range m.runningNames() {
		running[strings.ToLower(n)] = true
	}
	m.mu.Lock()
	for _, lp := range m.live {
		l.Profiles = append(l.Profiles, ProfileInfo{Name: lp.spec.Name, Mode: lp.spec.Mode, Where: lp.spec.Desc(), Running: true})
	}
	m.mu.Unlock()
	for _, s := range m.reg.Known() {
		if !running[strings.ToLower(s.Name)] {
			l.Profiles = append(l.Profiles, ProfileInfo{Name: s.Name, Mode: s.Mode, Where: s.Desc()})
		}
	}
	if !running[AttachName] {
		l.Profiles = append(l.Profiles, ProfileInfo{Name: AttachName, Mode: ModeAttach, Where: Spec{Mode: ModeAttach}.Desc()})
	}
	l.Edge = EdgeProfiles("")
	var sb strings.Builder
	sb.WriteString("Choose which Edge to drive.\nProfiles:\n")
	for _, p := range l.Profiles {
		state := "not running"
		if p.Running {
			state = "running"
		}
		fmt.Fprintf(&sb, "  - %s [%s, %s]: %s\n", p.Name, p.Mode, state, p.Where)
	}
	if len(l.Edge) > 0 {
		sb.WriteString("Edge profiles you could clone:\n")
		for _, e := range l.Edge {
			fmt.Fprintf(&sb, "  - %s (%s %s)\n", e.Folder, e.Name, e.Email)
		}
	}
	sb.WriteString("How: a listed name (already cloned: it is started or reused) -> edge_open_profile name=<name>  (CLI: edgeai profile-open <name>).\n" +
		"Attach to your own running Edge: tick \"Allow remote debugging\" at edge://inspect/#remote-debugging, then edge_open_profile mode=attach (CLI: profile-open attach); Edge shows one Allow prompt.\n" +
		"Clone one of your Edge profiles: edge_open_profile mode=clone profile=<folder> confirm=true (CLI: profile-open clone --profile \"Profile 1\" --yes). The first copy takes minutes and you sign in once in the clone; later starts reuse it.")
	l.Hint = sb.String()
	return l
}

func (m *master) nameLock(name string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := strings.ToLower(name)
	if m.opening[k] == nil {
		m.opening[k] = &sync.Mutex{}
	}
	return m.opening[k]
}

// open brings a profile up (or returns it when it already runs): attach connects (Edge shows its Allow
// prompt), a clone starts its Edge from the copy (making the copy only when create), an endpoint connects.
func (m *master) open(spec Spec, create bool) (*liveProfile, error) {
	if spec.Mode == "" {
		if k, ok := m.reg.Lookup(spec.Name); ok {
			spec = k
		} else {
			return nil, fmt.Errorf("profile %q is not known", spec.Name)
		}
	}
	if spec.Name == "" {
		spec.Name = map[string]string{ModeAttach: AttachName, ModeClone: spec.ProfileName}[spec.Mode]
	}
	lk := m.nameLock(spec.Name)
	lk.Lock()
	defer lk.Unlock()
	m.mu.Lock()
	for n, lp := range m.live {
		if strings.EqualFold(n, spec.Name) {
			m.mu.Unlock()
			return lp, nil
		}
	}
	m.mu.Unlock()

	if spec.Mode == ModeClone && spec.UserDataDir == "" {
		if k, ok := m.reg.Lookup(spec.Name); ok { // cloned before: reuse that folder, never copy again
			spec.UserDataDir, spec.Port = k.UserDataDir, k.Port
			if spec.ProfileName == "" {
				spec.ProfileName = k.ProfileName
			}
		}
	}
	var err error
	if spec.Mode == ModeClone {
		if spec, err = startClone(spec, create, logf); err != nil {
			if err == errNoCloneYet {
				return nil, fmt.Errorf("%q is not cloned yet. Copying profile %q takes minutes and needs a sign-in afterwards. "+
					"To go ahead, ask again with confirm=true (CLI: --yes)", spec.Name, spec.ProfileName)
			}
			return nil, err
		}
	}
	b := browser.New(spec.Options())
	if _, err := b.Version(); err != nil { // connect now: an attach shows Edge's Allow prompt at this point
		b.Close()
		if spec.Mode == ModeAttach {
			return nil, fmt.Errorf("could not attach to your Edge: %w\n(tick \"Allow remote debugging\" at edge://inspect/#remote-debugging, then click Allow when Edge asks)", err)
		}
		return nil, err
	}
	local := &cmds.Local{B: b, DefaultOnDialog: "leave", DefaultProfile: spec.ProfileName, Isolate: os.Getenv("EDGEAI_SHARED_WINDOW") == ""}
	lp := &liveProfile{spec: spec, local: local, since: time.Now()}
	m.mu.Lock()
	m.live[spec.Name] = lp
	m.mu.Unlock()
	if spec.Mode != ModeEndpoint {
		m.reg.Remember(spec)
	}
	m.saveLive()
	logf("profile %q is up (%s)", spec.Name, spec.Desc())
	return lp, nil
}

// live.json lets a master that takes over bring the clones back by itself.
func livePath() string { return filepath.Join(Dir(), "live.json") }

func (m *master) saveLive() {
	m.mu.Lock()
	var specs []Spec
	for _, lp := range m.live {
		specs = append(specs, lp.spec)
	}
	m.mu.Unlock()
	raw, _ := json.MarshalIndent(specs, "", "  ")
	_ = os.WriteFile(livePath(), raw, 0o600)
}

func (m *master) keepCyberArkSessions() {
	now := time.Now()
	var profiles []*liveProfile
	m.mu.Lock()
	for _, lp := range m.live {
		if lp.keepAliveRunning || now.Sub(lp.keepAliveAt) < 10*time.Second {
			continue
		}
		lp.keepAliveAt, lp.keepAliveRunning = now, true
		profiles = append(profiles, lp)
	}
	m.mu.Unlock()
	for _, lp := range profiles {
		go func(lp *liveProfile) {
			res, _ := lp.local.Run(cmds.Request{Cmd: "cyberark", Args: []string{"keepalive"}})
			if status, ok := res.(*cyberark.KeepAliveResult); ok && status.Resumed {
				logf("CyberArk session kept active in profile %q", lp.spec.Name)
			}
			m.mu.Lock()
			lp.keepAliveRunning = false
			m.mu.Unlock()
		}(lp)
	}
}

// reopenPrevious, on promotion, reconnects the clones and endpoints the dead master had open. It never
// re-attaches to the user's own Edge by itself: that would pop an Allow prompt nobody asked for; the next
// request that needs it does.
func (m *master) reopenPrevious() {
	b, err := os.ReadFile(livePath())
	if err != nil {
		return
	}
	var specs []Spec
	if json.Unmarshal(b, &specs) != nil {
		return
	}
	for _, s := range specs {
		if s.Mode == ModeAttach {
			continue
		}
		if _, err := m.open(s, false); err != nil {
			logf("could not reopen %q after taking over: %v", s.Name, err)
		}
	}
}
