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
	"edgeai/internal/browser/downloads"
)

const (
	baseEnv      = "GOUI_CYBERARK_URL"
	edgeBaseEnv  = "EDGEAI_CYBERARK_URL"
	emailEnv     = "EDGEAI_CYBERARK_EMAIL"
	accountsPath = "/PasswordVault/v10/Accounts"
	requestPath  = "/PasswordVault/v10/CreateRequest"
	loginPath    = "/PasswordVault/v10/logon"
	samlPath     = "/PasswordVault/v10/logon/saml"
)

var aliasPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
var errRequestRequired = errors.New("CyberArk requires an access request")
var errRequestSatisfied = errors.New("CyberArk access request is already satisfied")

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
	Action   string   `json:"action,omitempty"`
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
	Preview         bool      `json:"preview"`
	Account         Account   `json:"account"`
	Feedback        any       `json:"feedback,omitempty"`
	VM              string    `json:"vm,omitempty"`
	VMs             []Machine `json:"vms,omitempty"`
	VMRequired      bool      `json:"vmRequired,omitempty"`
	RequestRequired bool      `json:"requestRequired,omitempty"`
	Next            string    `json:"next,omitempty"`
	Tab             string    `json:"tab"`
}

type RequestResult struct {
	Preview        bool      `json:"preview"`
	Account        Account   `json:"account"`
	VMs            []Machine `json:"vms,omitempty"`
	VMRequired     bool      `json:"vmRequired,omitempty"`
	ReasonRequired bool      `json:"reasonRequired,omitempty"`
	Submitted      bool      `json:"submitted,omitempty"`
	Connected      bool      `json:"connected,omitempty"`
	Next           string    `json:"next,omitempty"`
	Tab            string    `json:"tab"`
}

type KeepAliveResult struct {
	Tab      string `json:"tab"`
	Resumed  bool   `json:"resumed,omitempty"`
	Ready    bool   `json:"ready"`
	AuthWait bool   `json:"authWait,omitempty"`
}

type RunResult struct {
	Connect  *ConnectResult    `json:"connect"`
	Request  *RequestResult    `json:"request,omitempty"`
	Download *downloads.Result `json:"download,omitempty"`
	Next     string            `json:"next,omitempty"`
}

type Machine struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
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
			aliases[alias] = username
		}
	}
	return aliases, nil
}

func aliasRows(rows []Account, aliases map[string]string) []Account {
	allowed := make(map[string][]string, len(aliases))
	type redactor struct {
		alias    string
		username string
		re       *regexp.Regexp
	}
	redactors := make([]redactor, 0, len(aliases))
	for alias, username := range aliases {
		allowed[normalize(username)] = append(allowed[normalize(username)], alias)
		redactors = append(redactors, redactor{
			alias:    alias,
			username: username,
			re:       regexp.MustCompile(`(?i)` + regexp.QuoteMeta(username)),
		})
	}
	sort.Slice(redactors, func(i, j int) bool {
		return len(redactors[i].re.String()) > len(redactors[j].re.String())
	})
	out := make([]Account, 0, len(rows))
	for _, row := range rows {
		var matchingAliases []string
		var username string
		for _, cell := range row.Cells {
			if matches, ok := allowed[normalize(cell)]; ok {
				matchingAliases, username = matches, cell
				break
			}
		}
		if len(matchingAliases) == 0 {
			continue
		}
		sort.Strings(matchingAliases)
		for _, alias := range matchingAliases {
			aliased := row
			aliased.Cells = append([]string(nil), row.Cells...)
			for i := range aliased.Cells {
				for _, redactor := range redactors {
					replacement := redactor.alias
					if strings.EqualFold(normalize(redactor.username), normalize(username)) {
						replacement = alias
					}
					aliased.Cells[i] = redactor.re.ReplaceAllString(aliased.Cells[i], replacement)
				}
			}
			aliased.Alias, aliased.Username = alias, username
			aliased.Account = strings.Join(aliased.Cells, " | ")
			out = append(out, aliased)
		}
	}
	return out
}

func configuredVM(alias string) string {
	name := strings.ToUpper(alias)
	if value := strings.TrimSpace(os.Getenv("GOUI_CYBERARK_" + name + "_VM")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("EDGEAI_CYBERARK_" + name + "_VM"))
}

