package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// DefaultPolicies is the managed-profile policy set of PLAN.md §7.4. Values
// with ${...} are bound at launch, so nothing environment-specific is stored.
func DefaultPolicies() map[string]any {
	return map[string]any{
		"SyncDisabled":                 true,
		"PasswordManagerEnabled":       false,
		"AutofillCreditCardEnabled":    false,
		"AutofillAddressEnabled":       false,
		"HideFirstRunExperience":       true,
		"DefaultBrowserSettingEnabled": false,
		"MetricsReportingEnabled":      false,
		"PromptForDownloadLocation":    false,
		"DownloadDirectory":            "${EDGEAI_DOWNLOADS_DIR}",
		"BrowserAddPersonEnabled":      false,
		"BrowserGuestModeEnabled":      false,
		"ExtensionInstallBlocklist":    []string{"*"},
		"URLAllowlist":                 []string{},
		"URLBlocklist":                 []string{},
	}
}

// CreateManaged makes an empty managed template: our layout, our policies, no
// personal data.
func CreateManaged(dest, name, edgeVersion string) (Template, error) {
	if err := os.MkdirAll(filepath.Join(dest, "Default"), 0o700); err != nil {
		return Template{}, err
	}
	if err := os.MkdirAll(filepath.Join(dest, "edgeai"), 0o700); err != nil {
		return Template{}, err
	}
	if err := os.WriteFile(filepath.Join(dest, "Local State"), LocalState(), 0o600); err != nil {
		return Template{}, err
	}
	if err := os.WriteFile(filepath.Join(dest, "Default", "Preferences"), []byte("{}\n"), 0o600); err != nil {
		return Template{}, err
	}
	ext, _ := CanonicalJSON([]Extension{})
	if err := os.WriteFile(filepath.Join(dest, "edgeai", "extensions.json"), ext, 0o600); err != nil {
		return Template{}, err
	}
	pol, _ := CanonicalJSON(DefaultPolicies())
	if err := os.WriteFile(filepath.Join(dest, "edgeai", "policies.json"), pol, 0o600); err != nil {
		return Template{}, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	t := Template{
		Schema:         Schema,
		Name:           name,
		Kind:           "managed",
		Layers:         []string{LayerBase},
		Source:         Source{OS: runtime.GOOS, Arch: runtime.GOARCH, EdgeVersion: edgeVersion},
		PrefsAllowList: 1,
		Created:        now.Format(time.RFC3339),
		CreatedBy:      "edgeai",
	}
	if err := WriteTemplate(dest, t); err != nil {
		return t, err
	}
	if err := FinalizeTemplate(dest, &t, now); err != nil {
		return t, err
	}
	findings, err := Lint(dest, LintOptions{Layers: t.Layers})
	if err != nil {
		return t, err
	}
	t.Lint = LintSummary{Passed: len(findings) == 0, Rules: len(lintRules)}
	if err := WriteTemplate(dest, t); err != nil {
		return t, err
	}
	if len(findings) > 0 {
		return t, fmt.Errorf("lint failed for a new managed template: %v", findings)
	}
	return t, nil
}
