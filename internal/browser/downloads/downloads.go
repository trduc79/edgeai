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

const listJS = `(() => {
  const app = document.querySelector('downloads-full-page-app');
  const list = app?.shadowRoot?.querySelector('downloads-list');
  const items = list?.shadowRoot ? [...list.shadowRoot.querySelectorAll('download-item')] : [];
  const flat = root => {
    const out = [];
    const walk = node => {
      for (const e of node.querySelectorAll('*')) {
        out.push(e);
        if (e.shadowRoot) walk(e.shadowRoot);
      }
    };
    walk(root);
    return out;
  };
  return items.map(item => {
    const root = item.shadowRoot;
    const text = (root?.textContent || '').replace(/\\s+/g, ' ').trim();
    const controls = root ? flat(root).filter(e => /^(BUTTON|A|MAI-BUTTON)$/.test(e.tagName) ||
      ['button','link'].includes(e.getAttribute('role'))) : [];
    const actions = controls.map(e => (e.getAttribute('aria-label') || e.innerText || e.textContent || '')
      .replace(/\\s+/g, ' ').trim()).filter(Boolean);
    const keep = controls.find(e => /(^|\\s)Keep($|\\s)/i.test(
      (e.getAttribute('aria-label') || e.innerText || e.textContent || '').replace(/\\s+/g, ' ').trim()));
    const rect = keep?.getBoundingClientRect();
    let name = text;
    const warning = text.toLowerCase().includes('could harm your device');
    const marker = warning ? ' could harm your device' : '';
    if (marker) {
      const i = text.toLowerCase().indexOf(marker);
      name = text.slice(0, i) + ' could harm your device. Do you want to keep it anyway?';
    } else if (actions.length) {
      name = text;
      for (const action of actions) {
        const i = name.indexOf(action);
        if (i >= 0) name = name.slice(0, i);
      }
    }
    return {name: name.trim(), warning, actions,
      x: rect ? rect.left + rect.width / 2 : 0,
      y: rect ? rect.top + rect.height / 2 : 0};
  });
})()`

const keepJS = `name => {
  const app = document.querySelector('downloads-full-page-app');
  const list = app?.shadowRoot?.querySelector('downloads-list');
  const items = list?.shadowRoot ? [...list.shadowRoot.querySelectorAll('download-item')] : [];
  const walk = root => {
    const out = [];
    for (const e of root.querySelectorAll('*')) {
      out.push(e);
      if (e.shadowRoot) out.push(...walk(e.shadowRoot));
    }
    return out;
  };
  const normalized = text => {
    let value = text.replace(/\\s+/g, ' ').trim();
    const i = value.toLowerCase().indexOf(' could harm your device');
    return i >= 0 ? value.slice(0, i).trim() : value;
  };
  const matches = items.filter(item => {
    const text = normalized(item.shadowRoot?.textContent || '');
    return text.toLowerCase() === name.toLowerCase();
  });
  if (matches.length !== 1) return {clicked:false, matches:matches.length};
  const controls = walk(matches[0].shadowRoot);
  const keep = controls.find(e => /^Keep$/i.test((e.getAttribute('aria-label') || e.textContent || '')
    .replace(/\\s+/g, ' ').trim()));
  const button = keep?.matches?.('button,a') ? keep : keep?.shadowRoot?.querySelector('button,a');
  if (!button) return {clicked:false, matches:1};
  button.click();
  return {clicked:true, matches:1};
}`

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
	status, err := List(b)
	if err != nil {
		return status, err
	}
	if _, err := b.Reload(status.Tab); err != nil {
		return status, fmt.Errorf("refresh hidden edge://downloads: %w", err)
	}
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
		time.Sleep(300 * time.Millisecond)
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
	var dom struct {
		Clicked bool `json:"clicked"`
		Matches int  `json:"matches"`
	}
	if err := b.EvalIn(sid, fmt.Sprintf("(%s)(%s)", keepJS, browser.JSArg(name)), &dom); err != nil {
		return Result{}, fmt.Errorf("invoke Keep for %q in edge://downloads: %w", name, err)
	}
	if !dom.Clicked {
		return Result{}, fmt.Errorf("edge://downloads exposed %d matching item(s) for %q but no Keep control", dom.Matches, name)
	}
	verification := time.Now().Add(8 * time.Second)
	for {
		fresh, err := Refresh(b)
		if err != nil {
			return Result{}, err
		}
		for _, current := range fresh.Items {
			if !strings.EqualFold(normalizedName(current.Name), name) {
				continue
			}
			if current.Warning {
				break
			}
			current.Saved, err = saved(name)
			if err != nil {
				return Result{}, err
			}
			if current.Saved {
				return Result{Download: current, Status: fresh}, nil
			}
		}
		if time.Now().After(verification) {
			return Result{}, fmt.Errorf("download %q left its warning state but no nonzero file was found in the Downloads folder", name)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func SnapshotBaseline(b *browser.Browser) (map[string]bool, error) {
	status, err := List(b)
	if err != nil {
		return nil, err
	}
	return baseline(status.Items), nil
}
