package hub

import (
	"os"
	"path/filepath"
)

// Dir is the folder every edgeai of this user shares: ~/.edgeai. EDGEAI_STATE_DIR overrides it
// (tests, or a machine where the home folder is not writable).
func Dir() string {
	if d := os.Getenv("EDGEAI_STATE_DIR"); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".edgeai")
	}
	return filepath.Join(os.TempDir(), "edgeai")
}

func lockPath() string     { return filepath.Join(Dir(), "orchestrator.lock") }
func statePath() string    { return filepath.Join(Dir(), "orchestrator.json") }
func registryPath() string { return filepath.Join(Dir(), "profiles.json") }

// LogPath is the orchestrator's log when a CLI call started it in the background.
func LogPath() string { return filepath.Join(Dir(), "orchestrator.log") }

// ProfilesDir is where every cloned profile lives: ~/.edgeai/profiles/<name>. Each folder is the
// user-data-dir of one clone.
func ProfilesDir() string { return filepath.Join(Dir(), "profiles") }

// TemplatesDir is where portable, secret-free profile templates live:
// ~/.edgeai/templates/<name>. An instance lives under ProfilesDir().
func TemplatesDir() string { return filepath.Join(Dir(), "templates") }

// legacyProfilesDir is where clones lived before: %LOCALAPPDATA%\EdgeAIControl (made by Start-EdgeClone.ps1).
func legacyProfilesDir() string {
	if os.Getenv("EDGEAI_STATE_DIR") != "" { // tests and relocated state: no machine-wide legacy folder
		return ""
	}
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "EdgeAIControl")
	}
	return ""
}