func (b *Client) configuredEmail() string {
	if email := strings.TrimSpace(os.Getenv(emailEnv)); email != "" {
		return email
	}
	return strings.TrimSpace(browser.ProfileEmail(b.Opts, ""))
}

func redactPrivateEmail(value, email string) string {
	if email == "" {
		return value
	}
	for _, private := range []string{email, url.QueryEscape(email)} {
		value = regexp.MustCompile(`(?i)`+regexp.QuoteMeta(private)).ReplaceAllString(value, "[redacted]")
	}
	return value
}

func redactAuthenticationURL(value string) string {
	u, err := url.Parse(value)
	if err != nil || (!browser.IsMicrosoftLoginHost(u.Hostname()) &&
		!strings.HasPrefix(u.Path, loginPath)) {
		return value
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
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
		next = "Finish authentication in Edge, then retry cyberark_run."
	} else if ready {
		next = "CyberArk is ready; retry cyberark_run."
	}
	return Status{Tab: tab, URL: state.URL, Title: title, Ready: ready, AuthRequired: auth, Next: next}
}

func shouldStartSAML(current Status) bool {
	return !current.Ready && !current.AuthRequired
}

func (b *Client) Open(o Opts) (*Status, error) {
	return b.OpenUntil(o, 90*time.Second)
}

// OpenUntil follows the SAML entry point until authentication is required or
// the accounts page is ready. Authentication remains entirely user-driven.
func (b *Client) OpenUntil(o Opts, timeout time.Duration) (*Status, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	previousTimeout := b.Timeout
	if timeout < previousTimeout {
		b.Timeout = timeout
		defer func() { b.Timeout = previousTimeout }()
	}
	sid, id, err := b.findTab(cfg, o.Tab)
	if err != nil {
		if o.Tab != "" {
			return nil, err
		}
		tab, createErr := b.NewTab(cfg.SAML.String())
		if createErr != nil {
			return nil, createErr
		}
		id = tab.TargetID()
		sid, err = b.Session(id)
		if err != nil {
			return nil, err
		}
	} else {
		current, stateErr := b.state(sid)
		if stateErr != nil {
			return nil, stateErr
		}
		currentStatus := status(browser.ShortID(id), current.Title, current, cfg)
		if shouldStartSAML(currentStatus) {
			if _, err := b.Navigate(id, cfg.SAML.String()); err != nil {
				return nil, err
			}
		}
	}
	b.SetPump(sid, true)
	var st PageState
	deadline := time.Now().Add(timeout)
	for {
		st, err = b.state(sid)
		if err != nil {
			return nil, err
		}
		s := status(browser.ShortID(id), st.Title, st, cfg)
		if s.Ready {
			break
		}
		if s.AuthRequired {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		b.Tick(sid, 200*time.Millisecond)
	}
	short := browser.ShortID(id)
	result := status(short, st.Title, st, cfg)
	if result.AuthRequired {
		result.Next = "CyberArk is still waiting for authentication; complete the sign-in prompt in Edge, then retry cyberark_run with the same arguments."
	}
	result.URL = redactAuthenticationURL(result.URL)
	return &result, nil
}

// Run performs the stealth end-to-end CyberArk flow: edgeai/CDP handles
// authentication state, account selection, the VM and final Connect; the
// hidden edge://downloads tab handles Keep. If that page cannot keep and verify
// the file, the run fails; it never falls back to a separate UI click path.
func (b *Client) Run(o Opts, which, requestedVM, reason string, authTimeout, downloadTimeout time.Duration, confirm bool, downloadMatch downloads.Match) (*RunResult, error) {
	if !confirm {
		preview, err := b.Connect(o, which, requestedVM, false)
		if err != nil {
			return nil, err
		}
		if preview.RequestRequired {
			return &RunResult{
				Connect: preview,
				Next:    "This account offers Request instead of Connect. Ask for the access-request reason, then call cyberark_run again with reason and confirm=true.",
			}, nil
		}
		return &RunResult{
			Connect: preview,
			Next:    "Call again with --yes/confirm=true to run the full CyberArk and hidden Downloads flow",
		}, nil
	}
	before, err := downloads.SnapshotBaseline(b.Browser)
	if err != nil {
		return nil, fmt.Errorf("edgeai could not access edge://downloads before requesting the RDP: %w", err)
	}
	status, err := b.OpenUntil(o, authTimeout)
	if err != nil {
		return nil, err
	}
	if !status.Ready {
		return &RunResult{Next: status.Next}, fmt.Errorf("CyberArk authentication was not completed in %s", authTimeout)
	}
	connected, err := b.Connect(o, which, requestedVM, false)
	if err != nil {
		return nil, err
	}
	if !connected.RequestRequired {
		connected, err = b.Connect(o, which, requestedVM, true)
		if err != nil {
			return nil, err
		}
	}
	if connected.VMRequired {
		return &RunResult{Connect: connected, Next: connected.Next}, nil
	}
	if connected.RequestRequired {
		requested, err := b.Request(o, which, requestedVM, reason, true)
		if err != nil {
			return nil, err
		}
		result := &RunResult{Connect: connected, Request: requested, Next: requested.Next}
		if requested.ReasonRequired || requested.VMRequired || requested.Submitted || !requested.Connected {
			return result, nil
		}
		connected.Next = requested.Next
	}
	sid, _, err := b.On(connected.Tab)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		if err := b.connectFailure(sid); err != nil {
			return &RunResult{Connect: connected}, err
		}
		if time.Now().After(deadline) {
			break
		}
		b.Tick(sid, 300*time.Millisecond)
	}
	match := downloadMatch
	if len(match.Extensions) == 0 && len(match.Patterns) == 0 {
		match, err = downloads.MatchFromEnv()
		if err != nil {
			return nil, err
		}
	}
	approved, err := downloads.KeepNew(b.Browser, before, match, downloadTimeout)
	if err != nil {
		return &RunResult{Connect: connected},
			fmt.Errorf("edgeai requested the RDP but could not complete Keep on edge://downloads: %w", err)
	}
	return &RunResult{
		Connect:  connected,
		Download: &approved,
		Next:     "CyberArk RDP downloaded and verified; edgeai clicked Keep in the hidden Downloads tab",
	}, nil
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
	b.SetPump(sid, true)
	st, err := b.state(sid)
	return cfg, sid, id, st, err
}

