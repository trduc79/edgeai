package hub

// Doctor: one command that answers "why can edgeai not reach Edge?".
//
// Every check is read-only: it never starts the orchestrator, a clone or Edge,
// and it never changes a profile. Each finding carries a short fix, so the
// answer is useful without the README open.

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/cdp"
)

// Check is one doctor finding.
type Check struct {
	Name   string `json:"check"`
	Status string `json:"status"` // ok | warn | fail | info
	Detail string `json:"detail,omitempty"`
	Fix    string `json:"fix,omitempty"`
}

// DoctorReport is what `edgeai doctor` prints.
type DoctorReport struct {
	Platform string         `json:"platform"`
	EdgeAI   string         `json:"edgeai,omitempty"`
	Checks   []Check        `json:"checks"`
	Summary  map[string]int `json:"summary"`
	Hint     string         `json:"hint,omitempty"`
}

// DoctorOptions says what to look at: the Edge channel, an explicit endpoint or
// clone folder (the same flags as the other commands), and the edgeai version.
type DoctorOptions struct {
	Channel     string
	Endpoint    string
	UserDataDir string
	Version     string
}

// Doctor runs every check and returns the report. Nothing is started or changed.
func Doctor(o DoctorOptions) DoctorReport {
	if o.Channel == "" {
		o.Channel = "stable"
	}
	rep := DoctorReport{Platform: runtime.GOOS + "/" + runtime.GOARCH, EdgeAI: o.Version, Summary: map[string]int{}}
	add := func(cs ...Check) {
		for _, c := range cs {
			rep.Checks = append(rep.Checks, c)
			rep.Summary[c.Status]++
		}
	}

	if p := readDebugPolicy(); p.Managed {
		if p.Allowed {
			add(Check{Name: "Edge policy", Status: "ok", Detail: "RemoteDebuggingAllowed is allowed (" + p.Where + ")"})
		} else {
			add(Check{Name: "Edge policy", Status: "fail", Detail: "RemoteDebuggingAllowed = 0 (" + p.Where + "): neither ATTACH nor CLONE can work",
				Fix: "This is an IT policy, not a bug: ask IT to allow remote debugging for your use, and do not try to work around it"})
		}
	} else {
		add(Check{Name: "Edge policy", Status: "ok", Detail: "RemoteDebuggingAllowed is not managed (allowed)"})
	}

	if exe, err := edgeExe(o.Channel); err != nil {
		add(Check{Name: "Edge executable", Status: "fail", Detail: err.Error(),
			Fix: "Install Microsoft Edge (" + o.Channel + " channel), or use --channel for the one you have"})
	} else {
		add(Check{Name: "Edge executable", Status: "ok", Detail: exe})
	}

	if def, err := cdp.DefaultUserDataDir(o.Channel); err != nil {
		add(Check{Name: "Edge profile folder", Status: "fail", Detail: err.Error()})
	} else {
		if _, err := os.Stat(def); err != nil {
			add(Check{Name: "Edge profile folder", Status: "warn", Detail: "not found: " + def,
				Fix: "Start Edge once with this channel, then try again"})
		} else {
			add(Check{Name: "Edge profile folder", Status: "ok", Detail: def})
		}
		add(debugPortChecks(o, def)...)
	}

	add(orchestratorChecks()...)
	add(profileChecks()...)

	switch {
	case rep.Summary["fail"] > 0:
		rep.Hint = "Fix the [fail] items above, then run edgeai doctor again."
	case rep.Summary["warn"] > 0:
		rep.Hint = "Everything needed to run works; the [warn] items are optional setup."
	default:
		rep.Hint = "No problems found."
	}
	return rep
}

