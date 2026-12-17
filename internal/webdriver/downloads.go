package webdriver

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
)

// Downloads, in two layers.
//
// The browser saves a download into the profile's own Downloads folder, as it always does; edgeai does not
// change that setting, so the user's other downloads are not touched. edgeai learns about each download from
// the browser's download events (Browser.downloadWillBegin and Browser.downloadProgress, enabled while a
// session holds downloads), matches it to the session by the tab it started in, and when it completes moves
// the file into the session's own folder: <Downloads>\<session id> by default, or "edgeai:downloadDir". The
// name gets the session's "edgeai:downloadPrefix" in front, and a " (1)" suffix if the name is taken.
//
// Selenium's file calls (GET, POST and DELETE /se/files) list, fetch and delete the finished files of the
// session, and GET /edgeai/downloads reports every download's state: inProgress, finished, canceled or failed.

// dlItem is one download of a session.
type dlItem struct {
	ss       *session
	guid     string
	name     string // the file name: the suggested name, then the saved name
	state    string
	received float64
	total    float64
	path     string // where the file is now
	err      string
	saving   bool
}

var dl struct {
	sync.Mutex
	users  int                 // sessions holding downloads
	unsub  func()              // the event subscription, while users > 0
	frames map[string]*session // tab (target id) -> its session
	items  map[string]*dlItem  // download guid -> item
}

// dlSetup serialises the browser calls that switch download events on and off. It is never held while the
// event handler runs, so the read loop cannot wait for it.
var dlSetup sync.Mutex

// profileDownload sets the browser's download behaviour: "default" leaves saving to the profile, and events
// switches the download events on or off.
var profileDownload = func(b *browser.Browser, behavior string, events bool) error {
	return b.Call("", "Browser.setDownloadBehavior", map[string]any{"behavior": behavior, "eventsEnabled": events}, nil)
}

// browserConn is the connection the events arrive on (a variable so tests can use a stand-in).
var browserConn = func(b *browser.Browser) (*cdp.Conn, error) { return b.Connect() }

// trackTab and untrackTab keep the tab -> session map that the events are matched with.
func (ss *session) trackTab(target string) {
	dl.Lock()
	defer dl.Unlock()
	if dl.frames == nil {
		dl.frames = map[string]*session{}
	}
	dl.frames[target] = ss
}

func (ss *session) untrackTab(target string) {
	dl.Lock()
	defer dl.Unlock()
	if dl.frames[target] == ss {
		delete(dl.frames, target)
	}
}

// enableDownloads sets the session's folder and prefix and starts following its downloads.
func (ss *session) enableDownloads(dir, prefix string) error {
	if strings.ContainsAny(prefix, `/\:*?"<>|`) {
		return wderr("invalid argument", "edgeai:downloadPrefix cannot contain / \\ : * ? \" < > |")
	}
	if dir == "" {
		dir = filepath.Join(defaultDownloadsDir(), ss.id)
		ss.ownDownloads = true
	} else if !filepath.IsAbs(dir) {
		return wderr("invalid argument", "edgeai:downloadDir must be an absolute path, not %q", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wderr("unknown error", "cannot create the download folder: %v", err)
	}
	ss.downloads, ss.prefix = dir, prefix
	return ss.holdDownloads()
}

// holdDownloads counts this session as one that wants downloads; the first one switches the events on.
func (ss *session) holdDownloads() error {
	dlSetup.Lock()
	defer dlSetup.Unlock()
	dl.Lock()
	first := dl.users == 0
	dl.users++
	dl.Unlock()
	ss.dlHeld = true
	if !first {
		return nil
	}
	conn, err := browserConn(ss.b)
	var unsub func()
	if err == nil {
		unsub = conn.Subscribe(onBrowserEvent)
		err = profileDownload(ss.b, "default", true)
		if err != nil {
			unsub()
		}
	}
	if err != nil {
		dl.Lock()
		dl.users--
		dl.Unlock()
		ss.dlHeld = false
		return mapErr(err)
	}
	dl.Lock()
	dl.unsub = unsub
	dl.Unlock()
	return nil
}

// releaseDownloads ends this session's hold; the last one switches the events off again.
func (ss *session) releaseDownloads() {
	dlSetup.Lock()
	defer dlSetup.Unlock()
	if !ss.dlHeld {
		return
	}
	ss.dlHeld = false
	dl.Lock()
	dl.users--
	last := dl.users == 0
	unsub := dl.unsub
	dl.unsub = nil
	dl.Unlock()
	if last {
		if unsub != nil {
			unsub()
		}
		_ = profileDownload(ss.b, "default", false)
	}
}

// onBrowserEvent follows the downloads of the tabs of the sessions. It runs on the connection's read loop, so
// it only updates state under dl's lock; moving a file happens in its own goroutine.
func onBrowserEvent(e cdp.Event) {
	switch e.Method {
	case "Browser.downloadWillBegin":
		var p struct {
			FrameID   string `json:"frameId"`
			GUID      string `json:"guid"`
			Suggested string `json:"suggestedFilename"`
		}
		if json.Unmarshal(e.Params, &p) != nil {
			return
		}
		dl.Lock()
		defer dl.Unlock()
		ss := dl.frames[p.FrameID]
		if ss == nil {
			return // not a download of a session's tab
		}
		if dl.items == nil {
			dl.items = map[string]*dlItem{}
		}
		it := &dlItem{ss: ss, guid: p.GUID, name: p.Suggested, state: "inProgress"}
		dl.items[p.GUID] = it
		ss.items = append(ss.items, it)
	case "Browser.downloadProgress":
		var p struct {
			GUID     string  `json:"guid"`
			State    string  `json:"state"`
			Received float64 `json:"receivedBytes"`
			Total    float64 `json:"totalBytes"`
			FilePath string  `json:"filePath"`
		}
		if json.Unmarshal(e.Params, &p) != nil {
			return
		}
		dl.Lock()
		it := dl.items[p.GUID]
		if it == nil || it.saving || it.state != "inProgress" {
			dl.Unlock()
			return
		}
		it.received, it.total = p.Received, p.Total
		switch p.State {
		case "completed":
			it.saving = true
			dl.Unlock()
			go it.save(p.FilePath)
			return
		case "canceled":
			it.state = "canceled"
		}
		dl.Unlock()
	}
}

// save moves a completed download into the session's folder under its final name.
func (it *dlItem) save(src string) {
	dir, prefix := it.ss.downloads, it.ss.prefix
	dest, err := moveFile(src, dir, prefix+it.name)
	dl.Lock()
	defer dl.Unlock()
	if err != nil {
		it.state, it.err, it.path = "failed", err.Error(), src
		return
	}
	it.state, it.path, it.name = "finished", dest, filepath.Base(dest)
}

// moveFile puts src into dir as name, or name with a " (n)" suffix when that name is taken. It retries a
// little while Edge still holds the file, and copies when the move crosses drives.
func moveFile(src, dir, name string) (string, error) {
	var err error
	for try := 0; try < 25; try++ {
		dest := uniquePath(dir, name)
		if err = os.Rename(src, dest); err == nil {
			return dest, nil
		}
		if _, serr := os.Stat(src); serr != nil {
			return "", fmt.Errorf("the download is gone: %v", serr)
		}
		time.Sleep(200 * time.Millisecond)
	}
	dest := uniquePath(dir, name)
	if cerr := copyFile(src, dest); cerr != nil {
		return "", fmt.Errorf("cannot move the download to %s: %v (copy: %v)", dest, err, cerr)
	}
	_ = os.Remove(src)
	return dest, nil
}

func uniquePath(dir, name string) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	cand := filepath.Join(dir, name)
	for n := 1; ; n++ {
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
		cand = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, ext))
	}
}

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dest)
		return err
	}
	return out.Close()
}