func (b *Client) KeepAlive(o Opts) (*KeepAliveResult, error) {
	cfg, sid, id, st, err := b.attach(o)
	if err != nil {
		return nil, err
	}
	result := &KeepAliveResult{
		Tab:      browser.ShortID(id),
		Ready:    strings.EqualFold(st.Hostname, cfg.Origin.Hostname()) && st.Path == accountsPath,
		AuthWait: browser.IsMicrosoftLoginHost(st.Hostname),
	}
	if !result.Ready {
		return result, nil
	}
	var prompt struct {
		Found bool
		Error string
		X     float64
		Y     float64
	}
	if err := b.call(sid, "resume()", &prompt); err != nil {
		return nil, err
	}
	if prompt.Error != "" {
		return nil, errors.New(prompt.Error)
	}
	if prompt.Found {
		if err := b.Mouse(sid, prompt.X, prompt.Y, "left"); err != nil {
			return nil, err
		}
		result.Resumed = true
	}
	return result, nil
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
			opened, openErr := b.Open(o)
			if openErr != nil {
				return nil, openErr
			}
			if !opened.Ready {
				return nil, fmt.Errorf("%s", opened.Next)
			}
			cfg, sid, id, st, err = b.attach(o)
			if err != nil {
				return nil, err
			}
			s = status(browser.ShortID(id), st.Title, st, cfg)
			if !s.Ready {
				return nil, errors.New("CyberArk authentication completed but the accounts page was not stable")
			}
		} else {
			return nil, fmt.Errorf("the CyberArk tab is not on its accounts page; run `edgeai cyberark open`")
		}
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
		Next: "Use one configured key with cyberark_run; preview first, then call it again with confirm=true after the user agrees. Unconfigured accounts are not returned.",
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

func configuredAccount(which string) (Account, error) {
	which = strings.TrimSpace(which)
	aliases, err := loadAliases(os.Environ())
	if err != nil {
		return Account{}, err
	}
	alias := strings.ToLower(which)
	if _, ok := aliases[alias]; !ok {
		available := make([]string, 0, len(aliases))
		for key := range aliases {
			available = append(available, key)
		}
		sort.Strings(available)
		return Account{}, fmt.Errorf("cyberark request: key %q is not configured (available: %s)", which, strings.Join(available, ", "))
	}
	return Account{Alias: alias, Action: "request"}, nil
}

func (b *Client) vmChooser(sid string) (map[string]any, error) {
	var chooser map[string]any
	err := b.call(sid, "chooser()", &chooser)
	return chooser, err
}