// debugPortChecks looks at DevToolsActivePort for the user's Edge (ATTACH) and,
// when one is given, the clone folder.
func debugPortChecks(o DoctorOptions, defaultDir string) []Check {
	var out []Check
	if o.Endpoint != "" {
		ws, src, err := cdp.Resolve(cdp.Options{Endpoint: o.Endpoint})
		if err != nil {
			return []Check{{Name: "debug endpoint", Status: "fail", Detail: fmt.Sprintf("%s: %v", o.Endpoint, err),
				Fix: "Check that Edge is running with --remote-debugging-port and that the address is right"}}
		}
		return []Check{{Name: "debug endpoint", Status: "ok", Detail: ws + " (" + src + ")"}}
	}

	dirs := []struct{ what, dir string }{{"ATTACH (your Edge)", defaultDir}}
	if o.UserDataDir != "" && filepath.Clean(o.UserDataDir) != filepath.Clean(defaultDir) {
		dirs = append(dirs, struct{ what, dir string }{"CLONE (" + filepath.Base(filepath.Clean(o.UserDataDir)) + ")", o.UserDataDir})
	}
	for _, d := range dirs {
		port, wsPath, err := cdp.ReadActivePort(d.dir)
		switch {
		case err != nil:
			out = append(out, Check{Name: d.what + " debug port", Status: "warn", Detail: "no DevToolsActivePort in " + d.dir,
				Fix: attachOrCloneFix(d.what)})
		case !debugPortAnswers(port):
			out = append(out, Check{Name: d.what + " debug port", Status: "warn",
				Detail: fmt.Sprintf("DevToolsActivePort says port %d (%s) but nothing answers there: Edge was closed, or remote debugging was switched off", port, wsPath),
				Fix:    "Close Edge, then enable debugging again (ATTACH: edge://inspect/#remote-debugging; CLONE: scripts\\Start-EdgeClone.ps1 -Refresh). Deleting the stale DevToolsActivePort is safe"})
		default:
			out = append(out, Check{Name: d.what + " debug port", Status: "ok", Detail: fmt.Sprintf("Edge answers on 127.0.0.1:%d", port)})
		}
	}
	return out
}

func attachOrCloneFix(what string) string {
	if strings.HasPrefix(what, "ATTACH") {
		return "In Edge open edge://inspect/#remote-debugging and tick \"Allow remote debugging for this browser instance\", or start a clone: scripts\\Start-EdgeClone.ps1"
	}
	return "Start the clone: edgeai profile-open <name>, or scripts\\Start-EdgeClone.ps1"
}

// orchestratorChecks reports the shared group and the portal, if one is up. It
// never starts them.
func orchestratorChecks() []Check {
	st, err := Find()
	if err != nil {
		if _, statErr := os.Stat(statePath()); statErr == nil {
			return []Check{{Name: "orchestrator", Status: "warn", Detail: "orchestrator.json exists but no master answers: " + err.Error(),
				Fix: "edgeai serve to start it again, or edgeai stop to clean up the stale state"}}
		}
		return []Check{{Name: "orchestrator", Status: "info", Detail: "not running (it starts with the first command)"}}
	}
	out := []Check{{Name: "orchestrator", Status: "ok", Detail: fmt.Sprintf("master pid %d on 127.0.0.1:%d", st.PID, st.Port)}}
	if n := LiveNodes(); n < GroupSize {
		out = append(out, Check{Name: "orchestrator group", Status: "warn", Detail: fmt.Sprintf("%d of %d processes alive", n, GroupSize),
			Fix: "edgeai stop, then edgeai serve (the master starts the missing processes by itself within a few seconds)"})
	} else {
		out = append(out, Check{Name: "orchestrator group", Status: "ok", Detail: fmt.Sprintf("%d of %d processes alive", n, GroupSize)})
	}
	if st.Portal > 0 {
		if conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", st.Portal), time.Second); err == nil {
			conn.Close()
			out = append(out, Check{Name: "portal", Status: "ok", Detail: fmt.Sprintf("127.0.0.1:%d", st.Portal)})
		} else {
			out = append(out, Check{Name: "portal", Status: "warn", Detail: fmt.Sprintf("port %d does not answer: %v", st.Portal, err),
				Fix: "edgeai stop, then edgeai portal"})
		}
	}
	return out
}

