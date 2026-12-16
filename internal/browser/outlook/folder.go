package outlook

// Outlook on the web: creating a folder or subfolder. This is the only change
// edgeai makes to the folder pane. It never renames, moves or deletes a folder:
// the folder menu also offers those, and mailFolderMenuAllowed lets only the
// "Create new folder/subfolder" entries be clicked.
//
// Before creating anything it expands every collapsed folder, lists them all,
// and refuses when the name already exists anywhere in that mailbox.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// MailMkfolderOpts says what to create.
type MailMkfolderOpts struct {
	Name    string // the new folder's name
	Parent  string // parent folder (index, name or Parent/Child); empty = top level of the mailbox
	Mailbox string // words from the mailbox name, needed when the pane shows several mailboxes
	Confirm bool   // false = check and preview only
}

var mailBadFolderChars = regexp.MustCompile(`[\\/:*?"<>|]`)

// validFolderName checks the name the way Outlook would refuse it.
func validFolderName(n string) error {
	switch {
	case n == "":
		return errors.New("give the new folder's name")
	case len([]rune(n)) > 100:
		return errors.New("the folder name is longer than 100 characters")
	case mailBadFolderChars.MatchString(n):
		return fmt.Errorf(`the folder name %q contains a character Outlook does not allow (\ / : * ? " < > |)`, n)
	case strings.HasPrefix(n, ".") || strings.HasSuffix(n, "."):
		return errors.New("the folder name cannot start or end with a dot")
	}
	return nil
}

// MailMkfolder creates a folder, after checking that the name is not taken.
func (b *Client) MailMkfolder(o MailOpts, m MailMkfolderOpts) (map[string]any, error) {
	name := strings.TrimSpace(m.Name)
	if err := validFolderName(name); err != nil {
		return nil, err
	}
	sid, _, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	if st.Searching {
		if err := b.mailExitSearch(sid); err != nil {
			return nil, err
		}
	}
	// 1. List every folder, expanding the collapsed ones (and collapse them again at the end).
	ex := b.mailExpandAll(sid)
	defer b.mailCollapse(sid, ex.Expanded)
	var all []MailFolder
	if err := b.mailCall(sid, "folders()", &all); err != nil {
		return nil, err
	}

	// 2. Which mailbox and which parent.
	accounts := map[string]bool{}
	for _, f := range all {
		if f.Account != "" {
			accounts[f.Account] = true
		}
	}
	var parent *MailFolder
	account := ""
	if strings.TrimSpace(m.Parent) != "" {
		darg := map[string]any{"text": m.Parent}
		if m.Mailbox != "" {
			darg["mailbox"] = m.Mailbox
		}
		var d struct {
			OK         bool
			Folder     MailFolder
			Error      string
			Candidates []string
		}
		if err := b.mailCall(sid, "resolveFolder("+browser.JSArg(darg)+")", &d); err != nil {
			return nil, err
		}
		if !d.OK {
			msg := fmt.Sprintf("parent folder %q: %s", m.Parent, d.Error)
			if len(d.Candidates) > 0 {
				msg += ". Candidates:\n  " + strings.Join(d.Candidates, "\n  ")
			}
			return nil, errors.New(msg)
		}
		parent, account = &d.Folder, d.Folder.Account
	} else {
		switch {
		case m.Mailbox != "":
			for a := range accounts {
				if strings.Contains(browser.FoldText(a), browser.FoldText(m.Mailbox)) {
					if account != "" && account != a {
						return nil, fmt.Errorf("--to-mailbox %q matches several mailboxes", m.Mailbox)
					}
					account = a
				}
			}
			if account == "" {
				return nil, fmt.Errorf("no mailbox matches %q", m.Mailbox)
			}
		case len(accounts) == 1:
			for a := range accounts {
				account = a
			}
		default:
			var names []string
			for a := range accounts {
				names = append(names, a)
			}
			return nil, fmt.Errorf("the folder pane shows several mailboxes (%s); say which with --to-mailbox", strings.Join(names, ", "))
		}
	}

	// 3. The name must not exist anywhere in that mailbox.
	want := browser.FoldText(name)
	var clash []string
	var mailboxFolders []string
	for _, f := range all {
		if f.Account != account {
			continue
		}
		mailboxFolders = append(mailboxFolders, f.Path)
		if browser.FoldText(f.Name) == want {
			clash = append(clash, f.Path)
		}
	}
	where := "the top level of " + account
	if parent != nil {
		where = parent.Path
	}
	out := map[string]any{"mailbox": account, "name": name, "parent": where, "foldersChecked": len(mailboxFolders)}
	if len(ex.Stuck) > 0 {
		out["note"] = fmt.Sprintf("%d item(s) stayed collapsed after the click (usually folders without subfolders): %s", len(ex.Stuck), strings.Join(ex.Stuck, ", "))
	}
	if len(clash) > 0 {
		out["created"], out["exists"], out["existingPaths"] = false, true, clash
		return out, fmt.Errorf("not created: a folder called %q already exists in this mailbox (%s). Pick another name", name, strings.Join(clash, ", "))
	}
	if !m.Confirm {
		out["created"], out["dryRun"] = false, true
		out["next"] = "the name is free. Nothing was created; repeat with --yes (MCP: confirm=true) to create it"
		return out, nil
	}

	// 4. Create it through the folder pane's own menu.
	var spec map[string]any
	item := "Create new subfolder"
	if parent != nil {
		spec = map[string]any{"index": parent.Index}
		if parent.Account != "" {
			spec = map[string]any{"text": parent.Path, "mailbox": parent.Account}
		}
	} else {
		spec = map[string]any{"root": account}
		item = "Create new folder"
	}
	if !mailFolderMenuAllowed.MatchString(item) {
		return nil, errors.New("internal: refused menu entry " + item)
	}
	p, err := b.mailFolderPoint(sid, spec)
	if err != nil {
		return nil, err
	}
	if !p.OK {
		return nil, errors.New(p.Error)
	}
	if err := b.Mouse(sid, p.X, p.Y, ""); err != nil {
		return nil, err
	}
	b.Tick(sid, 300*time.Millisecond)
	if err := b.Mouse(sid, p.X, p.Y, "right"); err != nil {
		return nil, err
	}
	b.Tick(sid, 700*time.Millisecond)
	if _, _, err := b.mailMenuClick(sid, regexp.MustCompile("(?i)"+regexp.QuoteMeta(item)), 4*time.Second); err != nil {
		b.mailCloseMenus(sid)
		return nil, err
	}
	// The pane opens an inline name box; wait for it, then type into it.
	var in struct {
		OK   bool
		X, Y float64
	}
	for i := 0; i < 20 && !in.OK; i++ {
		b.Tick(sid, 250*time.Millisecond)
		if err := b.mailCall(sid, "treeInput()", &in); err != nil {
			return nil, err
		}
	}
	if !in.OK {
		b.mailCloseMenus(sid)
		return nil, errors.New("not created: Outlook did not show the new-folder name box")
	}
	if err := b.Mouse(sid, in.X, in.Y, "left"); err != nil {
		return nil, err
	}
	if err := b.CallWatch(sid, "Input.insertText", map[string]any{"text": name}, nil); err != nil {
		return nil, err
	}
	b.Tick(sid, 300*time.Millisecond)
	var typed struct{ Value string }
	_ = b.mailCall(sid, "treeInputValue()", &typed)
	if typed.Value != name {
		b.mailCloseMenus(sid)
		return nil, fmt.Errorf("not created: the name box holds %q instead of %q", typed.Value, name)
	}
	if err := b.PressOn(sid, "Enter"); err != nil {
		return nil, err
	}

	// 5. Verify by listing again.
	for i := 0; i < 20; i++ {
		b.Tick(sid, 400*time.Millisecond)
		var now []MailFolder
		if err := b.mailCall(sid, "folders()", &now); err != nil {
			return nil, err
		}
		for _, f := range now {
			if f.Account == account && browser.FoldText(f.Name) == want {
				out["created"], out["path"] = true, f.Path
				return out, nil
			}
		}
	}
	b.mailCloseMenus(sid)
	return nil, errors.New("not confirmed: the new folder did not show up in the folder pane (Outlook may have refused the name)")
}

