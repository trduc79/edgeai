package cyberark

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"edgeai/internal/browser"
)

const (
	baseEnv      = "GOUI_CYBERARK_URL"
	edgeBaseEnv  = "EDGEAI_CYBERARK_URL"
	accountsPath = "/PasswordVault/v10/Accounts"
	loginPath    = "/PasswordVault/v10/logon"
	samlPath     = "/PasswordVault/v10/logon/saml"
)

var aliasPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)

type Config struct {
	Origin   *url.URL
	Accounts *url.URL
	SAML     *url.URL
}

func LoadConfig() (Config, error) {
	raw := strings.TrimSpace(os.Getenv(baseEnv))
	source := baseEnv
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv(edgeBaseEnv))
		source = edgeBaseEnv
	}
	if raw == "" {
		return Config{}, fmt.Errorf("%s is not set; configure it in the local .env file", baseEnv)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return Config{}, fmt.Errorf("%s must be an https URL with a host and no credentials", source)
	}
	origin := *u
	origin.Path, origin.RawQuery, origin.Fragment = "", "", ""
	accounts := origin
	accounts.Path = accountsPath
	saml := origin
	saml.Path = samlPath
	return Config{Origin: &origin, Accounts: &accounts, SAML: &saml}, nil
}

type Opts struct {
	Tab string
}

type PageState struct {
	Host, Hostname, Path, URL, Title string
	Body                             string `json:"-"`
}

type Status struct {
	Tab          string `json:"tab"`
	URL          string `json:"url"`
	Title        string `json:"title,omitempty"`
	Ready        bool   `json:"ready"`
	AuthRequired bool   `json:"authRequired,omitempty"`
	Next         string `json:"next,omitempty"`
}

type Account struct {
	Index    int      `json:"index"`
	Alias    string   `json:"key"`
	Account  string   `json:"account"`
	Cells    []string `json:"cells,omitempty"`
	Username string   `json:"-"`
	RowText  string   `json:"-"`
}

type Accounts struct {
	Tab      string    `json:"tab"`
	URL      string    `json:"url"`
	Accounts []Account `json:"accounts"`
	Resumed  bool      `json:"resumed,omitempty"`
	Next     string    `json:"next,omitempty"`
}

type ConnectResult struct {
	Preview  bool    `json:"preview"`
	Account  Account `json:"account"`
	Feedback any     `json:"feedback,omitempty"`
	Next     string  `json:"next,omitempty"`
	Tab      string  `json:"tab"`
}

func (b *Client) call(sid, method string, out any) error {
	return b.EvalIn(sid, "("+cyberarkLib+")."+method, out)
}

func normalize(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func loadAliases(environ []string) (map[string]string, error) {
	const suffix = "_USERNAME"
	aliases := map[string]string{}
	users := map[string]string{}
	// GOUI values win over EDGEAI fallbacks when both standalone and helper
	// environments are present.
	for _, prefix := range []string{"EDGEAI_CYBERARK_", "GOUI_CYBERARK_"} {
		for _, item := range environ {
			key, value, ok := strings.Cut(item, "=")
			key = strings.ToUpper(key)
			if !ok || !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
				continue
			}
			alias := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(key, prefix), suffix))
			if !aliasPattern.MatchString(alias) {
				return nil, fmt.Errorf("%s%s%s: alias must be letters, digits and _ and start with a letter (at most 24)", prefix, strings.ToUpper(alias), suffix)
			}
			username := strings.TrimSpace(value)
			if username == "" {
				return nil, fmt.Errorf("%s%s%s is empty", prefix, strings.ToUpper(alias), suffix)
			}
			normalized := normalize(username)
			if previous, exists := users[normalized]; exists && previous != alias {
				return nil, fmt.Errorf("CyberArk aliases %s and %s refer to the same username", previous, alias)
			}
			if old, exists := aliases[alias]; exists && !strings.EqualFold(old, username) {
				delete(users, normalize(old))
			}
			aliases[alias] = username
			users[normalized] = alias
		}
	}
	return aliases, nil
}

