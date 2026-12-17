package webdriver

import (
	"encoding/json"
	"time"

	"edgeai/internal/browser"
)

// The W3C Actions API: sources of key, pointer (mouse) and wheel actions, run tick by tick. A tick lasts as
// long as its longest action; sources that have no action in a tick are idle. Pointer moves with a duration
// are animated, so a page sees the pointer travel as it would for a person.

// inputState is what the session keeps between action commands: the pointer position, the buttons held,
// the keys held and the click count of the last press (for double clicks).
type inputState struct {
	x, y       float64
	buttons    int // CDP button mask: left 1, right 2, middle 4
	held       map[string]bool
	lastBtn    string
	lastPress  time.Time
	clickCount int
}

type rawAction struct {
	Type     string          `json:"type"`
	Duration float64         `json:"duration"`
	Value    string          `json:"value"`
	Button   int             `json:"button"`
	X        float64         `json:"x"`
	Y        float64         `json:"y"`
	DeltaX   float64         `json:"deltaX"`
	DeltaY   float64         `json:"deltaY"`
	Origin   json.RawMessage `json:"origin"`
}

type rawSource struct {
	Type       string         `json:"type"`
	ID         string         `json:"id"`
	Parameters map[string]any `json:"parameters"`
	Actions    []rawAction    `json:"actions"`
}

var buttonNames = []string{"left", "middle", "right"}

// buttonBit maps a W3C button index (0 left, 1 middle, 2 right) to the CDP button name and bit.
func buttonBit(i int) (string, int, bool) {
	switch i {
	case 0:
		return "left", 1, true
	case 1:
		return "middle", 4, true
	case 2:
		return "right", 2, true
	}
	return "", 0, false
}

// parseSources checks the "actions" of a request and returns its sources.
func parseSources(body map[string]any) ([]rawSource, error) {
	raw, ok := body["actions"]
	if !ok {
		return nil, wderr("invalid argument", "actions is required (a list of input sources)")
	}
	buf, _ := json.Marshal(raw)
	var srcs []rawSource
	if err := json.Unmarshal(buf, &srcs); err != nil {
		return nil, wderr("invalid argument", "actions: %v", err)
	}
	for _, s := range srcs {
		switch s.Type {
		case "none", "wheel":
		case "key":
		case "pointer":
			if pt, _ := s.Parameters["pointerType"].(string); pt != "" && pt != "mouse" {
				return nil, wderr("unsupported operation", "pointerType %q is not supported; only mouse is", pt)
			}
		default:
			return nil, wderr("invalid argument", "unknown input source type %q", s.Type)
		}
		for _, a := range s.Actions {
			if err := checkAction(s.Type, a); err != nil {
				return nil, err
			}
		}
	}
	return srcs, nil
}

func checkAction(src string, a rawAction) error {
	if a.Duration < 0 {
		return wderr("invalid argument", "action duration must not be negative")
	}
	switch src {
	case "none":
		if a.Type != "pause" {
			return wderr("invalid argument", "a none source only pauses, not %q", a.Type)
		}
	case "key":
		switch a.Type {
		case "keyDown", "keyUp":
			if a.Value == "" {
				return wderr("invalid argument", "%s needs a value", a.Type)
			}
		case "pause":
		default:
			return wderr("invalid argument", "a key source cannot %q", a.Type)
		}
	case "pointer":
		switch a.Type {
		case "pointerMove":
		case "pointerDown", "pointerUp":
			if _, _, ok := buttonBit(a.Button); !ok {
				return wderr("unsupported operation", "mouse button %d is not supported (0 left, 1 middle, 2 right)", a.Button)
			}
		case "pause":
		default:
			return wderr("invalid argument", "a pointer source cannot %q", a.Type)
		}
	case "wheel":
		if a.Type != "scroll" && a.Type != "pause" {
			return wderr("invalid argument", "a wheel source cannot %q", a.Type)
		}
	}
	return nil
}

// performActions runs the sources tick by tick.
func (ss *session) performActions(srcs []rawSource) error {
	n := 0
	for _, s := range srcs {
		n = max(n, len(s.Actions))
	}
	for i := 0; i < n; i++ {
		start := time.Now()
		var tick time.Duration
		for _, s := range srcs {
			if i >= len(s.Actions) {
				continue
			}
			a := s.Actions[i]
			tick = max(tick, time.Duration(a.Duration*float64(time.Millisecond)))
			if err := ss.runAction(s, a); err != nil {
				return err
			}
		}
		if rest := tick - time.Since(start); rest > 0 {
			time.Sleep(rest)
		}
	}
	return nil
}

