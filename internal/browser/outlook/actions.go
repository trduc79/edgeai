package outlook

// Outlook on the web: changing a message in place (read/unread, flag). Both use
// the quick-action buttons that Outlook shows on a hovered list row, so the
// message is never opened (nothing is marked as read by accident). Every action
// previews by default and only acts with Confirm, like `mail move`.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// MailActOpts is shared by the in-place message actions.
type MailActOpts struct {
	Confirm bool // false = preview only
}

// mailTarget resolves the message an action is about. Rows of the Drafts folder
// are refused: touching one opens it for editing and Outlook may re-save it.
func (b *Client) mailTarget(o MailOpts, spec string) (sid, folder, id string, row MailRow, st mailState, err error) {
	if strings.TrimSpace(spec) == "" {
		err = errors.New("say which message (index or id from `mail list`, or words from the sender or subject)")
		return
	}
	if sid, _, st, err = b.mailTab(o); err != nil {
		return
	}
	if folder, err = b.mailPrepare(sid, o, st); err != nil {
		return
	}
	if strings.EqualFold(folder, "Drafts") {
		err = errors.New("this is the Drafts folder: touching a draft opens it for editing and Outlook may re-save it, so mail actions refuse it")
		return
	}
	if id, _, err = b.mailResolve(sid, spec, o); err != nil {
		return
	}
	if id == "" {
		err = errors.New("no message given")
		return
	}
	var r struct {
		OK    bool
		Row   MailRow
		Error string
	}
	if err = b.mailCall(sid, "describeRow("+browser.JSArg(id)+")", &r); err != nil {
		return
	}
	if !r.OK {
		err = errors.New(r.Error)
		return
	}
	row = r.Row
	return
}

func mailBrief(r MailRow) map[string]any {
	return map[string]any{"from": r.From, "subject": r.Subject, "time": r.Time, "unread": r.Unread, "flagged": r.Flagged}
}

// mailRowButtonClick hovers the row and clicks its quick-action button whose label
// matches re (real mouse). It reports the label it clicked.
func (b *Client) mailRowButtonClick(sid, id string, re *regexp.Regexp) (string, error) {
	var seen []string
	for try := 0; try < 6; try++ {
		if _, err := b.mailHoverRow(sid, id); err != nil {
			return "", err
		}
		var r struct {
			OK      bool
			Error   string
			Buttons []struct {
				Label string
				Shown bool
				X, Y  float64
			}
		}
		if err := b.mailCall(sid, "rowButtons("+browser.JSArg(id)+")", &r); err != nil {
			return "", err
		}
		if !r.OK {
			return "", errors.New(r.Error)
		}
		seen = seen[:0]
		for _, bt := range r.Buttons {
			seen = append(seen, bt.Label)
			if bt.Shown && re.MatchString(bt.Label) {
				return bt.Label, b.Mouse(sid, bt.X, bt.Y, "left")
			}
		}
		b.Tick(sid, 300*time.Millisecond)
	}
	return "", fmt.Errorf("the row has no visible %s button (buttons: %s)", re, strings.Join(seen, " | "))
}

// mailRowState re-reads the row after an action, waiting until ok(row) holds.
func (b *Client) mailRowState(sid, id string, ok func(MailRow) bool) (MailRow, bool) {
	var last MailRow
	for i := 0; i < 15; i++ {
		var r struct {
			OK  bool
			Row MailRow
		}
		if b.mailCall(sid, "describeRow("+browser.JSArg(id)+")", &r) == nil && r.OK {
			last = r.Row
			if ok(last) {
				return last, true
			}
		}
		b.Tick(sid, 300*time.Millisecond)
	}
	return last, false
}

// restoreMailUnread marks a message that was unread before it was opened unread again, once the message
// has been read (--preserve-read-status). It returns warnings for what could not be restored.
func (b *Client) restoreMailUnread(sid, id string) []string {
	var r struct {
		OK  bool
		Row MailRow
	}
	b.Tick(sid, 2*time.Second) // Outlook marks the message read a moment after it opens
	if err := b.mailCall(sid, "describeRow("+browser.JSArg(id)+")", &r); err != nil || !r.OK {
		return []string{"this message was unread; it could not be found again to mark it unread, so it may stay read"}
	}
	if r.Row.Unread {
		return nil // Outlook did not mark it read
	}
	if _, err := b.mailRowButtonClick(sid, id, regexp.MustCompile(`(?i)^mark as unread$`)); err != nil {
		return []string{fmt.Sprintf("this message was unread and could not be marked unread again: %v", err)}
	}
	if _, ok := b.mailRowState(sid, id, func(r MailRow) bool { return r.Unread }); !ok {
		return []string{"clicked \"Mark as unread\", but the message did not become unread"}
	}
	return nil
}

// MailMark marks a message read or unread (read = true: read).
func (b *Client) MailMark(o MailOpts, spec string, read bool, a MailActOpts) (map[string]any, error) {
	sid, folder, id, row, st, err := b.mailTarget(o, spec)
	if err != nil {
		return nil, err
	}
	want := map[bool]string{true: "read", false: "unread"}[read]
	out := map[string]any{"account": MailFlavor(st.URL), "folder": folder, "id": id, "message": mailBrief(row), "mark": want}
	if row.Unread == !read {
		out["changed"], out["note"] = false, "already "+want
		return out, nil
	}
	if !a.Confirm {
		out["changed"], out["dryRun"] = false, true
		out["next"] = "nothing was changed. Repeat with --yes (MCP: confirm=true) to mark it " + want
		return out, nil
	}
	re := regexp.MustCompile(`(?i)^mark as ` + want + `$`)
	if _, err := b.mailRowButtonClick(sid, id, re); err != nil {
		return nil, err
	}
	after, ok := b.mailRowState(sid, id, func(r MailRow) bool { return r.Unread == !read })
	if !ok {
		return nil, fmt.Errorf("clicked, but the message did not become %s", want)
	}
	out["changed"], out["message"] = true, mailBrief(after)
	return out, nil
}

// MailFlag flags or unflags a message.
func (b *Client) MailFlag(o MailOpts, spec string, flag bool, a MailActOpts) (map[string]any, error) {
	sid, folder, id, row, st, err := b.mailTarget(o, spec)
	if err != nil {
		return nil, err
	}
	want := map[bool]string{true: "flagged", false: "not flagged"}[flag]
	out := map[string]any{"account": MailFlavor(st.URL), "folder": folder, "id": id, "message": mailBrief(row), "flag": flag}
	if row.Flagged == flag {
		out["changed"], out["note"] = false, "already "+want
		return out, nil
	}
	if !a.Confirm {
		out["changed"], out["dryRun"] = false, true
		out["next"] = "nothing was changed. Repeat with --yes (MCP: confirm=true) to make it " + want
		return out, nil
	}
	if _, err := b.mailRowButtonClick(sid, id, regexp.MustCompile(`(?i)flag`)); err != nil {
		return nil, err
	}
	after, ok := b.mailRowState(sid, id, func(r MailRow) bool { return r.Flagged == flag })
	if !ok {
		return nil, fmt.Errorf("clicked, but the message did not become %s", want)
	}
	out["changed"], out["message"] = true, mailBrief(after)
	return out, nil
}
