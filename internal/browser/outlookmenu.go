package browser

// Outlook on the web: driving the ribbon, its dropdown menus and the row controls with real (trusted)
// mouse input. Outlook ignores synthetic events (and a CDP right click opens no
// context menu), so clicks go through CDP Input. Everything that
// changes a message (flag, read/unread, category, move, download) builds on
// these helpers.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// MailMenuItem is one entry of an open Outlook context menu.
type MailMenuItem struct {
	Label    string  `json:"label"`
	Role     string  `json:"role,omitempty"`
	X        float64 `json:"-"`
	Y        float64 `json:"-"`
	Popup    bool    `json:"submenu,omitempty"`
	Disabled bool    `json:"disabled,omitempty"`
	Checked  bool    `json:"checked,omitempty"`
}

// mouse sends a real (trusted) mouse move and, when button is set, a click.
var mouseButtons = map[string]int{"left": 1, "right": 2}

func (b *Browser) mouse(sid string, x, y float64, button string) error {
	evs := []map[string]any{{"type": "mouseMoved", "x": x, "y": y}}
	if button != "" {
		evs = append(evs,
			map[string]any{"type": "mousePressed", "x": x, "y": y, "button": button, "buttons": mouseButtons[button], "clickCount": 1},
			map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": button, "clickCount": 1})
	}
	for _, ev := range evs {
		if err := b.callWatch(sid, "Input.dispatchMouseEvent", ev, nil); err != nil {
			return err
		}
	}
	return nil
}

func (b *Browser) mailMenuItems(sid string) ([]MailMenuItem, error) {
	var its []MailMenuItem
	err := b.mailCall(sid, "menuItems()", &its)
	return its, err
}

// mailCloseMenus closes any open menu without choosing anything.
func (b *Browser) mailCloseMenus(sid string) {
	for i := 0; i < 3; i++ {
		_ = b.pressOn(sid, "Escape")
		b.tick(sid, 150*time.Millisecond)
	}
}

// mailMenuClick clicks the first open menu item whose label matches re and
// returns the items that were showing. A submenu entry opens on that click.
func (b *Browser) mailMenuClick(sid string, re *regexp.Regexp, wait time.Duration) (MailMenuItem, []MailMenuItem, error) {
	var seen []MailMenuItem
	end := time.Now().Add(wait)
	for {
		its, err := b.mailMenuItems(sid)
		if err != nil {
			return MailMenuItem{}, seen, err
		}
		if len(its) > 0 {
			seen = its
		}
		for _, it := range its {
			if re.MatchString(it.Label) {
				if it.Disabled {
					return it, its, fmt.Errorf("the menu item %q is disabled", it.Label)
				}
				if err := b.mouse(sid, it.X, it.Y, ""); err != nil {
					return it, its, err
				}
				b.tick(sid, 250*time.Millisecond)
				return it, its, b.mouse(sid, it.X, it.Y, "left")
			}
		}
		if time.Now().After(end) {
			return MailMenuItem{}, seen, fmt.Errorf("no menu item matches %s (menu: %s)", re, strings.Join(menuLabels(seen), " | "))
		}
		b.tick(sid, 200*time.Millisecond)
	}
}

func menuLabels(its []MailMenuItem) []string {
	out := make([]string, len(its))
	for i, it := range its {
		out[i] = it.Label
	}
	return out
}

// mailHoverRow moves the real mouse over a row, which makes Outlook show its
// checkbox and quick-action buttons.
func (b *Browser) mailHoverRow(sid, id string) (MailRow, error) {
	var p struct {
		OK    bool
		Error string
		X, Y  float64
		Row   MailRow
	}
	if err := b.mailCall(sid, "rowPoint("+jsArg(id)+")", &p); err != nil {
		return p.Row, err
	}
	if !p.OK {
		return p.Row, errors.New(p.Error)
	}
	if err := b.mouse(sid, p.X, p.Y, ""); err != nil {
		return p.Row, err
	}
	b.tick(sid, 300*time.Millisecond)
	return p.Row, nil
}

type rowCheckPos struct {
	OK      bool
	Error   string
	X, Y    float64
	Checked bool
}

// mailSetRowChecked ticks or unticks the select checkbox of a row with a real
// click. Ticking selects the message for the ribbon commands without opening it,
// so it is not marked as read. Never use it in the Drafts folder.
func (b *Browser) mailSetRowChecked(sid, id string, want bool) error {
	for try := 0; try < 3; try++ {
		if _, err := b.mailHoverRow(sid, id); err != nil {
			return err
		}
		var c rowCheckPos
		if err := b.mailCall(sid, "rowCheck("+jsArg(id)+")", &c); err != nil {
			return err
		}
		if !c.OK {
			if c.Error != "" {
				return errors.New(c.Error)
			}
			b.tick(sid, 300*time.Millisecond)
			continue
		}
		if c.Checked == want {
			return nil
		}
		if err := b.mouse(sid, c.X, c.Y, "left"); err != nil {
			return err
		}
		b.tick(sid, 400*time.Millisecond)
		if err := b.mailCall(sid, "rowCheck("+jsArg(id)+")", &c); err == nil && c.Checked == want {
			return nil
		}
	}
	return fmt.Errorf("could not %s the message's select checkbox", map[bool]string{true: "tick", false: "untick"}[want])
}

// mailRibbonClick clicks the ribbon button whose label matches src, once it is enabled.
func (b *Browser) mailRibbonClick(sid, src string, wait time.Duration) (string, error) {
	end := time.Now().Add(wait)
	var last string
	for {
		var r struct {
			OK       bool
			Label    string
			X, Y     float64
			Disabled bool
		}
		if err := b.mailCall(sid, "ribbon("+jsArg(src)+")", &r); err != nil {
			return "", err
		}
		if r.OK && !r.Disabled {
			return r.Label, b.mouse(sid, r.X, r.Y, "left")
		}
		if r.OK {
			last = r.Label + " is disabled"
		}
		if time.Now().After(end) {
			if last == "" {
				last = "no ribbon button matches " + src + " (is the Home tab open?)"
			}
			return "", errors.New(last)
		}
		b.tick(sid, 250*time.Millisecond)
	}
}

// MailMenu is a diagnostic: it ticks a message, opens the ribbon dropdown whose
// label matches ribbon (for example Move, Categorize, Flag), lists its items,
// closes it with Escape and unticks the message. It chooses nothing.
func (b *Browser) MailMenu(o MailOpts, spec, ribbon string) (map[string]any, error) {
	sid, _, st, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	folder, err := b.mailPrepare(sid, o, st)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(folder, "Drafts") {
		return nil, errors.New("not in Drafts: clicking a draft opens it for editing")
	}
	if ribbon == "" {
		ribbon = "^Move"
	}
	parts := strings.Split(ribbon, ">")
	if strings.TrimSpace(spec) != "" { // with a message: tick it first (ribbon commands need a selection)
		id, _, err := b.mailResolve(sid, spec, o)
		if err != nil {
			return nil, err
		}
		if err := b.mailSetRowChecked(sid, id, true); err != nil {
			return nil, err
		}
		defer func() { _ = b.mailSetRowChecked(sid, id, false) }()
	}
	defer b.mailCloseMenus(sid)
	label, err := b.mailRibbonClick(sid, parts[0], 4*time.Second)
	if err != nil {
		return nil, err
	}
	b.tick(sid, 800*time.Millisecond)
	its, err := b.mailMenuItems(sid)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"folder": folder, "ribbon": label, "items": menuLabels(its)}
	// Further steps: click the menu item matching each, then show the dialog if one opened.
	for _, step := range parts[1:] {
		re, err := regexp.Compile("(?i)" + strings.TrimSpace(step))
		if err != nil {
			return out, err
		}
		it, _, err := b.mailMenuClick(sid, re, 3*time.Second)
		if err != nil {
			return out, err
		}
		b.tick(sid, 1200*time.Millisecond)
		out["clicked"] = it.Label
		if more, e := b.mailMenuItems(sid); e == nil {
			out["items"] = menuLabels(more)
		}
	}
	var d map[string]any
	if err := b.mailCall(sid, "dialog()", &d); err == nil && d["ok"] == true {
		out["dialog"] = d
	}
	return out, nil
}