func (b *Client) selectVM(sid, name, action string) (string, error) {
	var selection struct {
		OK              bool
		Open            bool
		NeedsOpen       bool
		AlreadySelected bool
		Name            string
		Error           string
		X               float64
		Y               float64
		Confirm         *struct {
			X float64
			Y float64
		}
		Machines []Machine
	}
	deadline := time.Now().Add(12 * time.Second)
	var selectedName string
	var clickedConnectAt time.Time
	for time.Now().Before(deadline) {
		selection = struct {
			OK              bool
			Open            bool
			NeedsOpen       bool
			AlreadySelected bool
			Name            string
			Error           string
			X               float64
			Y               float64
			Confirm         *struct {
				X float64
				Y float64
			}
			Machines []Machine
		}{}
		if err := b.call(sid, "chooseVM("+browser.JSArg(name)+")", &selection); err != nil {
			b.SetPump(sid, true)
			b.Tick(sid, 300*time.Millisecond)
			continue
		}
		if selection.NeedsOpen {
			var opened struct{ OK bool }
			if err := b.call(sid, "openVM()", &opened); err != nil || !opened.OK {
				b.Tick(sid, 300*time.Millisecond)
				continue
			}
			b.Tick(sid, 500*time.Millisecond)
			continue
		}
		if selection.OK && selection.AlreadySelected {
			selectedName = selection.Name
		}
		if selection.OK && selectedName == "" {
			var picked struct {
				OK   bool
				Name string
			}
			if err := b.call(sid, "pickVM("+browser.JSArg(name)+")", &picked); err != nil || !picked.OK {
				b.Tick(sid, 300*time.Millisecond)
				continue
			}
			selectedName = picked.Name
			b.Tick(sid, 500*time.Millisecond)
			var selected struct {
				Name    string
				Matches bool
			}
			if err := b.call(sid, "selectedVM("+browser.JSArg(name)+")", &selected); err != nil {
				return "", err
			}
			if !selected.Matches {
				return "", errors.New("CyberArk selected a VM that did not match the configured VM")
			}
			continue
		}
		if selectedName != "" {
			if action == "connect" {
				var request struct{ OK bool }
				if err := b.call(sid, "confirmVM("+browser.JSArg("request")+")", &request); err == nil && request.OK {
					return "", errRequestRequired
				}
			}
			waitClosed := func() bool {
				clickedConnectAt = time.Now()
				closeDeadline := clickedConnectAt.Add(30 * time.Second)
				for time.Now().Before(closeDeadline) {
					b.Tick(sid, 500*time.Millisecond)
					var dialog struct{ Open bool }
					if err := b.call(sid, "vmDialog()", &dialog); err == nil && !dialog.Open {
						return true
					}
				}
				return false
			}
			if action == "request" {
				var connect struct {
					OK bool
					X  float64
					Y  float64
				}
				if err := b.call(sid, "confirmVM("+browser.JSArg("connect")+")", &connect); err == nil && connect.OK {
					if err := b.Mouse(sid, connect.X, connect.Y, "left"); err != nil {
						return "", err
					}
					if waitClosed() {
						return selectedName, errRequestSatisfied
					}
				}
			}
			var activated struct{ OK bool }
			if err := b.call(sid, "activateAction("+browser.JSArg(action)+")", &activated); err == nil && activated.OK {
				if waitClosed() {
					return selectedName, nil
				}
			}
			var confirm struct {
				OK   bool
				Open bool
				X    float64
				Y    float64
			}
			if err := b.call(sid, "confirmVM("+browser.JSArg(action)+")", &confirm); err == nil && confirm.OK {
				if err := b.Mouse(sid, confirm.X, confirm.Y, "left"); err != nil {
					b.Tick(sid, 300*time.Millisecond)
					continue
				}
				if waitClosed() {
					return selectedName, nil
				}
				var focused struct{ OK bool }
				if err := b.call(sid, "focusAction("+browser.JSArg(action)+")", &focused); err == nil && focused.OK {
					if err := b.KeyEvent(sid, "Enter", true, 0); err == nil {
						_ = b.KeyEvent(sid, "Enter", false, 0)
						if waitClosed() {
							return selectedName, nil
						}
					}
				}
				return "", errors.New("CyberArk's Connect dialog remained open after mouse and Enter activation")
			}
		}
		b.SetPump(sid, true)
		b.Tick(sid, 300*time.Millisecond)
	}
	if selectedName != "" && !clickedConnectAt.IsZero() {
		for time.Since(clickedConnectAt) < 10*time.Second {
			var dialog struct{ Open bool }
			if err := b.call(sid, "vmDialog()", &dialog); err == nil && !dialog.Open {
				return selectedName, nil
			}
			b.Tick(sid, 250*time.Millisecond)
		}
	}
	if selectedName != "" {
		return "", fmt.Errorf("the VM was selected, but CyberArk's %s button did not become stable and enabled", action)
	}
	if selection.Error != "" {
		names := make([]string, 0, len(selection.Machines))
		for _, machine := range selection.Machines {
			names = append(names, machine.Name)
		}
		if len(names) > 0 {
			return "", fmt.Errorf("%s (available: %s)", selection.Error, strings.Join(names, ", "))
		}
		return "", errors.New(selection.Error)
	}
	return "", errors.New("the CyberArk VM chooser was not stable long enough to select a machine")
}

