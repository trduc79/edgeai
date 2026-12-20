package profile

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PrefChange is one preference Edge dropped or rewrote after instantiate.
type PrefChange struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// Doctor compares the Preferences of a running instance with the baseline
// saved at instantiate time and names every setting that did not survive.
func Doctor(instanceDir string) ([]PrefChange, error) {
	baseRaw, err := os.ReadFile(filepath.Join(instanceDir, "edgeai", "instantiated-prefs.json"))
	if err != nil {
		return nil, fmt.Errorf("no baseline for this profile (instantiate it again): %w", err)
	}
	curRaw, err := os.ReadFile(filepath.Join(instanceDir, "Default", "Preferences"))
	if err != nil {
		return nil, err
	}
	bv, err := DecodeJSON(baseRaw)
	if err != nil {
		return nil, err
	}
	cv, err := DecodeJSON(curRaw)
	if err != nil {
		return nil, err
	}
	base := map[string]string{}
	cur := map[string]string{}
	flattenPrefs(bv, "", base)
	flattenPrefs(cv, "", cur)
	keys := make([]string, 0, len(base))
	for k := range base {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []PrefChange
	for _, k := range keys {
		want := base[k]
		got, ok := cur[k]
		switch {
		case !ok:
			out = append(out, PrefChange{Key: k, Reason: prefReason(k) + ": dropped"})
		case got != want:
			out = append(out, PrefChange{Key: k, Reason: prefReason(k) + ": changed"})
		}
	}
	return out, nil
}

func prefReason(pointer string) string {
	// The allow-list uses dotted keys; walk up the pointer until one matches.
	parts := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	allowed := false
	for i := len(parts); i > 0 && !allowed; i-- {
		allowed = allowedPref(strings.Join(parts[:i], "."))
	}
	if !allowed {
		return "not in the Preferences allow-list"
	}
	return "Edge reset or rewrote it"
}

// flattenPrefs turns a JSON tree into pointer -> canonical value.
func flattenPrefs(v any, ptr string, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			out[ptr] = "{}"
			return
		}
		for k, e := range x {
			flattenPrefs(e, ptr+"/"+k, out)
		}
	case []any:
		b, _ := CanonicalJSON(x)
		out[ptr] = string(bytes.TrimSpace(b))
	default:
		b, _ := CanonicalJSON(x)
		out[ptr] = string(bytes.TrimSpace(b))
	}
}
