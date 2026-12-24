package cyberark

import "strings"

func isPasskeyWindow(title, class string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	class = strings.ToLower(strings.TrimSpace(class))
	switch {
	case strings.Contains(class, "credential dialog"), strings.Contains(class, "credentialuibroker"):
		return true
	case strings.Contains(title, "passkey"), strings.Contains(title, "security key"),
		strings.Contains(title, "use your security key"), strings.Contains(title, "windows hello"):
		return true
	default:
		return false
	}
}