func aliasRows(rows []Account, aliases map[string]string) []Account {
	allowed := make(map[string]string, len(aliases))
	type redactor struct {
		alias string
		re    *regexp.Regexp
	}
	redactors := make([]redactor, 0, len(aliases))
	for alias, username := range aliases {
		allowed[normalize(username)] = alias
		redactors = append(redactors, redactor{
			alias: alias,
			re:    regexp.MustCompile(`(?i)` + regexp.QuoteMeta(username)),
		})
	}
	sort.Slice(redactors, func(i, j int) bool {
		return len(redactors[i].re.String()) > len(redactors[j].re.String())
	})
	out := make([]Account, 0, len(rows))
	for _, row := range rows {
		var alias, username string
		for _, cell := range row.Cells {
			if match, ok := allowed[normalize(cell)]; ok {
				alias, username = match, cell
				break
			}
		}
		if alias == "" {
			continue
		}
		for i := range row.Cells {
			for _, redactor := range redactors {
				row.Cells[i] = redactor.re.ReplaceAllString(row.Cells[i], redactor.alias)
			}
		}
		row.Alias, row.Username = alias, username
		row.Account = strings.Join(row.Cells, " | ")
		out = append(out, row)
	}
	return out
}

func (b *Client) findTab(cfg Config, explicit string) (sid, id string, err error) {
	if explicit != "" {
		sid, id, err = b.On(explicit)
		return
	}
	tabs, err := b.Tabs()
	if err != nil {
		return "", "", err
	}
	host := strings.ToLower(cfg.Origin.Hostname())
	var selected *browser.Tab
	for i := range tabs {
		u, parseErr := url.Parse(tabs[i].URL)
		if parseErr == nil && strings.EqualFold(u.Hostname(), host) && tabs[i].Busy == "" {
			if selected == nil || tabs[i].Selected {
				selected = &tabs[i]
			}
		}
	}
	if selected == nil {
		for i := range tabs {
			u, parseErr := url.Parse(tabs[i].URL)
			if tabs[i].Selected && parseErr == nil && (browser.IsMicrosoftLoginHost(u.Hostname()) || strings.EqualFold(u.Hostname(), host)) {
				selected = &tabs[i]
			}
		}
	}
	if selected == nil {
		return "", "", errors.New("no CyberArk tab is open; run `edgeai cyberark open` and finish sign-in")
	}
	id = selected.TargetID()
	sid, err = b.Session(id)
	return
}

func (b *Client) state(sid string) (PageState, error) {
	var state PageState
	err := b.call(sid, "state()", &state)
	return state, err
}

func status(tab, title string, state PageState, cfg Config) Status {
	ready := strings.EqualFold(state.Hostname, cfg.Origin.Hostname()) && state.Path == accountsPath
	auth := browser.IsMicrosoftLoginHost(state.Hostname) || (strings.EqualFold(state.Hostname, cfg.Origin.Hostname()) && strings.HasPrefix(state.Path, loginPath))
	next := ""
	if auth {
		next = "Finish authentication in Edge, then call cyberark_accounts."
	}
	return Status{Tab: tab, URL: state.URL, Title: title, Ready: ready, AuthRequired: auth, Next: next}
}

func (b *Client) Open(o Opts) (*Status, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	sid, id, err := b.findTab(cfg, o.Tab)
	if err != nil {
		if o.Tab != "" {
			return nil, err
		}
		tab, createErr := b.NewTab(cfg.Accounts.String())
		if createErr != nil {
			return nil, createErr
		}
		id = tab.TargetID()
		sid, err = b.Session(id)
		if err != nil {
			return nil, err
		}
	} else {
		if _, err := b.Navigate(id, cfg.Accounts.String()); err != nil {
			return nil, err
		}
	}
	_ = b.Visible(sid, id)
	var st PageState
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err = b.state(sid)
		if err != nil {
			return nil, err
		}
		s := status(browser.ShortID(id), st.Title, st, cfg)
		if s.Ready || s.AuthRequired {
			break
		}
		if strings.EqualFold(st.Hostname, cfg.Origin.Hostname()) && strings.TrimRight(st.Path, "/") == loginPath {
			if _, err := b.Navigate(id, cfg.SAML.String()); err != nil {
				return nil, err
			}
		}
		if time.Now().After(deadline) {
			break
		}
		b.Tick(sid, 500*time.Millisecond)
	}
	short := browser.ShortID(id)
	result := status(short, st.Title, st, cfg)
	return &result, nil
}

func (b *Client) attach(o Opts) (Config, string, string, PageState, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return cfg, "", "", PageState{}, err
	}
	sid, id, err := b.findTab(cfg, o.Tab)
	if err != nil {
		return cfg, "", "", PageState{}, err
	}
	_ = b.Visible(sid, id)
	st, err := b.state(sid)
	return cfg, sid, id, st, err
}

