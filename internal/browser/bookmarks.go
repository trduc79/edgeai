package browser

// Bookmarks (Edge calls them Favorites) are read straight from the profile's
// "Bookmarks" JSON file: no CDP call, no page, and it works whether or not Edge
// is running. Only opening one goes through the browser.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"edgeai/internal/cdp"
)

// Bookmark is one saved URL. Index is its position in the whole file (stable
// across searches), so it can be passed to BookmarkOpen.
type Bookmark struct {
	Index  int    `json:"index"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Folder string `json:"folder"`
	Added  string `json:"added,omitempty"`
}

// BookmarkList is the result of Bookmarks.
type BookmarkList struct {
	File      string     `json:"file"`
	Total     int        `json:"total"`
	Matched   int        `json:"matched"`
	Bookmarks []Bookmark `json:"bookmarks"`
	More      string     `json:"more,omitempty"`
	Note      string     `json:"note,omitempty"`
}

type bmNode struct {
	Type      string   `json:"type"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	DateAdded string   `json:"date_added"`
	Children  []bmNode `json:"children"`
}

// BookmarksPath returns <user-data-dir>/<profile>/Bookmarks. The user-data-dir
// comes from o (--user-data-dir / EDGE_USER_DATA_DIR, else the channel's
// default); the profile from profile (--profile / EDGE_PROFILE), else the
// profile Edge used last (Local State), else "Default".
func BookmarksPath(o cdp.Options, profile string) (string, error) {
	o = o.FromEnv()
	udd := o.UserDataDir
	if udd == "" {
		var err error
		if udd, err = cdp.DefaultUserDataDir(o.Channel); err != nil {
			return "", err
		}
	}
	if profile == "" {
		profile = lastUsedProfile(udd)
	}
	if profile == "" || profile == "." || profile == ".." || strings.ContainsAny(profile, `/\:`) {
		return "", fmt.Errorf("bad profile name %q: give a folder name such as Default or \"Profile 1\" (see edge://version -> Profile path)", profile)
	}
	return filepath.Join(udd, profile, "Bookmarks"), nil
}

func lastUsedProfile(udd string) string {
	var ls struct {
		Profile struct {
			LastUsed string `json:"last_used"`
		} `json:"profile"`
	}
	if b, err := os.ReadFile(filepath.Join(udd, "Local State")); err == nil && json.Unmarshal(b, &ls) == nil && ls.Profile.LastUsed != "" {
		return ls.Profile.LastUsed
	}
	return "Default"
}

