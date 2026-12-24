package envfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDoesNotOverrideProcess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("# values\nEDGEAI_TEST_ENV=from-file\nEDGEAI_KEEP=changed\nEMPTY=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDGEAI_KEEP", "process")
	t.Setenv("EDGEAI_TEST_ENV", "")
	if err := os.Unsetenv("EDGEAI_TEST_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("EDGEAI_TEST_ENV"); got != "from-file" {
		t.Errorf("EDGEAI_TEST_ENV = %q", got)
	}
	if got := os.Getenv("EDGEAI_KEEP"); got != "process" {
		t.Errorf("EDGEAI_KEEP = %q", got)
	}
}

func TestLoadRejectsMalformedLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("NOT_AN_ASSIGNMENT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Load(path); err == nil {
		t.Fatal("malformed .env line was accepted")
	}
}
