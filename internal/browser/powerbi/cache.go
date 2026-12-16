package powerbi

// A file cache for what the slow Power BI reads find out. A semantic model is big
// and rarely changes, and so does the field mapping of a report, but reading
// either takes minutes of clicking. Both URLs carry a UUID (the model in
// /modeling/<uuid>/, the report in /reports/<uuid>), which is the cache key.
//
//	model-<modelId>.json         the PBIModel
//	link-<reportId>.json         which model a report uses (so a report needs no clicking at all)
//	fields-<reportId>-<scope>.json  the PBIFields of the report: scope "all" (every page) or "page-<hash>"
//
// Only complete reads are stored (a read that hit its time limit is not). The
// files hold names of tables, columns, measures and visuals, never data values.
// `--refresh` reads again and overwrites; `powerbi cache` lists and clears.

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// cacheDir is %LOCALAPPDATA%\edgeai\cache\powerbi (EDGEAI_STATE_DIR overrides the
// edgeai folder, as for the session files).
func cacheDir() string { return filepath.Join(browser.StateDir(), "cache", "powerbi") }

var (
	uuidRe      = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`
	reportIDRe  = regexp.MustCompile(`/reports/(` + uuidRe + `)`)
	modelIDRe   = regexp.MustCompile(`/modeling/(` + uuidRe + `)`)
	workspaceRe = regexp.MustCompile(`/groups/([^/?#]+)`)
	unsafeName  = regexp.MustCompile(`[^A-Za-z0-9._-]`)
)

// ReportID is the report UUID of a Power BI URL, or "".
func ReportID(u string) string {
	if m := reportIDRe.FindStringSubmatch(u); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// ModelID is the semantic model UUID of a Model view URL, or "".
func ModelID(u string) string {
	if m := modelIDRe.FindStringSubmatch(u); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

func workspaceID(u string) string {
	if m := workspaceRe.FindStringSubmatch(u); m != nil {
		return m[1]
	}
	return ""
}

func pageScope(page string) string {
	h := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(page))))
	return "page-" + hex.EncodeToString(h[:])[:10]
}

type cacheFile struct {
	Kind    string          `json:"kind"`
	Key     string          `json:"key"`
	Name    string          `json:"name,omitempty"` // for humans: the model or report title
	SavedAt time.Time       `json:"savedAt"`
	Data    json.RawMessage `json:"data"`
}

func cachePath(kind, key string) string {
	return filepath.Join(cacheDir(), kind+"-"+unsafeName.ReplaceAllString(key, "_")+".json")
}

// cacheGet loads an entry into out and returns when it was saved.
func cacheGet(kind, key string, out any) (time.Time, bool) {
	b, err := os.ReadFile(cachePath(kind, key))
	if err != nil {
		return time.Time{}, false
	}
	var f cacheFile
	if json.Unmarshal(b, &f) != nil || f.Kind != kind || json.Unmarshal(f.Data, out) != nil {
		return time.Time{}, false // unreadable or from another version: read it again
	}
	return f.SavedAt, true
}

// cachePut stores an entry (atomically: write a temp file, then rename).
func cachePut(kind, key, name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(cacheFile{Kind: kind, Key: key, Name: name, SavedAt: time.Now(), Data: data}, "", " ")
	if err != nil {
		return err
	}
	p := cachePath(kind, key)
	if err = os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err = os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func fmtSaved(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// CacheEntry is one cached read, as `powerbi cache` lists it.
type CacheEntry struct {
	File    string `json:"file,omitempty"` // file name inside the cache folder
	Kind    string `json:"kind"` // model | link | fields
	Key     string `json:"key"`
	Name    string `json:"name,omitempty"`
	SavedAt string `json:"savedAt"`
	Bytes   int64  `json:"bytes"`
}

// PowerBICache lists the cache (what is "") or removes entries: what = "all", or
// a UUID (every entry of that model or report), or a file-name part.
func PowerBICache(clear string) (map[string]any, error) {
	dir := cacheDir()
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(files)
	var list []CacheEntry
	removed := 0
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var f cacheFile
		if json.Unmarshal(b, &f) != nil {
			continue
		}
		if clear != "" && (clear == "all" || strings.Contains(strings.ToLower(filepath.Base(p)), strings.ToLower(clear))) {
			if os.Remove(p) == nil {
				removed++
			}
			continue
		}
		list = append(list, CacheEntry{File: filepath.Base(p), Kind: f.Kind, Key: f.Key, Name: f.Name, SavedAt: fmtSaved(f.SavedAt), Bytes: int64(len(b))})
	}
	res := map[string]any{"dir": dir}
	if clear != "" {
		if removed == 0 {
			return nil, fmt.Errorf("nothing in the cache matches %q (list it with `powerbi cache`)", clear)
		}
		res["removed"] = removed
	}
	if list == nil {
		list = []CacheEntry{}
	}
	res["entries"] = list
	return res, nil
}

// cacheFileIn resolves a cache file name (as listed in CacheEntry.File) to a path inside the cache
// folder only: a name with a folder part or a wrong extension is refused.
func cacheFileIn(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || !strings.HasSuffix(name, ".json") || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("bad cache file name %q", name)
	}
	return filepath.Join(cacheDir(), name), nil
}

// CacheRead returns the content of one cache entry, as saved.
func CacheRead(name string) ([]byte, error) {
	p, err := cacheFileIn(name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// CachePurge removes one cache entry by file name.
func CachePurge(name string) error {
	p, err := cacheFileIn(name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}
