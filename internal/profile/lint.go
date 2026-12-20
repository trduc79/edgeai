package profile

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// LintOptions carries the layers to allow and the identity terms that must not
// appear. The terms are values to search for, never printed in a finding.
type LintOptions struct {
	Layers      []string
	UserName    string
	MachineName string
	HomeDir     string
}

// Finding is one lint failure: where and what kind, never the value.
type Finding struct {
	Rule   string
	Path   string
	Detail string
}

func (f Finding) String() string { return fmt.Sprintf("%s: %s: %s", f.Rule, f.Path, f.Detail) }

type lintRule struct{ name, what string }

var lintRules = []lintRule{
	{"allow-list", "a file not in any layer allow-list"},
	{"crypto", "an os_crypt key or an encrypted blob"},
	{"credentials", "a token, key or credential-shaped value"},
	{"identity", "an email, SID, user/machine name or home path"},
	{"paths", "an absolute path"},
	{"hygiene", "a lock file, a torn database or a name the target OS cannot hold"},
}

var (
	reEmail = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reSID   = regexp.MustCompile(`(?i)\bS-1-5-\d+(-\d+)+\b`)
	// An absolute path starts the string or follows a separator such as a quote or a space. Inside a
	// URL ("https://host/home/x") the slash follows a host or path character, so a web path is not a
	// file path.
	reAbsPath   = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9._~%:/\\-])([A-Z]:[\\/]|\\\\[A-Za-z0-9._\-]+\\|/(home|users|root|tmp|var|opt|mnt|srv|etc)/|~[\\/])`)
	reFileURL   = regexp.MustCompile(`(?i)\bfile:/`)
	rePrivKey   = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	reBearer    = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/\-]{10,}`)
	reJWT       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\b`)
	reCredParam = regexp.MustCompile(`(?i)[?&#](access_token|refresh_token|id_token|code|sig|se|sp|sv|signature|password|pwd|apikey|api_key|session|sid|state|x-amz-signature)=`)
	reVersion   = regexp.MustCompile(`^v(10|11|20)[A-Za-z0-9+/=_\-]{16,}$`)
)

// Lint checks a template folder against the rules of PLAN.md §5.7.
func Lint(root string, o LintOptions) ([]Finding, error) {
	var findings []Finding
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		base := filepath.Base(p)
		if MapName(base) != base {
			findings = append(findings, Finding{"hygiene", rel, "name is not portable to every target OS"})
		}
		if d.IsDir() {
			return nil
		}
		if isLockName(base) {
			findings = append(findings, Finding{"hygiene", rel, "lock file"})
		}
		if strings.HasSuffix(base, "-wal") || strings.HasSuffix(base, "-journal") {
			if info, err := d.Info(); err == nil && info.Size() > 0 {
				findings = append(findings, Finding{"hygiene", rel, "torn database (non-empty journal)"})
			}
		}
		if !AllowedFile(rel, o.Layers) {
			findings = append(findings, Finding{"allow-list", rel, "file is not in a layer allow-list"})
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		ff, err := scanFile(rel, f, o)
		if err != nil {
			return err
		}
		findings = append(findings, ff...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Path != findings[j].Path {
			return findings[i].Path < findings[j].Path
		}
		return findings[i].Rule < findings[j].Rule
	})
	return findings, nil
}

func isLockName(base string) bool {
	switch base {
	case "LOCK", "lockfile", "SingletonLock", "SingletonCookie", "SingletonSocket":
		return true
	}
	return strings.HasPrefix(base, "Singleton")
}