func chooserMachines(raw map[string]any) []Machine {
	items, _ := raw["machines"].([]any)
	out := make([]Machine, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if name != "" {
			out = append(out, Machine{Index: len(out), Name: name})
		}
	}
	return out
}

func (b *Client) normalizeAccounts(o Opts) error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	sid, id, err := b.findTab(cfg, o.Tab)
	if err != nil {
		if o.Tab != "" {
			return err
		}
		_, err = b.Open(o)
		return err
	}
	if _, err := b.Navigate(id, cfg.Accounts.String()); err != nil {
		return err
	}
	b.SetPump(sid, true)
	deadline := time.Now().Add(8 * time.Second)
	for {
		st, stateErr := b.state(sid)
		if stateErr != nil {
			return stateErr
		}
		s := status(browser.ShortID(id), st.Title, st, cfg)
		if s.Ready {
			return nil
		}
		if s.AuthRequired {
			opened, openErr := b.Open(o)
			if openErr != nil {
				return openErr
			}
			if !opened.Ready {
				return fmt.Errorf("%s", opened.Next)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("CyberArk did not reach its accounts page")
		}
		b.Tick(sid, 250*time.Millisecond)
	}
}

func (b *Client) Connect(o Opts, which, requestedVM string, confirm bool) (*ConnectResult, error) {
	if err := b.normalizeAccounts(o); err != nil {
		return nil, err
	}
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
	result := &ConnectResult{Account: account, Preview: !confirm, Tab: accounts.Tab}
	if !confirm {
		if account.Action == "request" {
			result.RequestRequired = true
			result.Next = "This account offers Request instead of Connect. Preview cyberark_run, then confirm it with a reason after the user agrees."
		} else {
			result.Next = "No download was requested. Call again with confirm=true after the user agrees."
		}
		return result, nil
	}
	if account.Action == "request" {
		result.RequestRequired = true
		result.Next = "CyberArk requires approval before this account can connect. Call cyberark_run with the access-request reason and confirm=true after the user agrees."
		return result, nil
	}
	desiredVM := strings.TrimSpace(requestedVM)
	if desiredVM == "" {
		desiredVM = configuredVM(account.Alias)
	}
	choose := func() (handled bool, err error) {
		chooser, e := b.vmChooser(sid)
		if e != nil {
			return false, e
		}
		open, _ := chooser["open"].(bool)
		if !open {
			return false, nil
		}
		result.VMs = chooserMachines(chooser)
		if desiredVM == "" {
			result.VMRequired = true
			result.Next = "CyberArk asked which machine to use. Choose one of vms, then call cyberark_run again with vm set and confirm=true."
			return true, nil
		}
		name, e := b.selectVM(sid, desiredVM, "connect")
		if e != nil {
			if errors.Is(e, errRequestRequired) {
				result.RequestRequired = true
				result.Next = "CyberArk requires approval before this connection. Call cyberark_run with the access-request reason and confirm=true after the user agrees."
				return true, nil
			}
			return true, e
		}
		result.VM = name
		if err := b.connectFailure(sid); err != nil {
			return true, err
		}
		result.Next = "The configured or requested VM was selected and the final Connect button was clicked. Accept Edge's download prompt if it is shown."
		return true, nil
	}
	if handled, err := choose(); err != nil {
		return nil, err
	} else if handled {
		return result, nil
	}
	var prepared struct {
		OK      bool
		Account string
		Cells   []string
		Error   string
		X       float64
		Y       float64
	}
	if err := b.call(sid, fmt.Sprintf("prepare(%d,%q)", account.Index, "connect"), &prepared); err != nil {
		return nil, err
	}
	if !prepared.OK {
		return nil, errors.New(prepared.Error)
	}
	if err := b.Mouse(sid, prepared.X, prepared.Y, "left"); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		b.Tick(sid, 500*time.Millisecond)
		if err := b.connectFailure(sid); err != nil {
			return nil, err
		}
		var requestAction struct{ OK bool }
		if err := b.call(sid, "confirmVM("+browser.JSArg("request")+")", &requestAction); err == nil && requestAction.OK {
			result.RequestRequired = true
			result.Next = "CyberArk requires approval before this connection. Call cyberark_run with the access-request reason and confirm=true after the user agrees."
			return result, nil
		}

		chooser, e := b.vmChooser(sid)
		if e != nil {
			return nil, e
		}
		if open, _ := chooser["open"].(bool); open {
			if handled, e := choose(); e != nil {
				return nil, e
			} else if handled {
				return result, nil
			}
		}
		if time.Now().After(deadline) {
			break
		}
	}
	state, stateErr := b.state(sid)
	feedback := map[string]any{"action": "click", "x": prepared.X, "y": prepared.Y}
	if stateErr == nil {
		feedback["url"] = state.URL
	}
	result.Feedback = feedback
	result.Next = "The RDP download was requested. Accept Edge's download prompt if it is shown."
	return result, nil
}

