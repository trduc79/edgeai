package profile

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// All fixtures are fake: no real account, token, machine or company data.

const fakeJWT = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJmYWtlIn0.c2lnbmF0dXJlLWZha2UtZmFrZQ"

func writeFile(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeSource builds a user-data-dir that looks like a real Edge profile,
// seeded with secret canaries that must never reach a template.
func fakeSource(t *testing.T) string {
	t.Helper()
	udd := filepath.Join(t.TempDir(), "User Data")
	writeFile(t, filepath.Join(udd, "Local State"), []byte(`{
  "os_crypt": {"encrypted_key": "RFBBUElDANARY-CANARY-KEY"},
  "profile": {"last_used": "Profile 3", "info_cache": {"Profile 3": {"name": "Work", "user_name": "someone@example.test"}}},
  "user_experience_metrics": {"client_id2": "CANARY-METRICS-ID"}
}`))
	p := filepath.Join(udd, "Profile 3")
	writeFile(t, filepath.Join(p, "Preferences"), []byte(`{
  "browser": {"show_home_button": true, "window_placement": {"left": 10}},
  "homepage": "https://intranet.example.test/home?access_token=CANARYTOKEN",
  "homepage_is_newtabpage": false,
  "session": {"restore_on_startup": 1, "startup_urls": ["https://example.test/start"]},
  "intl": {"accept_languages": "en-US,vi"},
  "download": {"default_directory": "C:\\Users\\someone\\Downloads", "prompt_for_download": true},
  "account_info": [{"email": "someone@example.test", "gaia": "CANARY-ACCOUNT"}],
  "media": {"default_audio_capture_device": "CANARY-DEVICE-ID"},
  "protection": {"macs": {"homepage": "CANARY-MAC"}},
  "profile": {
    "avatar_index": 5,
    "content_settings": {"exceptions": {
      "notifications": {"https://chat.example.test:443,*": {"setting": 1, "last_modified": "13300000000000000"}},
      "file_system_last_picked_directory": {"https://x.example.test:443,*": {"setting": {"path": "C:\\Users\\someone\\Documents"}}}
    }}
  },
  "extensions": {"settings": {"abcdefghijklmnopabcdefghijklmnop": {"path": "C:\\dev\\ext"}}, "pinned_extensions": ["abcdefghijklmnopabcdefghijklmnop"]},
  "webkit": {"webprefs": {"default_font_size": 16}}
}`))
	writeFile(t, filepath.Join(p, "Bookmarks"), []byte(`{
  "checksum": "0123456789abcdef",
  "version": 1,
  "roots": {
    "bookmark_bar": {"type": "folder", "name": "Favorites bar", "id": "1", "guid": "g1", "date_added": "1", "date_modified": "1",
      "children": [
        {"type": "url", "name": "Admin console", "url": "https://console.example.test/admin/users/", "id": "4", "guid": "g4", "date_added": "1"},
        {"type": "url", "name": "Signed link", "url": "https://files.example.test/a.pdf?sv=2024&sig=CANARYSIG&keep=1", "id": "5", "guid": "g5", "date_added": "1"},
        {"type": "url", "name": "Login", "url": "https://login.microsoftonline.com/common/oauth2?code=CANARYCODE", "id": "6", "guid": "g6", "date_added": "1"},
        {"type": "folder", "name": "Empty", "id": "7", "guid": "g7", "date_added": "1", "date_modified": "1", "children": []}
      ]},
    "other": {"type": "folder", "name": "Other favorites", "id": "2", "guid": "g2", "date_added": "1", "date_modified": "1", "children": []},
    "synced": {"type": "folder", "name": "Mobile favorites", "id": "3", "guid": "g3", "date_added": "1", "date_modified": "1", "children": []}
  },
  "sync_metadata": "CANARY-SYNC"
}`))
	// Secret stores and site storage: none of these may be copied.
	writeFile(t, filepath.Join(p, "Network", "Cookies"), []byte("SQLite format 3\x00CANARY-COOKIE"))
	writeFile(t, filepath.Join(p, "Login Data"), []byte("SQLite format 3\x00CANARY-PASSWORD"))
	writeFile(t, filepath.Join(p, "Web Data"), []byte("SQLite format 3\x00CANARY-CARD"))
	writeFile(t, filepath.Join(p, "Local Storage", "leveldb", "000003.log"), []byte("msal.token "+fakeJWT))
	writeFile(t, filepath.Join(p, "IndexedDB", "x", "1.log"), []byte("CANARY-IDB"))
	writeFile(t, filepath.Join(p, "Local Extension Settings", "abcdefghijklmnopabcdefghijklmnop", "000003.log"), []byte("CANARY-EXTDATA"))
	writeFile(t, filepath.Join(p, "Extensions", "abcdefghijklmnopabcdefghijklmnop", "1.2.0_0", "manifest.json"), []byte(`{"name":"x","version":"1.2.0"}`))
	writeFile(t, filepath.Join(p, "History"), []byte("SQLite format 3\x00https://example.test/page"))
	return udd
}

func lintEnv(t *testing.T) {
	// A user name that is also a common URL word must not fail the lint.
	t.Setenv("USERNAME", "admin")
	t.Setenv("USER", "admin")
}

func extractFake(t *testing.T, history bool) (string, *ExtractResult) {
	t.Helper()
	lintEnv(t)
	dest := filepath.Join(t.TempDir(), "tpl")
	res, err := Extract(ExtractOptions{Source: fakeSource(t), Name: "work", Dest: dest, WithHistory: history})
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	return dest, res
}

func treeBytes(t *testing.T, root string) []byte {
	t.Helper()
	var all bytes.Buffer
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		all.WriteString(p + "\n")
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			all.Write(b)
		}
		return nil
	})
	return all.Bytes()
}

