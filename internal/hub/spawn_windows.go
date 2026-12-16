//go:build windows

package hub

import (
	"os"
	"os/exec"
	"syscall"
)

const (
	detachedProcess        = 0x00000008
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
	createNoWindow         = 0x08000000
)

// startDetached launches cmd so it outlives the calling console. It first tries
// to break away from the caller's job object (some terminals kill their whole
// job on exit) and falls back when the job does not allow breakaway.
func startDetached(cmd *exec.Cmd, log *os.File) error {
	cmd.Stdout, cmd.Stderr, cmd.Stdin = log, log, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow | createBreakawayFromJob}
	if err := cmd.Start(); err == nil {
		return nil
	}
	retry := exec.Command(cmd.Path, cmd.Args[1:]...)
	retry.Env, retry.Dir = cmd.Env, cmd.Dir
	retry.Stdout, retry.Stderr = log, log
	retry.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow}
	*cmd = *retry
	return cmd.Start()
}

// quiet keeps a helper process (powershell, robocopy) from flashing a console window.
func quiet(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
