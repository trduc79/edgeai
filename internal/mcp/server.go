// Package mcp is a dependency-free Model Context Protocol server (JSON-RPC 2.0
// over newline-delimited stdio) exposing the browser package as tools.
package mcp

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"edgeai/internal/cmds"
)

const protocolVersion = "2025-06-18"

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(a args) (any, error)
}

type args map[string]any

func (a args) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%d", int(v))
	}
	return ""
}
func (a args) boolean(k string) bool { v, _ := a[k].(bool); return v }
func (a args) num(k string, def float64) float64 {
	if v, ok := a[k].(float64); ok {
		return v
	}
	return def
}

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var (
	pTab    = map[string]any{"type": "string", "description": "Tab index or id from edge_tabs. Omit for the selected tab."}
	pTarget = map[string]any{"type": "string", "description": `Element: snapshot ref number ("12"), "text=Sign in", or a CSS selector ("#email").`}
	pStr    = map[string]any{"type": "string"}
	pNum    = map[string]any{"type": "number"}
	pBool   = map[string]any{"type": "boolean"}
)

func desc(base map[string]any, d string) map[string]any {
	m := map[string]any{}
	for k, v := range base {
		m[k] = v
	}
	m["description"] = d
	return m
}

func strs(a args, k string) []string {
	var out []string
	if l, ok := a[k].([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func tools(run cmds.Runner, allowEval bool) []tool {
	do := func(build func(a args) cmds.Request) func(a args) (any, error) {
		return func(a args) (any, error) {
			r := build(a)
			if r.Tab == "" {
				r.Tab = a.str("tab")
			}
			return run.Run(r)
		}
	}
	simple := func(cmd string, argKeys ...string) func(a args) (any, error) {
		return do(func(a args) cmds.Request {
			r := cmds.Request{Cmd: cmd}
			for _, k := range argKeys {
				if v := a.str(k); v != "" {
					r.Args = append(r.Args, v)
				}
			}
			return r
		})
	}
	ts := []tool{
		{"edge_profiles", "List the Edge profiles the orchestrator can drive: running ones, clones made before, your own Edge (attach) and the Edge profiles you could clone. " +
			"If another tool says NO PROFILE SELECTED, call this, then edge_open_profile.", schema(nil), simple("profiles")},
		{"edge_open_profile", "Choose (and start if needed) the Edge this session drives. name = a profile from edge_profiles (cloned before: it is just started or reused). " +
			"mode=attach connects your own running Edge (needs remote debugging ticked at edge://inspect; Edge shows one Allow prompt). " +
			"mode=clone with profile=<Edge profile folder> copies that profile once; the copy takes minutes and needs a sign-in, so ask the user first and pass confirm=true only after they agree.",
			schema(map[string]any{"name": desc(pStr, "A listed profile name, or the name to give a new clone"), "mode": desc(pStr, "attach | clone"),
				"profile": desc(pStr, `clone: the Edge profile folder to copy, e.g. "Profile 1"`), "confirm": desc(pBool, "clone: allow making the copy")}),
			do(func(a args) cmds.Request {
				what := a.str("mode")
				if what == "" {
					what = a.str("name")
				}
				r := cmds.Request{Cmd: "profile-open", Args: []string{what}, Profile: a.str("profile"), Yes: a.boolean("confirm")}
				if a.str("mode") != "" {
					r.Text = a.str("name")
				}
				return r
			})},
		{"edge_status", "Connect to Edge and show version, mode and endpoint.", schema(nil), simple("status")},
		{"edge_tabs", "List open tabs.", schema(nil), simple("tabs")},
		{"edge_select_tab", "Make a tab the default target and bring it to front.", schema(map[string]any{"tab": pTab}, "tab"),
			do(func(a args) cmds.Request { return cmds.Request{Cmd: "select", Args: []string{a.str("tab")}} })},
		{"edge_new_tab", "Open a new tab, optionally at a URL, and select it.", schema(map[string]any{"url": pStr}), simple("open", "url")},
		{"edge_close_tab", "Close a tab.", schema(map[string]any{"tab": pTab}), simple("close")},
		{"edge_navigate", "Load a URL in a tab.", schema(map[string]any{"url": pStr, "tab": pTab}, "url"), simple("goto", "url")},
		{"edge_back", "Go back in history.", schema(map[string]any{"tab": pTab}), simple("back")},
		{"edge_snapshot", "List headings and interactive elements with [ref] numbers; flags pop-ups and covered elements. Call before click/type; refs reset when the page changes.",
			schema(map[string]any{"tab": pTab, "limit": desc(pNum, "Max elements (default 400)")}),
			do(func(a args) cmds.Request { return cmds.Request{Cmd: "snapshot", Limit: int(a.num("limit", 400))} })},
		{"edge_text", "Visible text of the page. selector = only those elements (e.g. an open email body); main=true keeps only the main content (article/main).",
			schema(map[string]any{"tab": pTab, "selector": desc(pStr, `CSS selector, e.g. "div[role=main] .a3s" for an open Gmail message`),
				"main": pBool, "maxChars": desc(pNum, "Default 20000; -1 = everything")}),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "text", Selector: a.str("selector"), Main: a.boolean("main"), Max: int(a.num("maxChars", 20000))}
			})},
		{"edge_query", "Read-only data extraction: elements matching a CSS selector with tag, text, href/src/value, id and any extra attributes. " +
			"Fast way to gather lists (search results, table rows, links) without running code.",
			schema(map[string]any{"selector": desc(pStr, `CSS selector, e.g. "#b_results li.b_algo h2 a", "table tr"`),
				"attrs": map[string]any{"type": "array", "items": pStr, "description": `Extra attributes, e.g. ["aria-label"]; "html" = outerHTML`},
				"limit": desc(pNum, "Max elements (default 50)"), "chars": desc(pNum, "Max text chars per element (default 300)"), "tab": pTab}, "selector"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "query", Args: append([]string{a.str("selector")}, strs(a, "attrs")...),
					Limit: int(a.num("limit", 50)), Chars: int(a.num("chars", 300))}
			})},
		{"edge_click", "Real mouse click. Refuses (and lists the blocker's buttons as refs) if a pop-up covers the target, unless force=true. " +
			"Reports navigation, HTTP status, new tab (auto-selected), dialogs and page errors.",
			schema(map[string]any{"target": pTarget, "force": desc(pBool, "Click even if covered"), "tab": pTab}, "target"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "click", Args: []string{a.str("target")}, Force: a.boolean("force")}
			})},
		{"edge_type", "Type into an input (replaces content unless append=true). Omit target to type into the element that has focus; that fails, naming the element, if it is not a text field. Reports the field's resulting value (passwords masked).",
			schema(map[string]any{"target": desc(pTarget, "Optional: omit to type into the focused element"), "text": pStr, "submit": desc(pBool, "Press Enter afterwards"), "append": pBool, "tab": pTab}, "text"),
			do(func(a args) cmds.Request {
				args := []string{a.str("text")}
				if t := a.str("target"); t != "" {
					args = []string{t, a.str("text")}
				}
				return cmds.Request{Cmd: "type", Args: args, Submit: a.boolean("submit"), Append: a.boolean("append")}
			})},
		{"edge_press", `Press a key or chord, e.g. "Enter", "Escape", "Control+A".`, schema(map[string]any{"key": pStr, "tab": pTab}, "key"), simple("press", "key")},
		{"edge_scroll", "Scroll by dy pixels (negative = up).", schema(map[string]any{"dy": pNum, "tab": pTab}),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "scroll", Args: []string{fmt.Sprint(a.num("dy", 600))}}
			})},
		{"edge_wait_for", "Wait until an element exists.", schema(map[string]any{"target": pTarget, "timeoutMs": pNum, "tab": pTab}, "target"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "wait", Args: []string{a.str("target"), fmt.Sprint(int(a.num("timeoutMs", 15000)))}}
			})},
		{"edge_dialog", "Accept or dismiss a blocking alert/confirm/prompt.", schema(map[string]any{"accept": pBool, "promptText": pStr, "tab": pTab}, "accept"),
			do(func(a args) cmds.Request {
				v := "dismiss"
				if a.boolean("accept") {
					v = "accept"
				}
				r := cmds.Request{Cmd: "dialog", Args: []string{v}}
				if p := a.str("promptText"); p != "" {
					r.Args = append(r.Args, p)
				}
				return r
			})},
		{"edge_screenshot", "PNG screenshot of a tab (brings it to front).", schema(map[string]any{"tab": pTab, "fullPage": pBool}),
			do(func(a args) cmds.Request { return cmds.Request{Cmd: "screenshot", Full: a.boolean("fullPage")} })},
	}
	pAccount := desc(pStr, `"personal" (teams.live.com) or "work" (teams.cloud.microsoft). Only needed when both are open.`)
	teams := func(sub string, build func(a args, r *cmds.Request)) func(a args) (any, error) {
		return do(func(a args) cmds.Request {
			r := cmds.Request{Cmd: "teams", Args: []string{sub}, Account: a.str("account"), Since: a.str("since"),
				Pages: int(a.num("pages", 0)), Limit: int(a.num("limit", 0))}
			build(a, &r)
			return r
		})
	}
	withArg := func(k string) func(a args, r *cmds.Request) {
		return func(a args, r *cmds.Request) {
			if v := a.str(k); v != "" {
				r.Args = append(r.Args, v)
			}
		}
	}
	ts = append(ts,
		tool{"teams_chats", "Microsoft Teams: list chats (most recent first) and, in work Teams, channels (with their team): index, stable id, title, last message preview, time, unread. " +
			"Works on personal Teams (teams.live.com/v2) and work Teams (teams.cloud.microsoft) open in a tab.",
			schema(map[string]any{"filter": desc(pStr, "Only chats whose title or last message contains this (case/accent-insensitive)"),
				"limit": desc(pNum, "Max chats (default 30); more are loaded by scrolling the list"), "account": pAccount, "tab": pTab}),
			teams("chats", withArg("filter"))},
		tool{"teams_read", "Microsoft Teams: open a chat or channel and return its messages as a transcript (time, author, text, quotes, files, reactions). " +
			"Channels show posts with their replies; a post with collapsed replies names the thread id to read in full. " +
			"Loads older history by scrolling up as needed. Omit chat to read the one open now.",
			schema(map[string]any{"chat": desc(pStr, "Chat or channel: index or id from teams_chats (ids are stable), or a name (exact title first, then substring)"),
				"limit":              desc(pNum, "Newest N messages (default 50; 500 with since)"),
				"since":              desc(pStr, "Load back to this date: 2025-01-31, 2025-01-31T09:00, or an age like 7d, 12h, 2w"),
				"pages":              desc(pNum, "Extra 'scroll up' loads of older history"),
				"json":               desc(pBool, "Structured JSON instead of a transcript"),
				"thread":             desc(pStr, "Channel post id: read that post's whole thread (all replies)"),
				"preserveReadStatus": desc(pBool, "true: if the chat was unread, mark it unread again after reading it"),
				"account":            pAccount, "tab": pTab}),
			teams("read", func(a args, r *cmds.Request) {
				r.Preserve = a.boolean("preserveReadStatus")
				withArg("chat")(a, r)
				r.JSON, r.Thread = a.boolean("json"), a.str("thread")
			})},
		tool{"teams_search", "Microsoft Teams: search with the Teams search box and return the results of one tab (default messages: chat, author, time, text). " +
			"The server index can miss messages (especially personal Teams); use teams_find for an exhaustive scan of recent chats.",
			schema(map[string]any{"query": pStr, "kind": desc(pStr, "Results tab: messages (default), people, files, or another tab the page offers"),
				"limit": desc(pNum, "Max results (default 25; pages through results)"), "account": pAccount, "tab": pTab}, "query"),
			teams("search", func(a args, r *cmds.Request) { withArg("query")(a, r); r.Kind = a.str("kind") })},
		tool{"teams_find", "Microsoft Teams: scan the history of the most recent chats in the page for text (case- and accent-insensitive). " +
			"Slower than teams_search but does not depend on the search index. Returns hits with chat, time, author, text.",
			schema(map[string]any{"text": pStr, "chats": desc(pNum, "How many recent chats to scan (default 10)"),
				"since": desc(pStr, "Only messages since: 2025-01-31 or 7d"), "limit": desc(pNum, "Messages to load per chat (default 150)"),
				"preserveReadStatus": desc(pBool, "true: chats that were unread are marked unread again after scanning them"),
				"account":            pAccount, "tab": pTab}, "text"),
			teams("find", func(a args, r *cmds.Request) {
				withArg("text")(a, r)
				r.Chats, r.Preserve = int(a.num("chats", 0)), a.boolean("preserveReadStatus")
			})},
	)
	slackCmd := func(sub string, build func(a args, r *cmds.Request)) func(a args) (any, error) {
		return do(func(a args) cmds.Request {
			r := cmds.Request{Cmd: "slack", Args: []string{sub}, Since: a.str("since"),
				Pages: int(a.num("pages", 0)), Limit: int(a.num("limit", 0)), Preserve: a.boolean("preserveReadStatus")}
			build(a, &r)
			return r
		})
	}
	ts = append(ts,
		tool{"slack_channels", "Slack (web, read-only): list the sidebar: channels and DMs with stable id, kind, section, unread, muted. " +
			"Needs a Slack tab open and signed in (edgeai slack open). Never launches the desktop app.",
			schema(map[string]any{"filter": desc(pStr, "Only names or sections containing this (case/accent-insensitive)"),
				"limit": desc(pNum, "Max rows (default 100)"), "tab": pTab}),
			slackCmd("channels", withArg("filter"))},
		tool{"slack_read", "Slack (web, read-only): open a channel or DM and return its messages as a transcript (time, author, text, attachments, files, reactions). " +
			"A message with replies shows its thread id; pass it as thread to read the whole thread. Loads older history by scrolling up. Omit channel to read the one open now.",
			schema(map[string]any{"channel": desc(pStr, "Channel or DM: name or id (C..., D...) from slack_channels"),
				"limit":              desc(pNum, "Newest N messages (default 50; 500 with since)"),
				"since":              desc(pStr, "Load back to this date: 2025-01-31, 2025-01-31T09:00, or an age like 7d, 12h, 2w"),
				"pages":              desc(pNum, "Extra 'scroll up' loads of older history"),
				"json":               desc(pBool, "Structured JSON instead of a transcript"),
				"thread":             desc(pStr, "Thread id (the message ts): read that thread (root and replies)"),
				"preserveReadStatus": desc(pBool, "Opening a conversation marks it read in Slack. true: if it was unread, mark it unread again afterwards (from its first unread message)"), "tab": pTab}),
			slackCmd("read", func(a args, r *cmds.Request) {
				withArg("channel")(a, r)
				r.JSON, r.Thread = a.boolean("json"), a.str("thread")
			})},
		tool{"slack_search", "Slack (web, read-only): use the Slack search box and return message hits (channel, channelId, author, time, text, id). " +
			"Reaches channels that are not in the sidebar; use slack_find to scan recent sidebar conversations exhaustively.",
			schema(map[string]any{"query": desc(pStr, "Slack search query (supports from:, in:, before:, after: modifiers)"),
				"limit": desc(pNum, "Max results (default 25)"), "tab": pTab}, "query"),
			slackCmd("search", withArg("query"))},
		tool{"slack_find", "Slack (web, read-only): scan the latest messages of the most recent sidebar channels and DMs for text (case- and accent-insensitive). " +
			"Slower than slack_search but does not depend on Slack's search index.",
			schema(map[string]any{"text": pStr, "chats": desc(pNum, "How many sidebar conversations to scan (default 10)"),
				"since": desc(pStr, "Only messages since: 2025-01-31 or 7d"), "limit": desc(pNum, "Max hits (default 30)"),
				"preserveReadStatus": desc(pBool, "Mark conversations that were unread unread again after scanning them"), "tab": pTab}, "text"),
			slackCmd("find", func(a args, r *cmds.Request) { withArg("text")(a, r); r.Chats = int(a.num("chats", 0)) })},
	)
	pMailbox := desc(pStr, "Words from the mailbox (email address) whose folder section to open when it is collapsed. Default: the first mailbox below Favorites.")
	pMailAccount := desc(pStr, `"work" (outlook.cloud.microsoft, outlook.office.com) or "personal" (outlook.live.com). Only needed when both are open.`)
	pFolder := desc(pStr, `Folder to open first: index from mail_folders, or a name such as "Inbox", "Sent Items" or "Parent/Child". Omit for the open folder.`)
	mail := func(sub string, build func(a args, r *cmds.Request)) func(a args) (any, error) {
		return do(func(a args) cmds.Request {
			r := cmds.Request{Cmd: "mail", Args: []string{sub}, Account: a.str("account"), Folder: a.str("folder"), Mailbox: a.str("mailbox"),
				Since: a.str("since"), Limit: int(a.num("limit", 0)), Unread: a.boolean("unread")}
			build(a, &r)
			return r
		})
	}
	pMailList := map[string]any{"folder": pFolder, "limit": desc(pNum, "Max messages (default 25)"), "unread": desc(pBool, "Only unread messages"),
		"since": desc(pStr, "Only messages since: 2025-01-31 or an age like 7d, 12h, 2w"), "account": pMailAccount, "mailbox": pMailbox, "tab": pTab}
	ts = append(ts,
		tool{"mail_folders", "Outlook on the web: list the folder pane (index, name, path, item and unread counts). " +
			"Works on outlook.cloud.microsoft/mail (work) or outlook.live.com/mail (personal) open in a tab. Read-only.",
			schema(map[string]any{"filter": desc(pStr, "Only folders whose path contains this"), "all": desc(pBool, "Expand collapsed mailboxes and folders first so every folder is listed (they are collapsed again afterwards)"), "account": pMailAccount, "mailbox": pMailbox, "tab": pTab}),
			mail("folders", func(a args, r *cmds.Request) {
				r.All = a.boolean("all")
				if v := a.str("filter"); v != "" {
					r.Args = append(r.Args, v)
				}
			})},
		tool{"mail_list", "Outlook on the web: list messages of a folder, newest first: index, id, sender (and address), subject, time, preview, unread, attachments, flagged. Read-only.",
			schema(pMailList), mail("list", func(a args, r *cmds.Request) {})},
		tool{"mail_read", "Outlook on the web: open a message and return its conversation as a transcript (from, to, cc, date, attachments, text). " +
			"Opening an UNREAD message can mark it as read in Outlook (the user's own setting decides), so prefer mail_list previews when they are enough. Omit message to read the open one.",
			schema(map[string]any{"message": desc(pStr, "Index or id from mail_list, or words from the sender or subject"), "folder": pFolder, "json": desc(pBool, "Structured JSON instead of a transcript"),
				"preserveReadStatus": desc(pBool, "true: if the message was unread, mark it unread again after reading it"),
				"account":            pMailAccount, "tab": pTab}),
			mail("read", func(a args, r *cmds.Request) {
				r.Preserve = a.boolean("preserveReadStatus")
				if v := a.str("message"); v != "" {
					r.Args = append(r.Args, v)
				}
				r.JSON = a.boolean("json")
			})},
		tool{"mail_search", "Outlook on the web: search with Outlook's search box in the open folder (or `folder`) and list the matches like mail_list. " +
			"Outlook syntax works: from:name, subject:text, hasattachments:yes. Searches one folder, not the whole mailbox.",
			schema(func() map[string]any {
				m := map[string]any{"query": pStr}
				for k, v := range pMailList {
					m[k] = v
				}
				return m
			}(), "query"),
			mail("search", func(a args, r *cmds.Request) { r.Args = append(r.Args, a.str("query")) })},
		tool{"mail_create_folder", "Outlook on the web: create a folder, or a subfolder with `parent`. It first expands and lists every folder and REFUSES when the name already exists anywhere in that mailbox. " +
			"This changes the user's mailbox: call it first WITHOUT confirm (checks the name, creates nothing), show the result to the user, and only call again with confirm=true after they agree. " +
			"There is no rename or delete, by design.",
			schema(map[string]any{"name": desc(pStr, "Name of the new folder"), "parent": desc(pStr, "Parent folder (index, name or Parent/Child from mail_folders). Omit for the top level of the mailbox"),
				"toMailbox": desc(pStr, "Words from the mailbox name when the pane shows several mailboxes"),
				"confirm":   desc(pBool, "true = really create it. Omit or false = check only"), "account": pMailAccount, "tab": pTab}, "name"),
			mail("mkfolder", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, a.str("name"))
				r.Parent, r.ToMailbox, r.Yes = a.str("parent"), a.str("toMailbox"), a.boolean("confirm")
			})},
		tool{"mail_mark", "Outlook on the web: mark ONE message read or unread without opening it. This changes the user's mailbox: " +
			"call it first WITHOUT confirm (preview), show that to the user, and only call again with confirm=true after they agree. Refuses the Drafts folder.",
			schema(map[string]any{"message": desc(pStr, "Index or id from mail_list, or words from the sender or subject"),
				"state": desc(pStr, `"read" or "unread"`), "folder": pFolder, "confirm": desc(pBool, "true = really change it. Omit or false = preview only"),
				"account": pMailAccount, "tab": pTab}, "message", "state"),
			func(a args) (any, error) {
				sub := map[string]string{"read": "markread", "unread": "markunread"}[a.str("state")]
				if sub == "" {
					return nil, fmt.Errorf(`state must be "read" or "unread"`)
				}
				return mail(sub, func(a args, r *cmds.Request) { r.Args = append(r.Args, a.str("message")); r.Yes = a.boolean("confirm") })(a)
			}},
		tool{"mail_flag", "Outlook on the web: flag or unflag ONE message without opening it. This changes the user's mailbox: " +
			"call it first WITHOUT confirm (preview), show that to the user, and only call again with confirm=true after they agree. Refuses the Drafts folder.",
			schema(map[string]any{"message": desc(pStr, "Index or id from mail_list, or words from the sender or subject"),
				"flag": desc(pBool, "true (default) = flag it, false = remove the flag"), "folder": pFolder,
				"confirm": desc(pBool, "true = really change it. Omit or false = preview only"), "account": pMailAccount, "tab": pTab}, "message"),
			func(a args) (any, error) {
				sub := "flag"
				if v, ok := a["flag"].(bool); ok && !v {
					sub = "unflag"
				}
				return mail(sub, func(a args, r *cmds.Request) { r.Args = append(r.Args, a.str("message")); r.Yes = a.boolean("confirm") })(a)
			}},
		tool{"mail_move", "Outlook on the web: move ONE message to a folder of this or another mailbox in the folder pane. This changes the user's mailbox: " +
			"call it first WITHOUT confirm (preview: shows the message and destination, moves nothing), show that to the user, and only call again with confirm=true after they agree.",
			schema(map[string]any{"message": desc(pStr, "Index or id from mail_list, or words from the sender or subject"),
				"to":        desc(pStr, `Destination folder: index from mail_folders, a name, or "Parent/Child"`),
				"toMailbox": desc(pStr, "Destination mailbox (words from its name in mail_folders) when the folder name exists in several"),
				"folder":    pFolder, "confirm": desc(pBool, "true = really move. Omit or false = preview only"),
				"account": pMailAccount, "tab": pTab}, "message", "to"),
			mail("move", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, a.str("message"))
				r.To, r.ToMailbox, r.Yes = a.str("to"), a.str("toMailbox"), a.boolean("confirm")
			})},
	)
	pProfile := desc(pStr, `Edge profile folder, e.g. "Default" or "Profile 1". Omit for the last-used profile (or EDGE_PROFILE).`)
	ts = append(ts,
		tool{"edge_bookmarks", "List or search the user's Edge bookmarks (favorites): index, title, url, folder path, date added. " +
			"Read from the profile's Bookmarks file, so it works without a page. Use the index with edge_open_bookmark.",
			schema(map[string]any{"query": desc(pStr, "Words that must all appear in title, URL or folder (case/accent-insensitive). Omit to list all."),
				"limit": desc(pNum, "Max bookmarks returned (default 50)"), "profile": pProfile}),
			func(a args) (any, error) {
				r := cmds.Request{Cmd: "bookmarks", Limit: int(a.num("limit", 0)), Profile: a.str("profile")}
				if q := a.str("query"); q != "" {
					r.Args = []string{q}
				}
				return run.Run(r)
			}},
		tool{"edge_open_bookmark", "Open one of the user's Edge bookmarks: by index from edge_bookmarks, or by text that matches exactly one bookmark " +
			"(if several match, the error lists them with their index). Returns the bookmark and the navigation feedback.",
			schema(map[string]any{"bookmark": desc(pStr, "Index from edge_bookmarks, or search text"),
				"newTab": desc(pBool, "Open in a new tab instead of the target tab"), "profile": pProfile, "tab": pTab}, "bookmark"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "bookmarks", Args: []string{"open", a.str("bookmark")}, NewTab: a.boolean("newTab"), Profile: a.str("profile")}
			})},
	)
	cyberarkCmd := func(sub string, build func(a args, r *cmds.Request)) func(a args) (any, error) {
		return do(func(a args) cmds.Request {
			r := cmds.Request{Cmd: "cyberark", Args: []string{sub}, Tab: a.str("tab")}
			build(a, &r)
			return r
		})
	}
	ts = append(ts,
		tool{"cyberark_open", "CyberArk: open the accounts page configured in EDGEAI_CYBERARK_URL and follow its SAML entry point. " +
			"It uses EDGEAI_CYBERARK_EMAIL when configured, otherwise the signed-in Edge profile email; if neither is available, it leaves sign-in to the user. " +
			"It opens or resumes the current SAML page, then hands authentication to Edge and the user without clicking, typing, or activating the prompt. " +
			"It never handles the user's password, passkey response, or MFA.",
			schema(map[string]any{"tab": pTab}),
			cyberarkCmd("open", func(a args, r *cmds.Request) {})},
		tool{"cyberark_accounts", "CyberArk: list configured account aliases and whether each offers Connect or Request. " +
			"Real usernames are resolved only from GOUI_CYBERARK_<ALIAS>_USERNAME in the local process and are never returned. " +
			"Run cyberark_open first and finish any sign-in shown in Edge.",
			schema(map[string]any{"tab": pTab}),
			cyberarkCmd("accounts", func(a args, r *cmds.Request) {})},
		tool{"cyberark_connect", "CyberArk: connect one account and request its RDP download. " +
			"Call first WITHOUT confirm to preview the exact row and ask the user; only call again with confirm=true after they agree. " +
			"The tool clicks the application's Connect action but never reads a password.",
			schema(map[string]any{"account": desc(pStr, "The configured key from cyberark_accounts; never the real CyberArk username"),
				"vm":      desc(pStr, "Machine name when CyberArk offered several choices. Matching is case-insensitive; omit to use EDGEAI_CYBERARK_<ALIAS>_VM or receive the available names"),
				"confirm": desc(pBool, "true = click Connect and request the RDP download. Omit or false = preview only"), "tab": pTab}, "account"),
			cyberarkCmd("connect", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, a.str("account"))
				r.VM = a.str("vm")
				r.Yes = a.boolean("confirm")
			})},
		tool{"cyberark_request", "CyberArk: request access for a configured account before connecting. " +
			"Call first WITHOUT confirm to preview the exact row and ask the user; only call again with confirm=true after they agree. " +
			"The confirmed flow opens Request Connection, fills the reason, selects all remote machines, and uses the next available half-hour through the same time two days later. If the request is already satisfied and CyberArk offers Connect, it continues with Connect instead. " +
			"If the reason is missing, the result reports reasonRequired.",
			schema(map[string]any{
				"account": desc(pStr, "The configured key from cyberark_accounts; never the real CyberArk username"),
				"vm":      desc(pStr, "Connection machine to use before opening Create request; omit to use EDGEAI_CYBERARK_<ALIAS>_VM"),
				"reason":  desc(pStr, "Reason to submit when the CyberArk request dialog requires one"),
				"confirm": desc(pBool, "true = activate Request and submit the access request"),
				"tab":     pTab,
			}, "account"),
			cyberarkCmd("request", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, a.str("account"))
				r.VM = a.str("vm")
				r.Reason = a.str("reason")
				r.Yes = a.boolean("confirm")
			})},
		tool{"cyberark_run", "CyberArk: complete the full stealth workflow for one configured account. " +
			"Waits for manual Microsoft/Windows authentication, connects through CyberArk DOM automation, and clicks Keep plus verifies the exact file on the hidden edge://downloads page. If the account requires approval, it stops with requestRequired instead of downloading. " +
			"It never handles credentials. If edge://downloads cannot be automated, the result says fallback=goui.",
			schema(map[string]any{
				"account":                desc(pStr, "Configured public-safe account alias, e.g. prod"),
				"vm":                     desc(pStr, "Exact configured machine name; omit to use EDGEAI_CYBERARK_<ALIAS>_VM"),
				"authTimeoutSeconds":     desc(pNum, "Manual authentication wait, default 300 seconds"),
				"downloadTimeoutSeconds": desc(pNum, "New RDP warning wait, default 90 seconds"),
				"extensions":             map[string]any{"type": "array", "items": pStr, "description": "Allowed download extensions; overrides environment defaults"},
				"patterns":               map[string]any{"type": "array", "items": pStr, "description": "Allowed filename regexes; combined with extensions using AND"},
				"confirm":                desc(pBool, "true = request and keep the allowlisted RDP download"),
				"tab":                    pTab,
			}, "account", "confirm"),
			cyberarkCmd("run", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, a.str("account"))
				r.VM = a.str("vm")
				r.Yes = a.boolean("confirm")
				r.AuthTimeout = time.Duration(a.num("authTimeoutSeconds", 300)) * time.Second
				r.DownloadTimeout = time.Duration(a.num("downloadTimeoutSeconds", 90)) * time.Second
				r.DownloadExtensions = strs(a, "extensions")
				r.DownloadPatterns = strs(a, "patterns")
			})},
		tool{"edge_downloads", "List Edge's hidden edge://downloads items, warnings and actions through the shadow DOM. Read-only.",
			schema(nil),
			do(func(a args) cmds.Request { return cmds.Request{Cmd: "downloads"} })},
		tool{"edge_download_keep", "Click Keep for one exact/unique allowlisted blocked item in hidden edge://downloads, then verify the exact nonzero file exists. Requires confirmation.",
			schema(map[string]any{
				"file":       desc(pStr, "Exact filename or unique substring"),
				"extensions": map[string]any{"type": "array", "items": pStr, "description": "Allowed download extensions; overrides environment defaults"},
				"patterns":   map[string]any{"type": "array", "items": pStr, "description": "Allowed filename regexes"},
				"confirm":    desc(pBool, "Approve the allowlisted warning override"),
			}, "file", "confirm"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "downloads", Args: []string{"keep", a.str("file")}, Yes: a.boolean("confirm"),
					DownloadExtensions: strs(a, "extensions"), DownloadPatterns: strs(a, "patterns")}
			})},
	)
	pbi := func(sub string, build func(a args, r *cmds.Request)) func(a args) (any, error) {
		return do(func(a args) cmds.Request {
			r := cmds.Request{Cmd: "powerbi", Args: []string{sub}, Profile: a.str("profile")}
			build(a, &r)
			return r
		})
	}
	ts = append(ts,
		tool{"powerbi_bookmarks", "List the user's bookmarked Power BI pages (reports, apps, dashboards): index, title, kind, folder. " +
			"Read from the Edge bookmarks file, so it works without a page. Open one with powerbi_open.",
			schema(map[string]any{"query": desc(pStr, "Words that must all appear in title, URL or folder. Omit to list all Power BI bookmarks."), "profile": pProfile}),
			pbi("bookmarks", func(a args, r *cmds.Request) {
				if q := a.str("query"); q != "" {
					r.Args = append(r.Args, q)
				}
			})},
		tool{"powerbi_open", "Power BI on the web: open a bookmarked Power BI page (index from powerbi_bookmarks, or words from its title) or a Power BI URL in a new tab, " +
			"and wait until the report has rendered (can take up to a minute). Requires the browser profile to be signed in to Power BI. Read-only navigation.",
			schema(map[string]any{"bookmark": desc(pStr, "Index from powerbi_bookmarks, search words, or an https Power BI URL"), "profile": pProfile, "tab": desc(pStr, "Reuse this tab instead of opening a new one")}, "bookmark"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "powerbi", Args: []string{"open", a.str("bookmark")}, Profile: a.str("profile"), Tab: a.str("tab")}
			})},
		tool{"powerbi_pages", "Power BI on the web: list the reports of the open app and the pages of the open report (index, name, which is open). Read-only.",
			schema(map[string]any{"tab": pTab}), pbi("pages", func(a args, r *cmds.Request) {})},
		tool{"powerbi_fields", "Power BI on the web: show which fields each visual of the page uses (table and column or measure per field well: Rows, Values, Axis, ...), plus visual-level filters. " +
			"Needs the Edit view; a report open inside an app has none, so for an app report this derives the workspace URL and opens that copy in a new tab itself (you need edit rights on it). " +
			"It switches the report to Editing and back again; it never saves or changes anything. Takes up to a minute or two on a large page. " +
			"allPages = every page of the report in one run (several minutes) and a summary of which visuals use which table and column. " +
			"SLOW: runs as a background job. If it is not finished in about 50 seconds you get NOT FINISHED YET and a job id: call powerbi_job with it until the result comes (do not restart it, do not give up). A result read before is cached and returns at once.",
			schema(map[string]any{"page": desc(pStr, "Page index or name (view mode only); omit for the open page"), "allPages": desc(pBool, "Read every page of the report and add the fields-by-table summary"), "refresh": desc(pBool, "Read again instead of using the cache (the cache is keyed by report id)"),
				"json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("fields", func(a args, r *cmds.Request) {
				if v := a.str("page"); v != "" {
					r.Args = append(r.Args, v)
				}
				r.All = a.boolean("allPages")
				r.Refresh = a.boolean("refresh")
				r.JSON = a.boolean("json")
			})},
		tool{"powerbi_model", "Power BI on the web: the semantic model behind the open report: every table with its columns, measures and hierarchies, and the relationships between tables " +
			"(which column of which table links to which, cardinality, filter direction, active or not). It clicks View semantic model in the report's Home ribbon (the report is switched to Editing and back; " +
			"an app report uses its workspace copy, which needs edit rights), reads the model's read-only Model view in a new tab, and closes that tab. It signs in with the configured account if asked. " +
			"Never saves or changes anything. Takes one to two minutes on a big model. Also works on a Model view tab that is already open. " +
			"SLOW: runs as a background job. If it is not finished in about 50 seconds you get NOT FINISHED YET and a job id: call powerbi_job with it until the result comes (do not restart it, do not give up). A model read before is cached and returns at once.",
			schema(map[string]any{"refresh": desc(pBool, "Read the model again instead of using the cache (keyed by model id, and by report id)"), "json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("model", func(a args, r *cmds.Request) { r.JSON = a.boolean("json"); r.Refresh = a.boolean("refresh") })},
		tool{"powerbi_measures", "Power BI on the web: list the measures of the semantic model behind the open report, grouped by table (all of them, or only the tables whose name matches `table`). " +
			"With dax = true each measure comes with its DAX expression (read by selecting the measure in the model's Model view, read-only; nothing is changed). " +
			"Every measure lives in a home table in Power BI, so none is outside a table; the result also names the tables that hold only measures. " +
			"Names come from the model read (powerbi_model; cached), DAX is cached per model too, so a repeat is instant; refresh reads again. " +
			"SLOW when not cached (model read 1-2 minutes, DAX about a second per measure): runs as a background job. If it is not finished in about 50 seconds you get NOT FINISHED YET and a job id: call powerbi_job with it until the result comes (do not restart it, do not give up).",
			schema(map[string]any{"table": desc(pStr, "Only measures of the table with this name (exact, else contains)"), "dax": desc(pBool, "Include each measure's DAX expression"), "refresh": desc(pBool, "Read again instead of using the cache"),
				"json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("measures", func(a args, r *cmds.Request) {
				r.Table, r.Dax, r.Refresh, r.JSON = a.str("table"), a.boolean("dax"), a.boolean("refresh"), a.boolean("json")
			})},
		tool{"powerbi_measure", "Power BI on the web: read the DAX of one measure of the semantic model (found by name, exact match first, else contains; add `table` when several tables have the same name). " +
			"Works like powerbi_measures with dax, for just those measures: it selects the measure in the model's Model view and reads the formula bar. Read-only. " +
			"SLOW when the model is not cached yet: runs as a background job; on NOT FINISHED YET call powerbi_job with the job id until the result comes.",
			schema(map[string]any{"name": desc(pStr, "Measure name"), "table": desc(pStr, "Its home table, to tell same-named measures apart"), "refresh": desc(pBool, "Read again instead of using the cache"),
				"json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}, "name"),
			pbi("measure", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, a.str("name"))
				r.Table, r.Refresh, r.JSON = a.str("table"), a.boolean("refresh"), a.boolean("json")
			})},
		tool{"powerbi_refresh", "Power BI on the web: refresh the DATA of the semantic model behind the open report (the Refresh > Data item of the model's Model view; never Schema, never Schema and data). " +
			"This changes the model's data and loads its source: call it first WITHOUT confirm (only checks that Data is available, starts nothing), show that to the user, and only call again with confirm=true after they agree. " +
			"Afterwards follow the run with powerbi_refresh_history. SLOW: runs as a background job; on NOT FINISHED YET call powerbi_job with the job id.",
			schema(map[string]any{"confirm": desc(pBool, "true = really refresh the data. Omit or false = check only"), "json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("refresh", func(a args, r *cmds.Request) { r.Yes, r.JSON = a.boolean("confirm"), a.boolean("json") })},
		tool{"powerbi_refresh_schedule", "Power BI on the web: read the refresh schedule of the semantic model behind the open report (Refresh > Schedule refresh: frequency, time zone, times, notifications). Read-only; nothing is changed. " +
			"SLOW: runs as a background job; on NOT FINISHED YET call powerbi_job with the job id.",
			schema(map[string]any{"json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("refresh", func(a args, r *cmds.Request) { r.Args = append(r.Args, "schedule"); r.JSON = a.boolean("json") })},
		tool{"powerbi_refresh_history", "Power BI on the web: the refresh history of the semantic model behind the open report (Refresh > Refresh history), newest first: type, start, end, status, message and the refresh's id (UUID, from its details). " +
			"Details of finished refreshes are cached per model by refresh id, so only new or running refreshes are opened again; refresh=true reads all again. Read-only. " +
			"SLOW when not cached: runs as a background job; on NOT FINISHED YET call powerbi_job with the job id.",
			schema(map[string]any{"limit": desc(pNum, "How many refreshes, newest first (default 10)"), "refresh": desc(pBool, "Open the details again even for refreshes in the cache"), "json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("refresh", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, "history")
				r.Limit, r.Refresh, r.JSON = int(a.num("limit", 0)), a.boolean("refresh"), a.boolean("json")
			})},
		tool{"powerbi_lineage", "Power BI on the web: the lineage of the semantic model behind the open report (the Lineage dropdown of its Model view). " +
			"scope=item (default): the model and the items around it: the reports that use it, and what feeds it. scope=workspace: the whole workspace's lineage page: the data sources (Snowflake, Excel on SharePoint, ...) " +
			"and the semantic models, with the arrows between them (data flows from source to model to report). Read-only; nothing is changed or notified. " +
			"SLOW (opens the model's Model view): runs as a background job; on NOT FINISHED YET call powerbi_job with the job id.",
			schema(map[string]any{"scope": desc(pStr, "item (default) | workspace"), "json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("lineage", func(a args, r *cmds.Request) {
				if v := a.str("scope"); v != "" {
					r.Args = append(r.Args, v)
				}
				r.JSON = a.boolean("json")
			})},
		tool{"powerbi_cache", "Power BI on the web: list what powerbi_model and powerbi_fields have cached (semantic models by model id, report field mappings by report id, with when they were read), or clear entries. " +
			"A cached model or field mapping is returned at once, with no browser steps; pass refresh to read again.",
			schema(map[string]any{"clear": desc(pStr, "Omit to list. \"all\", or a model or report id, or part of a file name, to remove those entries")}),
			pbi("cache", func(a args, r *cmds.Request) {
				if v := a.str("clear"); v != "" {
					r.Args = append(r.Args, "clear "+v)
				}
			})},
		tool{"powerbi_slicers", "Power BI on the web: list the slicers of the open page with index, caption, kind (list, dropdown, buttons, date, range) and current selection. Read-only.",
			schema(map[string]any{"tab": pTab}), pbi("slicers", func(a args, r *cmds.Request) {})},
		tool{"powerbi_slicer", "Power BI on the web: read or change ONE slicer of the open page (filter, dropdown, date range, button tiles). " +
			"action: values = list its options and which are selected; set = select exactly these values; add / remove = change the selection by these values; " +
			"clear = remove the selection; range = date or number range slicer, values = [from, to] typed in the format the slicer shows (\"-\" keeps one side). " +
			"Values are matched by text (exact, then contains) and a long list is scrolled to find them. It changes the view only (nothing is saved to the report), " +
			"re-renders the page and returns the selection before and after. Then call powerbi_read for the updated numbers.",
			schema(map[string]any{"slicer": desc(pStr, "Index from powerbi_slicers, or words of its caption"),
				"action": desc(pStr, "values | set | add | remove | clear | range"),
				"values": map[string]any{"type": "array", "items": pStr, "description": "Option texts (set/add/remove) or [from, to] (range)"},
				"json":   desc(pBool, "Structured JSON instead of text"), "tab": pTab}, "slicer", "action"),
			pbi("slicer", func(a args, r *cmds.Request) {
				r.Args = append(r.Args, a.str("slicer"), a.str("action"))
				if vs, ok := a["values"].([]any); ok {
					for _, v := range vs {
						if s, ok := v.(string); ok {
							r.Args = append(r.Args, s)
						}
					}
				}
				r.JSON = a.boolean("json")
			})},
		tool{"powerbi_drill", "Power BI on the web: drill up and down on charts and matrices that have a hierarchy. " +
			"Without visual it lists the page's charts and tables (index, type, title) and whether each has a hierarchy and which drill controls are enabled. " +
			"With visual (index or words of title/type) and action: up = Drill up one level; next = go to the next level for all data points; expand = expand all down one level; " +
			"mode (values [\"on\"|\"off\"]) = the Drill down toggle; points = list the clickable data points (a matrix: its row headers); " +
			"down = drill into one data point, named by pointText (words in its series and label, e.g. \"2026\" or \"Blockfort\"; text is the default and is never read as an index) or, only when you mean an index, pointIndex (from points); never both. " +
			"Returns what the visual showed before and after. It changes the view only (nothing is saved to the report). " +
			"Then call powerbi_read for the new numbers.",
			schema(map[string]any{"visual": desc(pStr, "Index from the list, or words of the visual's title or type; omit to list"),
				"action":     desc(pStr, "up | down | next | expand | mode | points"),
				"values":     map[string]any{"type": "array", "items": pStr, "description": "mode: [\"on\"] or [\"off\"]"},
				"pointIndex": desc(pNum, "down: the data point's index from the points action (a number, never text)"),
				"pointText":  desc(pStr, "down: words in the data point's series and label; always treated as text, even if it looks like a number (a year)"),
				"json":       desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("drill", func(a args, r *cmds.Request) {
				if v := a.str("visual"); v != "" {
					r.Args = append(r.Args, v, a.str("action"))
					if vs, ok := a["values"].([]any); ok {
						for _, x := range vs {
							if s, ok := x.(string); ok {
								r.Args = append(r.Args, s)
							}
						}
					}
				}
				if a["pointIndex"] != nil {
					r.Index = strconv.Itoa(int(a.num("pointIndex", 0)))
				}
				r.Text = a.str("pointText")
				r.JSON = a.boolean("json")
			})},
		tool{"powerbi_read", "Power BI on the web: read the open report page as text: notes, slicer selections (date range, currency, filters), KPI cards, tables, chart axes and data labels, filter pane. " +
			"Give page (index or name from powerbi_pages) to open another page first, and report to switch report within the app. " +
			"Read-only (use powerbi_slicer to change a slicer). Only visuals rendered on screen are read; use a screenshot to see the page itself. Waits for the report to render.",
			schema(map[string]any{"page": desc(pStr, "Page index or name from powerbi_pages; omit to read the open page"),
				"report": desc(pStr, "Report index or name from powerbi_pages to open first"), "json": desc(pBool, "Structured JSON instead of text"), "tab": pTab}),
			pbi("read", func(a args, r *cmds.Request) {
				if v := a.str("page"); v != "" {
					r.Args = append(r.Args, v)
				}
				r.Report, r.JSON = a.str("report"), a.boolean("json")
			})},
	)
	if allowEval {
		ts = append(ts, tool{"edge_evaluate", "Run JavaScript in the page to gather information quickly. Accepts an expression " +
			"(document.title) or statements with return; await works. Returns {ok, type, value, console, error}. " +
			"DOM elements are described, console.log output is captured, errors give your code's line numbers. " +
			"Prefer read-only code; do not change page state or read credentials/cookies unless the user asked.",
			schema(map[string]any{"expression": pStr, "maxChars": desc(pNum, "Max JSON chars of value (default 20000)"), "tab": pTab}, "expression"),
			do(func(a args) cmds.Request {
				return cmds.Request{Cmd: "eval", Args: []string{a.str("expression")}, Max: int(a.num("maxChars", 20000))}
			})})
	}
	return ts
}

// Serve runs the MCP server until stdin closes.
func Serve(run cmds.Runner, in io.Reader, out io.Writer, allowEval bool) error {
	session := newSessionOwner()
	ts := tools(ownerRunner{Runner: run, owner: session}, allowEval)
	jl := newJobList()
	// a job gets its own owner name, and its requests hold the tabs they use until the job ends
	mkTool := func(name, owner string) tool {
		for _, x := range tools(ownerRunner{Runner: run, owner: owner, lease: true}, allowEval) {
			if x.Name == name {
				return x
			}
		}
		return tool{Name: name, run: func(args) (any, error) { return nil, errors.New("unknown tool " + name) }}
	}
	ts = append(ts, tool{Name: "powerbi_job", Description: "Power BI on the web: collect the result of a slow read that did not finish in time (powerbi_model, powerbi_fields, powerbi_measures, powerbi_measure). " +
		"Those return \"NOT FINISHED YET\" with a job id after about 50 seconds; call this with that id, again and again, until the result comes back (each call waits up to 50 seconds). " +
		"Omit id for the latest job. Nothing is started or changed by this call.",
		InputSchema: schema(map[string]any{"id": desc(pStr, "Job id from the NOT FINISHED YET message, e.g. j1; omit for the latest")})})
	byName := map[string]tool{}
	for _, t := range ts {
		byName[t.Name] = t
	}
	var wmu sync.Mutex
	send := func(id json.RawMessage, result any, rpcErr map[string]any) {
		m := map[string]any{"jsonrpc": "2.0", "id": id}
		if rpcErr != nil {
			m["error"] = rpcErr
		} else {
			m["result"] = result
		}
		bs, _ := json.Marshal(m)
		wmu.Lock()
		out.Write(append(bs, '\n'))
		wmu.Unlock()
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m rpcMsg
		if err := json.Unmarshal(line, &m); err != nil {
			send(json.RawMessage("null"), nil, map[string]any{"code": -32700, "message": "parse error"})
			continue
		}
		if len(m.ID) == 0 { // notification
			continue
		}
		switch m.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(m.Params, &p)
			v := p.ProtocolVersion
			if v == "" {
				v = protocolVersion
			}
			send(m.ID, map[string]any{
				"protocolVersion": v,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "edgeai", "version": Version},
				"instructions": "Controls the user's own Microsoft Edge (real profile, real logins). " +
					"Typical loop: edge_tabs -> edge_snapshot -> edge_click/edge_type by [ref] -> read the returned feedback -> edge_snapshot again. " +
					"Every action returns feedback: url/title, navigated, HTTP status, newTab (auto-selected), dialog, pageErrors, warnings, next. " +
					"If a click is blocked by a pop-up, the error lists the pop-up's buttons as refs: dismiss it, then retry. " +
					"Ask the user before submitting forms, purchases, messages or anything irreversible. " +
					"To find or open a saved site use edge_bookmarks / edge_open_bookmark. " +
					"For bookmarked Power BI reports use powerbi_bookmarks, powerbi_open, powerbi_pages, powerbi_slicers and powerbi_read to read; powerbi_slicer changes one slicer (filter, dropdown, date range) and powerbi_drill drills a chart or matrix up and down; both change only the view, never the saved report." +
					"For Outlook mail (outlook.cloud.microsoft/mail) use mail_folders, mail_list, mail_search and mail_read; they never send or change mail. mail_move moves a message: preview first, and move only after the user agrees. " +
					"For Microsoft Teams use the teams_* tools (chats, read, search, find): they parse chats and messages directly. " +
					"For CyberArk configured in GOUI_CYBERARK_URL (standalone: EDGEAI_CYBERARK_URL), use cyberark_open, cyberark_accounts, then the reported connect or request action with a configured alias key. Real usernames remain in the local environment; connection and access-request actions must be previewed first and confirmed by the user.",
			}, nil)
		case "ping":
			send(m.ID, map[string]any{}, nil)
		case "tools/list":
			send(m.ID, map[string]any{"tools": ts}, nil)
		case "tools/call":
			var p struct {
				Name      string `json:"name"`
				Arguments args   `json:"arguments"`
			}
			_ = json.Unmarshal(m.Params, &p)
			t, ok := byName[p.Name]
			if !ok {
				send(m.ID, nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name})
				continue
			}
			if p.Arguments == nil {
				p.Arguments = args{}
			}
			if t.Name == "powerbi_job" || longTools[t.Name] {
				// Slow: handled off the read loop, so the server keeps answering (ping, other tools).
				var meta struct {
					Meta struct {
						ProgressToken json.RawMessage `json:"progressToken"`
					} `json:"_meta"`
				}
				_ = json.Unmarshal(m.Params, &meta)
				go func(id json.RawMessage, t tool, a args, token json.RawMessage) {
					send(id, runLong(jl, t, a, session, mkTool, func(elapsed time.Duration) {
						if len(token) == 0 {
							return
						}
						bs, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress", "params": map[string]any{
							"progressToken": json.RawMessage(token), "progress": int(elapsed.Seconds()), "message": "still reading (" + t.Name + "), " + elapsed.Round(time.Second).String()}})
						wmu.Lock()
						out.Write(append(bs, '\n'))
						wmu.Unlock()
					}), nil)
				}(m.ID, t, p.Arguments, meta.Meta.ProgressToken)
				continue
			}
			res, err := t.run(p.Arguments)
			send(m.ID, toResult(res, err), nil)
		default:
			send(m.ID, nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method})
		}
	}
	return sc.Err()
}

func toResult(res any, err error) map[string]any {
	if err != nil {
		return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}
	}
	switch v := res.(type) {
	case cmds.Image:
		return map[string]any{"content": []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(v.PNG)}}}
	case string:
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": v}}}
	default:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.TrimRight(buf.String(), "\n")}}}
	}
}

