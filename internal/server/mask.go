package server

import (
	"errors"
	"strings"
)

// maskedPassword replaces a camera password in API answers (owner decision
// 6 of the refactor plan). config.json keeps the password itself.
const maskedPassword = "***"

// secretParams are query parameters whose values are masked like the
// userinfo password (compared without case). passwd, secret and token are
// used by some cameras and RTSP gateways for the same purpose.
var secretParams = []string{"password", "pass", "pwd", "passwd", "secret", "token"}

// errPasswordRequired refuses a masked or missing password for an address
// the stored password does not belong to.
var errPasswordRequired = errors.New("password required for a new address")

// splitURL cuts a source URL into "scheme://", user, password and the rest
// (host, path, query), without parsing or re-encoding it: & ? and other
// characters of the camera URL stay as typed (issues #367, #473).
//
// Camera passwords often carry raw @ / ? or #, so the userinfo ends at the
// last @ and the password runs from the first colon to it. The user name
// before that colon cannot hold / ? or #; when it would, the @ belongs to
// the path or query, and the userinfo, if any, ends at the first @ before
// the path. hasPass tells "user:@host" from "user@host".
func splitURL(u string) (prefix, user, pass, rest string, hasUser, hasPass bool) {
	i := strings.Index(u, "://")
	if i < 0 {
		return "", "", "", u, false, false
	}
	prefix, after := u[:i+3], u[i+3:]
	if at := strings.LastIndex(after, "@"); at >= 0 {
		user, pass, hasPass = strings.Cut(after[:at], ":")
		if !strings.ContainsAny(user, "/?#") {
			return prefix, user, pass, after[at+1:], true, hasPass
		}
	}
	at := strings.Index(hostOf(after), "@")
	if at < 0 {
		return prefix, "", "", after, false, false
	}
	user, pass, hasPass = strings.Cut(after[:at], ":")
	return prefix, user, pass, after[at+1:], true, hasPass
}

// joinURL is the inverse of splitURL.
func joinURL(prefix, user, pass, rest string, hasUser, hasPass bool) string {
	if !hasUser {
		return prefix + rest
	}
	if hasPass {
		return prefix + user + ":" + pass + "@" + rest
	}
	return prefix + user + "@" + rest
}

// hostOf is the host:port of host+path.
func hostOf(rest string) string {
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		return rest[:i]
	}
	return rest
}

// query splits host+path into the part up to and with the ?, the query
// parameters and the fragment (with its #). params is nil without a query.
func query(rest string) (base string, params []string, fragment string) {
	q := strings.Index(rest, "?")
	if q < 0 {
		return rest, nil, ""
	}
	base, qs := rest[:q+1], rest[q+1:]
	if f := strings.Index(qs, "#"); f >= 0 {
		qs, fragment = qs[:f], qs[f:]
	}
	return base, strings.Split(qs, "&"), fragment
}

// secretParam reports whether a "key=value" parameter carries a password.
func secretParam(p string) (key, value string, ok bool) {
	key, value, hasValue := strings.Cut(p, "=")
	if !hasValue {
		return "", "", false
	}
	for _, s := range secretParams {
		if strings.EqualFold(key, s) {
			return key, value, true
		}
	}
	return "", "", false
}

// maskURL hides the password in the userinfo and in the secretParams
// query parameters: rtsp://user:***@host/path?pwd=***.
func maskURL(u string) string {
	prefix, user, pass, rest, hasUser, hasPass := splitURL(u)
	if hasPass && pass != "" {
		pass = maskedPassword
	}
	if base, params, fragment := query(rest); params != nil {
		for i, p := range params {
			if key, value, ok := secretParam(p); ok && value != "" {
				params[i] = key + "=" + maskedPassword
			}
		}
		rest = base + strings.Join(params, "&") + fragment
	}
	return joinURL(prefix, user, pass, rest, hasUser, hasPass)
}

// keepPassword returns the URL to store when a client sends newURL for a
// channel that had oldURL. A userinfo password that is *** (the masked
// value the API gave out), missing or empty stands for the stored one, and
// so does a secretParams query parameter with the value ***. They are put back
// only when scheme, user and host:port are those of oldURL; path and query
// may change. For another address such a URL is refused, so a stored
// password never goes to a host the client chose. A new password, or a URL
// without credentials, is taken as sent.
func keepPassword(newURL, oldURL string) (string, error) {
	np, nuser, npass, nrest, nHasUser, nHasPass := splitURL(newURL)
	op, ouser, opass, orest, _, oHasPass := splitURL(oldURL)
	sameAddr := strings.EqualFold(np, op) && nuser == ouser && strings.EqualFold(hostOf(nrest), hostOf(orest))

	if nHasUser && (!nHasPass || npass == "" || npass == maskedPassword) {
		switch {
		case oHasPass && opass != "":
			if !sameAddr {
				return "", errPasswordRequired
			}
			npass, nHasPass = opass, true
		case npass == maskedPassword:
			return "", errPasswordRequired // nothing stored to put back
		}
	}

	if base, params, fragment := query(nrest); params != nil {
		_, oldParams, _ := query(orest)
		for i, p := range params {
			key, value, ok := secretParam(p)
			if !ok || value != maskedPassword {
				continue
			}
			old, found := paramValue(oldParams, key)
			if !sameAddr || !found {
				return "", errPasswordRequired
			}
			params[i] = key + "=" + old
		}
		nrest = base + strings.Join(params, "&") + fragment
	}
	return joinURL(np, nuser, npass, nrest, nHasUser, nHasPass), nil
}

// paramValue finds the value of key among "key=value" parameters.
func paramValue(params []string, key string) (string, bool) {
	for _, p := range params {
		if k, v, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}
