package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"edgeai/internal/cdp"
)

func TestPowerBIKind(t *testing.T) {
	for in, want := range map[string]string{
		"https://app.powerbi.com/groups/me/apps/a1/reports/r1/ReportSection1?ctid=x":                                 "report",
		"https://app.powerbi.com/groups/ws/reports/r1":                                                               "report",
		"https://app.powerbi.com/groups/me/dashboards/d1":                                                            "dashboard",
		"https://app.powerbi.com/groups/me/apps/a1":                                                                  "app",
		"https://app.powerbi.com/browse/recent?ctid=x&experience=power-bi":                                           "home",
		"https://app.powerbi.com/singleSignOn?ctid=x":                                                                "other",
		"https://app.fabric.microsoft.com/groups/ws/reports/r1":                                                      "report",
		"https://msit.powerbi.com/home":                                                                              "home",
		"https://blog.crossjoin.co.uk/2024/05/12/the-partialbatch-commit-mode-in-the-power-bi-enhanced-refresh-api/": "",
		"https://login.microsoftonline.com/x/oauth2?redirect_uri=https://app.powerbi.com/signin":                     "",
		"https://example.com/app.powerbi.com/reports/x":                                                              "",
		"https://notpowerbi.com/reports/x":                                                                           "",
	} {
		if got := PowerBIKind(in); got != want {
			t.Errorf("PowerBIKind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickPBIBookmark(t *testing.T) {
	all := []Bookmark{
		{Index: 0, Title: "Docs", URL: "https://learn.microsoft.com/x"},
		{Index: 1, Title: "Wallet Transaction Report - Power BI", URL: "https://app.powerbi.com/groups/me/apps/a/reports/r1/p1"},
		{Index: 2, Title: "Power BI Prod", URL: "https://app.powerbi.com/browse/recent"},
		{Index: 3, Title: "Power BI blog", URL: "https://blog.example.com/power-bi"},
		{Index: 4, Title: "MID Reconciliation Report - Power BI", URL: "https://app.powerbi.com/groups/me/apps/a/reports/r2/p2"},
	}
	if bm, err := pickPBIBookmark(all, "1"); err != nil || bm.Index != 1 {
		t.Errorf("index 1: %v %v", bm, err)
	}
	if _, err := pickPBIBookmark(all, "3"); err == nil {
		t.Error("bookmark 3 is not Power BI, want an error")
	}
	if _, err := pickPBIBookmark(all, "0"); err == nil {
		t.Error("bookmark 0 is not Power BI, want an error")
	}
	if bm, err := pickPBIBookmark(all, "mid recon"); err != nil || bm.Index != 4 {
		t.Errorf("words: %v %v", bm, err)
	}
	if _, err := pickPBIBookmark(all, "report"); err == nil || !strings.Contains(err.Error(), "match") {
		t.Errorf("two matches should list candidates, got %v", err)
	}
	if _, err := pickPBIBookmark(all, ""); err == nil {
		t.Error("empty should fail")
	}
}

func TestPBITranscript(t *testing.T) {
	p := &PBIPage{Title: "Wallet Transaction Report - Report — Power BI", Page: "Overview 1/3", Updated: "9/9/26",
		Visuals: []PBIVisual{
			{Type: "textbox", Text: "PBI will be sunset on 31st Dec 2026."},
			{Type: "slicer", Label: "Trans. Date", Title: "Date", Selected: []string{"5/12/2026 – 5/15/2026"}},
			{Type: "slicer", Title: "TYPE_3", Selected: nil},
			{Type: "cardVisual", Items: []PBIItem{{"GTV", "€ 1,262,273"}, {"Latest", ""}}},
			{Type: "pivotTable", Columns: []string{"Date", "Total"}, Rows: [][]string{{"15/05/2026", "€ 325,230"}}, More: true},
			{Type: "pivotTable"},
			{Type: "lineChart", Title: "GTV", Text: "€ 0.0M\nMay 12", Points: []string{"Nuvei", "16393.21"}, PointsMore: 3},
		},
		Filters:  []string{"Source is (All)"},
		Warnings: []string{"w1"},
	}
	out := p.Transcript()
	for _, want := range []string{
		"Report: Wallet Transaction Report", "Page: Overview 1/3", "Data updated: 9/9/26",
		"PBI will be sunset", "Trans. Date [Date]: 5/12/2026 – 5/15/2026", "TYPE_3: (nothing selected)",
		"GTV: € 1,262,273", "Date | Total", "15/05/2026 | € 325,230", "the table scrolls", "no rows rendered",
		"axes and legend: € 0.0M, May 12", "Nuvei | 16393.21 (+3 more)", "Source is (All)", "Note: w1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("transcript lacks %q:\n%s", want, out)
		}
	}
}

func TestPowerBIWorkspaceURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://app.powerbi.com/groups/me/apps/eec69a65-08f8/reports/17e97186-4e4f/452ef230?ctid=x&experience=power-bi": "https://app.powerbi.com/groups/me/reports/17e97186-4e4f/452ef230?ctid=x&experience=power-bi",
		"https://app.powerbi.com/groups/me/reports/17e97186-4e4f/452ef230":                                               "",
		"https://app.powerbi.com/browse/recent":                                                                          "",
	} {
		if got := PowerBIWorkspaceURL(in); got != want {
			t.Errorf("PowerBIWorkspaceURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPBIFieldsTranscript(t *testing.T) {
	f := &PBIFields{Report: "Wallet Transaction Report", Page: "Overview 1/3", Visuals: []PBIVisualFields{
		{Name: "Gross Transaction Volume", Group: "Header / Sub", Type: "Matrix", Wells: []PBIWell{
			{Well: "Rows", Fields: []PBIFieldRef{{Name: "Date", Table: "DIM_DATE", Column: "DATE_KEY"}}},
			{Well: "Columns", Fields: []PBIFieldRef{{Name: "Gateway", Table: "FP", Column: "FP Gateway"}}},
			{Well: "Values", Fields: []PBIFieldRef{{Name: "Selected Measure", Table: "DIM_MEASURES", Column: "Selected Measure"}}},
			{Well: "Tooltips"}}, Filters: []string{"Date is on or after 1/1/2020", "Gateway is (All)"}},
		{Name: "Text box", Wells: []PBIWell{}},
		{Name: "Card", Wells: []PBIWell{{Well: "Tooltips"}}, Filters: []string{"X is (All)"}},
	}, Warnings: []string{"w"}}
	out := f.Transcript()
	for _, want := range []string{"Gross Transaction Volume [Matrix]  (in Header / Sub)", "Rows           'DIM_DATE'[DATE_KEY] as Date",
		"'FP'[FP Gateway] as Gateway", "'DIM_MEASURES'[Selected Measure]\n", "filter         Date is on or after 1/1/2020", "(no fields)", "Note: w"} {
		if !strings.Contains(out, want) {
			t.Errorf("transcript lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"Tooltips", "X is (All)", "Gateway is (All)"} {
		if strings.Contains(out, not) {
			t.Errorf("transcript should not show %q:\n%s", not, out)
		}
	}
}

func TestIsPBILoginPage(t *testing.T) {
	for _, c := range []struct {
		host, path string
		want       bool
	}{
		{"login.microsoftonline.com", "/e3a9/oauth2/v2.0/authorize", true},
		{"login.live.com", "/", true},
		{"app.powerbi.com", "/singleSignOn", true},
		{"app.powerbi.com", "/signin", true},
		{"app.powerbi.com", "/groups/me/reports/r1", false},
		{"example.com", "/singleSignOn", false},
	} {
		if got := isPBILoginPage(c.host, c.path); got != c.want {
			t.Errorf("isPBILoginPage(%q, %q) = %v, want %v", c.host, c.path, got, c.want)
		}
	}
}

func TestIsMicrosoftLoginHost(t *testing.T) {
	for host, want := range map[string]bool{
		"login.microsoftonline.com": true, "LOGIN.MICROSOFTONLINE.COM": true, "login.live.com": true,
		"contoso.b2clogin.com": true, "teams.cloud.microsoft": false, "outlook.office.com": false, "example.com": false,
	} {
		if got := isMicrosoftLoginHost(host); got != want {
			t.Errorf("isMicrosoftLoginHost(%q) = %v, want %v", host, got, want)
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
