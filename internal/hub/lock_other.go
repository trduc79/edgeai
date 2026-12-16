//go:build !windows

package hub

import (
	"os"
	"syscall"
)

// fileLock holds the orchestrator lock as an flock on a file. The OS drops it when the process
// ends, however it ends, so there is never a stale lock to clean up.
type fileLock struct{ f *os.File }

func tryLock(path string) (*fileLock, error) {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errLocked
	}
	return &fileLock{f: f}, nil
}

func (l *fileLock) Unlock() {
	if l != nil {
		_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		l.f.Close()
	}
}