// paneItem is one entry of the folder pane (a mailbox header, a folder, Favorites).
type paneItem struct {
	Key      string
	Lvl      int
	Title    string
	Expanded string // "true", "false", or "" when it has no children
	Fav      bool
	Has      bool // its chevron is on screen
	X, Y     float64
}

func (b *Client) mailPaneItems(sid string) ([]paneItem, error) {
	var its []paneItem
	err := b.mailCall(sid, "paneItems()", &its)
	return its, err
}

// mailPaneToggle opens (want "true") or closes ("false") the entry with this key by a
// real click on its chevron, and reports whether the state changed to want.
func (b *Client) mailPaneToggle(sid, key, want string) bool {
	state := func() (paneItem, bool) {
		its, err := b.mailPaneItems(sid)
		if err != nil {
			return paneItem{}, false
		}
		for _, it := range its {
			if it.Key == key {
				return it, true
			}
		}
		return paneItem{}, false
	}
	for try := 0; try < 2; try++ {
		it, ok := state()
		if !ok {
			return false
		}
		if it.Expanded == want {
			return true
		}
		if !it.Has {
			return false
		}
		if b.Mouse(sid, it.X, it.Y, "left") != nil {
			return false
		}
		for i := 0; i < 8; i++ {
			b.Tick(sid, 150*time.Millisecond)
			if cur, ok := state(); ok && cur.Expanded == want {
				return true
			}
		}
	}
	return false
}

// paneExpansion is what mailExpandAll did.
type paneExpansion struct {
	Expanded []string // keys it opened
	Stuck    []string // keys that stayed closed after the click (usually folders without subfolders)
}

// mailExpandAll opens every collapsed mailbox and folder, one level per round,
// until nothing collapsed is left.
func (b *Client) mailExpandAll(sid string) paneExpansion {
	var ex paneExpansion
	stuck := map[string]bool{}
	for round := 0; round < 8; round++ {
		items, err := b.mailPaneItems(sid)
		if err != nil {
			break
		}
		did := false
		for _, it := range items {
			if it.Expanded != "false" || stuck[it.Key] {
				continue
			}
			did = true
			if b.mailPaneToggle(sid, it.Key, "true") {
				ex.Expanded = append(ex.Expanded, it.Key)
			} else {
				stuck[it.Key] = true
				ex.Stuck = append(ex.Stuck, it.Key)
			}
			b.Tick(sid, 200*time.Millisecond)
		}
		if !did {
			break
		}
		b.Tick(sid, 300*time.Millisecond)
	}
	return ex
}

// mailCollapse closes again what mailExpandAll opened, deepest first.
func (b *Client) mailCollapse(sid string, keys []string) {
	for i := len(keys) - 1; i >= 0; i-- {
		b.mailPaneToggle(sid, keys[i], "false")
	}
}
