package downloads

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"edgeai/internal/browser"
)

const PageURL = "edge://downloads/"

type Match struct {
	Extensions []string
	Patterns   []string
}

type Item struct {
	Name    string   `json:"name"`
	Warning bool     `json:"warning,omitempty"`
	Actions []string `json:"actions,omitempty"`
	Saved   bool     `json:"saved,omitempty"`
	Path    string   `json:"path,omitempty"`
	X       float64  `json:"-"`
	Y       float64  `json:"-"`
}

type Status struct {
	Tab   string `json:"tab"`
	Items []Item `json:"items,omitempty"`
}

type Result struct {
	Download Item   `json:"download"`
	Status   Status `json:"status"`
}

func normalizedName(raw string) string {
	name := strings.TrimSpace(raw)
	if i := strings.Index(strings.ToLower(name), " could harm your device"); i >= 0 {
		name = name[:i]
	}
	return strings.TrimSpace(name)
}

const downloadsLib = `(() => {
  const clean = text => (text || '').replace(/\\s+/g, ' ').trim();
  const roots = start => {
    const out = [], seen = new Set();
    const add = root => {
      if (!root || seen.has(root)) return;
      seen.add(root);
      out.push(root);
      for (const element of [...root.querySelectorAll('*')]) {
        if (element.shadowRoot) add(element.shadowRoot);
        if (element.tagName === 'IFRAME' || element.tagName === 'FRAME') {
          try { add(element.contentDocument); } catch (_) {}
        }
      }
    };
    add(start);
    return out;
  };
  const elements = (root, selector) => {
    const out = [], seen = new Set();
    for (const part of roots(root)) {
      for (const element of part.querySelectorAll(selector)) {
        if (!seen.has(element)) {
          seen.add(element);
          out.push(element);
        }
      }
    }
    return out;
  };
  const controls = item => elements(item.shadowRoot, 'button, a, mai-button, [role=button], [role=link]');
  const label = element => clean(element.getAttribute('aria-label') || element.innerText || element.textContent);
  const itemText = item => clean(item.shadowRoot?.textContent || '');
  const normalized = text => {
    const value = clean(text);
    const i = value.toLowerCase().indexOf(' could harm your device');
    return i >= 0 ? value.slice(0, i).trim() : value;
  };
  const pointFor = (element, scroll) => {
    if (scroll) {
      element.scrollIntoView({block:'center', inline:'center', behavior:'instant'});
      let frameWindow = element.ownerDocument.defaultView;
      while (frameWindow?.frameElement) {
        frameWindow.frameElement.scrollIntoView({block:'center', inline:'center', behavior:'instant'});
        frameWindow = frameWindow.parent;
      }
    }
    const r = element.getBoundingClientRect();
    let left = r.left + r.width / 2, top = r.top + r.height / 2;
    let win = element.ownerDocument.defaultView;
    while (win && win.frameElement) {
      const frame = win.frameElement.getBoundingClientRect();
      const style = win.frameElement.ownerDocument.defaultView.getComputedStyle(win.frameElement);
      left += frame.left + (parseFloat(style.borderLeftWidth) || 0);
      top += frame.top + (parseFloat(style.borderTopWidth) || 0);
      win = win.parent;
    }
    return r.width > 0 && r.height > 0 ? {x:left, y:top} : null;
  };
  const downloads = () => elements(document, 'download-item');
  const keepControl = item => controls(item).find(element => /^Keep$/i.test(label(element)));
  const list = () => downloads().map(item => {
    const text = itemText(item);
    const actions = controls(item).map(label).filter(Boolean);
    const warning = text.toLowerCase().includes('could harm your device');
    const keep = keepControl(item);
    const point = keep ? pointFor(keep, false) : null;
    let name = text;
    if (warning) {
      const i = text.toLowerCase().indexOf(' could harm your device');
      name = text.slice(0, i) + ' could harm your device. Do you want to keep it anyway?';
    } else {
      for (const action of actions) {
        const i = name.indexOf(action);
        if (i >= 0) name = name.slice(0, i);
      }
    }
    return {name:name.trim(), warning, actions, x:point?.x || 0, y:point?.y || 0};
  });
  const locate = name => {
    const matches = downloads().filter(item =>
      normalized(itemText(item)).toLowerCase() === name.toLowerCase());
    if (matches.length !== 1) return {matches:matches.length, found:false};
    const keep = keepControl(matches[0]);
    if (!keep) return {matches:1, found:false};
    const point = keep && pointFor(keep, true);
    return point ? {matches:1, found:true, ...point} : {matches:1, found:false};
  };
  const click = name => {
    const matches = downloads().filter(item =>
      normalized(itemText(item)).toLowerCase() === name.toLowerCase());
    if (matches.length !== 1) return {matches:matches.length, clicked:false};
    const keep = keepControl(matches[0]);
    if (!keep) return {matches:1, clicked:false};
    keep.click();
    return {matches:1, clicked:true};
  };
  return {list, locate, click};
})()`

