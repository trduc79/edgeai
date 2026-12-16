//go:build windows

package hub

import (
	"os"
	"syscall"
)

// fileLock holds the orchestrator lock: a file opened with no sharing, so a second open fails
// for as long as this process lives. The OS releases it when the process ends, however it ends,
// so there is never a stale lock to clean up.
type fileLock struct{ h syscall.Handle }

func tryLock(path string) (*fileLock, error) {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return nil, err
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, errLocked
	}
	return &fileLock{h: h}, nil
}

func (l *fileLock) Unlock() {
	if l != nil {
		_ = syscall.CloseHandle(l.h)
	}
}