// ReadBookmarks parses a Chromium/Edge Bookmarks file into a flat list, in
// the order Edge shows them (favorites bar, other favorites, mobile).
func ReadBookmarks(path string) ([]Bookmark, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no bookmarks file at %s (wrong profile? use --profile or EDGE_PROFILE; a clone only has bookmarks copied at its last -Refresh)", path)
		}
		return nil, err
	}
	var f struct {
		Roots map[string]json.RawMessage `json:"roots"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var out []Bookmark
	var walk func(n bmNode, folder string)
	walk = func(n bmNode, folder string) {
		switch n.Type {
		case "url":
			out = append(out, Bookmark{Index: len(out), Title: n.Name, URL: n.URL, Folder: folder, Added: chromeTime(n.DateAdded)})
		case "folder":
			sub := n.Name
			if folder != "" {
				sub = folder + "/" + n.Name
			}
			for _, c := range n.Children {
				walk(c, sub)
			}
		}
	}
	order := []string{"bookmark_bar", "other", "synced"}
	for k := range f.Roots {
		if k != "bookmark_bar" && k != "other" && k != "synced" {
			order = append(order, k) // unknown roots last (sorted below for stable output)
		}
	}
	sortTail(order, 3)
	for _, k := range order {
		raw, ok := f.Roots[k]
		if !ok {
			continue
		}
		var n bmNode
		if json.Unmarshal(raw, &n) != nil || n.Type != "folder" {
			continue // e.g. legacy non-node entries
		}
		if n.Name == "" {
			n.Name = k
		}
		walk(n, "")
	}
	return out, nil
}

func sortTail(s []string, from int) {
	for i := from + 1; i < len(s); i++ {
		for j := i; j > from && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// chromeTime converts Chromium's microseconds-since-1601 to a date.
func chromeTime(s string) string {
	us, err := strconv.ParseInt(s, 10, 64)
	if err != nil || us <= 0 {
		return ""
	}
	const epochDiff = 11644473600 // seconds from 1601-01-01 to 1970-01-01
	return time.Unix(us/1e6-epochDiff, 0).UTC().Format("2006-01-02")
}

// FilterBookmarks keeps bookmarks whose title, URL or folder contains every
// word of query (case- and accent-insensitive). An empty query keeps all.
func FilterBookmarks(all []Bookmark, query string) []Bookmark {
	words := strings.Fields(FoldText(query))
	if len(words) == 0 {
		return all
	}
	var out []Bookmark
	for _, bm := range all {
		hay := FoldText(bm.Title + " " + bm.URL + " " + bm.Folder)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, bm)
		}
	}
	return out
}

// Bookmarks lists (and optionally searches) the profile's bookmarks.
func (b *Browser) Bookmarks(profile, query string, limit int) (*BookmarkList, error) {
	path, err := BookmarksPath(b.Opts, profile)
	if err != nil {
		return nil, err
	}
	all, err := ReadBookmarks(path)
	if err != nil {
		return nil, err
	}
	m := FilterBookmarks(all, query)
	if limit <= 0 {
		limit = 50
	}
	res := &BookmarkList{File: path, Total: len(all), Matched: len(m), Bookmarks: m, Note: BookmarksNote(b.Opts, profile, path)}
	if len(m) > limit {
		res.Bookmarks = m[:limit]
		res.More = fmt.Sprintf("%d more; narrow the query or raise --limit", len(m)-limit)
	}
	if res.Bookmarks == nil {
		res.Bookmarks = []Bookmark{}
	}
	return res, nil
}

// BookmarkOpen opens one bookmark, chosen by its index or by a query that
// matches exactly one bookmark (or one whose title equals the query), in the
// target tab or, with newTab, in a new tab.
func (b *Browser) BookmarkOpen(profile, which, tab string, newTab bool) (any, error) {
	path, err := BookmarksPath(b.Opts, profile)
	if err != nil {
		return nil, err
	}
	all, err := ReadBookmarks(path)
	if err != nil {
		return nil, err
	}
	bm, err := PickBookmark(all, which)
	if err != nil {
		return nil, err
	}
	if newTab {
		t, err := b.NewTab(bm.URL)
		return map[string]any{"bookmark": bm, "tab": t}, err
	}
	fb, err := b.Navigate(tab, bm.URL)
	return map[string]any{"bookmark": bm, "feedback": fb}, err
}

func PickBookmark(all []Bookmark, which string) (Bookmark, error) {
	which = strings.TrimSpace(which)
	if which == "" {
		return Bookmark{}, errors.New("bookmarks open: give a bookmark index or search text")
	}
	if i, err := strconv.Atoi(which); err == nil {
		if i < 0 || i >= len(all) {
			return Bookmark{}, fmt.Errorf("no bookmark with index %d (0..%d)", i, len(all)-1)
		}
		return all[i], nil
	}
	m := FilterBookmarks(all, which)
	if len(m) == 1 {
		return m[0], nil
	}
	var exact []Bookmark
	for _, bm := range m {
		if FoldText(bm.Title) == FoldText(which) {
			exact = append(exact, bm)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(m) == 0 {
		return Bookmark{}, fmt.Errorf("no bookmark matches %q", which)
	}
	var lines []string
	for i, bm := range m {
		if i == 10 {
			lines = append(lines, fmt.Sprintf("  ... %d more", len(m)-10))
			break
		}
		lines = append(lines, fmt.Sprintf("  %d  %s  %s", bm.Index, bm.Title, bm.URL))
	}
	return Bookmark{}, fmt.Errorf("%d bookmarks match %q; open one by index:\n%s", len(m), which, strings.Join(lines, "\n"))
}

// BookmarksNote explains a guess. With an explicit endpoint (--endpoint /
// EDGE_CDP_ENDPOINT), no --user-data-dir and no --profile, edgeai cannot tell
// which profile the browser runs, so the bookmarks come from the default Edge
// profile root's last-used profile, which is not necessarily the one connected
// to (typically a clone). Returns "" when nothing was guessed.
func BookmarksNote(o cdp.Options, profile, path string) string {
	o = o.FromEnv()
	if profile != "" || o.Endpoint == "" || o.UserDataDir != "" {
		return ""
	}
	return fmt.Sprintf("profile guessed from Edge's default profile root (%s) because you connect through an explicit endpoint; "+
		"if that is not the profile you use, pass --profile \"<folder>\" (e.g. \"Profile 1\") or --user-data-dir / EDGE_USER_DATA_DIR", filepath.Base(filepath.Dir(path)))
}