func (b *Client) List(o Opts) (*Accounts, error) {
	cfg, sid, id, st, err := b.attach(o)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(st.Hostname, cfg.Origin.Hostname()) && strings.HasPrefix(st.Path, loginPath) {
		if st.Path != samlPath {
			if _, err := b.Navigate(id, cfg.SAML.String()); err != nil {
				return nil, err
			}
		}
		st, err = b.state(sid)
		if err != nil {
			return nil, err
		}
	}
	s := status(browser.ShortID(id), st.Title, st, cfg)
	if !s.Ready {
		if s.AuthRequired {
			return nil, fmt.Errorf("%s", s.Next)
		}
		return nil, fmt.Errorf("the CyberArk tab is not on its accounts page; run `edgeai cyberark open`")
	}
	var rows []Account
	resumed := false
	resumeClicks := 0
	deadline := time.Now().Add(30 * time.Second)
	for {
		var keepalive struct {
			Found bool
			Error string
			X     float64
			Y     float64
		}
		if err := b.call(sid, "resume()", &keepalive); err != nil {
			return nil, err
		}
		if keepalive.Found {
			if resumeClicks >= 2 {
				return nil, errors.New("CyberArk continued to show the Continue working button after two attempts; complete the session warning in Edge")
			}
			if err := b.Mouse(sid, keepalive.X, keepalive.Y, "left"); err != nil {
				return nil, err
			}
			resumed = true
			resumeClicks++
			b.Tick(sid, time.Second)
			continue
		}
		if keepalive.Error != "" {
			return nil, errors.New(keepalive.Error)
		}
		rows = nil
		if err := b.call(sid, "rows()", &rows); err != nil {
			return nil, err
		}
		if len(rows) > 0 || time.Now().After(deadline) {
			break
		}
		b.Tick(sid, 500*time.Millisecond)
	}
	aliases, err := loadAliases(os.Environ())
	if err != nil {
		return nil, err
	}
	rows = aliasRows(rows, aliases)
	return &Accounts{
		Tab: browser.ShortID(id), URL: st.URL, Accounts: rows, Resumed: resumed,
		Next: "Use one configured key, then call cyberark_connect with confirm=true only after the user agrees to download. Unconfigured accounts are not returned.",
	}, nil
}

func pickAccount(rows []Account, which string) (Account, error) {
	which = strings.TrimSpace(which)
	if which == "" {
		return Account{}, errors.New("cyberark connect: give a configured account key from cyberark accounts")
	}
	want := strings.ToLower(which)
	for _, row := range rows {
		if strings.EqualFold(row.Alias, want) {
			return row, nil
		}
	}
	available := make([]string, 0, len(rows))
	for _, row := range rows {
		available = append(available, row.Alias)
	}
	return Account{}, fmt.Errorf("cyberark connect: key %q is not configured or available (available: %s)", which, strings.Join(available, ", "))
}

func (b *Client) Connect(o Opts, which string, confirm bool) (*ConnectResult, error) {
	accounts, err := b.List(o)
	if err != nil {
		return nil, err
	}
	account, err := pickAccount(accounts.Accounts, which)
	if err != nil {
		return nil, err
	}
	sid, _, err := b.On(accounts.Tab)
	if err != nil {
		return nil, err
	}
	var prepared struct {
		OK      bool
		Account string
		Cells   []string
		Error   string
		X       float64
		Y       float64
	}
	if err := b.call(sid, fmt.Sprintf("prepare(%d)", account.Index), &prepared); err != nil {
		return nil, err
	}
	if !prepared.OK {
		return nil, errors.New(prepared.Error)
	}
	result := &ConnectResult{Account: account, Preview: !confirm, Tab: accounts.Tab}
	if !confirm {
		result.Next = "No download was requested. Call again with confirm=true after the user agrees."
		return result, nil
	}
	if err := b.Mouse(sid, prepared.X, prepared.Y, "left"); err != nil {
		return nil, err
	}
	b.Tick(sid, 750*time.Millisecond)
	state, stateErr := b.state(sid)
	feedback := map[string]any{"action": "click", "x": prepared.X, "y": prepared.Y}
	if stateErr == nil {
		feedback["url"] = state.URL
	}
	result.Feedback = feedback
	result.Next = "The RDP download was requested. Accept Edge's download prompt if it is shown."
	return result, nil
}
