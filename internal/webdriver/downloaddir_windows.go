//go:build windows

package webdriver

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// defaultDownloadsDir is the Downloads folder of the user, the one Edge saves into by default. Windows
// reports it as the Downloads known folder (it can be moved away from %USERPROFILE%\Downloads).
func defaultDownloadsDir() string {
	fallback := func() string {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, "Downloads")
	}
	shell32 := syscall.NewLazyDLL("shell32.dll")
	ole32 := syscall.NewLazyDLL("ole32.dll")
	getPath := shell32.NewProc("SHGetKnownFolderPath")
	freeMem := ole32.NewProc("CoTaskMemFree")
	if getPath.Find() != nil || freeMem.Find() != nil {
		return fallback()
	}
	// FOLDERID_Downloads {374DE290-123F-4565-9164-39C4925E467B}
	id := syscall.GUID{Data1: 0x374DE290, Data2: 0x123F, Data3: 0x4565, Data4: [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B}}
	var p *uint16
	hr, _, _ := getPath.Call(uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&p)))
	if hr != 0 || p == nil {
		return fallback()
	}
	defer freeMem.Call(uintptr(unsafe.Pointer(p)))
	n := 0
	for ptr := unsafe.Pointer(p); *(*uint16)(unsafe.Add(ptr, n*2)) != 0; n++ {
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}
