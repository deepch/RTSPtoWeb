package server

import (
	"errors"
	"strings"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// The stream key of an RTMP push target is masked in API answers like a
// camera password (owner decision 6 of the refactor plan): the last path
// element and anything after it (query, fragment) become ***, a password
// in the userinfo as in maskURL. config.json keeps the key itself.

// errKeyRequired refuses a masked key that cannot be matched to a stored
// target.
var errKeyRequired = errors.New("stream key required for a new address")

// maskPushURL hides the stream key and a password of an rtmp:// or
// rtmps:// URL: rtmp://a.rtmp.youtube.com/live2/***.
func maskPushURL(u string) string {
	prefix, user, pass, rest, hasUser, hasPass := splitURL(maskURL(u))
	if base, key := splitKey(rest); key != "" {
		rest = base + maskedPassword
	}
	return joinURL(prefix, user, pass, rest, hasUser, hasPass)
}

// splitKey cuts host+path at the last / of the path: the base with that /
// and the key with the query and fragment. A URL without a path has no
// key.
func splitKey(rest string) (base, key string) {
	end := len(rest)
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		end = i
	}
	slash := strings.LastIndex(rest[:end], "/")
	if slash < 0 {
		return rest, ""
	}
	return rest[:slash+1], rest[slash+1:]
}

// keepPushURL returns the URL to store when a client sends newURL for a
// target. A URL equal to the masked form of a stored target (the address
// the API gave out, sent back) stands for that target's URL; at is the
// index of the target being edited and wins when several stored targets
// look alike, otherwise such a URL must match exactly one. A URL that
// still holds *** but matches none is refused, so a stored key never goes
// to an address the client chose. Any other URL is taken as sent.
func keepPushURL(newURL string, stored []string, at int) (string, error) {
	if at >= 0 && at < len(stored) && maskPushURL(stored[at]) == newURL {
		return stored[at], nil
	}
	match := -1
	for i, old := range stored {
		if maskPushURL(old) == newURL {
			if match >= 0 {
				return "", errKeyRequired // two targets look alike
			}
			match = i
		}
	}
	if match >= 0 {
		return stored[match], nil
	}
	if strings.Contains(newURL, maskedPassword) {
		return "", errKeyRequired
	}
	return newURL, nil
}

// keepPushes applies keepPushURL to the targets of a channel edit. A body
// without "push" keeps the stored targets, so clients that do not know
// them do not drop them.
func keepPushes(targets, stored []config.Push) ([]config.Push, error) {
	if targets == nil {
		return stored, nil
	}
	urls := make([]string, len(stored))
	for i, p := range stored {
		urls[i] = p.URL
	}
	out := make([]config.Push, len(targets))
	for i, p := range targets {
		url, err := keepPushURL(p.URL, urls, i)
		if err != nil {
			return nil, err
		}
		p.URL = url
		out[i] = p
	}
	return out, nil
}

// maskPushes is the push list as the channel answers show it.
func maskPushes(targets []config.Push) []config.Push {
	if len(targets) == 0 {
		return nil
	}
	out := make([]config.Push, len(targets))
	for i, p := range targets {
		out[i] = config.Push{URL: maskPushURL(p.URL), Audio: p.Audio}
	}
	return out
}