const listJS = `(` + downloadsLib + `).list()`
const locateKeepJS = `name => (` + downloadsLib + `).locate(name)`
const clickKeepJS = `name => (` + downloadsLib + `).click(name)`

func tab(b *browser.Browser) (browser.Tab, string, error) {
	tabs, err := b.Tabs()
	if err != nil {
		return browser.Tab{}, "", err
	}
	for _, t := range tabs {
		if t.URL == PageURL || strings.HasPrefix(t.URL, PageURL) {
			return t, t.ID, nil
		}
	}
	created, err := b.OpenBackground(PageURL)
	if err != nil {
		return browser.Tab{}, "", err
	}
	return created, created.ID, nil
}

func List(b *browser.Browser) (Status, error) {
	t, id, err := tab(b)
	if err != nil {
		return Status{}, err
	}
	sid, _, err := b.On(id)
	if err != nil {
		return Status{}, err
	}
	b.SetPump(sid, true)
	var items []Item
	if err := b.EvalIn(sid, listJS, &items); err != nil {
		return Status{}, fmt.Errorf("read edge://downloads shadow DOM: %w", err)
	}
	return Status{Tab: t.ID, Items: items}, nil
}

func Refresh(b *browser.Browser) (Status, error) {
	return List(b)
}

func baseline(items []Item) map[string]bool {
	out := map[string]bool{}
	for _, item := range items {
		if item.Warning {
			out[strings.ToLower(normalizedName(item.Name))] = true
		}
	}
	return out
}

func envList(names ...string) ([]string, error) {
	for _, name := range names {
		value := strings.TrimSpace(os.Getenv(name))
		if value == "" {
			continue
		}
		if strings.HasPrefix(value, "[") {
			return nil, fmt.Errorf("%s JSON arrays are not supported by edgeai; use comma or semicolon separators", name)
		}
		return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }), nil
	}
	return nil, nil
}

func MatchFromEnv() (Match, error) {
	extensions, err := envList("EDGEAI_EDGE_DOWNLOAD_EXTENSIONS", "GOUI_EDGE_DOWNLOAD_EXTENSIONS")
	if err != nil {
		return Match{}, err
	}
	patterns, err := envList("EDGEAI_EDGE_DOWNLOAD_PATTERNS", "GOUI_EDGE_DOWNLOAD_PATTERNS")
	if err != nil {
		return Match{}, err
	}
	return Match{Extensions: extensions, Patterns: patterns}, nil
}

func compile(match Match) (func(string) bool, error) {
	extensions := make([]string, 0, len(match.Extensions))
	for _, extension := range match.Extensions {
		ext := strings.ToLower(strings.TrimSpace(extension))
		if ext == "" {
			return nil, errors.New("download extension cannot be blank")
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		extensions = append(extensions, ext)
	}
	patterns := make([]*regexp.Regexp, 0, len(match.Patterns))
	for _, pattern := range match.Patterns {
		re, err := regexp.Compile("(?i:" + pattern + ")")
		if err != nil {
			return nil, fmt.Errorf("invalid download regex %q: %w", pattern, err)
		}
		patterns = append(patterns, re)
	}
	return func(name string) bool {
		lower := strings.ToLower(name)
		extensionOK := len(extensions) == 0
		for _, ext := range extensions {
			if strings.HasSuffix(lower, ext) {
				extensionOK = true
			}
		}
		patternOK := len(patterns) == 0
		for _, pattern := range patterns {
			if pattern.MatchString(name) {
				patternOK = true
			}
		}
		return extensionOK && patternOK
	}, nil
}

func directory() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("EDGEAI_DOWNLOAD_DIR")); dir != "" {
		return filepath.Clean(dir), nil
	}
	if dir := strings.TrimSpace(os.Getenv("GOUI_EDGE_DOWNLOAD_DIR")); dir != "" {
		return filepath.Clean(dir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}

func saved(name string) (bool, error) {
	name = normalizedName(name)
	dir, err := directory()
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("read Downloads folder: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(entry.Name(), name) {
			continue
		}
		info, err := entry.Info()
		return err == nil && info.Size() > 0, err
	}
	return false, nil
}

func displayPath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	rel, err := filepath.Rel(home, path)
	if err == nil && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Join("~", rel)
	}
	for _, key := range []string{"EDGEAI_DOWNLOAD_DIR", "GOUI_EDGE_DOWNLOAD_DIR"} {
		root := strings.TrimSpace(os.Getenv(key))
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(filepath.Clean(root), path)
		if err == nil && rel != "." && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.Join("%"+key+"%", rel)
		}
	}
	return filepath.Base(path)
}

func savedPath(name string) string {
	dir, err := directory()
	if err != nil {
		return ""
	}
	path := filepath.Join(dir, normalizedName(name))
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return ""
	}
	return displayPath(path)
}