func (b *Client) connectFailure(sid string) error {
	var failure struct {
		Found   bool
		Message string
		X       float64
		Y       float64
	}
	if err := b.call(sid, "connectFailure()", &failure); err != nil {
		return err
	}
	if !failure.Found {
		return nil
	}
	if failure.X != 0 || failure.Y != 0 {
		_ = b.Mouse(sid, failure.X, failure.Y, "left")
	}
	message := strings.TrimSpace(failure.Message)
	if code := regexp.MustCompile(`EPVWA\d+`).FindString(message); code != "" {
		message = code + ": failed to establish the CyberArk session"
	} else {
		message = "system error: " + normalize(message)
		if len(message) > 120 {
			message = message[:120]
		}
	}
	return fmt.Errorf("CyberArk Connect failed: %s", message)
}

func (b *Client) Request(o Opts, which, requestedVM, reason string, confirm bool) (*RequestResult, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	sid, id, err := b.findTab(cfg, o.Tab)
	if err != nil {
		return nil, err
	}
	state, err := b.state(sid)
	if err != nil {
		return nil, err
	}
	if state.Path == requestPath {
		account, err := configuredAccount(which)
		if err != nil {
			return nil, err
		}
		return b.fillRequest(browser.ShortID(id), sid, account, reason, confirm)
	}
	if confirm {
		if err := b.normalizeAccounts(o); err != nil {
			return nil, err
		}
	}
	accounts, err := b.List(o)
	if err != nil {
		return nil, err
	}
	account, err := pickAccount(accounts.Accounts, which)
	if err != nil {
		return nil, err
	}
	result := &RequestResult{Account: account, Preview: !confirm, Tab: accounts.Tab}
	if !confirm {
		result.Next = "No access request was submitted. Call again with reason and confirm=true after the user agrees."
		return result, nil
	}
	sid, _, err = b.On(accounts.Tab)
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
	if err := b.call(sid, fmt.Sprintf("prepare(%d,%q)", account.Index, account.Action), &prepared); err != nil {
		return nil, err
	}
	if !prepared.OK {
		return nil, errors.New(prepared.Error)
	}
	if err := b.Mouse(sid, prepared.X, prepared.Y, "left"); err != nil {
		return nil, err
	}
	desiredVM := strings.TrimSpace(requestedVM)
	if desiredVM == "" {
		desiredVM = configuredVM(account.Alias)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		b.Tick(sid, 500*time.Millisecond)
		state, stateErr := b.state(sid)
		if stateErr == nil && state.Path == requestPath {
			return b.fillRequest(accounts.Tab, sid, account, reason, true)
		}
		var requestAction struct {
			OK bool
			X  float64
			Y  float64
		}
		if err := b.call(sid, "confirmVM("+browser.JSArg("request")+")", &requestAction); err == nil && requestAction.OK {
			if err := b.Mouse(sid, requestAction.X, requestAction.Y, "left"); err != nil {
				return nil, err
			}
			b.Tick(sid, 500*time.Millisecond)
			continue
		}
		var connectAction struct {
			OK bool
			X  float64
			Y  float64
		}
		if err := b.call(sid, "confirmVM("+browser.JSArg("connect")+")", &connectAction); err == nil && connectAction.OK {
			if err := b.Mouse(sid, connectAction.X, connectAction.Y, "left"); err != nil {
				return nil, err
			}
			result.Connected = true
			result.Next = "The access request is already satisfied; CyberArk Connect was activated. Accept Edge's download prompt if it is shown."
			return result, nil
		}
		chooser, err := b.vmChooser(sid)
		if err != nil {
			return nil, err
		}
		if open, _ := chooser["open"].(bool); open {
			result.VMs = chooserMachines(chooser)
			if desiredVM == "" {
				result.VMRequired = true
				result.Next = "CyberArk asked which connection machine to use. Choose one of vms, then call cyberark_run again with vm set and confirm=true."
				return result, nil
			}
			if _, err := b.selectVM(sid, desiredVM, "request"); err != nil {
				if errors.Is(err, errRequestSatisfied) {
					result.Connected = true
					result.Next = "The access request is already satisfied; CyberArk Connect was activated. Accept Edge's download prompt if it is shown."
					return result, nil
				}
				return nil, err
			}
			continue
		}
		if time.Now().After(deadline) {
			break
		}
	}
	return nil, errors.New("CyberArk did not open the Create request page after Request Connection")
}