func TestExtractCarriesNoSecrets(t *testing.T) {
	dest, _ := extractFake(t, false)
	all := treeBytes(t, dest)
	for _, canary := range []string{"CANARY", "os_crypt", "someone@example.test", fakeJWT, "Cookies", "Login Data",
		"Web Data", "Local Storage", "IndexedDB", "Local Extension Settings", `C:\\Users`, "Profile 3/"} {
		if bytes.Contains(all, []byte(canary)) {
			t.Errorf("template contains %q", canary)
		}
	}
}

func readJSON(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPreferencesNestedAllowList(t *testing.T) {
	dest, _ := extractFake(t, false)
	prefs := readJSON(t, filepath.Join(dest, "Default", "Preferences"))
	browser, _ := prefs["browser"].(map[string]any)
	if browser["show_home_button"] != true {
		t.Errorf("browser.show_home_button not kept: %v", prefs)
	}
	if _, ok := browser["window_placement"]; ok {
		t.Error("browser.window_placement kept (not allow-listed)")
	}
	if s, _ := prefs["session"].(map[string]any); s == nil || s["startup_urls"] == nil {
		t.Errorf("session.startup_urls not kept: %v", prefs)
	}
	if il, _ := prefs["intl"].(map[string]any); il == nil || il["accept_languages"] != "en-US,vi" {
		t.Errorf("intl.accept_languages not kept")
	}
	if d, _ := prefs["download"].(map[string]any); d == nil || d["prompt_for_download"] != true || d["default_directory"] != nil {
		t.Errorf("download prefs wrong: %v", d)
	}
	if h, _ := prefs["homepage"].(string); strings.Contains(h, "access_token") || h == "" {
		t.Errorf("homepage not scrubbed or dropped: %q", h)
	}
	ex := prefs["profile"].(map[string]any)["content_settings"].(map[string]any)["exceptions"].(map[string]any)
	if _, ok := ex["notifications"].(map[string]any)["https://chat.example.test:443,*"]; !ok {
		t.Error("notification permission not kept")
	}
	if fs, ok := ex["file_system_last_picked_directory"].(map[string]any); ok && len(fs) > 0 {
		t.Error("path-bearing content setting kept")
	}
	for _, k := range []string{"account_info", "media", "protection"} {
		if _, ok := prefs[k]; ok {
			t.Errorf("%s kept", k)
		}
	}
	if e, _ := prefs["extensions"].(map[string]any); e == nil || e["pinned_extensions"] == nil || e["settings"] != nil {
		t.Errorf("extensions prefs wrong: %v", e)
	}
}

func TestBookmarksStayLoadable(t *testing.T) {
	dest, res := extractFake(t, false)
	bm := readJSON(t, filepath.Join(dest, "Default", "Bookmarks"))
	if _, ok := bm["checksum"]; ok {
		t.Error("checksum kept")
	}
	roots := bm["roots"].(map[string]any)
	for _, r := range []string{"bookmark_bar", "other", "synced"} {
		n, ok := roots[r].(map[string]any)
		if !ok {
			t.Fatalf("root %s missing", r)
		}
		if _, ok := n["children"].([]any); !ok {
			t.Errorf("root %s has no children list (Edge refuses such a file)", r)
		}
	}
	kids := roots["bookmark_bar"].(map[string]any)["children"].([]any)
	var urls []string
	for _, k := range kids {
		m := k.(map[string]any)
		if m["type"] == "folder" {
			if _, ok := m["children"].([]any); !ok {
				t.Error("empty folder lost its children list")
			}
			continue
		}
		urls = append(urls, m["url"].(string))
	}
	joined := strings.Join(urls, " ")
	if !strings.Contains(joined, "console.example.test/admin/users/") {
		t.Errorf("ordinary bookmark lost: %s", joined)
	}
	if strings.Contains(joined, "sig=") || strings.Contains(joined, "login.microsoftonline.com") || !strings.Contains(joined, "keep=1") {
		t.Errorf("scrub wrong: %s", joined)
	}
	if res.Template.Scrubbed.Bookmarks != 2 {
		t.Errorf("scrubbed bookmarks = %d, want 2", res.Template.Scrubbed.Bookmarks)
	}
}

func TestDeterministicTemplateID(t *testing.T) {
	lintEnv(t)
	src := fakeSource(t)
	a := filepath.Join(t.TempDir(), "a")
	b := filepath.Join(t.TempDir(), "b")
	ra, err := Extract(ExtractOptions{Source: src, Name: "x", Dest: a})
	if err != nil {
		t.Fatal(err)
	}
	// Same content and creation time must give the same id.
	tb, err := ReadTemplate(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyTree(b, a); err != nil {
		t.Fatal(err)
	}
	if err := FinalizeTemplate(b, &tb, mustTime(t, tb.Created)); err != nil {
		t.Fatal(err)
	}
	if tb.TemplateID != ra.Template.TemplateID {
		t.Errorf("ids differ: %s vs %s", tb.TemplateID, ra.Template.TemplateID)
	}
}

func TestExtractRefusesNonEmptyDest(t *testing.T) {
	lintEnv(t)
	dest := filepath.Join(t.TempDir(), "tpl")
	writeFile(t, filepath.Join(dest, "Default", "Stale"), []byte("x"))
	if _, err := Extract(ExtractOptions{Source: fakeSource(t), Name: "x", Dest: dest}); err == nil {
		t.Error("extract into a non-empty folder was accepted")
	}
}

func TestHistoryLayer(t *testing.T) {
	dest, res := extractFake(t, true)
	if !res.Template.HasLayer(LayerHistory) {
		t.Fatal("history layer missing")
	}
	if _, err := os.Stat(filepath.Join(dest, "Default", "History")); err != nil {
		t.Error("History not copied")
	}
}

func TestLintNoFalsePositivesOnURLs(t *testing.T) {
	o := LintOptions{UserName: "admin", MachineName: "build", HomeDir: `C:\Users\admin`}
	for _, s := range []string{
		"https://console.example.test/admin/users/",
		"https://example.test/home/feed",
		"https://example.test/var/opt/etc/",
		"https://medium.example.test/@writer.name/post",
		"rebuild the build",
	} {
		if got := checkString(s, o); len(got) > 0 {
			t.Errorf("%q flagged: %v", s, got)
		}
	}
	for _, s := range []string{
		`C:\Users\admin\Downloads`, "/home/admin/x", "/Users/admin", "someone@example.test", fakeJWT,
		"https://x.example.test/?access_token=1", "S-1-5-21-1-2-3-1001",
	} {
		if got := checkString(s, o); len(got) == 0 {
			t.Errorf("%q not flagged", s)
		}
	}
}

func TestLintBlocksSecretFiles(t *testing.T) {
	dest, res := extractFake(t, false)
	writeFile(t, filepath.Join(dest, "Default", "Network", "Cookies"), []byte("SQLite format 3\x00x"))
	writeFile(t, filepath.Join(dest, "Default", "Preferences"), []byte(`{"homepage":"`+fakeJWT+`"}`))
	f, err := Lint(dest, LintOptions{Layers: res.Template.Layers})
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, x := range f {
		rules = append(rules, x.Rule)
		if strings.Contains(x.String(), fakeJWT) {
			t.Error("finding prints the secret value")
		}
	}
	got := strings.Join(rules, ",")
	if !strings.Contains(got, "allow-list") || !strings.Contains(got, "credentials") {
		t.Errorf("findings = %v", f)
	}
}

func TestPBKDF2Vector(t *testing.T) {
	// PBKDF2-HMAC-SHA256, P="password", S="salt", c=1, dkLen=32.
	got := hex.EncodeToString(PBKDF2([]byte("password"), []byte("salt"), 1, 32))
	want := "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"
	if got != want {
		t.Errorf("PBKDF2 = %s", got)
	}
}

func testKey(t *testing.T, b byte) *Key {
	k, err := keyFromBytes(bytes.Repeat([]byte{b}, 32), "test")
	if err != nil {
		t.Fatal(err)
	}
	return &k
}

func TestPackRoundTripAndInstantiate(t *testing.T) {
	dest, res := extractFake(t, true)
	pkg := filepath.Join(t.TempDir(), "work.edgeprofile")
	if _, err := Pack(dest, pkg, PackOptions{Key: testKey(t, 1)}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "templates", "work")
	tpl, err := Unpack(pkg, out, UnpackOptions{Key: testKey(t, 1)})
	if err != nil {
		t.Fatal(err)
	}
	if tpl.TemplateID != res.Template.TemplateID {
		t.Errorf("id changed: %s", tpl.TemplateID)
	}
	inst := filepath.Join(t.TempDir(), "profiles", "work")
	// A target where Edge already made its own Local State and key.
	writeFile(t, filepath.Join(inst, "Local State"), []byte(`{"os_crypt":{"encrypted_key":"TARGET-NATIVE"},"profile":{"last_used":"Default"}}`))
	if _, err := Instantiate(out, inst, InstantiateOptions{Name: "work", Merge: true}); err != nil {
		t.Fatal(err)
	}
	ls := readJSON(t, filepath.Join(inst, "Local State"))
	if ls["os_crypt"].(map[string]any)["encrypted_key"] != "TARGET-NATIVE" {
		t.Error("target-native key replaced")
	}
	if _, err := os.Stat(filepath.Join(inst, "Default", "Bookmarks")); err != nil {
		t.Error("bookmarks not instantiated")
	}
	changes, err := Doctor(inst)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Errorf("doctor on an untouched instance: %v", changes)
	}
}

func TestUnpackRejects(t *testing.T) {
	dest, _ := extractFake(t, false)
	dir := t.TempDir()
	pkg := filepath.Join(dir, "p.edgeprofile")
	if _, err := Pack(dest, pkg, PackOptions{Key: testKey(t, 1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := Unpack(pkg, filepath.Join(dir, "o1"), UnpackOptions{Key: testKey(t, 2)}); err == nil {
		t.Error("wrong key accepted")
	}
	raw, _ := os.ReadFile(pkg)
	trunc := filepath.Join(dir, "t.edgeprofile")
	writeFile(t, trunc, raw[:len(raw)-5])
	if _, err := Unpack(trunc, filepath.Join(dir, "o2"), UnpackOptions{Key: testKey(t, 1)}); err == nil {
		t.Error("truncated package accepted")
	}
	tam := append([]byte{}, raw...)
	tam[len(tam)-40] ^= 1
	tamp := filepath.Join(dir, "x.edgeprofile")
	writeFile(t, tamp, tam)
	if _, err := Unpack(tamp, filepath.Join(dir, "o3"), UnpackOptions{Key: testKey(t, 1)}); err == nil {
		t.Error("tampered package accepted")
	}
	pub, _, _ := ed25519.GenerateKey(nil)
	if _, err := Unpack(pkg, filepath.Join(dir, "o4"), UnpackOptions{Key: testKey(t, 1), VerifyKey: pub}); err == nil {
		t.Error("unsigned package accepted although a verify key was given")
	}
	for _, o := range []string{"o1", "o2", "o3", "o4"} {
		if _, err := os.Stat(filepath.Join(dir, o)); err == nil {
			t.Errorf("%s written despite the error", o)
		}
	}
}

func TestSignedPackage(t *testing.T) {
	dest, _ := extractFake(t, false)
	pub, priv, _ := ed25519.GenerateKey(nil)
	pkg := filepath.Join(t.TempDir(), "s.edgeprofile")
	if _, err := Pack(dest, pkg, PackOptions{Key: testKey(t, 1), SignKey: priv}); err != nil {
		t.Fatal(err)
	}
	if _, err := Unpack(pkg, filepath.Join(t.TempDir(), "o"), UnpackOptions{Key: testKey(t, 1), VerifyKey: pub}); err != nil {
		t.Errorf("signed package refused: %v", err)
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if _, err := Unpack(pkg, filepath.Join(t.TempDir(), "o"), UnpackOptions{Key: testKey(t, 1), VerifyKey: other}); err == nil {
		t.Error("signature by another key accepted")
	}
}

func TestUnencryptedOnlyBase(t *testing.T) {
	dest, _ := extractFake(t, true)
	if _, err := Pack(dest, filepath.Join(t.TempDir(), "p"), PackOptions{}); err == nil {
		t.Error("unencrypted package with the history layer accepted")
	}
}

func TestPackRefusesTemplateThatFailsLint(t *testing.T) {
	dest, _ := extractFake(t, false)
	writeFile(t, filepath.Join(dest, "Default", "Login Data"), []byte("SQLite format 3\x00x"))
	if _, err := Pack(dest, filepath.Join(t.TempDir(), "p"), PackOptions{Key: testKey(t, 1)}); err == nil {
		t.Error("pack accepted a template with a secret store")
	}
}

func TestManagedTemplate(t *testing.T) {
	lintEnv(t)
	dest := filepath.Join(t.TempDir(), "m")
	tpl, err := CreateManaged(dest, "ops", "")
	if err != nil {
		t.Fatal(err)
	}
	if tpl.Kind != "managed" || !tpl.Lint.Passed {
		t.Errorf("managed template: %+v", tpl)
	}
}

func TestMapTreeNested(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot create the names this maps")
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a?b", "c*d"), []byte("x"))
	m, err := MapTree(root)
	if err != nil {
		t.Fatal(err)
	}
	for from, to := range m {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(to))); err != nil {
			t.Errorf("map %s -> %s points at nothing", from, to)
		}
	}
}

func TestDoctorReasonUsesDottedKey(t *testing.T) {
	if r := prefReason("/browser/show_home_button"); !strings.Contains(r, "reset") {
		t.Errorf("allow-listed key reported as %q", r)
	}
	if r := prefReason("/browser/window_placement"); !strings.Contains(r, "allow-list") {
		t.Errorf("not allow-listed key reported as %q", r)
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}
