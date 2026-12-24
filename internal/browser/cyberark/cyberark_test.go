package cyberark

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
)

func TestLoadConfigRequiresEnvironmentURL(t *testing.T) {
	t.Setenv(baseEnv, "")
	t.Setenv(edgeBaseEnv, "")
	if _, err := LoadConfig(); err == nil || !strings.Contains(err.Error(), baseEnv) {
		t.Fatalf("LoadConfig error = %v", err)
	}
}

func TestLoadConfigBuildsPagesWithoutDefaultHost(t *testing.T) {
	t.Setenv(baseEnv, "https://vault.example.test/base?ignored=1")
	t.Setenv(edgeBaseEnv, "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Origin.String() != "https://vault.example.test" {
		t.Errorf("origin = %q", cfg.Origin)
	}
	if cfg.Accounts.Path != accountsPath {
		t.Errorf("accounts path = %q", cfg.Accounts.Path)
	}
	if cfg.SAML.Path != samlPath {
		t.Errorf("SAML path = %q", cfg.SAML.Path)
	}
}

func TestLoadConfigRejectsCredentialsAndHTTP(t *testing.T) {
	for _, value := range []string{"http://vault.example.test", "https://user:pass@vault.example.test"} {
		t.Setenv(baseEnv, value)
		if _, err := LoadConfig(); err == nil {
			t.Errorf("LoadConfig(%q) succeeded", value)
		}
	}
}

func TestPickAccount(t *testing.T) {
	rows := []Account{
		{Index: 0, Alias: "prod", Account: "Production | prod"},
		{Index: 1, Alias: "test", Account: "Test | test"},
	}
	if got, err := pickAccount(rows, "prod"); err != nil || got.Index != 0 {
		t.Fatalf("alias: got %+v, %v", got, err)
	}
	if _, err := pickAccount(rows, "Production"); err == nil {
		t.Fatal("real row text was accepted instead of an alias")
	}
}

func TestLoadAliasesUsesGouiPrefixAndRedactsUsername(t *testing.T) {
	aliases, err := loadAliases([]string{
		"EDGEAI_CYBERARK_OLD_USERNAME=old_user",
		"GOUI_CYBERARK_ABC_USERNAME=real_user",
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := aliasRows([]Account{{
		Index: 0,
		Cells: []string{"real_user", "server.example", "Domain_real_user"},
	}}, aliases)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Alias != "abc" || rows[0].Username != "real_user" {
		t.Fatalf("mapping = %+v", rows[0])
	}
	if strings.Contains(rows[0].Account, "real_user") || strings.Contains(strings.Join(rows[0].Cells, "|"), "real_user") {
		t.Fatalf("username was not redacted: %+v", rows[0])
	}
	if got := rows[0].Cells[2]; got != "Domain_abc" {
		t.Fatalf("embedded username was not redacted: %q", got)
	}
}

func TestLoadAliasesRejectsInvalidAliasAndDuplicateUsername(t *testing.T) {
	for _, env := range [][]string{
		{"GOUI_CYBERARK_1BAD_USERNAME=user"},
		{"GOUI_CYBERARK_A_USERNAME=user", "GOUI_CYBERARK_B_USERNAME=user"},
	} {
		if _, err := loadAliases(env); err == nil {
			t.Fatalf("loadAliases(%v) succeeded", env)
		}
	}
}

func TestConfiguredVMPrefersGouiAndNormalizesAliasCase(t *testing.T) {
	t.Setenv("EDGEAI_CYBERARK_PROD_VM", "edge-vm")
	t.Setenv("GOUI_CYBERARK_PROD_VM", "goui-vm")
	if got := configuredVM("PrOd"); got != "goui-vm" {
		t.Errorf("configuredVM = %q", got)
	}
	t.Setenv("GOUI_CYBERARK_PROD_VM", "")
	if got := configuredVM("PROD"); got != "edge-vm" {
		t.Errorf("fallback configuredVM = %q", got)
	}
}

func TestConfiguredEmailUsesPrivateEnvironment(t *testing.T) {
	t.Setenv(emailEnv, " user@example.test ")
	client := New(browser.New(cdp.Options{}))
	if got := client.configuredEmail(); got != "user@example.test" {
		t.Errorf("configuredEmail = %q", got)
	}
}

func TestConfiguredEmailFallsBackToEdgeProfile(t *testing.T) {
	t.Setenv(emailEnv, "")
	dir := t.TempDir()
	localState := `{"profile":{"last_used":"Default","info_cache":{"Default":{"user_name":"profile@example.test"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "Local State"), []byte(localState), 0o600); err != nil {
		t.Fatal(err)
	}
	client := New(browser.New(cdp.Options{UserDataDir: dir}))
	if got := client.configuredEmail(); got != "profile@example.test" {
		t.Errorf("configuredEmail = %q", got)
	}
}

func TestRedactPrivateEmailFromOutput(t *testing.T) {
	const email = "User@example.test"
	for _, value := range []string{email, url.QueryEscape(email)} {
		if got := redactPrivateEmail("sign in as "+value, email); strings.Contains(strings.ToLower(got), strings.ToLower(value)) {
			t.Errorf("redactPrivateEmail(%q) = %q", value, got)
		}
	}
}

func TestPasskeyWindowClassification(t *testing.T) {
	for _, tc := range []struct {
		title, class string
		want         bool
	}{
		{"Windows Security", "Credential Dialog Xaml Host", true},
		{"", "Credential Dialog Xaml Host", true},
		{"Use your passkey", "Chrome_WidgetWin_1", true},
		{"Security key", "Xaml_WindowedPopupClass", true},
		{"Microsoft Edge", "Chrome_WidgetWin_1", false},
		{"Windows Security", "ApplicationFrameWindow", false},
	} {
		if got := isPasskeyWindow(tc.title, tc.class); got != tc.want {
			t.Errorf("isPasskeyWindow(%q, %q) = %v", tc.title, tc.class, got)
		}
	}
}

func TestChooserMachines(t *testing.T) {
	machines := chooserMachines(map[string]any{"machines": []any{
		map[string]any{"index": float64(0), "name": "machine-one"},
		map[string]any{"index": float64(1), "name": "machine-two"},
	}})
	if len(machines) != 2 || machines[1].Index != 1 || machines[1].Name != "machine-two" {
		t.Fatalf("chooserMachines = %+v", machines)
	}
}

func TestEnvironmentDoesNotExposeValueInError(t *testing.T) {
	const secret = "https://private.invalid"
	t.Setenv(baseEnv, secret)
	_ = os.Setenv("UNRELATED", secret)
	_, err := LoadConfig()
	if err != nil && strings.Contains(err.Error(), secret) {
		t.Fatal("error disclosed configured URL")
	}
}
