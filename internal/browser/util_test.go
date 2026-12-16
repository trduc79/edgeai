package browser

import (
	"testing"
	"time"
)

func TestParseSince(t *testing.T) {
	d, err := ParseSince("2025-01-31")
	if err != nil || d.Format("2006-01-02 15:04") != "2025-01-31 00:00" || d.Location() != time.Local {
		t.Errorf("date: %v %v", d, err)
	}
	if d, err := ParseSince("2025-01-31T09:30"); err != nil || d.Hour() != 9 || d.Minute() != 30 {
		t.Errorf("date+time: %v %v", d, err)
	}
	r, err := ParseSince("7d")
	if err != nil || time.Since(r) < 7*24*time.Hour-time.Minute || time.Since(r) > 7*24*time.Hour+time.Minute {
		t.Errorf("7d: %v %v", r, err)
	}
	if z, err := ParseSince(""); err != nil || !z.IsZero() {
		t.Errorf("empty: %v %v", z, err)
	}
	if _, err := ParseSince("last tuesday"); err == nil {
		t.Error("expected an error for an unknown format")
	}
}

func TestFoldText(t *testing.T) {
	if FoldText("Cám  ƠN em") != "cam on em" || FoldText("Đào Võ") != "dao vo" {
		t.Errorf("fold: %q %q", FoldText("Cám  ƠN em"), FoldText("Đào Võ"))
	}
}
