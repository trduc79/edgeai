package hub

// The web portal: a small page served by the master on its own loopback port, to see what the
// orchestrator is doing, look at and purge the caches, and try commands on a profile's tabs in a
// playground. `edgeai portal` opens it.
//
// Security: loopback only; a login code (separate from the API token) that `edgeai portal` reads
// from orchestrator.json and exchanges for an HttpOnly SameSite=Strict cookie; a Host check against
// DNS rebinding; and every POST must carry the portal's own Origin. The playground cannot run
// `eval`. Page content (tab titles, cached names) is shown as text, never as HTML.

import (
	"crypto/subtle"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/browser/powerbi"
	"edgeai/internal/cmds"
)

//go:embed portal.html
var portalHTML []byte

const portalCookie = "edgeai_portal"

// playground is what the portal may run. No eval (it would run any code in a signed-in page).
var playground = map[string]bool{
	"status": true, "tabs": true, "select": true, "open": true, "close": true, "goto": true, "back": true, "forward": true, "reload": true, "mute": true,
	"snapshot": true, "text": true, "query": true, "click": true, "type": true, "press": true, "scroll": true,
	"wait": true, "dialog": true, "screenshot": true, "bookmarks": true, "teams": true, "slack": true, "mail": true, "powerbi": true,
}

func portalFile() string { return filepath.Join(Dir(), "portal.json") }

// startPortal serves the portal. Its port and login code are kept in portal.json and reused by the
// next master, so an open portal page (and its cookie) keeps working when the master is replaced:
// it only has to wait for the new master to bind the same port. A clean stop deletes the file.
func (m *master) startPortal() (port int, code string, err error) {
	var prev struct {
		Port int    `json:"port"`
		Code string `json:"code"`
	}
	if raw, e := os.ReadFile(portalFile()); e == nil {
		_ = json.Unmarshal(raw, &prev)
	}
	code = prev.Code
	if len(code) < 32 {
		code = newToken()
	}
	m.portalStop = make(chan struct{})
	var ln net.Listener
	if prev.Port > 0 {
		// The master that is handing over may not have released the port yet: wait a little for it.
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			if ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", prev.Port)); err == nil || time.Now().After(end) {
				break
			}
		}
		if ln == nil {
			// Never move to another port: an open portal page and its bookmarks point at this one. Keep trying
			// in the background until it is free (or this master stops).
			logf("portal: port %d is still in use; waiting for it (%v)", prev.Port, err)
			raw, _ := json.Marshal(map[string]any{"port": prev.Port, "code": code})
			_ = os.WriteFile(portalFile(), raw, 0o600)
			srv := &http.Server{Handler: m.portalHandler(prev.Port, code), ReadHeaderTimeout: 10 * time.Second}
			m.portal = srv
			stop := m.portalStop
			go func() {
				for {
					select {
					case <-stop:
						return
					case <-time.After(500 * time.Millisecond):
					}
					if l, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", prev.Port)); e == nil {
						logf("portal: port %d is free again", prev.Port)
						_ = srv.Serve(l)
						return
					}
				}
			}()
			return prev.Port, code, nil
		}
	}
	if ln == nil {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return 0, "", err
		}
	}
	port = ln.Addr().(*net.TCPAddr).Port
	raw, _ := json.Marshal(map[string]any{"port": port, "code": code})
	_ = os.WriteFile(portalFile(), raw, 0o600)
	m.portal = &http.Server{Handler: m.portalHandler(port, code), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = m.portal.Serve(ln) }()
	return port, code, nil
}

func (m *master) closePortal() {
	if m.portalStop != nil {
		select {
		case <-m.portalStop:
		default:
			close(m.portalStop)
		}
	}
	if m.portal != nil {
		_ = m.portal.Close()
	}
}

