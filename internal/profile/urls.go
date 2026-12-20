package profile

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// jwtShape matches a JSON Web Token: three base64url parts, the first a JSON
// object ("eyJ...").
var jwtShape = regexp.MustCompile(`^eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

// sensitiveNames are query/fragment parameters whose value is a credential or
// a one-time code. Compared case-insensitively.
var sensitiveNames = map[string]bool{
	"token": true, "access_token": true, "id_token": true, "refresh_token": true,
	"code": true, "state": true, "session": true, "sid": true, "sessionid": true,
	"sig": true, "signature": true, "se": true, "sp": true, "sv": true,
	"key": true, "apikey": true, "api_key": true, "password": true, "pwd": true,
	"auth": true, "authorization": true, "otp": true, "nonce": true, "assertion": true,
	"samlresponse": true, "jwt": true, "ticket": true, "secret": true,
}

// idpHosts are identity-provider hosts whose URLs are dropped entirely.
var idpHosts = []string{
	"login.microsoftonline.com", "login.live.com", "login.windows.net",
	"accounts.google.com", "accounts.youtube.com",
}

func isIDPHost(host string) bool {
	h := strings.ToLower(host)
	for _, s := range idpHosts {
		if h == s || strings.HasSuffix(h, "."+s) {
			return true
		}
	}
	return strings.HasPrefix(h, "accounts.")
}

// highEntropy is a deliberately simple heuristic for a random-looking value:
// long, from the base64/hex alphabet, with digits and mixed case.
func highEntropy(v string) bool {
	if len(v) < 32 || len(v) > 4096 {
		return false
	}
	digits, upper, lower := 0, 0, 0
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower++
		case r == '-' || r == '_' || r == '.' || r == '+' || r == '/' || r == '=':
			// base64url / base64 padding
		default:
			return false
		}
	}
	return digits > 0 && upper > 0 && lower > 0
}

func sensitiveParam(name, value string) bool {
	n := strings.ToLower(name)
	if sensitiveNames[n] || strings.HasPrefix(n, "x-amz-") {
		return true
	}
	if strings.HasSuffix(n, "token") || strings.HasSuffix(n, "_key") || strings.HasSuffix(n, "_secret") {
		return true
	}
	return jwtShape.MatchString(value) || highEntropy(value)
}

// ScrubURL removes credentials from a URL and returns the cleaned URL plus the
// names of what was removed (never the values). An identity-provider URL or an
// unsafe scheme returns "".
func ScrubURL(raw string) (string, []string) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", []string{"unparseable URL"}
	}
	switch strings.ToLower(u.Scheme) {
	case "javascript", "data", "vbscript":
		return "", []string{"unsafe scheme"}
	case "http", "https":
	default:
		return raw, nil // edge://, chrome://, file:// are handled by the path rules
	}
	if isIDPHost(u.Hostname()) {
		return "", []string{"identity-provider URL"}
	}
	var removed []string
	if u.User != nil {
		u.User = nil
		removed = append(removed, "userinfo")
	}
	if u.RawQuery != "" {
		q := u.Query()
		names := make([]string, 0, len(q))
		for k := range q {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			vals := q[k]
			keep := vals[:0]
			for _, v := range vals {
				if sensitiveParam(k, v) {
					removed = append(removed, k)
					continue
				}
				keep = append(keep, v)
			}
			if len(keep) == 0 {
				q.Del(k)
			} else {
				q[k] = keep
			}
		}
		u.RawQuery = q.Encode()
	}
	if u.Fragment != "" {
		if f, err := url.ParseQuery(u.Fragment); err == nil && len(f) > 0 {
			changed := false
			for k := range f {
				if sensitiveParam(k, f.Get(k)) {
					f.Del(k)
					removed = append(removed, "#"+k)
					changed = true
				}
			}
			if changed {
				u.Fragment = f.Encode()
			}
		} else if highEntropy(u.Fragment) {
			u.Fragment = ""
			removed = append(removed, "fragment")
		}
	}
	return u.String(), removed
}
