//go:build !windows

package browser

// BringPasskeyWindow is unavailable on non-Windows platforms.
func BringPasskeyWindow() bool { return false }
