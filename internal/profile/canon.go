package profile

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CanonicalJSON re-serialises a value with sorted keys, two-space indent and a
// trailing newline. The same input always gives the same bytes.
func CanonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodeJSON decodes JSON keeping numbers exact (they become json.Number).
func DecodeJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// canonicalTar writes a deterministic tar of root: sorted members, fixed
// mtime, uid/gid 0 and no user names. include filters relative slash paths.
func canonicalTar(root string, created time.Time, include func(rel string) bool) ([]byte, error) {
	type ent struct {
		rel string
		abs string
		dir bool
	}
	var ents []ent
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
		if include != nil && !include(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		ents = append(ents, ent{rel: rel, abs: p, dir: d.IsDir()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].rel < ents[j].rel })

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range ents {
		info, err := os.Lstat(e.abs)
		if err != nil {
			return nil, err
		}
		switch {
		case info.Mode().IsDir():
			hdr := &tar.Header{Name: e.rel, Typeflag: tar.TypeDir, Mode: 0o700,
				ModTime: created.UTC(), Uid: 0, Gid: 0}
			if err := tw.WriteHeader(hdr); err != nil {
				return nil, err
			}
		case info.Mode().IsRegular():
			hdr := &tar.Header{Name: e.rel, Typeflag: tar.TypeReg, Mode: 0o600,
				Size: info.Size(), ModTime: created.UTC(), Uid: 0, Gid: 0}
			if err := tw.WriteHeader(hdr); err != nil {
				return nil, err
			}
			f, err := os.Open(e.abs)
			if err != nil {
				return nil, err
			}
			_, err = io.Copy(tw, f)
			f.Close()
			if err != nil {
				return nil, err
			}
		default:
			// A template holds only regular files and folders; a link is a way
			// out of the template and is refused.
			return nil, fmt.Errorf("template contains a non-regular file: %s", e.rel)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ContentID is the template id: SHA-256 of the canonical tar of the content,
// excluding template.json and checksums.sha256 (which cannot contain their own
// hash). It is stable across machines and runs.
func ContentID(root string, created time.Time) (string, error) {
	b, err := canonicalTar(root, created, func(rel string) bool {
		return rel != "template.json" && rel != "checksums.sha256"
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// WriteChecksums writes checksums.sha256 for every template file except
// template.json (which carries the id) and the checksum file itself.
func WriteChecksums(root string) error {
	var lines []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "checksums.sha256" || rel == "template.json" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+rel)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(lines)
	return os.WriteFile(filepath.Join(root, "checksums.sha256"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// VerifyChecksums checks every line of checksums.sha256.
func VerifyChecksums(root string) error {
	b, err := os.ReadFile(filepath.Join(root, "checksums.sha256"))
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		want, rel, ok := strings.Cut(line, "  ")
		if !ok {
			return fmt.Errorf("bad checksum line: %q", line)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			return fmt.Errorf("%s: checksum mismatch", rel)
		}
	}
	return nil
}

// ReadTemplate loads template.json from a template folder.
func ReadTemplate(root string) (Template, error) {
	var t Template
	b, err := os.ReadFile(filepath.Join(root, "template.json"))
	if err != nil {
		return t, err
	}
	err = json.Unmarshal(b, &t)
	return t, err
}

// WriteTemplate writes template.json canonically.
func WriteTemplate(root string, t Template) error {
	b, err := CanonicalJSON(t)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "template.json"), b, 0o600)
}

// FinalizeTemplate maps file names for the target OSes, computes the template
// id and writes template.json and checksums.sha256. The manifest is updated in
// place.
func FinalizeTemplate(root string, t *Template, created time.Time) error {
	names, err := MapTree(root)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		b, err := CanonicalJSON(names)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(root, "edgeai"), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, "edgeai", "names.json"), b, 0o600); err != nil {
			return err
		}
	}
	id, err := ContentID(root, created)
	if err != nil {
		return err
	}
	t.TemplateID = id
	if err := WriteTemplate(root, *t); err != nil {
		return err
	}
	return WriteChecksums(root)
}