func (m *master) portalHandler(port int, token string) http.Handler {
	mux := http.NewServeMux()
	self := fmt.Sprintf("127.0.0.1:%d", port)

	authed := func(r *http.Request) bool {
		c, err := r.Cookie(portalCookie)
		return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(token)) == 1
	}
	api := func(post bool, h func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !authed(r) {
				http.Error(w, "not logged in: open the portal with `edgeai portal`", http.StatusUnauthorized)
				return
			}
			if post {
				if r.Method != http.MethodPost {
					http.Error(w, "POST only", http.StatusMethodNotAllowed)
					return
				}
				if o := r.Header.Get("Origin"); o != "http://"+self && o != "http://localhost:"+fmt.Sprint(port) {
					http.Error(w, "bad origin", http.StatusForbidden)
					return
				}
			}
			h(w, r)
		}
	}

	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("t")), []byte(token)) != 1 {
			http.Error(w, "bad login code", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: portalCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if !authed(r) {
			http.Error(w, "not logged in: open the portal with `edgeai portal`", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; connect-src 'self'")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(portalHTML)
	})

	mux.HandleFunc("/api/info", api(false, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, m.info()) }))

	mux.HandleFunc("/api/run", api(true, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Profile string       `json:"profile"`
			Req     cmds.Request `json:"req"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSON(w, Response{Error: "bad request: " + err.Error()})
			return
		}
		if !playground[in.Req.Cmd] {
			writeJSON(w, Response{Error: fmt.Sprintf("%q is not available in the playground", in.Req.Cmd)})
			return
		}
		in.Req.Owner, in.Req.Lease = "", false // act like the CLI: respects other sessions' leases, takes none
		m.touch()
		lp, err := m.pick(RunRequest{Profile: in.Profile})
		if err != nil {
			writeJSON(w, Response{Error: err.Error()})
			return
		}
		res, err := lp.local.Run(in.Req)
		writeJSON(w, encode(res, err))
	}))

	mux.HandleFunc("/api/profile/open", api(true, func(w http.ResponseWriter, r *http.Request) {
		var in OpenRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSON(w, Response{Error: "bad request: " + err.Error()})
			return
		}
		m.touch()
		lp, err := m.open(in.Spec, in.Create)
		if err != nil {
			writeJSON(w, Response{Error: err.Error()})
			return
		}
		writeJSON(w, encode(map[string]any{"profile": lp.spec.Name, "where": lp.spec.Desc()}, nil))
	}))

	// One JPEG frame of a tab, for the playground's live view. GET, so the cookie (SameSite=Strict) and the
	// Host check are what protect it: a page on another site cannot embed it.
	mux.HandleFunc("/api/screen", api(false, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		m.touch()
		lp, err := m.pick(RunRequest{Profile: q.Get("profile")})
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		quality, _ := strconv.Atoi(q.Get("q"))
		width, _ := strconv.Atoi(q.Get("w"))
		jpg, at, err := lp.local.B.Mirror(q.Get("tab"), quality, width)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("X-Frame-Age-Ms", strconv.FormatInt(time.Since(at).Milliseconds(), 10)) // how long the page has not changed
		w.Header().Set("X-Frame-At", strconv.FormatInt(at.UnixNano(), 10))
		if since, _ := strconv.ParseInt(q.Get("since"), 10, 64); since == at.UnixNano() {
			w.WriteHeader(http.StatusNoContent) // the viewer already has this frame: send nothing
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(jpg)
	}))
	// The same frames pushed: one long response, a new JPEG the moment the page changes, nothing while it is
	// still. Each message is an 8-byte header (uint32 JPEG length, uint32 ms since the page last changed,
	// big endian) and the JPEG; length 0 is a keep-alive that only refreshes the age. Only the newest frame
	// is ever kept, so a slow viewer skips frames instead of queueing them.
	mux.HandleFunc("/api/screen/stream", api(false, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming is not supported", http.StatusInternalServerError)
			return
		}
		m.touch()
		lp, err := m.pick(RunRequest{Profile: q.Get("profile")})
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		quality, _ := strconv.Atoi(q.Get("q"))
		width, _ := strconv.Atoi(q.Get("w"))
		maxFPS, _ := strconv.Atoi(q.Get("fps"))
		if maxFPS <= 0 || maxFPS > 60 {
			maxFPS = 30
		}
		minGap := time.Second / time.Duration(maxFPS)
		var seq uint64
		var last time.Time
		first := true
		for r.Context().Err() == nil {
			m.touch() // a watched screen is activity: it must not let the orchestrator time out
			jpg, at, n, got, err := lp.local.B.MirrorNext(q.Get("tab"), quality, width, seq, 2*time.Second)
			if err != nil {
				if first {
					http.Error(w, err.Error(), http.StatusBadGateway)
				}
				return // after the first frame the viewer just reconnects and sees the error
			}
			if !first && got {
				if d := minGap - time.Since(last); d > 0 { // frames in between are dropped: the next call returns the newest
					select {
					case <-time.After(d):
					case <-r.Context().Done():
						return
					}
				}
			}
			if first {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("X-Accel-Buffering", "no")
			}
			first = false
			var hdr [8]byte
			if got {
				binary.BigEndian.PutUint32(hdr[0:], uint32(len(jpg)))
				seq = n
			}
			binary.BigEndian.PutUint32(hdr[4:], uint32(time.Since(at).Milliseconds()))
			if _, err := w.Write(hdr[:]); err != nil {
				return
			}
			if got {
				if _, err := w.Write(jpg); err != nil {
					return
				}
			}
			fl.Flush()
			last = time.Now()
		}
	}))
	// Remote control: a click, wheel turn or key from the Screen panel, replayed in the tab. POST, so the
	// Origin check applies like for every other action.
	mux.HandleFunc("/api/input", api(true, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Profile string              `json:"profile"`
			Tab     string              `json:"tab"`
			Input   browser.RemoteInput `json:"input"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			writeJSON(w, Response{Error: "bad request: " + err.Error()})
			return
		}
		m.touch()
		lp, err := m.pick(RunRequest{Profile: in.Profile})
		if err != nil {
			writeJSON(w, Response{Error: err.Error()})
			return
		}
		what, ctx, err := lp.local.B.RemoteWithContext(in.Tab, in.Input)
		writeJSON(w, encode(map[string]any{"did": what, "ctx": ctx}, err))
	}))
	mux.HandleFunc("/api/node/kill", api(true, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			PID int `json:"pid"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
			writeJSON(w, Response{Error: "bad request"})
			return
		}
		writeJSON(w, encode(m.killNode(in.PID)))
	}))
	mux.HandleFunc("/api/reload", api(true, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, encode(m.reload()))
	}))
	mux.HandleFunc("/api/node/promote", api(true, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			PID int `json:"pid"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
			writeJSON(w, Response{Error: "bad request"})
			return
		}
		writeJSON(w, encode(m.promoteNode(in.PID)))
	}))
	mux.HandleFunc("/api/cache", api(false, func(w http.ResponseWriter, r *http.Request) {
		res, err := powerbi.PowerBICache("")
		if err != nil {
			writeJSON(w, Response{Error: err.Error()})
			return
		}
		if d, ok := res["dir"].(string); ok {
			res["dir"] = tilde(d)
		}
		writeJSON(w, res)
	}))
	mux.HandleFunc("/api/cache/read", api(false, func(w http.ResponseWriter, r *http.Request) {
		b, err := powerbi.CacheRead(r.URL.Query().Get("file"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	mux.HandleFunc("/api/cache/purge", api(true, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			File string `json:"file"` // one file name, or "all"
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			writeJSON(w, Response{Error: "bad request"})
			return
		}
		if in.File == "all" {
			res, err := powerbi.PowerBICache("all")
			if err != nil {
				writeJSON(w, Response{Error: err.Error()})
				return
			}
			writeJSON(w, res)
			return
		}
		if err := powerbi.CachePurge(in.File); err != nil {
			writeJSON(w, Response{Error: err.Error()})
			return
		}
		writeJSON(w, map[string]any{"removed": 1})
	}))

	// DNS-rebinding guard for everything.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != self && r.Host != fmt.Sprintf("localhost:%d", port) {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// info is the overview page: the master, the three nodes, profiles, who holds which tab, the caches' size.
func (m *master) info() map[string]any {
	m.mu.Lock()
	idle := time.Since(m.last).Round(time.Second).String()
	reqs := m.requests
	m.mu.Unlock()

	type nodeInfo struct {
		PID     int    `json:"pid"`
		Alive   bool   `json:"alive"`
		AgeSec  int    `json:"ageSec"`
		Role    string `json:"role"`
		Commit  string `json:"commit"`
		Differs bool   `json:"differs"` // built from another commit than the master
	}
	nodes := []nodeInfo{}
	ents, _ := os.ReadDir(nodesDir())
	for _, e := range ents {
		var pid int
		fmt.Sscanf(strings.TrimSuffix(e.Name(), ".json"), "%d", &pid)
		fi, err := e.Info()
		if err != nil || pid == 0 {
			continue
		}
		age := time.Since(fi.ModTime())
		role := "standby"
		if pid == m.node.id() {
			role = "master"
		}
		c := readBeat(pid).Commit
		if pid == m.node.id() {
			c = m.node.Commit
		}
		if c == "" {
			c = "unknown" // started by an edgeai from before commits were reported
		}
		nodes = append(nodes, nodeInfo{PID: pid, Alive: age < beatStale, AgeSec: int(age.Seconds()), Role: role, Commit: c, Differs: c != m.node.Commit})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].PID < nodes[j].PID })

	leases := []browser.LeaseInfo{}
	for _, l := range browser.ActiveLeases() {
		leases = append(leases, l)
	}
	sort.Slice(leases, func(i, j int) bool { return leases[i].Since.Before(leases[j].Since) })

	l := m.listing()
	for i := range l.Profiles {
		l.Profiles[i].Where = tilde(l.Profiles[i].Where)
	}
	if l.Profiles == nil {
		l.Profiles = []ProfileInfo{}
	}
	if l.Edge == nil {
		l.Edge = []EdgeProfile{}
	}
	return map[string]any{
		"master": map[string]any{"pid": m.node.id(), "version": m.node.Version, "commit": m.node.Commit, "requests": reqs, "idleFor": idle,
			"idleTimeout": m.node.Idle.String(), "groupSize": m.node.Size, "started": m.started.Format(time.RFC3339),
			"uptime": time.Since(m.started).Round(time.Second).String()},
		"dir": tilde(Dir()), "cacheDir": tilde(filepath.Join(browser.StateDir(), "cache")),
		"nodes": nodes, "profiles": l.Profiles, "edgeProfiles": l.Edge, "leases": leases,
	}
}

// tilde shows the user's home folder as ~, so the page does not print the account name.
func tilde(s string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return s
	}
	lh, ls := strings.ToLower(home), strings.ToLower(s)
	var out strings.Builder
	for {
		i := strings.Index(ls, lh)
		if i < 0 {
			out.WriteString(s)
			return out.String()
		}
		out.WriteString(s[:i])
		out.WriteString("~")
		s, ls = s[i+len(home):], ls[i+len(home):]
	}
}

