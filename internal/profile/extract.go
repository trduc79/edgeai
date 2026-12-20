package profile

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// ExtractOptions says what to take from a source Edge profile.
type ExtractOptions struct {
	Source             string // user-data-dir or one profile folder
	Name               string // template name
	Dest               string // template folder to create
	WithHistory        bool
	WithTabs           bool
	WithExtensionFiles bool
	TabURLs            []string
	EdgeChannel        string
	EdgeVersion        string
	Logf               func(string, ...any)
}

// ExtractResult reports what was taken and what was skipped.
type ExtractResult struct {
	Template    Template
	UserDataDir string
	ProfileDir  string
	Folder      string
	Excluded    []string
}

// ResolveProfileSource accepts a user-data-dir or a profile folder and returns
// the user-data-dir, the profile folder and its name.
func ResolveProfileSource(src string) (udd, pdir, folder string, err error) {
	info, err := os.Stat(src)
	if err != nil {
		return "", "", "", err
	}
	if !info.IsDir() {
		return "", "", "", fmt.Errorf("%s is not a folder", src)
	}
	if _, err := os.Stat(filepath.Join(src, "Local State")); err == nil {
		udd = src
		folder = "Default"
		if ls, ok := readLastUsed(src); ok && ls != "" {
			folder = ls
		}
		return udd, filepath.Join(udd, folder), folder, nil
	}
	if _, err := os.Stat(filepath.Join(src, "Preferences")); err == nil {
		pdir = src
		udd = filepath.Dir(src)
		return udd, pdir, filepath.Base(src), nil
	}
	if _, err := os.Stat(filepath.Join(src, "Default", "Preferences")); err == nil {
		return src, filepath.Join(src, "Default"), "Default", nil
	}
	return "", "", "", fmt.Errorf("%s is not an Edge user-data-dir or profile folder (no Local State or Preferences)", src)
}

// readLastUsed reads profile.last_used from Local State without keeping anything else.
func readLastUsed(udd string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(udd, "Local State"))
	if err != nil {
		return "", false
	}
	v, err := DecodeJSON(b)
	if err != nil {
		return "", false
	}
	m, _ := v.(map[string]any)
	p, _ := m["profile"].(map[string]any)
	s, _ := p["last_used"].(string)
	return s, s != ""
}

