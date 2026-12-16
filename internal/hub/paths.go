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

// ClonesDir is where profiles cloned by edgeai itself live.
func ClonesDir() string { return filepath.Join(Dir(), "clones") }