// scanFile reads a file in chunks and checks its content. JSON files get
// per-value pointers; everything else is reported at a byte offset.
func scanFile(rel string, r io.Reader, o LintOptions) ([]Finding, error) {
	data, err := io.ReadAll(io.LimitReader(r, 64<<20))
	if err != nil {
		return nil, err
	}
	var out []Finding
	seen := map[string]int{}
	add := func(rule, ptr, detail string) {
		if seen[rule] >= 5 {
			return
		}
		seen[rule]++
		out = append(out, Finding{rule, rel, fmt.Sprintf("%s at %s", detail, ptr)})
	}
	check := func(ptr, s string) {
		for _, issue := range checkString(s, o) {
			add(issue.rule, ptr, issue.detail)
		}
	}
	if v, err := DecodeJSON(data); err == nil {
		walkStrings(v, "", check)
		return out, nil
	}
	// Not JSON: scan the bytes, keeping a small overlap so a pattern split
	// across two reads is still seen once.
	const window = 1 << 20
	br := bufio.NewReader(bytes.NewReader(data))
	var carry []byte
	off := 0
	for {
		buf := make([]byte, window)
		n, err := io.ReadFull(br, buf)
		if n > 0 {
			chunk := append(append([]byte{}, carry...), buf[:n]...)
			for _, issue := range checkBytes(chunk, o, sqliteAllowed(rel)) {
				add(issue.rule, fmt.Sprintf("byte %d", off-len(carry)), issue.detail)
			}
			off += n
			if len(chunk) > 512 {
				carry = chunk[len(chunk)-512:]
			} else {
				carry = chunk
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

type issue struct{ rule, detail string }

func checkString(s string, o LintOptions) []issue {
	var out []issue
	if s == "" {
		return out
	}
	if strings.Contains(s, "os_crypt") {
		out = append(out, issue{"crypto", "os_crypt reference"})
	}
	if reVersion.MatchString(s) {
		out = append(out, issue{"crypto", "encrypted blob prefix"})
	}
	if reJWT.MatchString(s) {
		out = append(out, issue{"credentials", "JWT-shaped value"})
	}
	if m := reCredParam.FindStringSubmatch(s); m != nil {
		out = append(out, issue{"credentials", "credential parameter " + strings.ToLower(m[1])})
	}
	if rePrivKey.MatchString(s) {
		out = append(out, issue{"credentials", "private key"})
	}
	if reBearer.MatchString(s) {
		out = append(out, issue{"credentials", "bearer token"})
	}
	if reEmail.MatchString(s) {
		out = append(out, issue{"identity", "email address"})
	}
	if reSID.MatchString(s) {
		out = append(out, issue{"identity", "Windows SID"})
	}
	if reAbsPath.MatchString(s) || reFileURL.MatchString(s) {
		out = append(out, issue{"paths", "absolute path"})
	}
	lower := strings.ToLower(s)
	if re := userPathRE(o.UserName); re != nil && re.MatchString(s) {
		out = append(out, issue{"identity", "source user name"})
	}
	if re := machineRE(o.MachineName); re != nil && re.MatchString(s) {
		out = append(out, issue{"identity", "source machine name"})
	}
	if o.HomeDir != "" && len(o.HomeDir) > 3 && strings.Contains(lower, strings.ToLower(o.HomeDir)) {
		out = append(out, issue{"identity", "home folder"})
	}
	return out
}

var (
	identMu    sync.Mutex
	identCache = map[string]*regexp.Regexp{}
)

func cachedRE(key, expr string) *regexp.Regexp {
	identMu.Lock()
	defer identMu.Unlock()
	if re, ok := identCache[key]; ok {
		return re
	}
	re := regexp.MustCompile(expr)
	identCache[key] = re
	return re
}

// userPathRE matches the source user name where it identifies someone: as the
// folder after Users or home. A user name is often a common word ("admin"),
// so a bare occurrence in a URL or a title is not a finding.
func userPathRE(name string) *regexp.Regexp {
	if len(name) < 2 {
		return nil
	}
	q := regexp.QuoteMeta(name)
	return cachedRE("u:"+name, `(?i)([\\/](users|home)[\\/]`+q+`([\\/]|$|[^A-Za-z0-9._-]))|^`+q+`$`)
}

// machineRE matches the source machine name as a whole token. A name that is
// also an ordinary word (short, letters only) is skipped: it would flag text,
// not identity.
func machineRE(name string) *regexp.Regexp {
	if len(name) < 5 {
		return nil
	}
	if len(name) < 8 && !strings.ContainsAny(name, "0123456789-_") {
		return nil
	}
	return cachedRE("m:"+name, `(?i)(^|[^A-Za-z0-9_-])`+regexp.QuoteMeta(name)+`($|[^A-Za-z0-9_-])`)
}

// sqliteAllowed are the template files that are SQLite databases by design
// (the history layer). Any other SQLite file is a secret store or unknown.
func sqliteAllowed(rel string) bool {
	for _, f := range LayerFiles[LayerHistory] {
		if rel == "Default/"+f {
			return true
		}
	}
	for _, d := range LayerDirs[LayerHistory] {
		if strings.HasPrefix(rel, "Default/"+d+"/") {
			return true
		}
	}
	return false
}

// checkBytes is checkString for a non-JSON chunk: the same patterns, minus the
// JSON-blob prefix rule which would be too noisy on binary data.
func checkBytes(b []byte, o LintOptions, allowSQLite bool) []issue {
	var out []issue
	s := string(b)
	for _, issue := range checkString(s, o) {
		if issue.rule == "crypto" && issue.detail == "encrypted blob prefix" {
			continue
		}
		out = append(out, issue)
	}
	if !allowSQLite && bytes.Contains(b, []byte("SQLite format 3")) {
		out = append(out, issue{"crypto", "SQLite database (a secret store is never allowed)"})
	}
	return out
}

// walkStrings visits every string in a decoded JSON value with its JSON pointer.
func walkStrings(v any, ptr string, fn func(ptr, s string)) {
	switch x := v.(type) {
	case string:
		fn(ptr, x)
	case []any:
		for i, e := range x {
			walkStrings(e, fmt.Sprintf("%s/%d", ptr, i), fn)
		}
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fn(ptr+"/"+k, k) // the key itself can carry a path or an email
			walkStrings(x[k], ptr+"/"+k, fn)
		}
	}
}
