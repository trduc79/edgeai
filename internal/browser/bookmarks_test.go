package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"edgeai/internal/cdp"
)

const sampleBookmarks = `{
  "checksum": "x",
  "roots": {
    "bookmark_bar": {"type": "folder", "name": "Favorites bar", "children": [
      {"type": "url", "name": "Jira board", "url": "https://example.atlassian.net/jira", "date_added": "13350000000000000"},
      {"type": "folder", "name": "Ops", "children": [
        {"type": "url", "name": "Grafana", "url": "https://grafana.example.com/d/abc"},
        {"type": "url", "name": "Báo cáo ngày", "url": "https://reports.example.com/daily"}
      ]}
    ]},
    "other": {"type": "folder", "name": "Other favorites", "children": [
      {"type": "url", "name": "Grafana staging", "url": "https://grafana-staging.example.com"}
    ]},
    "synced": {"type": "folder", "name": "Mobile favorites", "children": []}
  },
  "version": 1
}`

func writeProfile(t *testing.T) (udd string) {
	t.Helper()
	udd = t.TempDir()
	if err := os.MkdirAll(filepath.Join(udd, "Profile 1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(udd, "Profile 1", "Bookmarks"), []byte(sampleBookmarks), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(udd, "Local State"), []byte(`{"profile":{"last_used":"Profile 1"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return udd
}

func TestReadBookmarks(t *testing.T) {
	udd := writeProfile(t)
	path, err := BookmarksPath(cdp.Options{UserDataDir: udd}, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(udd, "Profile 1", "Bookmarks"); path != want {
		t.Fatalf("path = %q, want %q (last-used profile from Local State)", path, want)
	}
	all, err := ReadBookmarks(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("got %d bookmarks, want 4: %+v", len(all), all)
	}
	if all[1].Folder != "Favorites bar/Ops" || all[1].Title != "Grafana" || all[1].Index != 1 {
		t.Errorf("nested bookmark = %+v", all[1])
	}
	if all[3].Folder != "Other favorites" {
		t.Errorf("other root folder = %q", all[3].Folder)
	}
	if all[0].Added != "2024-01-17" {
		t.Errorf("added = %q", all[0].Added)
	}
}

func TestFilterAndPick(t *testing.T) {
	all, err := ReadBookmarks(filepath.Join(writeProfile(t), "Profile 1", "Bookmarks"))
	if err != nil {
		t.Fatal(err)
	}
	if m := FilterBookmarks(all, "grafana"); len(m) != 2 {
		t.Fatalf("grafana matched %d, want 2", len(m))
	}
	if m := FilterBookmarks(all, "ops grafana"); len(m) != 1 || m[0].Index != 1 {
		t.Fatalf("all words must match: %+v", m)
	}
	if m := FilterBookmarks(all, "bao cao"); len(m) != 1 {
		t.Fatalf("accent-insensitive search failed: %+v", m)
	}
	if bm, err := pickBookmark(all, "Grafana"); err != nil || bm.Index != 1 {
		t.Fatalf("exact title should win among several matches: %+v %v", bm, err)
	}
	if bm, err := pickBookmark(all, "3"); err != nil || bm.Title != "Grafana staging" {
		t.Fatalf("pick by index: %+v %v", bm, err)
	}
	if _, err := pickBookmark(all, "example"); err == nil || !strings.Contains(err.Error(), "open one by index") {
		t.Fatalf("ambiguous pick should list matches, got %v", err)
	}
	if _, err := pickBookmark(all, "9"); err == nil {
		t.Fatal("out-of-range index should fail")
	}
}

func TestBookmarksPathRejectsTraversal(t *testing.T) {
	for _, p := range []string{"..", `..\Other`, "a/b", "C:x"} {
		if _, err := BookmarksPath(cdp.Options{UserDataDir: t.TempDir()}, p); err == nil {
			t.Errorf("profile %q accepted", p)
		}
	}
}