// Version is set by main.
var Version = "dev"

// Log writes to stderr (stdout is the protocol channel).
func Log(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }

// longTools are the tools that run as background jobs (see jobs.go).
var longTools = map[string]bool{"powerbi_model": true, "powerbi_fields": true, "powerbi_measures": true, "powerbi_measure": true,
	"powerbi_refresh": true, "powerbi_refresh_schedule": true, "powerbi_refresh_history": true, "powerbi_lineage": true}

// runLong starts (or, for powerbi_job, finds) a job and waits for it for one
// jobWait; past that it answers "not finished yet, call powerbi_job".
func runLong(jl *jobList, t tool, a args, session string, mk func(name, owner string) tool, tick func(time.Duration)) map[string]any {
	var j *job
	if t.Name == "powerbi_job" {
		if j = jl.get(a.str("id")); j == nil {
			return toResult(nil, errors.New("no such job: it may have been started before this server restarted. Start the read again (a finished read is cached, so it returns at once)"))
		}
	} else {
		j, _ = jl.start(t.Name, jobKey(t.Name, a), session, func(owner string) (any, error) { return mk(t.Name, owner).run(a) })
	}
	if !j.wait(jobWait, tick) {
		return j.pending()
	}
	return toResult(j.res, j.err)
}

// ownerRunner stamps every request with who is asking, so the browser layer can lease tabs to
// owners. lease marks a background job: its requests hold every tab they use until they end.
type ownerRunner struct {
	cmds.Runner
	owner string
	lease bool
}

func (o ownerRunner) Run(r cmds.Request) (any, error) {
	if r.Owner == "" {
		r.Owner, r.Lease = o.owner, o.lease
	}
	return o.Runner.Run(r)
}

// newSessionOwner names this MCP session: process id plus a random tail, so two sessions never share an owner.
func newSessionOwner() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("mcp-%d-%x", os.Getpid(), b)
}
