package profile

import "strings"

// LayerFiles are the per-profile files each layer may hold, relative to the
// profile folder ("Default"). Everything else is excluded until it is reviewed
// and added here.
var LayerFiles = map[string][]string{
	LayerBase:    {"Preferences", "Bookmarks", "Custom Dictionary.txt"},
	LayerHistory: {"History", "Favicons", "Top Sites", "Shortcuts"},
	LayerTabs:    {},
}

// LayerDirs are the per-profile folders a layer may hold.
var LayerDirs = map[string][]string{
	LayerHistory:        {"Edge Collections"},
	LayerExtensionFiles: {"Extensions"},
}

// TemplateFiles are the root files a template always has. template.json and
// checksums.sha256 are written by the pipeline itself.
var TemplateFiles = map[string]bool{
	"Local State":      true,
	"template.json":    true,
	"checksums.sha256": true,
}

// EdgeAIFiles are the files under edgeai/.
var EdgeAIFiles = map[string]bool{
	"extensions.json": true,
	"policies.json":   true,
	"tabs.json":       true,
	"names.json":      true,
}

func hasLayer(layers []string, name string) bool {
	for _, l := range layers {
		if l == name {
			return true
		}
	}
	return false
}

// AllowedFile reports whether a template-relative slash path may exist in a
// template with these layers.
func AllowedFile(rel string, layers []string) bool {
	if TemplateFiles[rel] {
		return true
	}
	if strings.HasPrefix(rel, "edgeai/") {
		return EdgeAIFiles[strings.TrimPrefix(rel, "edgeai/")]
	}
	if !strings.HasPrefix(rel, "Default/") {
		return false
	}
	rest := strings.TrimPrefix(rel, "Default/")
	for _, layer := range layers {
		for _, f := range LayerFiles[layer] {
			if rest == f {
				return true
			}
		}
		for _, d := range LayerDirs[layer] {
			if strings.HasPrefix(rest, d+"/") {
				return true
			}
		}
	}
	return false
}
