//go:build !windows

package hub

import (
	"os"
	"os/exec"
	"syscall"
)

// startDetached launches cmd in its own session so it outlives the terminal.
func startDetached(cmd *exec.Cmd, log *os.File) error {
	cmd.Stdout, cmd.Stderr, cmd.Stdin = log, log, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

func quiet(cmd *exec.Cmd) {}
