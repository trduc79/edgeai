package powerbi

import (
	"strings"
	"testing"

	"edgeai/internal/browser"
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
	all := []browser.Bookmark{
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

func TestSlicerTranscripts(t *testing.T) {
	l := &PBISlicerList{Page: "Overview", Slicers: []PBISlicer{
		{Index: 0, Name: "Trans. Date", Kind: "date", Selected: []string{"5/12/2026 – 5/15/2026"}},
		{Index: 1, Name: "Gateway", Kind: "dropdown"},
	}, Next: "n"}
	out := l.Transcript()
	for _, want := range []string{"Page: Overview", "0  Trans. Date [date]: 5/12/2026 – 5/15/2026", "1  Gateway [dropdown]: (nothing selected)"} {
		if !strings.Contains(out, want) {
			t.Errorf("slicers transcript lacks %q:\n%s", want, out)
		}
	}
	r := &PBISlicerResult{Slicer: PBISlicer{Name: "Gateway", Kind: "list", Selected: []string{"Nuvei"}}, Action: "set", Before: nil}
	out = r.Transcript()
	for _, want := range []string{"Gateway [list]", "was: (nothing selected)", "now: Nuvei"} {
		if !strings.Contains(out, want) {
			t.Errorf("result transcript lacks %q:\n%s", want, out)
		}
	}
	v := &PBISlicerResult{Slicer: PBISlicer{Name: "Gateway", Kind: "list"}, Action: "values",
		Options: []PBISlicerOption{{"Nuvei", true}, {"Stripe", false}}}
	if out = v.Transcript(); !strings.Contains(out, "* Nuvei") || !strings.Contains(out, "  Stripe") {
		t.Errorf("values transcript wrong:\n%s", out)
	}
}

func TestPowerBISlicerArgs(t *testing.T) {
	c := &Client{}
	for _, tc := range []struct {
		slicer, action string
		values         []string
	}{
		{"Gateway", "set", nil},
		{"Gateway", "range", nil},
		{"Gateway", "range", []string{"a", "b", "c"}},
		{"Gateway", "frobnicate", nil},
		{"", "clear", nil},
	} {
		if _, err := c.PowerBISlicer(PBIOpts{}, tc.slicer, tc.action, tc.values); err == nil {
			t.Errorf("PowerBISlicer(%q, %q, %v) should fail before touching the browser", tc.slicer, tc.action, tc.values)
		}
	}
}

func TestMatchDrillPoint(t *testing.T) {
	pts := []PBIDrillPoint{{Index: 0, Series: "Blockfort", Label: "568133.52"}, {Index: 1, Series: "OnRamp", Label: "449057.39"}, {Index: 2, Series: "USDT Exchange", Label: "175845.8"}}
	if p, err := matchDrillPoint(pts, "1"); err != nil || p.Series != "OnRamp" {
		t.Errorf("index: %v %v", p, err)
	}
	if p, err := matchDrillPoint(pts, "usdt exchange"); err != nil || p.Index != 2 {
		t.Errorf("words: %v %v", p, err)
	}
	if _, err := matchDrillPoint(pts, "9"); err == nil {
		t.Error("missing index should fail")
	}
	if _, err := matchDrillPoint(pts, "nothing"); err == nil || !strings.Contains(err.Error(), "no match") || !strings.Contains(err.Error(), "OnRamp") {
		t.Errorf("no match should list the points, got %v", err)
	}
	if _, err := matchDrillPoint(pts, "5"); err == nil {
		t.Error("an out-of-range index must not fall back to a text match")
	}
	dup := append(pts, PBIDrillPoint{Index: 3, Series: "OnRamp", Label: "1.0"})
	if _, err := matchDrillPoint(dup, "onramp"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("two matches should be ambiguous, got %v", err)
	}
}

func TestDrillTranscripts(t *testing.T) {
	l := &PBIDrillList{Page: "Overview", Visuals: []PBIDrillVisual{
		{Index: 0, Type: "areaChart"},
		{Index: 1, Type: "lineStackedColumnComboChart", Title: "GTV", Drillable: true, Mode: "off", Can: map[string]bool{"up": true, "mode": true, "expand": true}},
	}}
	out := l.Transcript()
	for _, want := range []string{"0  areaChart: no hierarchy", `1  lineStackedColumnComboChart "GTV": drill down off; can: up, mode, expand`} {
		if !strings.Contains(out, want) {
			t.Errorf("list transcript lacks %q:\n%s", want, out)
		}
	}
	r := &PBIDrillResult{Visual: PBIDrillVisual{Index: 1, Type: "pivotTable"}, Action: "up",
		Before: &PBIDrillView{Text: "Month\nMay"}, After: &PBIDrillView{Text: "Quarter\nQ2", Mode: "off", Can: map[string]bool{"up": true}}}
	out = r.Transcript()
	for _, want := range []string{"was: Month, May", "now: Quarter, Q2", "can: up"} {
		if !strings.Contains(out, want) {
			t.Errorf("result transcript lacks %q:\n%s", want, out)
		}
	}
}

func TestPowerBIDrillArgs(t *testing.T) {
	c := &Client{}
	for _, tc := range []struct {
		visual, action string
		args           []string
	}{
		{"1", "sideways", nil},
		{"1", "down", nil},
		{"1", "mode", nil},
		{"1", "mode", []string{"maybe"}},
		{"", "up", nil},
	} {
		if _, err := c.PowerBIDrill(PBIOpts{}, tc.visual, tc.action, tc.args); err == nil {
			t.Errorf("PowerBIDrill(%q, %q, %v) should fail before touching the browser", tc.visual, tc.action, tc.args)
		}
	}
	// Only drill commands may ever be clicked from a data point's menu: never Include / Exclude.
	for action, labels := range pbiDrillMenuLabels {
		for _, l := range labels {
			if strings.EqualFold(l, "Include") || strings.EqualFold(l, "Exclude") || !strings.Contains(strings.ToLower(l), "drill") && !strings.Contains(strings.ToLower(l), "level") {
				t.Errorf("menu label %q for %q is not a drill command", l, action)
			}
		}
	}
}
