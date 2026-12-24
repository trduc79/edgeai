package browser

// Microsoft sign-in (login.microsoftonline.com, login.live.com, ...) is the
// same screen for Teams, Outlook, Power BI and every other Microsoft 365 app, so
// the handling lives here and each app's "wait until the app has loaded" loop
// calls LoginStep.
//
// What it does: tell whether the tab is on a sign-in page, and, when a login
// email is configured (--login-email / EDGE_LOGIN_EMAIL) and the page is the
// "Pick an account" list, click the tile of that email. What it never does: type
// credentials, pick "Use another account", answer MFA or consent prompts. Any
// other sign-in step, or a configured account the picker does not offer, ends
// the command with a "SIGN-IN NEEDED" error that asks the user to sign in.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"edgeai/internal/cdp"
)

// msLoginLib is evaluated on the sign-in page itself (it uses no app code).
const msLoginLib = `(() => {
  const $$ = (s, r) => [...(r || document).querySelectorAll(s)];
  // On the "Pick an account" screen: click the tile of this email, and only that.
  function pickAccount(email) {
    const body = document.body ? document.body.innerText : '';
    if (!/Pick an account/i.test(body)) return { clicked: false, reason: 'not an account picker' };
    const want = String(email || '').trim().toLowerCase();
    if (!want) return { clicked: false, reason: 'no email given' };
    const EMAILS = /[\w.+'-]+@[\w-]+(?:\.[\w-]+)+/g;
    const hits = $$('[role=button], [data-test-id], .table-row, .tile, div, span').filter(e => {
      const t = (e.innerText || '').toLowerCase();
      return e.getBoundingClientRect().width > 0 && t.includes(want) && (t.match(EMAILS) || []).length === 1 && !/use another account/.test(t);
    }).sort((a, b) => a.innerText.length - b.innerText.length);
    if (!hits.length) return { clicked: false, reason: 'not listed' };
    (hits[0].closest('[role=button], [data-test-id], .table-row') || hits[0]).click();
    return { clicked: true };
  }
  // What the sign-in page wants now: picker | password | verify | other.
  function loginKind() {
    const body = document.body ? document.body.innerText : '';
    if ($$('input[type=password]').some(e => e.getBoundingClientRect().width > 0) || /Enter password/i.test(body)) return { kind: 'password' };
    if (/Verify your identity|Approve sign.?in|Enter code|Authenticator|verification code|Check your phone/i.test(body)) return { kind: 'verify' };
    if (/Pick an account/i.test(body)) return { kind: 'picker' };
    return { kind: 'other' };
  }
  return { pickAccount, loginKind };
})()`

// IsMicrosoftLoginHost reports whether host is a Microsoft sign-in host.
func IsMicrosoftLoginHost(host string) bool {
	h := strings.ToLower(host)
	switch {
	case h == "login.microsoftonline.com", h == "login.microsoft.com", h == "login.live.com", h == "login.windows.net",
		strings.HasPrefix(h, "login.microsoftonline."), strings.HasSuffix(h, ".b2clogin.com"):
		return true
	}
	return false
}

// MSLogin tracks one app's wait for sign-in.
type MSLogin struct {
	App   string // "Power BI", "Teams", "Outlook": for the message
	Email string // work account to pick on the account picker; "" = never pick
	picks int
	since time.Time // when the tab came to rest on a sign-in page
}

// LoginError asks the user to sign in. Nothing was typed or entered.
func LoginError(app, tabID, host string) error {
	return fmt.Errorf("SIGN-IN NEEDED: %s is showing a Microsoft sign-in page (%s) in tab %s. Nothing was typed or entered. "+
		"Please sign in there yourself with your work account (this browser profile only needs it once), then run the command again. "+
		"To have the account tile picked for you next time, set EDGE_LOGIN_EMAIL (or pass --login-email) to that account's email",
		app, host, ShortID(tabID))
}

