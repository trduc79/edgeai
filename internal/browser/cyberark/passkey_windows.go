//go:build windows

package cyberark

import (
	"syscall"
	"unsafe"
)

var (
	passkeyUser32                = syscall.NewLazyDLL("user32.dll")
	passkeyKernel32              = syscall.NewLazyDLL("kernel32.dll")
	procEnumWindows              = passkeyUser32.NewProc("EnumWindows")
	procIsWindowVisible          = passkeyUser32.NewProc("IsWindowVisible")
	procGetWindowTextW           = passkeyUser32.NewProc("GetWindowTextW")
	procGetClassNameW            = passkeyUser32.NewProc("GetClassNameW")
	procGetWindowThreadProcessID = passkeyUser32.NewProc("GetWindowThreadProcessId")
	procGetCurrentThreadID       = passkeyKernel32.NewProc("GetCurrentThreadId")
	procAttachThreadInput        = passkeyUser32.NewProc("AttachThreadInput")
	procAllowSetForegroundWindow = passkeyUser32.NewProc("AllowSetForegroundWindow")
	procShowWindow               = passkeyUser32.NewProc("ShowWindow")
	procIsIconic                 = passkeyUser32.NewProc("IsIconic")
	procBringWindowToTop         = passkeyUser32.NewProc("BringWindowToTop")
	procSetForegroundWindow      = passkeyUser32.NewProc("SetForegroundWindow")
	procGetForegroundWindow      = passkeyUser32.NewProc("GetForegroundWindow")
	procGetRootOwner             = passkeyUser32.NewProc("GetAncestor")
)

const (
	gaRootOwner = 3
	swRestore   = 9
	asfwAny     = ^uintptr(0)
)

func windowText(hwnd uintptr, text bool) string {
	buf := make([]uint16, 256)
	proc := procGetClassNameW
	if text {
		proc = procGetWindowTextW
	}
	n, _, _ := proc.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func passkeyRoot(hwnd uintptr) uintptr {
	root, _, _ := procGetRootOwner.Call(hwnd, gaRootOwner)
	if root == 0 {
		return hwnd
	}
	return root
}

func activatePasskeyWindow(hwnd uintptr) bool {
	root := passkeyRoot(hwnd)
	iconic, _, _ := procIsIconic.Call(root)
	if iconic != 0 {
		procShowWindow.Call(root, swRestore)
	}
	currentThread, _, _ := procGetCurrentThreadID.Call()
	foreground, _, _ := procGetForegroundWindow.Call()
	foregroundThread, _, _ := procGetWindowThreadProcessID.Call(foreground, 0)
	targetThread, _, _ := procGetWindowThreadProcessID.Call(root, 0)
	attachedForeground, attachedTarget := false, false
	if foregroundThread != 0 && foregroundThread != currentThread {
		ok, _, _ := procAttachThreadInput.Call(currentThread, foregroundThread, 1)
		attachedForeground = ok != 0
	}
	if targetThread != 0 && targetThread != currentThread && targetThread != foregroundThread {
		ok, _, _ := procAttachThreadInput.Call(currentThread, targetThread, 1)
		attachedTarget = ok != 0
	}
	defer func() {
		if attachedTarget {
			procAttachThreadInput.Call(currentThread, targetThread, 0)
		}
		if attachedForeground {
			procAttachThreadInput.Call(currentThread, foregroundThread, 0)
		}
	}()
	procAllowSetForegroundWindow.Call(asfwAny)
	procBringWindowToTop.Call(root)
	procSetForegroundWindow.Call(root)
	actual, _, _ := procGetForegroundWindow.Call()
	return passkeyRoot(actual) == root
}

func bringPasskeyWindow() bool {
	var found uintptr
	callback := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		visible, _, _ := procIsWindowVisible.Call(hwnd)
		if visible == 0 {
			return 1
		}
		title := windowText(hwnd, true)
		class := windowText(hwnd, false)
		if isPasskeyWindow(title, class) {
			found = passkeyRoot(hwnd)
			return 0
		}
		return 1
	})
	procEnumWindows.Call(callback, 0)
	return found != 0 && activatePasskeyWindow(found)
}
