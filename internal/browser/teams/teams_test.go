package teams

import (
	"strings"
	"testing"
)

func TestTeamsFlavor(t *testing.T) {
	for in, want := range map[string]string{
		"https://teams.live.com/v2/":                 "personal",
		"https://teams.cloud.microsoft/":             "work",
		"https://teams.microsoft.com/v2/?ctx=chat":   "work",
		"https://login.microsoftonline.com/common/x": "",
		"https://example.com/teams.live.com":         "",
	} {
		if got := TeamsFlavor(in); got != want {
			t.Errorf("TeamsFlavor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanLegacy(t *testing.T) {
	photo := `<URIObject uri="https://api.asm.skype.com/v1/objects/0-x" type="Picture.1" width="1">To view this shared photo, go to: <a href="https://login.skype.com/x">https://login.skype.com/x</a><OriginalName v="image.png"></OriginalName></URIObject>`
	if got := cleanLegacy(photo); got != "[shared picture: image.png]" {
		t.Errorf("URIObject: %q", got)
	}
	link := `see <a href="https://teams.live.com/l/invite/X" title="t" target="_blank">https://teams.live.com/l/invite/X</a> &amp; more`
	if got := cleanLegacy(link); got != "see https://teams.live.com/l/invite/X & more" {
		t.Errorf("anchor: %q", got)
	}
	for _, plain := range []string{"a < b and c > d", "x <3", "no markup"} {
		if got := cleanLegacy(plain); got != plain {
			t.Errorf("plain text changed: %q -> %q", plain, got)
		}
	}
}

func TestTranscript(t *testing.T) {
	l := &TeamsChatLog{Account: "personal", Chat: "An Vo", ChatID: "19:x@thread.v2", Shown: 2, Complete: true,
		Messages: []TeamsMessage{
			{ID: "1", Time: "2025-09-18T07:23:28.373Z", Author: "An Vo", Text: "line one\nline two", Edited: true},
			{ID: "2", Time: "2025-09-18T07:24:00Z", Author: "Sam Example", Text: "ok",
				ReplyTo: &TeamsQuote{Author: "An Vo", Time: "9/18/2025", Text: "line one"}, Reactions: []string{"1 Like"}, Files: []string{"a.pdf"}},
		}}
	s := l.Transcript()
	for _, want := range []string{"Teams (personal) chat: An Vo  [id 19:x@thread.v2]", "start of the conversation reached",
		"An Vo: line one\n    line two (edited)", "↳ replying to An Vo (9/18/2025): line one", "files: a.pdf", "reactions: 1 Like"} {
		if !strings.Contains(s, want) {
			t.Errorf("transcript lacks %q:\n%s", want, s)
		}
	}
}

func TestMessageTimeFallsBackToID(t *testing.T) {
	m := TeamsMessage{ID: "1758180208421"}
	if m.t().IsZero() || m.t().Year() != 2025 {
		t.Errorf("t() = %v", m.t())
	}
}
