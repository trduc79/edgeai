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

func TestProfileEmail(t *testing.T) {
	dir := t.TempDir()
	ls := `{"profile":{"last_used":"Profile 1","info_cache":{"Default":{"user_name":"me@hotmail.com"},"Profile 1":{"user_name":"  edwin@or.xyz "},"Profile 9":{"user_name":""}}}}`
	if err := os.WriteFile(filepath.Join(dir, "Local State"), []byte(ls), 0o600); err != nil {
		t.Fatal(err)
	}
	o := cdp.Options{UserDataDir: dir}
	for profile, want := range map[string]string{"": "edwin@or.xyz", "Default": "me@hotmail.com", "Profile 9": "", "Nope": ""} {
		if got := ProfileEmail(o, profile); got != want {
			t.Errorf("ProfileEmail(%q) = %q, want %q", profile, got, want)
		}
	}
	b := New(o)
	t.Setenv("EDGE_LOGIN_EMAIL", "")
	if got := b.LoginEmail("", ""); got != "edwin@or.xyz" {
		t.Errorf("profile fallback: %q", got)
	}
	t.Setenv("EDGE_LOGIN_EMAIL", "env@or.xyz")
	if got := b.LoginEmail("", ""); got != "env@or.xyz" {
		t.Errorf("env: %q", got)
	}
	if got := b.LoginEmail("flag@or.xyz", ""); got != "flag@or.xyz" {
		t.Errorf("flag wins: %q", got)
	}
}

func TestMsLoginNeedsYou(t *testing.T) {
	msg := msLoginNeedsYou("Teams", "ABCD1234FFFF", "edwin@or.xyz", "password", true).Error()
	for _, want := range []string{"SIGN-IN NEEDED", "After edwin@or.xyz was picked, Microsoft asks for the password", "tab ABCD1234", "(for Teams)", "Nothing was typed"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q: %s", want, msg)
		}
	}
	if m := msLoginNeedsYou("Outlook", "ABCD1234FFFF", "", "verify", false).Error(); !strings.Contains(m, "Microsoft asks for a verification") || strings.Contains(m, "picked") {
		t.Errorf("unpicked verify message: %s", m)
	}
}
