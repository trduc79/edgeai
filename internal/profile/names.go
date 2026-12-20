package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// reservedNames are Windows device names, reserved with or without an
// extension.
var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// MapName turns one path element into a name every supported OS can hold.
func MapName(name string) string {
	if name == "" || name == "." || name == ".." {
		return "_"
	}
	var b strings.Builder
	for _, r := range name {
		switch r {
		case ':', '*', '?', '"', '<', '>', '|':
			fmt.Fprintf(&b, "%%%02x", r)
		case 0:
			b.WriteString("%00")
		default:
			b.WriteRune(r)
		}
	}
	s := b.String()
	// Windows strips trailing dots and spaces, which silently changes a name.
	for len(s) > 0 && (s[len(s)-1] == '.' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1] + "_"
	}
	if s == "" {
		s = "_"
	}
	base := s
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if reservedNames[strings.ToUpper(base)] {
		s = "_" + s
	}
	return s
}

// bump makes "x" unique among names already taken: x~2, x~3, ...
func bump(name string, taken map[string]bool) string {
	for n := 2; ; n++ {
		if i := strings.LastIndex(name, "~"); i >= 0 {
			if _, err := fmt.Sscanf(name[i:], "~%d", new(int)); err == nil {
				name = name[:i]
			}
		}
		c := fmt.Sprintf("%s~%d", name, n)
		if !taken[strings.ToLower(c)] {
			return c
		}
	}
}

// MapTree renames every entry under root to a cross-OS name and returns the
// map original-relative -> mapped-relative (full paths on both sides, so a
// child of a renamed folder is recorded with the folder's new name). Case twins
// (legal on Linux) get a ~2 suffix; the mapping is recorded so a re-export
// returns the original names on the original OS.
func MapTree(root string) (map[string]string, error) {
	mapped := map[string]string{}
	join := func(a, b string) string {
		if a == "" {
			return b
		}
		return a + "/" + b
	}
	var walk func(dir, origRel, newRel string) error
	walk = func(dir, origRel, newRel string) error {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
		// Names that stay as they are claim their slot first, so a renamed
		// entry can never take the name of one that is not renamed.
		taken := map[string]bool{}
		for _, e := range ents {
			if MapName(e.Name()) == e.Name() && !taken[strings.ToLower(e.Name())] {
				taken[strings.ToLower(e.Name())] = true
			}
		}
		type ren struct{ from, to, tmp string }
		var renames []ren
		final := make([]string, len(ents))
		seen := map[string]bool{}
		for i, e := range ents {
			to := MapName(e.Name())
			if to == e.Name() && !seen[strings.ToLower(to)] {
				seen[strings.ToLower(to)] = true
				final[i] = to
				continue
			}
			for taken[strings.ToLower(to)] {
				to = bump(to, taken)
			}
			taken[strings.ToLower(to)] = true
			final[i] = to
			renames = append(renames, ren{
				from: filepath.Join(dir, e.Name()),
				to:   filepath.Join(dir, to),
				tmp:  filepath.Join(dir, fmt.Sprintf(".edgeai-rename-%d", i)),
			})
			mapped[join(origRel, e.Name())] = join(newRel, to)
		}
		// Two phases so a swap (A -> b, b -> A) cannot collide.
		for _, r := range renames {
			if err := os.Rename(r.from, r.tmp); err != nil {
				return err
			}
		}
		for _, r := range renames {
			if err := os.Rename(r.tmp, r.to); err != nil {
				return err
			}
		}
		for i, e := range ents {
			if e.IsDir() {
				if err := walk(filepath.Join(dir, final[i]), join(origRel, e.Name()), join(newRel, final[i])); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, "", ""); err != nil {
		return nil, err
	}
	return mapped, nil
}
