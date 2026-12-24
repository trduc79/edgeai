//go:build !windows

package browser

// BringPasskeyWindow finds a Windows passkey dialog and keeps it in front.
func BringPasskeyWindow() bool { return false }