// finished returns the session's finished downloads, by name.
func (ss *session) finished() []*dlItem {
	dl.Lock()
	defer dl.Unlock()
	var out []*dlItem
	for _, it := range ss.items {
		if it.state == "finished" {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// downloadNames lists the finished downloads of the session, for GET /se/files.
func (ss *session) downloadNames() ([]string, error) {
	if ss.downloads == "" {
		return nil, wderr("unsupported operation", "downloads are not enabled for this session")
	}
	names := []string{}
	for _, it := range ss.finished() {
		names = append(names, it.name)
	}
	return names, nil
}

// downloadZip returns one finished download as a zip archive holding that file, as Selenium expects.
func (ss *session) downloadZip(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return "", wderr("invalid argument", "the file name must be a plain name, not %q", name)
	}
	var path string
	for _, it := range ss.finished() {
		if it.name == name {
			path = it.path
		}
	}
	if path == "" {
		return "", wderr("invalid argument", "no finished download named %q in this session", name)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", wderr("unknown error", "cannot read %q: %v", name, err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err == nil {
		_, err = w.Write(data)
	}
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", wderr("unknown error", "cannot zip %q: %v", name, err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// deleteDownloads removes the finished downloads of the session from disk and from its list.
func (ss *session) deleteDownloads() error {
	dl.Lock()
	var keep []*dlItem
	var gone []string
	for _, it := range ss.items {
		if it.state == "finished" {
			gone = append(gone, it.path)
		} else {
			keep = append(keep, it)
		}
	}
	ss.items = keep
	dl.Unlock()
	for _, p := range gone {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return wderr("unknown error", "cannot delete %s: %v", p, err)
		}
	}
	return nil
}

// downloadStatus reports every download of the session, in the order they started.
func (ss *session) downloadStatus() []map[string]any {
	dl.Lock()
	defer dl.Unlock()
	out := []map[string]any{}
	for _, it := range ss.items {
		m := map[string]any{"guid": it.guid, "name": it.name, "state": it.state,
			"receivedBytes": it.received, "totalBytes": it.total}
		if it.state == "finished" {
			m["path"] = it.path
		}
		if it.err != "" {
			m["error"] = it.err
		}
		out = append(out, m)
	}
	return out
}

// removeDownloadFolder ends the session's downloads. The folder is removed only when it was the session's
// own default folder and is empty; a folder with files is the user's output and stays.
func (ss *session) removeDownloadFolder() {
	ss.releaseDownloads()
	if ss.downloads != "" && ss.ownDownloads {
		_ = os.Remove(ss.downloads)
	}
}
