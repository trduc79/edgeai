package browser

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// JSArg encodes v as a JavaScript literal, for building in-page calls.
func JSArg(v any) string { j, _ := json.Marshal(v); return string(j) }

// OneLine collapses whitespace and shortens s to n runes.
func OneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

var sinceAge = regexp.MustCompile(`^(\d+)\s*([hdw])$`)

// ParseSince accepts 2025-01-31, 2025-01-31T10:00, RFC 3339, or a relative age
// such as 12h, 7d, 2w.
func ParseSince(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if m := sinceAge.FindStringSubmatch(strings.ToLower(s)); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := map[string]time.Duration{"h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		return time.Now().Add(-time.Duration(n) * unit), nil
	}
	for _, f := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("--since %q: use a date (2025-01-31), a date and time (2025-01-31T09:00) or an age (12h, 7d, 2w)", s)
}

// FoldText lower-cases and strips accents (Vietnamese and other Latin scripts)
// the same way the in-page matcher does.
func FoldText(s string) string {
	var r strings.Builder
	for _, c := range strings.ToLower(s) {
		if f, ok := accentFold[c]; ok {
			c = f
		}
		r.WriteRune(c)
	}
	return strings.Join(strings.Fields(r.String()), " ")
}

var accentFold = func() map[rune]rune {
	m := map[rune]rune{'đ': 'd'}
	groups := map[rune]string{
		'a': "àáảãạăằắẳẵặâầấẩẫậäåā",
		'e': "èéẻẽẹêềếểễệëē",
		'i': "ìíỉĩịïî",
		'o': "òóỏõọôồốổỗộơờớởỡợöø",
		'u': "ùúủũụưừứửữựüû",
		'y': "ỳýỷỹỵÿ",
		'c': "ç",
		'n': "ñ",
	}
	for base, chars := range groups {
		for _, c := range chars {
			m[c] = base
		}
	}
	return m
}()