// msLoginNeedsYou is the error for a sign-in step only the user can do, usually
// right after the account tile was picked: Microsoft wants a password or approval.
func msLoginNeedsYou(app, tabID, email, kind string, picked bool) error {
	what := map[string]string{"password": "asks for the password", "verify": "asks for a verification (MFA, approval or code)"}[kind]
	if what == "" {
		what = "needs another sign-in step"
	}
	subject := "Microsoft"
	if picked {
		who := "the account"
		if email != "" {
			who = email
		}
		subject = "After " + who + " was picked, Microsoft"
	}
	return fmt.Errorf("SIGN-IN NEEDED: %s %s in tab %s (for %s). Nothing was typed or entered. "+
		"Please complete it there yourself, then run the command again", subject, what, ShortID(tabID), app)
}

// LoginStep is called on each poll of an app's wait loop. onLogin says the tab
// is on a sign-in page. It returns clicked=true after picking the configured
// account (poll again), or an error once the tab has stayed on the sign-in page
// long enough that it needs a person. An already signed-in profile passes
// through the sign-in host for a moment and comes back, hence the grace period.
func (b *Browser) LoginStep(sid, tabID, host string, onLogin bool, l *MSLogin) (clicked bool, err error) {
	if !onLogin {
		l.since = time.Time{}
		return false, nil
	}
	if l.Email != "" && l.picks < 2 {
		var r struct {
			Clicked bool
			Reason  string
		}
		if e := b.EvalIn(sid, "("+msLoginLib+").pickAccount("+JSArg(l.Email)+")", &r); e == nil {
			if r.Clicked {
				l.picks++
				l.since = time.Time{}
				b.Tick(sid, 2*time.Second)
				return true, nil
			}
			if r.Reason == "not listed" {
				return false, fmt.Errorf("SIGN-IN NEEDED: the Microsoft account picker in tab %s does not offer %s. Nothing was clicked. "+
					"Please sign in there yourself with that account, then run the command again", ShortID(tabID), l.Email)
			}
		}
	}
	// A password or MFA prompt always needs the person: hand back at once.
	var k struct{ Kind string }
	if e := b.EvalIn(sid, "("+msLoginLib+").loginKind()", &k); e == nil && (k.Kind == "password" || k.Kind == "verify") {
		BringPasskeyWindow()
		return false, msLoginNeedsYou(l.App, tabID, l.Email, k.Kind, l.picks > 0)
	}
	if l.since.IsZero() {
		l.since = time.Now()
	} else if time.Since(l.since) >= 6*time.Second {
		if l.picks > 0 {
			return false, msLoginNeedsYou(l.App, tabID, l.Email, "other", true)
		}
		return false, LoginError(l.App, tabID, host)
	}
	return false, nil
}

// ProfileEmail returns the account the browser profile is signed in with, as
// Edge records it in Local State (profile.info_cache.<profile>.user_name). The
// profile is chosen like for bookmarks: profile, else the last-used one in the
// user data dir. "" when none is signed in or it cannot be read.
func ProfileEmail(o cdp.Options, profile string) string {
	o = o.FromEnv()
	udd := o.UserDataDir
	if udd == "" {
		var err error
		if udd, err = cdp.DefaultUserDataDir(o.Channel); err != nil {
			return ""
		}
	}
	if profile == "" {
		profile = lastUsedProfile(udd)
	}
	var ls struct {
		Profile struct {
			InfoCache map[string]struct {
				UserName string `json:"user_name"`
			} `json:"info_cache"`
		} `json:"profile"`
	}
	raw, err := os.ReadFile(filepath.Join(udd, "Local State"))
	if err != nil || json.Unmarshal(raw, &ls) != nil {
		return ""
	}
	return strings.TrimSpace(ls.Profile.InfoCache[profile].UserName)
}

// LoginEmail is the account to pick on Microsoft's "Pick an account" screen:
// the explicit one (--login-email), else EDGE_LOGIN_EMAIL, else the email the
// browser profile is signed in with (see ProfileEmail), else "".
func (b *Browser) LoginEmail(explicit, profile string) string {
	if e := strings.TrimSpace(explicit); e != "" {
		return e
	}
	if e := strings.TrimSpace(os.Getenv("EDGE_LOGIN_EMAIL")); e != "" {
		return e
	}
	return ProfileEmail(b.Opts, profile)
}