func requestWindow(now time.Time) (time.Time, time.Time) {
	from := now.Truncate(30 * time.Minute)
	if from.Before(now) {
		from = from.Add(30 * time.Minute)
	}
	return from, from.AddDate(0, 0, 2)
}

func (b *Client) fillRequest(tab, sid string, account Account, reason string, confirm bool) (*RequestResult, error) {
	result := &RequestResult{Account: account, Preview: !confirm, Tab: tab}
	if !confirm {
		result.Next = "The Create request form is open. Call again with reason and confirm=true to select all remote machines, fill the next two-day window, and send it."
		return result, nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		result.ReasonRequired = true
		result.Next = "CyberArk requires a reason. Call cyberark_run again with reason set and confirm=true."
		return result, nil
	}
	from, to := requestWindow(time.Now())
	args := browser.JSArg(reason) + "," + browser.JSArg(from.Format("01/02/2006")) + "," + browser.JSArg(to.Format("01/02/2006"))
	var prepared struct {
		OK      bool
		Open    bool
		Error   string
		Waiting bool
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		prepared = struct {
			OK      bool
			Open    bool
			Error   string
			Waiting bool
		}{}
		if err := b.call(sid, "prepareRequestForm("+args+")", &prepared); err != nil {
			return nil, err
		}
		if prepared.Error != "" {
			return nil, errors.New(prepared.Error)
		}
		if prepared.OK {
			break
		}
		if time.Now().After(deadline) {
			return nil, errors.New("CyberArk request form did not finish selecting all remote machines")
		}
		b.Tick(sid, 300*time.Millisecond)
	}
	for _, item := range []struct{ kind, label string }{
		{"from", from.Format("3:04 PM")},
		{"to", to.Format("3:04 PM")},
	} {
		deadline = time.Now().Add(8 * time.Second)
		for {
			var picked struct{ OK, Waiting bool }
			if err := b.call(sid, "selectRequestTime("+browser.JSArg(item.kind)+","+browser.JSArg(item.label)+")", &picked); err != nil {
				return nil, err
			}
			if picked.OK {
				break
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("CyberArk did not offer the %s request time %s", item.kind, item.label)
			}
			b.Tick(sid, 300*time.Millisecond)
		}
	}
	var submit struct {
		OK bool
		X  float64
		Y  float64
	}
	deadline = time.Now().Add(8 * time.Second)
	for {
		if err := b.call(sid, "requestSubmit()", &submit); err != nil {
			return nil, err
		}
		if submit.OK {
			if err := b.Mouse(sid, submit.X, submit.Y, "left"); err != nil {
				return nil, err
			}
			result.Submitted = true
			result.Next = "The CyberArk connection request was submitted for all remote machines."
			return result, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("CyberArk Send Request did not become enabled")
		}
		b.Tick(sid, 300*time.Millisecond)
	}
}
