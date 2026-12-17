//go:build !windows

package webdriver

import (
	"os"
	"path/filepath"
)

// defaultDownloadsDir is the user's Downloads folder (the one browsers save into by default).
func defaultDownloadsDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads")
}
