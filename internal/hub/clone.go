package hub

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/cdp"
)

// Excluded from a copy: caches Edge rebuilds, and files that are locked or machine-bound.
var cloneSkipDirs = []string{"Cache", "Code Cache", "GPUCache", "DawnCache", "DawnGraphiteCache", "DawnWebGPUCache",
	"GrShaderCache", "ShaderCache", `Service Worker\CacheStorage`, `Service Worker\ScriptCache`,
	"Crashpad", "BrowserMetrics", "optimization_guide_model_store"}

// needsClone is returned when a clone's folder does not exist yet and nobody said to create it.
var errNoCloneYet = errors.New("this clone has not been created yet")

func debugPortAnswers(port int) bool {
	if port <= 0 {
		return false
	}
	cl := http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// runningPort finds the debug port of an Edge already running on the clone's folder.
func runningPort(s Spec) int {
	if debugPortAnswers(s.Port) {
		return s.Port
	}
	if p, _, err := cdp.ReadActivePort(s.UserDataDir); err == nil && debugPortAnswers(p) {
		return p
	}
	if p := portFromProcesses(s.UserDataDir); p > 0 && debugPortAnswers(p) {
		return p
	}
	return 0
}

var portFlag = regexp.MustCompile(`--remote-debugging-port=(\d+)`)

// portFromProcesses reads the command lines of the running msedge processes (Windows) for one that
// was started on this user-data-dir with a debug port, e.g. by Start-EdgeClone.ps1.
func portFromProcesses(udd string) int {
	if runtime.GOOS != "windows" || udd == "" {
		return 0
	}
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
		`Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | ForEach-Object { $_.CommandLine }`)
	quiet(cmd)
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	want := strings.ToLower(filepath.Clean(udd))
	for _, line := range strings.Split(string(out), "\n") {
		l := strings.ToLower(strings.ReplaceAll(line, `"`, ""))
		if !strings.Contains(l, want) {
			continue
		}
		if m := portFlag.FindStringSubmatch(line); m != nil {
			p, _ := strconv.Atoi(m[1])
			return p
		}
	}
	return 0
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func edgeExe(channel string) (string, error) {
	folder := map[string]string{"": "Edge", "stable": "Edge", "beta": "Edge Beta", "dev": "Edge Dev", "canary": "Edge SxS"}[channel]
	if folder == "" {
		return "", fmt.Errorf("unknown channel %q", channel)
	}
	var cands []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
			if root != "" {
				cands = append(cands, filepath.Join(root, "Microsoft", folder, "Application", "msedge.exe"))
			}
		}
	case "darwin":
		cands = []string{"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
	default:
		cands = []string{"/usr/bin/microsoft-edge", "/usr/bin/microsoft-edge-stable"}
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("msedge not found for channel %q", channel)
}

// startClone makes sure the clone's Edge is running and returns the spec with its debug port.
// create allows making the copy when the folder is missing (it takes minutes: it is a decision for
// the user, so the caller only sets it after being told so).
func startClone(s Spec, create bool, logf func(string, ...any)) (Spec, error) {
	if s.UserDataDir == "" {
		s.UserDataDir = filepath.Join(ProfilesDir(), safeName(s.Name))
	}
	if s.ProfileName == "" {
		s.ProfileName = lastUsedProfile(s.UserDataDir)
	}
	if p := runningPort(s); p > 0 {
		s.Port = p
		logf("clone %s already running on port %d", s.Name, p)
		return s, nil
	}
	if _, err := os.Stat(filepath.Join(s.UserDataDir, s.ProfileName)); err != nil {
		if !create {
			return s, errNoCloneYet
		}
		if err := copyProfile(s, logf); err != nil {
			return s, err
		}
	}
	exe, err := edgeExe(s.Channel)
	if err != nil {
		return s, err
	}
	port := s.Port
	if port <= 0 || !portFree(port) {
		if port, err = freePort(); err != nil {
			return s, err
		}
	}
	args := []string{
		"--user-data-dir=" + s.UserDataDir,
		"--profile-directory=" + s.ProfileName,
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-allow-origins=*", // edgeai's client sends no Origin; the port is loopback-only
		"--no-first-run", "--no-default-browser-check",
		// keep pages live while the window is in the background or covered (Teams stops rendering otherwise)
		"--disable-backgrounding-occluded-windows", "--disable-renderer-backgrounding", "--disable-background-timer-throttling",
		"--disable-features=CalculateNativeWinOcclusion",
	}
	logf("starting clone %s: %s %s", s.Name, exe, strings.Join(args, " "))
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return s, err
	}
	go func() { _ = cmd.Wait() }()
	for i := 0; i < 120; i++ {
		if debugPortAnswers(port) {
			s.Port = port
			return s, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return s, fmt.Errorf("Edge started on %s but its debug port %d never answered. If this folder is already open in a normal Edge window "+
		"(without a debug port), close that window and try again; check also that policy RemoteDebuggingAllowed is not disabled", s.UserDataDir, port)
}

func portFree(p int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func safeName(n string) string {
	n = unsafeName.ReplaceAllString(n, "_")
	if n == "" {
		return "clone"
	}
	return n
}

// copyProfile copies the user's Edge profile s.ProfileName into the clone's folder, once. Saved
// passwords and cookies may not decrypt in the copy (it gets its own key), so the user signs in
// again there once; those sign-ins then stay in the clone.
func copyProfile(s Spec, logf func(string, ...any)) error {
	if runtime.GOOS != "windows" {
		return errors.New("cloning is implemented for Windows only; copy the profile folder yourself and open it as a clone")
	}
	src, err := cdp.DefaultUserDataDir(s.Channel)
	if err != nil {
		return err
	}
	srcProfile := filepath.Join(src, s.ProfileName)
	if _, err := os.Stat(srcProfile); err != nil {
		return fmt.Errorf("profile %q not found in %s", s.ProfileName, src)
	}
	dst := filepath.Join(s.UserDataDir, s.ProfileName)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	if b, err := os.ReadFile(filepath.Join(src, "Local State")); err == nil {
		_ = os.WriteFile(filepath.Join(s.UserDataDir, "Local State"), b, 0o600)
	}
	args := []string{srcProfile, dst, "/MIR", "/R:0", "/W:0", "/NFL", "/NDL", "/NJH", "/NP", "/XD"}
	for _, d := range cloneSkipDirs {
		args = append(args, filepath.Join(srcProfile, d))
	}
	args = append(args, "/XF", "LOCK", "lockfile", "SingletonLock")
	logf("copying profile %s -> %s (this can take minutes)", srcProfile, dst)
	cmd := exec.Command("robocopy", args...)
	quiet(cmd)
	err = cmd.Run()
	// robocopy exits with a bitmask: below 8 is success, 8 = some files skipped (locked while Edge runs;
	// the clone is partial, which is fine), 16 = fatal.
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() >= 16 {
		return fmt.Errorf("robocopy failed (exit %d)", ee.ExitCode())
	} else if err != nil && !errors.As(err, &ee) {
		return err
	}
	return nil
}
