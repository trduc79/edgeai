package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// InstantiateOptions controls where a template becomes an instance.
type InstantiateOptions struct {
	Name    string
	Replace bool // delete an existing instance (and its sign-ins) first
	// Merge merges into an existing folder that Edge has already initialised
	// (PLAN.md §5.8: start Edge once on the empty folder, close it, then merge),
	// keeping its own Local State, key and stores.
	Merge bool
}

// Instantiated is the result of merging a template into an instance folder.
type Instantiated struct {
	Dir      string
	Template Template
}

// Instantiate creates an instance from a template. An existing instance's own
// Local State and Preferences keys are preserved: Edge's target-native key and
// stores are never replaced by the template.
func Instantiate(templateDir, dest string, o InstantiateOptions) (*Instantiated, error) {
	t, err := ReadTemplate(templateDir)
	if err != nil {
		return nil, err
	}
	created, err := time.Parse(time.RFC3339, t.Created)
	if err != nil {
		return nil, fmt.Errorf("template.json created: %w", err)
	}
	// Lint at the start of instantiate too: a template folder can be edited
	// after it was built.
	if err := checkTemplate(templateDir, t, created); err != nil {
		return nil, err
	}
	if _, err := os.Stat(dest); err == nil {
		switch {
		case o.Replace:
			if err := os.RemoveAll(dest); err != nil {
				return nil, err
			}
		case o.Merge:
		default:
			return nil, fmt.Errorf("%s already exists (use --replace, which deletes the instance and its sign-ins)", dest)
		}
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return nil, err
	}
	err = filepath.WalkDir(templateDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(templateDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if rel == "template.json" || rel == "checksums.sha256" || strings.HasPrefix(rel, "edgeai/") {
			return nil
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		switch rel {
		case "Local State":
			return mergeJSONFile(target, p, false)
		case "Default/Preferences":
			return mergeJSONFile(target, p, true)
		default:
			return copyFile(target, p)
		}
	})
	if err != nil {
		return nil, err
	}
	// The doctor baseline is what the template asked for, not the merged file:
	// Edge's own keys change all the time and are not findings.
	if b, err := os.ReadFile(filepath.Join(templateDir, "Default", "Preferences")); err == nil {
		if err := os.MkdirAll(filepath.Join(dest, "edgeai"), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dest, "edgeai", "instantiated-prefs.json"), b, 0o600); err != nil {
			return nil, err
		}
	}
	meta, err := CanonicalJSON(map[string]any{"kind": "imported", "name": o.Name, "templateId": t.TemplateID, "created": t.Created})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dest, "edgeai-profile.json"), meta, 0o600); err != nil {
		return nil, err
	}
	return &Instantiated{Dir: dest, Template: t}, nil
}

// mergeJSONFile merges src into dst: with templateWins, values from src replace
// dst's; otherwise dst's values win and only missing keys are added.
func mergeJSONFile(dst, src string, templateWins bool) error {
	sb, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	sv, err := DecodeJSON(sb)
	if err != nil {
		return err
	}
	var dv any = map[string]any{}
	if db, err := os.ReadFile(dst); err == nil {
		if dv, err = DecodeJSON(db); err != nil {
			return err
		}
	}
	sm, ok := sv.(map[string]any)
	if !ok {
		return copyFile(dst, src)
	}
	dm, ok := dv.(map[string]any)
	if !ok {
		dm = map[string]any{}
	}
	if templateWins {
		dm = mergeMaps(dm, sm)
	} else {
		dm = mergeMaps(sm, dm)
	}
	b, err := CanonicalJSON(dm)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}

// mergeMaps returns a copy of a with b merged in (b wins per key).
func mergeMaps(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		am, aok := out[k].(map[string]any)
		bm, bok := v.(map[string]any)
		if aok && bok {
			out[k] = mergeMaps(am, bm)
			continue
		}
		out[k] = v
	}
	return out
}
