package slack

import (
	"strings"
	"testing"
)

func TestIsSlack(t *testing.T) {
	for u, want := range map[string]bool{
		"https://app.slack.com/client/T1/C1": true, "https://coinweb.slack.com/ssb/redirect": true,
		"https://example.com/slack.com": false, "https://notslack.com/": false, "https://teams.cloud.microsoft/": false,
	} {
		if got := IsSlack(u); got != want {
			t.Errorf("IsSlack(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestIDsAndOrder(t *testing.T) {
	if !isID("C0AUM2PRLA3") || !isID("D01ABCDEF9") || isID("general") || isID("Cabc") {
		t.Error("isID")
	}
	if !tsLess("1797405336.631169", "1797405986.151879") || tsLess("1797405986.151879", "1797405336.631169") {
		t.Error("tsLess")
	}
}

func TestTranscript(t *testing.T) {
	l := &ChannelLog{Workspace: "W", Channel: "general", ChannelID: "C1", Shown: 1, Complete: true, Messages: []Message{
		{ID: "1.1", Time: "2026-12-17T09:00:00Z", Author: "Ann", Text: "hi\nthere", Reactions: []string{"2 :+1:"}, Replies: "1 reply"}}}
	out := l.Transcript()
	for _, want := range []string{"W — #general — 1 message(s)", "Ann: hi", "    there", "reactions: 2 :+1:", "↳ 1 reply (thread id 1.1)"} {
		if !strings.Contains(out, want) {
			t.Errorf("transcript lacks %q:\n%s", want, out)
		}
	}
}
