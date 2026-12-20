package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"edgeai/internal/cdp"
)

var errLocked = errors.New("orchestrator lock is held by another process")

// Modes of a profile.
const (
	ModeAttach   = "attach"   // the user's own Edge, "Allow remote debugging" ticked in edge://inspect
	ModeClone    = "clone"    // a copy of a profile in its own folder, started by edgeai with a debug port
	ModeEndpoint = "endpoint" // an Edge somebody else started: just connect to this debug endpoint
)

// Spec says which Edge a request is for and how to get a connection to it.
type Spec struct {
	Name        string `json:"name"`
	Mode        string `json:"mode"`
	Channel     string `json:"channel,omitempty"`     // attach: stable | beta | dev | canary
	Endpoint    string `json:"endpoint,omitempty"`    // endpoint: ws://... or http://127.0.0.1:9222
	UserDataDir string `json:"userDataDir,omitempty"` // clone: the clone's folder
	ProfileName string `json:"profileName,omitempty"` // clone: Edge profile folder inside it ("Default", "Profile 1")
	Port        int    `json:"port,omitempty"`        // clone: its debug port
}

// Desc is a human-readable description.
func (s Spec) Desc() string {
	switch s.Mode {
	case ModeEndpoint:
		return "endpoint " + s.Endpoint
	case ModeClone:
		d := "clone " + s.UserDataDir
		if s.ProfileName != "" {
			d += " (" + s.ProfileName + ")"
		}
		return d
	}
	ch := s.Channel
	if ch == "" {
		ch = "stable"
	}
	return "your own Edge, default user-data-dir (" + ch + ")"
}

// FromOptions turns the old instance-selecting flags (and EDGE_* variables) into a Spec; ok is false
// when none was given, which means "whatever the orchestrator is already managing, or ask".
func FromOptions(o cdp.Options) (Spec, bool) {
	o = o.FromEnv()
	switch {
	case o.Endpoint != "":
		return Spec{Name: "endpoint:" + o.Endpoint, Mode: ModeEndpoint, Endpoint: o.Endpoint}, true
	case o.UserDataDir != "":
		return Spec{Name: filepath.Base(filepath.Clean(o.UserDataDir)), Mode: ModeClone, UserDataDir: filepath.Clean(o.UserDataDir)}, true
	case o.Channel != "":
		n := AttachName
		if o.Channel != "stable" {
			n += "-" + o.Channel
		}
		return Spec{Name: n, Mode: ModeAttach, Channel: o.Channel}, true
	}
	return Spec{}, false
}

// AttachName is the profile name of the user's own Edge.
const AttachName = "attach"

// Options is how the browser layer reaches this profile once it runs. A clone is reached by its
// debug port (recent Edge does not reliably write DevToolsActivePort for a cloned folder); the
// folder stays in Options so profile-bound things (bookmarks, the signed-in account) read the clone.
func (s Spec) Options() cdp.Options {
	switch s.Mode {
	case ModeEndpoint:
		return cdp.Options{Endpoint: s.Endpoint}
	case ModeClone:
		o := cdp.Options{UserDataDir: s.UserDataDir}
		if s.Port > 0 {
			o.Endpoint = fmt.Sprintf("http://127.0.0.1:%d", s.Port)
		}
		return o
	}
	return cdp.Options{Channel: s.Channel}
}

// ---------------------------------------------------------------- registry

// registry is ~/.edgeai/profiles.json: the profiles edgeai has attached or cloned before, so a
// later start can say "already cloned" instead of asking again.
type registry struct {
	mu sync.Mutex
}

type registryFile struct {
	Profiles []Spec `json:"profiles"`
}

func (r *registry) load() []Spec {
	b, err := os.ReadFile(registryPath())
	if err != nil {
		return nil
	}
	var f registryFile
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.Profiles
}

func (r *registry) save(list []Spec) error {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(registryFile{Profiles: list}, "", "  ")
	tmp := registryPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, registryPath())
}

// Remember adds or replaces the entry with the spec's name.
func (r *registry) Remember(s Spec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.load()
	for i := range list {
		if strings.EqualFold(list[i].Name, s.Name) {
			list[i] = s
			_ = r.save(list)
			return
		}
	}
	_ = r.save(append(list, s))
}

// LookupProfile finds a remembered profile by name (case-insensitive).
func LookupProfile(name string) (Spec, bool) {
	var r registry
	return r.Lookup(name)
}