// mailFolderPoint finds where a folder (or mailbox, by name) of the folder pane is
// on screen, for real mouse events. spec: {index} or {text}, optional {mailbox};
// {root: "<mailbox words>"} aims at a mailbox header instead.
type folderPoint struct {
	OK         bool
	Error      string
	Candidates []string
	X, Y       float64
	Folder     MailFolder
}

func (b *Browser) mailFolderPoint(sid string, spec map[string]any) (folderPoint, error) {
	var p folderPoint
	err := b.mailCall(sid, "folderPoint("+jsArg(spec)+")", &p)
	return p, err
}

// MailFolderMenu is a diagnostic: it right-clicks a folder (or mailbox, with
// root=true) in the folder pane, lists the context menu and closes it. It chooses nothing.
func (b *Browser) MailFolderMenu(o MailOpts, name string, root bool) (map[string]any, error) {
	name, click, _ := strings.Cut(name, "|")
	name, click = strings.TrimSpace(name), strings.TrimSpace(click)
	sid, _, _, err := b.mailTab(o)
	if err != nil {
		return nil, err
	}
	spec := map[string]any{"text": name}
	if root {
		spec = map[string]any{"root": name}
	}
	p, err := b.mailFolderPoint(sid, spec)
	if err != nil {
		return nil, err
	}
	if !p.OK {
		return nil, errors.New(p.Error)
	}
	defer b.mailCloseMenus(sid)
	if err := b.mouse(sid, p.X, p.Y, ""); err != nil {
		return nil, err
	}
	b.tick(sid, 300*time.Millisecond)
	if err := b.mouse(sid, p.X, p.Y, "right"); err != nil {
		return nil, err
	}
	b.tick(sid, 900*time.Millisecond)
	its, err := b.mailMenuItems(sid)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"target": p.Folder.Path, "items": menuLabels(its)}
	if click != "" {
		if !mailFolderMenuAllowed.MatchString(click) {
			return nil, fmt.Errorf("only creating folders is supported; %q is refused", click)
		}
		it, _, err := b.mailMenuClick(sid, regexp.MustCompile("(?i)"+regexp.QuoteMeta(click)), 3*time.Second)
		if err != nil {
			return out, err
		}
		b.tick(sid, 1200*time.Millisecond)
		out["clicked"] = it.Label
		var d map[string]any
		if b.mailCall(sid, "focusInfo()", &d) == nil {
			out["focus"] = d
		}
	}
	return out, nil
}

// mailFolderMenuAllowed is the whole list of folder-menu entries edgeai will
// click: creating folders. Every other entry of that menu is off limits.
var mailFolderMenuAllowed = regexp.MustCompile(`(?i)^create new (sub)?folder$`)