// liveNode reports whether pid is a node of this group with a fresh heartbeat. Only such a pid may be
// acted on, so the portal cannot be used to kill an arbitrary process.
func liveNode(pid int) bool {
	if pid <= 0 {
		return false
	}
	fi, err := os.Stat(filepath.Join(nodesDir(), fmt.Sprintf("%d.json", pid)))
	return err == nil && time.Since(fi.ModTime()) < beatStale
}

// killNode ends a node the way a crash would: the process is killed and its heartbeat dropped. When it is
// the master itself, it exits a moment after answering. The group then recovers on its own.
func (m *master) killNode(pid int) (any, error) {
	if !liveNode(pid) {
		return nil, fmt.Errorf("pid %d is not a live node of this group", pid)
	}
	if pid == m.node.id() {
		logf("master killed from the portal; a standby should take over")
		go func() { time.Sleep(300 * time.Millisecond); os.Exit(1) }()
		return map[string]any{"killed": pid, "wasMaster": true}, nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil, err
	}
	if err := p.Kill(); err != nil {
		return nil, fmt.Errorf("could not kill %d: %w", pid, err)
	}
	_ = os.Remove(filepath.Join(nodesDir(), fmt.Sprintf("%d.json", pid)))
	logf("node %d killed from the portal", pid)
	return map[string]any{"killed": pid, "wasMaster": false}, nil
}