func KeepNew(b *browser.Browser, before map[string]bool, match Match, timeout time.Duration) (Result, error) {
	allowed, err := compile(match)
	if err != nil {
		return Result{}, err
	}
	if len(match.Extensions) == 0 && len(match.Patterns) == 0 {
		return Result{}, errors.New("configure EDGEAI_EDGE_DOWNLOAD_EXTENSIONS or GOUI_EDGE_DOWNLOAD_EXTENSIONS (or a pattern allowlist)")
	}
	status, err := Refresh(b)
	if err != nil {
		return Result{}, err
	}
	sid, _, err := b.On(status.Tab)
	if err != nil {
		return Result{}, err
	}
	deadline := time.Now().Add(timeout)
	for {
		for _, item := range status.Items {
			name := normalizedName(item.Name)
			if !item.Warning || before[strings.ToLower(name)] || !allowed(name) {
				continue
			}
			return keepItem(b, status, item)
		}
		if time.Now().After(deadline) {
			return Result{}, errors.New("timed out waiting for one new allowlisted blocked download")
		}
		b.Tick(sid, 300*time.Millisecond)
		status, err = Refresh(b)
		if err != nil {
			return Result{}, err
		}
	}
}

// Keep approves one exact warning item. It is the reusable primitive used by
// KeepNew and the explicit downloads CLI/MCP command.
func Keep(b *browser.Browser, query string, match Match) (Result, error) {
	allowed, err := compile(match)
	if err != nil {
		return Result{}, err
	}
	status, err := Refresh(b)
	if err != nil {
		return Result{}, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return Result{}, errors.New("download name or unique substring is required")
	}
	var candidates []Item
	for _, item := range status.Items {
		name := normalizedName(item.Name)
		if item.Warning && strings.Contains(strings.ToLower(name), query) && allowed(name) {
			candidates = append(candidates, item)
		}
	}
	if len(candidates) != 1 {
		return Result{}, fmt.Errorf("%d allowlisted blocked downloads match %q", len(candidates), query)
	}
	return keepItem(b, status, candidates[0])
}

func keepItem(b *browser.Browser, status Status, item Item) (Result, error) {
	name := normalizedName(item.Name)
	sid, _, err := b.On(status.Tab)
	if err != nil {
		return Result{}, err
	}
	b.SetPump(sid, true)
	click := func(inPage bool) (bool, error) {
		if inPage {
			var dom struct {
				Clicked bool `json:"clicked"`
				Matches int  `json:"matches"`
			}
			if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%s)", clickKeepJS, browser.JSArg(name)), &dom); err != nil {
				return false, fmt.Errorf("click Keep in edge://downloads: %w", err)
			}
			if !dom.Clicked {
				return false, fmt.Errorf("edge://downloads exposed %d matching item(s) for %q but could not click Keep", dom.Matches, name)
			}
			return true, nil
		}
		var dom struct {
			Found   bool    `json:"found"`
			Matches int     `json:"matches"`
			X       float64 `json:"x"`
			Y       float64 `json:"y"`
		}
		if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%s)", locateKeepJS, browser.JSArg(name)), &dom); err != nil {
			return false, fmt.Errorf("locate Keep for %q in edge://downloads: %w", name, err)
		}
		if !dom.Found {
			return false, fmt.Errorf("edge://downloads exposed %d matching item(s) for %q but no Keep control", dom.Matches, name)
		}
		if err := b.Mouse(sid, dom.X, dom.Y, "left"); err != nil {
			return false, fmt.Errorf("click Keep for %q in edge://downloads: %w", name, err)
		}
		return true, nil
	}
	if _, err := click(false); err != nil {
		return Result{}, err
	}
	verification := time.Now().Add(30 * time.Second)
	nextClick := time.Now().Add(3 * time.Second)
	attempts := 1
	for {
		b.Tick(sid, 250*time.Millisecond)
		fresh, err := Refresh(b)
		if err != nil {
			return Result{}, err
		}
		for _, current := range fresh.Items {
			if !strings.EqualFold(normalizedName(current.Name), name) {
				continue
			}
			if current.Warning {
				if attempts < 3 && !time.Now().Before(nextClick) {
					if _, err := click(attempts > 1); err != nil {
						return Result{}, err
					}
					attempts++
					nextClick = time.Now().Add(3 * time.Second)
				}
				break
			}
			current.Saved, err = saved(name)
			if err != nil {
				return Result{}, err
			}
			if current.Saved {
				current.Path = savedPath(name)
				return Result{Download: current, Status: fresh}, nil
			}
		}
		if time.Now().After(verification) {
			return Result{}, fmt.Errorf("download %q still blocked or no nonzero file was found in the Downloads folder after %d Keep attempts", name, attempts)
		}
	}
}

func SnapshotBaseline(b *browser.Browser) (map[string]bool, error) {
	status, err := List(b)
	if err != nil {
		return nil, err
	}
	return baseline(status.Items), nil
}
