package downloads

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompileMatch(t *testing.T) {
	match, err := compile(Match{Extensions: []string{"rdp"}, Patterns: []string{`^vanaly-`}})
	if err != nil {
		t.Fatal(err)
	}
	if !match("vanaly-easp02, PSM Address.123.rdp") {
		t.Fatal("allowed download rejected")
	}
	if match("other.rdp") || match("vanaly-easp02.exe") {
		t.Fatal("selector fields must be combined with AND")
	}
}

func TestSavedChecksExactNonzeroFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EDGEAI_DOWNLOAD_DIR", dir)
	name := "vanaly-easp02.rdp"
	ok, err := saved(name)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("missing file reported saved")
	}
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := saved(name); err != nil || ok {
		t.Fatalf("empty file = %v, %v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("rdp"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := saved(name); err != nil || !ok {
		t.Fatalf("saved file = %v, %v", ok, err)
	}
}

func TestDisplayPathUsesHomeTilde(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "Downloads", "session.rdp")
	if got := displayPath(path); got != filepath.Join("~", "Downloads", "session.rdp") {
		t.Fatalf("displayPath = %q", got)
	}
}

func TestSavedPathRequiresNonzeroFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOUI_EDGE_DOWNLOAD_DIR", dir)
	name := "session.rdp"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := savedPath(name); got != "" {
		t.Fatalf("empty savedPath = %q", got)
	}
	if err := os.WriteFile(path, []byte("rdp"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := savedPath(name); got == "" {
		t.Fatal("nonempty savedPath is empty")
	}
}

func TestBaselineOnlyTracksBlockedItems(t *testing.T) {
	items := []Item{
		{Name: "old.rdp could harm your device", Warning: true},
		{Name: "done.rdp"},
	}
	before := baseline(items)
	if len(before) != 1 || !before["old.rdp"] {
		t.Fatalf("baseline = %+v", before)
	}
}