// Extract builds a secret-free template from a source profile. The source is
// only ever read.
func Extract(o ExtractOptions) (*ExtractResult, error) {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	udd, pdir, folder, err := ResolveProfileSource(o.Source)
	if err != nil {
		return nil, err
	}
	layers := []string{LayerBase}
	if o.WithHistory {
		layers = append(layers, LayerHistory)
	}
	if o.WithTabs {
		layers = append(layers, LayerTabs)
	}
	if o.WithExtensionFiles {
		layers = append(layers, LayerExtensionFiles)
	}

	// A template is built in an empty folder: files left from an earlier run
	// would end up in the template without passing the sanitizers.
	if ents, err := os.ReadDir(o.Dest); err == nil && len(ents) > 0 {
		return nil, fmt.Errorf("%s is not empty; extract into a new folder", o.Dest)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(o.Dest, "Default"), 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(o.Dest, "edgeai"), 0o700); err != nil {
		return nil, err
	}
	res := &ExtractResult{UserDataDir: udd, ProfileDir: pdir, Folder: folder}

	// Preferences and Bookmarks: JSON, read with retries (Edge replaces them
	// atomically) and sanitised.
	prefsRaw, err := readJSONWithRetry(filepath.Join(pdir, "Preferences"))
	if err != nil {
		return nil, fmt.Errorf("Preferences: %w (close Edge on this profile and retry)", err)
	}
	prefs, nPrefs, droppedPrefs, err := SanitizePreferences(prefsRaw)
	if err != nil {
		return nil, fmt.Errorf("Preferences: %w", err)
	}
	res.Template.Scrubbed.Prefs = droppedPrefs
	if err := os.WriteFile(filepath.Join(o.Dest, "Default", "Preferences"), prefs, 0o600); err != nil {
		return nil, err
	}

	if bmRaw, err := readJSONWithRetry(filepath.Join(pdir, "Bookmarks")); err == nil {
		bm, nBM, err := SanitizeBookmarks(bmRaw)
		if err != nil {
			return nil, fmt.Errorf("Bookmarks: %w", err)
		}
		res.Template.Scrubbed.Bookmarks = nBM
		if err := os.WriteFile(filepath.Join(o.Dest, "Default", "Bookmarks"), bm, 0o600); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("Bookmarks: %w", err)
	}

	if dict := filepath.Join(pdir, "Custom Dictionary.txt"); fileExists(dict) {
		if err := copyFile(filepath.Join(o.Dest, "Default", "Custom Dictionary.txt"), dict); err != nil {
			return nil, err
		}
	}

	if err := os.WriteFile(filepath.Join(o.Dest, "Local State"), LocalState(), 0o600); err != nil {
		return nil, err
	}

	// Extensions: ids and versions always; packed code only when asked.
	exts, err := listExtensions(pdir)
	if err != nil {
		return nil, err
	}
	res.Template.Extensions = len(exts)
	for i := range exts {
		exts[i].Source = "store"
		if o.WithExtensionFiles {
			exts[i].Source = "files"
			src := filepath.Join(pdir, "Extensions", exts[i].ID, exts[i].Version)
			dst := filepath.Join(o.Dest, "Default", "Extensions", exts[i].ID, exts[i].Version)
			if err := copyTree(dst, src); err != nil {
				return nil, fmt.Errorf("extension %s: %w", exts[i].ID, err)
			}
		}
	}
	extJSON, err := CanonicalJSON(exts)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(o.Dest, "edgeai", "extensions.json"), extJSON, 0o600); err != nil {
		return nil, err
	}
	polJSON, _ := CanonicalJSON(map[string]any{})
	if err := os.WriteFile(filepath.Join(o.Dest, "edgeai", "policies.json"), polJSON, 0o600); err != nil {
		return nil, err
	}

	if o.WithHistory {
		for _, name := range LayerFiles[LayerHistory] {
			src := filepath.Join(pdir, name)
			if !fileExists(src) {
				continue
			}
			if err := checkQuietSQLite(src); err != nil {
				return nil, err
			}
			if err := copyFile(filepath.Join(o.Dest, "Default", name), src); err != nil {
				return nil, fmt.Errorf("%s: %w (close Edge and retry)", name, err)
			}
		}
		for _, d := range LayerDirs[LayerHistory] {
			src := filepath.Join(pdir, d)
			if dirExists(src) {
				if err := copyTree(filepath.Join(o.Dest, "Default", d), src); err != nil {
					return nil, err
				}
			}
		}
	}

	if o.WithTabs {
		tabs := make([]map[string]any, 0, len(o.TabURLs))
		for _, u := range o.TabURLs {
			clean, removed := ScrubURL(u)
			if len(removed) > 0 {
				res.Template.Scrubbed.Tabs++
			}
			if clean != "" {
				tabs = append(tabs, map[string]any{"url": clean})
			}
		}
		tj, err := CanonicalJSON(map[string]any{"tabs": tabs})
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(o.Dest, "edgeai", "tabs.json"), tj, 0o600); err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	res.Template = Template{
		Schema:         Schema,
		Name:           o.Name,
		Kind:           "clone",
		Layers:         layers,
		Source:         Source{OS: runtime.GOOS, Arch: runtime.GOARCH, EdgeChannel: o.EdgeChannel, EdgeVersion: o.EdgeVersion, ProfileFolder: folder},
		PrefsAllowList: 1,
		Scrubbed:       res.Template.Scrubbed,
		Extensions:     len(exts),
		Created:        now.Format(time.RFC3339),
		CreatedBy:      "edgeai",
	}
	if err := WriteTemplate(o.Dest, res.Template); err != nil {
		return nil, err
	}
	if err := FinalizeTemplate(o.Dest, &res.Template, now); err != nil {
		return nil, err
	}
	user, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	findings, err := Lint(o.Dest, LintOptions{Layers: layers, UserName: sourceUser(), MachineName: host, HomeDir: user})
	if err != nil {
		return nil, err
	}
	res.Template.Lint = LintSummary{Passed: len(findings) == 0, Rules: len(lintRules)}
	if err := WriteTemplate(o.Dest, res.Template); err != nil {
		return nil, err
	}
	if len(findings) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "lint failed for %s:", o.Dest)
		for _, f := range findings {
			fmt.Fprintf(&b, "\n  %s", f)
		}
		return res, fmt.Errorf("%s", b.String())
	}
	o.Logf("template %s: %d prefs, %d bookmarks, %d extensions", res.Template.TemplateID, nPrefs, res.Template.Scrubbed.Bookmarks, len(exts))
	return res, nil
}

// sourceUser is the OS user name, used only as a lint search term.
func sourceUser() string {
	if u := os.Getenv("USERNAME"); u != "" {
		return u
	}
	return os.Getenv("USER")
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// readJSONWithRetry reads a small JSON file that Edge may be replacing at the
// same moment. A file that does not parse is treated as torn and read again.
func readJSONWithRetry(p string) ([]byte, error) {
	var last error
	for i := 0; i < 20; i++ {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if _, err := DecodeJSON(b); err == nil {
			return b, nil
		} else {
			last = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, last
}

func copyFile(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyTree copies regular files and folders; anything else is refused.
func copyTree(dst, src string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("refusing non-regular file %s", p)
		}
		return copyFile(target, p)
	})
}

var extensionID = regexp.MustCompile(`^[a-p]{32}$`)

// listExtensions reads Extensions/<id>/<version> folders from a profile.
func listExtensions(pdir string) ([]Extension, error) {
	root := filepath.Join(pdir, "Extensions")
	ents, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Extension
	for _, e := range ents {
		// Extension ids are 32 letters a-p; skip Edge's own folders such as Temp.
		if !e.IsDir() || !extensionID.MatchString(e.Name()) {
			continue
		}
		vers, err := os.ReadDir(filepath.Join(root, e.Name()))
		if err != nil {
			continue
		}
		var names []string
		for _, v := range vers {
			if v.IsDir() {
				names = append(names, v.Name())
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			out = append(out, Extension{ID: e.Name(), Version: names[len(names)-1]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// checkQuietSQLite refuses a database with a non-empty write-ahead log or
// journal: it would be torn.
func checkQuietSQLite(p string) error {
	for _, suffix := range []string{"-wal", "-journal"} {
		info, err := os.Stat(p + suffix)
		if err == nil && info.Size() > 0 {
			return fmt.Errorf("%s has a non-empty %s; close Edge so it checkpoints, then retry", filepath.Base(p), suffix)
		}
	}
	return nil
}