func (ss *session) runAction(s rawSource, a rawAction) error {
	if a.Type == "pause" {
		return nil
	}
	tab, err := ss.tab()
	if err != nil {
		return err
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return mapErr(err)
	}
	st := &ss.input
	if st.held == nil {
		st.held = map[string]bool{}
	}
	mods := st.modifiers()
	switch s.Type + "/" + a.Type {
	case "pointer/pointerMove":
		tx, ty, err := ss.origin(a.Origin, a.X, a.Y)
		if err != nil {
			return err
		}
		steps := int(a.Duration / 16)
		if steps < 1 {
			steps = 1
		}
		x0, y0 := st.x, st.y
		for i := 1; i <= steps; i++ {
			f := float64(i) / float64(steps)
			x, y := x0+(tx-x0)*f, y0+(ty-y0)*f
			if err := ss.b.PointerEvent(sid, "mouseMoved", x, y, "", st.buttons, 0, mods); err != nil {
				return mapErr(err)
			}
			st.x, st.y = x, y
			if steps > 1 {
				time.Sleep(time.Duration(a.Duration/float64(steps)) * time.Millisecond)
			}
		}
		return nil
	case "pointer/pointerDown", "pointer/pointerUp":
		name, bit, _ := buttonBit(a.Button)
		if a.Type == "pointerDown" {
			if time.Since(st.lastPress) < 500*time.Millisecond && st.lastBtn == name {
				st.clickCount = min(st.clickCount+1, 3)
			} else {
				st.clickCount = 1
			}
			st.lastBtn, st.lastPress = name, time.Now()
			st.buttons |= bit
			return mapErr(ss.b.PointerEvent(sid, "mousePressed", st.x, st.y, name, st.buttons, st.clickCount, mods))
		}
		st.buttons &^= bit
		return mapErr(ss.b.PointerEvent(sid, "mouseReleased", st.x, st.y, name, st.buttons, max(st.clickCount, 1), mods))
	case "key/keyDown", "key/keyUp":
		name := keyName(a.Value)
		down := a.Type == "keyDown"
		if down {
			st.held[name] = true
		} else {
			delete(st.held, name)
		}
		mods = st.modifiers() // a modifier counts from its own key down and stops at its key up
		return mapErr(ignoreDialog(ss.b.KeyEvent(sid, name, down, mods)))
	case "wheel/scroll":
		tx, ty, err := ss.origin(a.Origin, a.X, a.Y)
		if err != nil {
			return err
		}
		st.x, st.y = tx, ty
		return mapErr(ignoreDialog(ss.b.Wheel(sid, tx, ty, a.DeltaX, a.DeltaY, mods)))
	}
	return wderr("invalid argument", "cannot run %s %q", s.Type, a.Type)
}

// keyName turns the character of a key action into a key name: Selenium's special keys and modifiers become
// their names, anything else stays as it is.
func keyName(v string) string {
	r := []rune(v)[0]
	if n, ok := specialKeys[r]; ok {
		return n
	}
	if n, ok := modifierKeys[r]; ok {
		return n
	}
	return string(r)
}

// modifiers is the CDP modifier mask of the modifier keys held now.
func (st *inputState) modifiers() int {
	m := 0
	for k := range st.held {
		m |= browser.ModifierBit(k)
	}
	return m
}

// origin resolves a pointer or scroll origin: "viewport" (default), "pointer" (relative to the pointer's
// last position) or an element (its centre, plus the offsets).
func (ss *session) origin(raw json.RawMessage, dx, dy float64) (float64, float64, error) {
	base := struct{ X, Y float64 }{}
	var name string
	if len(raw) > 0 && json.Unmarshal(raw, &name) == nil {
		switch name {
		case "viewport", "":
		case "pointer":
			base.X, base.Y = ss.input.x, ss.input.y
		default:
			return 0, 0, wderr("invalid argument", "unknown origin %q", name)
		}
	} else if len(raw) > 0 {
		var ref map[string]string
		if err := json.Unmarshal(raw, &ref); err != nil || ref[elementKey] == "" {
			return 0, 0, wderr("invalid argument", "origin must be viewport, pointer or an element")
		}
		v, err := ss.js("center", map[string]any{"id": ref[elementKey]}, "")
		if err != nil {
			return 0, 0, err
		}
		if err := json.Unmarshal(v, &base); err != nil {
			return 0, 0, wderr("unknown error", "cannot find the element's position")
		}
	}
	return base.X + dx, base.Y + dy, nil
}

// releaseActions lets go of every button and key an action sequence left down (DELETE actions).
func (ss *session) releaseActions() error {
	st := &ss.input
	tab, err := ss.tab()
	if err != nil || (st.buttons == 0 && len(st.held) == 0) {
		*st = inputState{}
		return nil
	}
	sid, _, err := ss.b.On(tab)
	if err != nil {
		return mapErr(err)
	}
	for i, name := range buttonNames {
		_, bit, _ := buttonBit(i)
		if st.buttons&bit != 0 {
			st.buttons &^= bit
			if err := ss.b.PointerEvent(sid, "mouseReleased", st.x, st.y, name, st.buttons, max(st.clickCount, 1), st.modifiers()); err != nil {
				return mapErr(err)
			}
		}
	}
	for name := range st.held {
		delete(st.held, name)
		if err := ss.b.KeyEvent(sid, name, false, st.modifiers()); err != nil && !browser.IsDialogOpened(err) {
			return mapErr(err)
		}
	}
	*st = inputState{}
	return nil
}

func ignoreDialog(err error) error {
	if browser.IsDialogOpened(err) {
		return nil
	}
	return err
}