// reload restarts the whole group on the exe that is on disk now (after a rebuild), without a gap: the
// standbys are killed and come back from the new exe, one of those takes over as master, and the old
// master leaves. The portal keeps its port and login code (portal.json), so the page just reloads.
func (m *master) reload() (any, error) {
	if !m.reloading.CompareAndSwap(false, true) {
		return nil, errors.New("a reload is already running")
	}
	old := map[int]bool{}
	for _, pid := range livePIDs() {
		old[pid] = true
	}
	go func() {
		defer m.reloading.Store(false)
		self := m.node.id()
		for pid := range old {
			if pid != self {
				if _, err := m.killNode(pid); err != nil {
					logf("reload: %v", err)
				}
			}
		}
		// the master's top-up starts the replacements from the exe on disk; wait for the first one
		fresh := 0
		for end := time.Now().Add(45 * time.Second); fresh == 0 && time.Now().Before(end); time.Sleep(time.Second) {
			for _, pid := range livePIDs() {
				if !old[pid] {
					fresh = pid
					break
				}
			}
		}
		if fresh == 0 {
			logf("reload: no replacement process started; keeping this master")
			return
		}
		logf("reload: handing over to node %d", fresh)
		if _, err := m.promoteNode(fresh); err != nil {
			logf("reload: %v", err)
			return
		}
		// once it has stepped down this process is only a standby on the old exe: leave, so the new master
		// tops the group up from the new one
		for end := time.Now().Add(20 * time.Second); m.node.isMaster.Load() && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		}
		m.node.forget()
		logf("reload: old master %d leaves", self)
		os.Exit(0)
	}()
	return map[string]any{"reloading": true, "replacing": len(old)}, nil
}

// livePIDs lists the nodes of the group with a fresh heartbeat.
func livePIDs() []int {
	var out []int
	ents, _ := os.ReadDir(nodesDir())
	for _, e := range ents {
		var pid int
		fmt.Sscanf(strings.TrimSuffix(e.Name(), ".json"), "%d", &pid)
		if pid > 0 && liveNode(pid) {
			out = append(out, pid)
		}
	}
	return out
}

// promoteNode makes a standby the master: the master records the choice, steps down (back to standing
// by, so the group stays at three) and the chosen standby takes the lock.
func (m *master) promoteNode(pid int) (any, error) {
	if pid == m.node.id() {
		return nil, errors.New("that node is already the master")
	}
	if !liveNode(pid) {
		return nil, fmt.Errorf("pid %d is not a live standby of this group", pid)
	}
	choosePromote(pid)
	select {
	case m.node.demoteCh() <- struct{}{}:
	default:
	}
	logf("master asked to step down in favour of node %d", pid)
	return map[string]any{"promoting": pid}, nil
}
