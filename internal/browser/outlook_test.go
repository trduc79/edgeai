package browser

import (
	"strings"
	"testing"
	"time"
)

func TestMailFlavor(t *testing.T) {
	for in, want := range map[string]string{
		"https://outlook.cloud.microsoft/mail/":                 "work",
		"https://outlook.cloud.microsoft/mail/inbox/id/AAQk%3D": "work",
		"https://outlook.office.com/mail/":                      "work",
		"https://outlook.office365.com/mail/inbox":              "work",
		"https://outlook.live.com/mail/0/":                      "personal",
		"https://outlook.cloud.microsoft/calendar/":             "",
		"https://outlook.cloud.microsoft/mailbox":               "",
		"https://login.microsoftonline.com/mail/":               "",
		"https://example.com/outlook.live.com/mail/":            "",
	} {
		if got := MailFlavor(in); got != want {
			t.Errorf("MailFlavor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseMailTime(t *testing.T) {
	for in, want := range map[string]string{
		"Mon 12/14/2026 9:30 AM":  "2026-12-14 09:30",
		"Tue 12/15/2026 12:05 PM": "2026-12-15 12:05",
		"12/3/2026 4:00 PM":       "2026-12-03 16:00",
		"Mon 12/14/2026 21:30":    "2026-12-14 21:30",
	} {
		got := parseMailTime(in)
		if got.IsZero() || got.Format("2006-01-02 15:04") != want || got.Location() != time.Local {
			t.Errorf("parseMailTime(%q) = %v, want %s", in, got, want)
		}
	}
	for _, bad := range []string{"", "yesterday", "Mon 14/12/2026 9:30", "Thứ Hai 14/12/2026"} {
		if got := parseMailTime(bad); !got.IsZero() {
			t.Errorf("parseMailTime(%q) = %v, want zero", bad, got)
		}
	}
}

func TestMailTranscript(t *testing.T) {
	th := &MailThread{Subject: "Weekly sync", Folder: "Inbox", Collapsed: 2,
		Warnings: []string{"was unread"},
		Messages: []MailMessage{{From: "A B", To: []string{"C D", "E F"}, Cc: []string{"G H"}, Time: "Mon 12/14/2026 9:30 AM",
			Text: "Hello", Attachments: []string{"Excel - q3.xlsx 12 KB"}}}}
	got := th.Transcript()
	for _, want := range []string{"Subject: Weekly sync", "Folder: Inbox", "=== Message 1 of 1 ===", "From: A B",
		"To: C D; E F", "Cc: G H", "Date: Mon 12/14/2026 9:30 AM", "Attachments: Excel - q3.xlsx 12 KB", "\nHello",
		"2 earlier message(s)", "Note: was unread"} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript lacks %q:\n%s", want, got)
		}
	}
	if strings.HasSuffix(got, "\n") {
		t.Errorf("transcript should not end with a newline")
	}
}

// The in-page library is built into the binary as a string, so a typo would
// only show up in a live Outlook tab. It must at least be a balanced expression.
func TestMailLibShape(t *testing.T) {
	if !strings.HasPrefix(mailLib, "(() => {") || !strings.HasSuffix(mailLib, "})()") {
		t.Fatal("mailLib must be an arrow-function expression evaluated immediately")
	}
	for _, m := range []string{"state()", "folders()", "openFolder(", "rows()", "listSig()", "listTop()", "growList()", "openRow(", "message()", "searchState()", "exitSearch()", "resolveFolder(", "describeRow(", "moveRow(", "expandAll(", "collapse("} {
		if !strings.Contains(mailLib, strings.TrimSuffix(strings.TrimSuffix(m, "()"), "(")+"(") {
			t.Errorf("mailLib lacks method %s", m)
		}
	}
	if strings.ContainsRune(mailLib, '`') {
		t.Error("mailLib must not contain a backtick (it lives in a Go raw string)")
	}
}
