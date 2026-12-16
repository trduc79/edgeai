package hub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/cdp"
)

// MoveStep is one clone folder of a migration.
type MoveStep struct {
	Name     string `json:"name"`
	From     string `json:"from"`
	To       string `json:"to"`
	Running  bool   `json:"running"`  // an Edge is using it and will be closed first
	Skipped  string `json:"skipped,omitempty"`
	Moved    bool   `json:"moved,omitempty"`
	Closed   bool   `json:"closed,omitempty"`
}

type edgeProc struct {
	PID  int
	Cmd  string
	Main bool // not a renderer/utility child
}

// edgeProcesses lists the running msedge processes with their command lines (Windows).
func edgeProcesses() []edgeProc {
	if runtime.GOOS != "windows" {
		return nil
	}
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
		`Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | ForEach-Object { "$($_.ProcessId)`+"\t"+`$($_.CommandLine)" }`)
	quiet(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var list []edgeProc
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n") {
		pid, cl, ok := strings.Cut(line, "\t")
		n, err := strconv.Atoi(strings.TrimSpace(pid))
		if !ok || err != nil {
			continue
		}
		list = append(list, edgeProc{PID: n, Cmd: cl, Main: !strings.Contains(cl, "--type=")})
	}
	return list
}

// userDataDirOf is the --user-data-dir value of a command line ("" when it has none). The flag is
// written three ways: --user-data-dir="C:\a b", "--user-data-dir=C:\a b" (the whole argument quoted)
// and --user-data-dir=C:\ab.
func userDataDirOf(cmdline string) string {
	const flag = "--user-data-dir="
	i := strings.Index(cmdline, flag)
	if i < 0 {
		return ""
	}
	rest := cmdline[i+len(flag):]
	switch {
	case strings.HasPrefix(rest, `"`):
		rest = rest[1:]
		if j := strings.Index(rest, `"`); j >= 0 {
			return rest[:j]
		}
		return rest
	case i > 0 && cmdline[i-1] == '"': // the whole argument is quoted
		if j := strings.Index(rest, `"`); j >= 0 {
			return rest[:j]
		}
		return rest
	}
	if j := strings.IndexAny(rest, " \t"); j >= 0 {
		return rest[:j]
	}
	return rest
}

func sameDir(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(filepath.Clean(a), `\/`), strings.TrimRight(filepath.Clean(b), `\/`))
}

// procsUsing returns the Edge processes started on exactly this user-data-dir (so "User" is not
// confused with "User Data").
func procsUsing(dir string) []edgeProc {
	var out []edgeProc
	for _, p := range edgeProcesses() {
		if d := userDataDirOf(p.Cmd); d != "" && sameDir(d, dir) {
			out = append(out, p)
		}
	}
	return out
}

// closeClone closes the Edge that runs on dir and waits until none of its processes is left. It asks
// politely (the browser's own close, which saves the profile), never kills.
func closeClone(dir string, logf func(string, ...any)) error {
	procs := procsUsing(dir)
	if len(procs) == 0 {
		return nil
	}
	closed := false
	if port := runningPort(Spec{UserDataDir: dir}); port > 0 {
		if ws, _, err := cdp.Resolve(cdp.Options{Endpoint: fmt.Sprintf("http://127.0.0.1:%d", port)}); err == nil {
			if c, err := cdp.Dial(ws, 10*time.Second); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = c.Call(ctx, "", "Browser.close", nil, nil)
				cancel()
				_ = c.Close()
				closed = true
			}
		}
	}
	if !closed { // no debug port: ask the windows of the main process to close, without /F
		for _, p := range procs {
			if p.Main {
				cmd := exec.Command("taskkill", "/PID", strconv.Itoa(p.PID))
				quiet(cmd)
				_ = cmd.Run()
			}
		}
	}
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if len(procsUsing(dir)) == 0 {
			time.Sleep(time.Second) // let it release its files
			return nil
		}
	}
	return fmt.Errorf("Edge is still running on %s after 60s (close it by hand, then run the migration again)", dir)
}

// PlanProfileMigration lists what MigrateProfiles would do.
func PlanProfileMigration() ([]MoveStep, error) {
	root := legacyProfilesDir()
	if root == "" {
		return nil, nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, nil // no old folder: nothing to do
	}
	var steps []MoveStep
	for _, e := range ents {
		from := filepath.Join(root, e.Name())
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(from, "Local State")); err != nil {
			steps = append(steps, MoveStep{Name: e.Name(), From: from, Skipped: "not a browser data folder (no Local State)"})
			continue
		}
		st := MoveStep{Name: e.Name(), From: from, To: filepath.Join(ProfilesDir(), e.Name()), Running: len(procsUsing(from)) > 0}
		if _, err := os.Stat(st.To); err == nil {
			st.Skipped = "the target already exists"
		}
		steps = append(steps, st)
	}
	return steps, nil
}

// MigrateProfiles closes the Edge of each old clone, moves the folder to ~/.edgeai/profiles and
// points the registry at the new place. It stops at the first failure and leaves the rest where
// they are; a folder that was moved stays moved.
func MigrateProfiles(logf func(string, ...any)) ([]MoveStep, error) {
	steps, err := PlanProfileMigration()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(ProfilesDir(), 0o700); err != nil {
		return steps, err
	}
	var reg registry
	for i := range steps {
		s := &steps[i]
		if s.Skipped != "" {
			continue
		}
		if s.Running {
			logf("closing the Edge that uses %s", s.From)
			if err := closeClone(s.From, logf); err != nil {
				return steps, errors.New(s.Name + ": " + err.Error())
			}
			s.Closed = true
		}
		logf("moving %s -> %s", s.From, s.To)
		if err := os.Rename(s.From, s.To); err != nil {
			return steps, fmt.Errorf("%s: move failed (%w); nothing was copied or deleted", s.Name, err)
		}
		s.Moved = true
	}
	reg.Rebase(legacyProfilesDir(), ProfilesDir())
	if root := legacyProfilesDir(); root != "" {
		_ = os.Remove(root) // only succeeds when it is empty
	}
	return steps, nil
}
