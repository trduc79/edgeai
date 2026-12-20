package profile

import "errors"

// errNotObject is returned when a JSON file that must be an object is not.
var errNotObject = errors.New("expected a JSON object")

// bookmarkNodeFields are the only fields kept from a bookmark node. Checksums
// and sync metadata are dropped; Edge recomputes them.
var bookmarkNodeFields = []string{
	"type", "name", "url", "guid", "id", "date_added", "date_modified", "date_last_used", "children",
}

// sanitizeNode keeps an allow-listed node, scrubs its URL and recurses. A node
// whose URL had to be dropped entirely is removed unless it has children.
func sanitizeNode(v any, scrubbed *int) (any, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	out := map[string]any{}
	for _, f := range bookmarkNodeFields {
		val, ok := m[f]
		if !ok {
			continue
		}
		switch f {
		case "url":
			s, _ := val.(string)
			clean, removed := ScrubURL(s)
			if len(removed) > 0 {
				*scrubbed = *scrubbed + 1
			}
			if clean == "" {
				continue
			}
			out["url"] = clean
		case "children":
			kids, _ := val.([]any)
			kept := []any{}
			for _, k := range kids {
				if n, ok := sanitizeNode(k, scrubbed); ok {
					kept = append(kept, n)
				}
			}
			out["children"] = kept
		default:
			out[f] = val
		}
	}
	if _, hasURL := out["url"]; !hasURL && out["type"] == "url" {
		return nil, false
	}
	// Edge refuses a Bookmarks file whose folder has no children list (it
	// treats the file as corrupt), so a folder always keeps one, even empty.
	if out["type"] == "folder" {
		if _, ok := out["children"]; !ok {
			out["children"] = []any{}
		}
	} else {
		delete(out, "children")
	}
	return out, true
}

// SanitizeBookmarks drops checksums and sync metadata, keeps the folder tree
// and scrubs every URL. It returns canonical JSON and the number of URLs that
// changed.
func SanitizeBookmarks(raw []byte) ([]byte, int, error) {
	root, err := jsonObject(raw)
	if err != nil {
		return nil, 0, err
	}
	scrubbed := 0
	out := map[string]any{}
	if v, ok := root["version"]; ok {
		out["version"] = v
	}
	if roots, ok := root["roots"].(map[string]any); ok {
		cleanRoots := map[string]any{}
		for name, node := range roots {
			if n, ok := sanitizeNode(node, &scrubbed); ok {
				cleanRoots[name] = n
			}
		}
		out["roots"] = cleanRoots
	}
	b, err := rawJSON(out)
	return b, scrubbed, err
}
