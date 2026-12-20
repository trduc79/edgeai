// Package profile builds, checks, packages and materialises portable Edge
// profile templates.
//
// A template is secret-free and target-neutral: an allow-listed set of files
// with paths and machine identity removed. An instance is a user-data-dir Edge
// has actually run on; it owns its cookies, keys and sign-ins, which never
// leave it: a profile moves as a template and signs in again on the target
// (see docs/PLAN.md §3-§5).
package profile

// Schema is the version of template.json this build writes.
const Schema = 1

// Layers a template can hold.
const (
	LayerBase           = "base"
	LayerHistory        = "history"
	LayerTabs           = "tabs"
	LayerExtensionFiles = "extension-files"
)

// Source records where a template came from, without identity: no user name,
// machine name or email address.
type Source struct {
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	EdgeChannel   string `json:"edgeChannel,omitempty"`
	EdgeVersion   string `json:"edgeVersion,omitempty"`
	ProfileFolder string `json:"profileFolder,omitempty"`
}

// Scrubbed counts what the sanitizers removed. Counts only, never values.
type Scrubbed struct {
	Bookmarks int `json:"bookmarks"`
	Tabs      int `json:"tabs"`
	Prefs     int `json:"prefs"`
}

// LintSummary is the result of the last lint gate.
type LintSummary struct {
	Passed bool `json:"passed"`
	Rules  int  `json:"rules"`
}

// Template is template.json: everything a target needs to know about a
// template. It is safe to show in a ticket.
type Template struct {
	Schema         int         `json:"schema"`
	Name           string      `json:"name"`
	Kind           string      `json:"kind"` // clone | managed
	TemplateID     string      `json:"templateId"`
	Parent         string      `json:"parent,omitempty"`
	Sequence       int         `json:"sequence,omitempty"`
	Base           string      `json:"base,omitempty"`
	Signer         string      `json:"signer,omitempty"`
	Layers         []string    `json:"layers"`
	Source         Source      `json:"source"`
	MinEdgeVersion int         `json:"minEdgeVersion,omitempty"`
	PrefsAllowList int         `json:"prefsAllowList"`
	Scrubbed       Scrubbed    `json:"scrubbed"`
	Extensions     int         `json:"extensions"`
	Created        string      `json:"created"`
	CreatedBy      string      `json:"createdBy"`
	Lint           LintSummary `json:"lint"`
}

// Extension is one entry of edgeai/extensions.json.
type Extension struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Source  string `json:"source"` // store | files
	Pinned  bool   `json:"pinned,omitempty"`
}

// HasLayer reports whether a template includes a layer.
func (t Template) HasLayer(name string) bool {
	for _, l := range t.Layers {
		if l == name {
			return true
		}
	}
	return false
}