// profileChecks lists remembered profiles and flags folders that are gone.
func profileChecks() []Check {
	var r registry
	list := r.Known()
	if len(list) == 0 {
		return []Check{{Name: "profiles", Status: "info", Detail: "none remembered yet (each profile is remembered when it is attached or cloned)"}}
	}
	var out []Check
	running := 0
	for _, s := range list {
		if s.Mode == ModeAttach || s.Mode == ModeEndpoint {
			out = append(out, Check{Name: "profile " + s.Name, Status: "info", Detail: "connected on demand: " + s.Desc()})
			continue
		}
		dir := s.UserDataDir
		if dir == "" {
			dir = filepath.Join(ProfilesDir(), safeName(s.Name))
		}
		if _, err := os.Stat(dir); err != nil {
			out = append(out, Check{Name: "profile " + s.Name, Status: "warn", Detail: "folder is missing: " + dir,
				Fix: "edgeai profile-open clone --profile \"<Edge profile>\" --text " + s.Name + " --yes to copy it again, or remove the entry from " + registryPath()})
			continue
		}
		if p := runningPort(s); p > 0 {
			running++
			out = append(out, Check{Name: "profile " + s.Name, Status: "ok", Detail: fmt.Sprintf("running on port %d (%s)", p, s.Desc())})
		} else {
			out = append(out, Check{Name: "profile " + s.Name, Status: "info", Detail: "not running (starts when used): " + s.Desc()})
		}
	}
	out = append(out, Check{Name: "profiles", Status: "info", Detail: fmt.Sprintf("%d remembered, %d running", len(list), running)})
	return out
}

// debugPolicy is Edge's RemoteDebuggingAllowed policy, when it is managed.
type debugPolicy struct {
	Managed bool
	Allowed bool
	Where   string
}

// readDebugPolicy reads the policy per platform, without changing anything:
// the registry on Windows, the defaults on macOS, the managed policy files on Linux.
func readDebugPolicy() debugPolicy {
	switch runtime.GOOS {
	case "windows":
		for _, hive := range []string{`HKLM\SOFTWARE\Policies\Microsoft\Edge`, `HKCU\SOFTWARE\Policies\Microsoft\Edge`} {
			cmd := exec.Command("reg", "query", hive, "/v", "RemoteDebuggingAllowed")
			quiet(cmd)
			if out, err := cmd.Output(); err == nil {
				if v, ok := parseRegDword(string(out)); ok {
					return debugPolicy{Managed: true, Allowed: v != 0, Where: hive}
				}
			}
		}
	case "darwin":
		cmd := exec.Command("defaults", "read", "com.microsoft.Edge", "RemoteDebuggingAllowed")
		quiet(cmd)
		if out, err := cmd.Output(); err == nil {
			if v, err := strconv.Atoi(strings.TrimSpace(string(out))); err == nil {
				return debugPolicy{Managed: true, Allowed: v != 0, Where: "com.microsoft.Edge defaults"}
			}
		}
	default:
		paths, _ := filepath.Glob("/etc/opt/edge/policies/managed/*.json")
		for _, p := range paths {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			var m map[string]any
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			if v, ok := m["RemoteDebuggingAllowed"]; ok {
				return debugPolicy{Managed: true, Allowed: policyTruthy(v), Where: p}
			}
		}
	}
	return debugPolicy{}
}

func policyTruthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != "" && x != "0" && !strings.EqualFold(x, "false")
	}
	return true
}

// parseRegDword reads the value from `reg query ... /v RemoteDebuggingAllowed`
// ("    RemoteDebuggingAllowed    REG_DWORD    0x0").
func parseRegDword(s string) (int, bool) {
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !strings.EqualFold(f[0], "RemoteDebuggingAllowed") {
			continue
		}
		raw, base := strings.ToLower(f[len(f)-1]), 10
		if strings.HasPrefix(raw, "0x") {
			raw, base = raw[2:], 16
		}
		if n, err := strconv.ParseInt(raw, base, 64); err == nil {
			return int(n), true
		}
	}
	return 0, false
}