// RememberProfile adds or replaces a profile in the shared registry.
func RememberProfile(s Spec) {
	var r registry
	r.Remember(s)
}

// ForgetProfile removes a profile from the registry.
func ForgetProfile(name string) {
	var r registry
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.load()
	kept := list[:0]
	for _, s := range list {
		if !strings.EqualFold(s.Name, name) {
			kept = append(kept, s)
		}
	}
	_ = r.save(kept)
}

// NameFor is the folder-safe form of a profile name.
func NameFor(n string) string { return safeName(n) }

// ProfileDir is the user-data-dir of a remembered profile.
func ProfileDir(name string) (string, bool) {
	s, ok := LookupProfile(name)
	if !ok {
		return "", false
	}
	if s.UserDataDir != "" {
		return s.UserDataDir, true
	}
	return filepath.Join(ProfilesDir(), safeName(s.Name)), true
}

// Known returns the remembered profiles plus clones found on disk that were made before the
// registry existed (the old %LOCALAPPDATA%\EdgeAIControl folders).
func (r *registry) Known() []Spec {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.load()
	seen := map[string]bool{}
	for _, s := range list {
		seen[strings.ToLower(filepath.Clean(s.UserDataDir))] = true
	}
	for _, root := range legacyCloneRoots() {
		ents, _ := os.ReadDir(root)
		for _, e := range ents {
			dir := filepath.Join(root, e.Name())
			if !e.IsDir() || seen[strings.ToLower(dir)] {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, "Local State")); err != nil {
				continue
			}
			list = append(list, Spec{Name: e.Name(), Mode: ModeClone, UserDataDir: dir, ProfileName: lastUsedProfile(dir)})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	return list
}

// legacyCloneRoots are the folders whose subfolders are clones: the current one, and the old one
// until `edgeai profiles-migrate` has moved its clones.
func legacyCloneRoots() []string {
	roots := []string{ProfilesDir()}
	if l := legacyProfilesDir(); l != "" {
		roots = append(roots, l)
	}
	return roots
}

// Rebase points every remembered clone under oldRoot at newRoot (after the folders were moved). The
// debug port is forgotten: the clone is started again.
func (r *registry) Rebase(oldRoot, newRoot string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.load()
	changed := false
	for i := range list {
		rel, err := filepath.Rel(oldRoot, list[i].UserDataDir)
		if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
			continue
		}
		list[i].UserDataDir, list[i].Port = filepath.Join(newRoot, rel), 0
		changed = true
	}
	if changed {
		_ = r.save(list)
	}
}

// Lookup finds a remembered or discovered profile by name (case-insensitive).
func (r *registry) Lookup(name string) (Spec, bool) {
	for _, s := range r.Known() {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}
	return Spec{}, false
}

// ---------------------------------------------------------------- Edge's own profiles

// EdgeProfile is one profile of the user's own Edge, a candidate to attach to or clone.
type EdgeProfile struct {
	Folder string `json:"folder"` // "Default", "Profile 1"
	Name   string `json:"name"`
	Email  string `json:"email,omitempty"`
}

type localState struct {
	Profile struct {
		LastUsed  string `json:"last_used"`
		InfoCache map[string]struct {
			Name     string `json:"name"`
			UserName string `json:"user_name"`
		} `json:"info_cache"`
	} `json:"profile"`
}

func readLocalState(udd string) (localState, bool) {
	var ls localState
	b, err := os.ReadFile(filepath.Join(udd, "Local State"))
	if err != nil || json.Unmarshal(b, &ls) != nil {
		return ls, false
	}
	return ls, true
}

func lastUsedProfile(udd string) string {
	if ls, ok := readLocalState(udd); ok && ls.Profile.LastUsed != "" {
		return ls.Profile.LastUsed
	}
	return "Default"
}

// EdgeProfiles lists the profiles of the user's own Edge (what "clone" can copy).
func EdgeProfiles(channel string) []EdgeProfile {
	udd, err := cdp.DefaultUserDataDir(channel)
	if err != nil {
		return nil
	}
	ls, ok := readLocalState(udd)
	if !ok {
		return nil
	}
	var out []EdgeProfile
	for folder, p := range ls.Profile.InfoCache {
		out = append(out, EdgeProfile{Folder: folder, Name: p.Name, Email: p.UserName})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Folder < out[j].Folder })
	return out
}
