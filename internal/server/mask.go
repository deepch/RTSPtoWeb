package server

import "strings"

// maskedPassword replaces a camera password in API answers (owner decision
// 6 of the refactor plan). config.json keeps the password itself.
const maskedPassword = "***"

// splitURL cuts a source URL into "scheme://", user, password and the rest
// (host, path, query), without parsing or re-encoding it: & ? and other
// characters of the camera URL stay as typed (issues #367, #473). The
// userinfo ends at the last @ before the path, since camera passwords often
// carry a raw @. hasPass tells "user:@host" from "user@host".
func splitURL(u string) (prefix, user, pass, rest string, hasUser, hasPass bool) {
	i := strings.Index(u, "://")
	if i < 0 {
		return "", "", "", u, false, false
	}
	prefix, after := u[:i+3], u[i+3:]
	authority := after
	if j := strings.IndexAny(after, "/?#"); j >= 0 {
		authority = after[:j]
	}
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return prefix, "", "", after, false, false
	}
	userinfo, rest := after[:at], after[at+1:]
	user, pass, hasPass = strings.Cut(userinfo, ":")
	return prefix, user, pass, rest, true, hasPass
}

// maskURL hides the password: rtsp://user:***@host/path.
func maskURL(u string) string {
	prefix, user, pass, rest, _, hasPass := splitURL(u)
	if !hasPass || pass == "" {
		return u
	}
	return prefix + user + ":" + maskedPassword + "@" + rest
}

// keepPassword returns the URL to store when a client sends newURL for a
// channel that had oldURL: the old password stays when the new one is ***
// (the masked value the API gave out), or when it is missing or empty and
// the user, host and path are the same. Otherwise newURL is taken as sent.
func keepPassword(newURL, oldURL string) string {
	np, nuser, npass, nrest, nHasUser, nHasPass := splitURL(newURL)
	_, ouser, opass, orest, _, oHasPass := splitURL(oldURL)
	if !oHasPass || opass == "" || !nHasUser {
		return newURL
	}
	switch {
	case nHasPass && npass == maskedPassword:
	case (!nHasPass || npass == "") && nuser == ouser && pathOf(nrest) == pathOf(orest):
	default:
		return newURL
	}
	return np + nuser + ":" + opass + "@" + nrest
}

// pathOf drops the query and fragment of host+path.
func pathOf(rest string) string {
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		return rest[:i]
	}
	return rest
}
