//go:build windows

package browser

import (
	"strings"
	"syscall"
	"unsafe"
)

var (
	passkeyUser32                = syscall.NewLazyDLL("user32.dll")
	passkeyKernel32              = syscall.NewLazyDLL("kernel32.dll")
	procEnumWindows              = passkeyUser32.NewProc("EnumWindows")
	procEnumChildWindows         = passkeyUser32.NewProc("EnumChildWindows")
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
	procSetFocus                 = passkeyUser32.NewProc("SetFocus")
	procIsWindowVisible          = passkeyUser32.NewProc("IsWindowVisible")
	procIsWindowEnabled          = passkeyUser32.NewProc("IsWindowEnabled")
)

const (
	swRestore = 9
	asfwAny   = ^uintptr(0)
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

func activatePasskeyWindow(hwnd uintptr) bool {
	iconic, _, _ := procIsIconic.Call(hwnd)
	if iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	}
	currentThread, _, _ := procGetCurrentThreadID.Call()
	foreground, _, _ := procGetForegroundWindow.Call()
	foregroundThread, _, _ := procGetWindowThreadProcessID.Call(foreground, 0)
	targetThread, _, _ := procGetWindowThreadProcessID.Call(hwnd, 0)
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
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)
	actual, _, _ := procGetForegroundWindow.Call()
	return actual == hwnd
}

func passkeyWindow() uintptr {
	var found uintptr
	callback := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if isPasskeyWindow(windowText(hwnd, true), windowText(hwnd, false)) {
			found = hwnd
			return 0
		}
		return 1
	})
	procEnumWindows.Call(callback, 0)
	return found
}

func passkeyInput(hwnd uintptr) uintptr {
	var found uintptr
	callback := syscall.NewCallback(func(child, _ uintptr) uintptr {
		visible, _, _ := procIsWindowVisible.Call(child)
		enabled, _, _ := procIsWindowEnabled.Call(child)
		if visible == 0 || enabled == 0 {
			return 1
		}
		class := strings.ToLower(windowText(child, false))
		if class == "edit" || strings.Contains(class, "richedit") {
			found = child
			return 0
		}
		return 1
	})
	procEnumChildWindows.Call(hwnd, callback, 0)
	return found
}

// BringPasskeyWindow finds a Windows passkey dialog and brings that exact
// dialog forward once, then focuses its editable field when one is exposed.
// It never pins or repeatedly activates its owner and never reads or types text.
func BringPasskeyWindow() bool {
	root := passkeyWindow()
	if root == 0 {
		return false
	}
	if !activatePasskeyWindow(root) {
		return false
	}
	input := passkeyInput(root)
	if input != 0 {
		_, _, _ = procSetFocus.Call(input)
	}
	return true
}
