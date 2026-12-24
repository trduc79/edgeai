package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"edgeai/internal/cdp"
)

func TestIsMicrosoftLoginHost(t *testing.T) {
	for host, want := range map[string]bool{
		"login.microsoftonline.com": true, "LOGIN.MICROSOFTONLINE.COM": true, "login.live.com": true,
		"contoso.b2clogin.com": true, "teams.cloud.microsoft": false, "outlook.office.com": false, "example.com": false,
	} {
		if got := IsMicrosoftLoginHost(host); got != want {
			t.Errorf("IsMicrosoftLoginHost(%q) = %v, want %v", host, got, want)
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

func TestProfileEmail(t *testing.T) {
	dir := t.TempDir()
	ls := `{"profile":{"last_used":"Profile 1","info_cache":{"Default":{"user_name":"me@hotmail.com"},"Profile 1":{"user_name":"  user@example.com "},"Profile 9":{"user_name":""}}}}`
	if err := os.WriteFile(filepath.Join(dir, "Local State"), []byte(ls), 0o600); err != nil {
		t.Fatal(err)
	}
	o := cdp.Options{UserDataDir: dir}
	for profile, want := range map[string]string{"": "user@example.com", "Default": "me@hotmail.com", "Profile 9": "", "Nope": ""} {
		if got := ProfileEmail(o, profile); got != want {
			t.Errorf("ProfileEmail(%q) = %q, want %q", profile, got, want)
		}
	}
	b := New(o)
	t.Setenv("EDGE_LOGIN_EMAIL", "")
	if got := b.LoginEmail("", ""); got != "user@example.com" {
		t.Errorf("profile fallback: %q", got)
	}
	t.Setenv("EDGE_LOGIN_EMAIL", "env@example.com")
	if got := b.LoginEmail("", ""); got != "env@example.com" {
		t.Errorf("env: %q", got)
	}
	if got := b.LoginEmail("flag@example.com", ""); got != "flag@example.com" {
		t.Errorf("flag wins: %q", got)
	}
}

func TestMsLoginNeedsYou(t *testing.T) {
	msg := msLoginNeedsYou("Teams", "ABCD1234FFFF", "user@example.com", "password", true).Error()
	for _, want := range []string{"SIGN-IN NEEDED", "After user@example.com was picked, Microsoft asks for the password", "tab ABCD1234", "(for Teams)", "Nothing was typed"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q: %s", want, msg)
		}
	}
	if m := msLoginNeedsYou("Outlook", "ABCD1234FFFF", "", "verify", false).Error(); !strings.Contains(m, "Microsoft asks for a verification") || strings.Contains(m, "picked") {
		t.Errorf("unpicked verify message: %s", m)
	}
}
