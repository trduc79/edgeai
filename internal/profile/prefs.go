package profile

import "strings"

// pathLike matches values that name a location on some machine. A preference
// whose value matches is dropped rather than rewritten: it is machine state,
// and the target regenerates it.
var pathLikePrefixes = []string{
	`\\`, "//",
	"/home/", "/users/", "/root/", "/tmp/", "/var/", "/opt/", "/mnt/", "/srv/", "/etc/",
	"~/", `~\`,
}

func looksLikePath(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if len(s) >= 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/') && isASCIILetter(s[0]) {
		return true
	}
	lower := strings.ToLower(s)
	for _, p := range pathLikePrefixes {
		if strings.HasPrefix(lower, strings.ToLower(p)) {
			return true
		}
	}
	return strings.HasPrefix(lower, "file://")
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func pathful(v any) bool {
	switch x := v.(type) {
	case string:
		return looksLikePath(x)
	case []any:
		for _, e := range x {
			if pathful(e) {
				return true
			}
		}
	case map[string]any:
		for k, e := range x {
			if looksLikePath(k) || pathful(e) {
				return true
			}
		}
	}
	return false
}

// prefExact is the reviewed allow-list of scalar Preferences keys.
var prefExact = map[string]bool{
	"browser.show_home_button":      true,
	"bookmark_bar.show_on_all_tabs": true,
	"homepage":                      true,
	"homepage_is_newtabpage":        true,
	"session.restore_on_startup":    true,
	"session.startup_urls":          true,
	"intl.accept_languages":         true,
	"spellcheck.dictionaries":       true,
	"spellcheck.use_autocorrect":    true,
	"translate.enabled":             true,
	"download.prompt_for_download":  true,
	"extensions.pinned_extensions":  true,
}

// prefPrefixes are trees that are portable as a whole, with per-entry checks.
var prefPrefixes = []string{
	"webkit.webprefs.",
	"partition.default_zoom_level.",
	"partition.per_host_zoom_levels.",
	"profile.content_settings.exceptions.",
	"translate.",
}

// prefDenied are trees that hold identity, account or device state even though
// they might look harmless.
var prefDenied = []string{
	"profile.avatar.", "account_info", "sync.", "media.default_",
	"extensions.settings", "protection.", "signin.", "edge.account",
}

func deniedPref(key string) bool {
	for _, p := range prefDenied {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// allowedPref reports whether a dotted Preferences key (browser.show_home_button)
// is kept as a whole.
func allowedPref(key string) bool {
	if deniedPref(key) {
		return false
	}
	if prefExact[key] {
		return true
	}
	for _, p := range prefPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// cleanPrefValue scrubs URLs and filters per-site permission entries down to
// their setting.
func cleanPrefValue(key string, v any) any {
	if strings.HasPrefix(key, "profile.content_settings.exceptions.") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		out := map[string]any{}
		for origin, entry := range m {
			if looksLikePath(origin) || pathful(entry) {
				continue
			}
			if em, ok := entry.(map[string]any); ok {
				if s, ok := em["setting"]; ok {
					out[origin] = map[string]any{"setting": s}
					continue
				}
			}
		}
		return out
	}
	switch x := v.(type) {
	case string:
		if cleaned, _ := ScrubURL(x); cleaned != x {
			return cleaned
		}
		return x
	case []any:
		for i := range x {
			x[i] = cleanPrefValue("", x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = cleanPrefValue("", x[k])
		}
		return x
	}
	return v
}

// mayHoldAllowed reports whether an allow-listed key lives below key, so the
// walk has to go into it.
func mayHoldAllowed(key string) bool {
	p := key + "."
	for k := range prefExact {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	for _, x := range prefPrefixes {
		if strings.HasPrefix(x, p) {
			return true
		}
	}
	return false
}

func emptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// sanitizePrefTree walks the nested Preferences object (Edge stores
// {"browser":{"show_home_button":true}}, not dotted keys) and keeps the
// allow-listed subtrees. kept counts allow-listed keys kept, dropped every key
// left out at the level where it was decided.
func sanitizePrefTree(prefix string, m map[string]any, kept, dropped *int) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch {
		case deniedPref(key) || looksLikePath(k):
			*dropped++
		case allowedPref(key):
			// Per-site permissions are filtered entry by entry; anything else
			// that holds a path anywhere is machine state and is dropped whole.
			if !strings.HasPrefix(key, "profile.content_settings.exceptions.") && pathful(v) {
				*dropped++
				continue
			}
			if c := cleanPrefValue(key, v); !emptyValue(c) {
				out[k] = c
				*kept++
			} else {
				*dropped++
			}
		default:
			sub, ok := v.(map[string]any)
			if !ok || !mayHoldAllowed(key) {
				*dropped++
				continue
			}
			if t := sanitizePrefTree(key, sub, kept, dropped); len(t) > 0 {
				out[k] = t
			}
		}
	}
	return out
}

// SanitizePreferences keeps only allow-listed, path-free, machine-free keys.
// It returns canonical JSON, how many allow-listed keys were kept and how many
// keys were left out.
func SanitizePreferences(raw []byte) ([]byte, int, int, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []byte("{}\n"), 0, 0, nil
	}
	v, err := DecodeJSON(raw)
	if err != nil {
		return nil, 0, 0, err
	}
	root, ok := v.(map[string]any)
	if !ok {
		return nil, 0, 0, errNotObject
	}
	kept, dropped := 0, 0
	out := sanitizePrefTree("", root, &kept, &dropped)
	b, err := CanonicalJSON(out)
	return b, kept, dropped, err
}

// LocalState generates a minimal Local State: one profile, no os_crypt, no
// metrics client id, no variations, no account identity. Edge fills in its own
// fields on first start.
func LocalState() []byte {
	v := map[string]any{
		"profile": map[string]any{
			"last_used": "Default",
			"info_cache": map[string]any{
				"Default": map[string]any{"name": "EdgeAI"},
			},
		},
	}
	b, _ := CanonicalJSON(v) // a map of strings always encodes
	return b
}

// jsonObject is a small helper for the sanitizers.
func jsonObject(raw []byte) (map[string]any, error) {
	v, err := DecodeJSON(raw)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errNotObject
	}
	return m, nil
}

// rawJSON re-encodes a value without HTML escaping.
func rawJSON(v any) ([]byte, error) { return CanonicalJSON(v) }
