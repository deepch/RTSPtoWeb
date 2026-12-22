package server

import (
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"strings"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/pion/stun/v4"
)

var iceHost = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// Use Pion’s parser and disallow userinfo, fragments and arbitrary query
// strings even when reading old configurations into the editor.
func validICEURL(raw string) bool {
	if len(raw) > 320 || strings.ContainsAny(raw, "@#%/\\") {
		return false
	}
	if _, q, found := strings.Cut(raw, "?"); found && q != "transport=tcp" && q != "transport=udp" {
		return false
	}
	u, err := stun.ParseURI(raw)
	if err != nil || u.Port < 1 || u.Port > 65535 || len(u.Host) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(u.Host); err == nil {
		return true
	}
	for _, label := range strings.Split(strings.TrimSuffix(u.Host, "."), ".") {
		if !iceHost.MatchString(label) {
			return false
		}
	}
	return true
}

func validCandidate(raw string) bool {
	ip, err := netip.ParseAddr(raw)
	return err == nil && ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast()
}

// A browser can read its own ICE configuration. Never include the server's
// TURN credentials. Preserve the legacy STUN fallback only for an absent list.
func browserSTUN(servers []string) []string {
	if servers == nil {
		return []string{"stun:stun.l.google.com:19302"}
	}
	urls := []string{}
	for _, raw := range servers {
		if strings.HasPrefix(strings.ToLower(raw), "stun:") && validICEURL(raw) {
			urls = append(urls, raw)
		}
	}
	return urls
}

func updateICE(c *config.Server, patch map[string]json.RawMessage) error {
	invalid := errors.New("Check STUN and TURN URLs, public IP addresses and TURN credentials.")
	clear, requested := patch["clear_ice_credential"]
	delete(patch, "clear_ice_credential")
	if requested {
		if string(clear) != "true" || patch["ice_credential"] != nil {
			return invalid
		}
		c.ICECredential = ""
		patch["ice_credential"] = json.RawMessage(`""`)
	} else if raw, ok := patch["ice_credential"]; ok {
		var password string
		if string(raw) == "null" || json.Unmarshal(raw, &password) != nil || len(password) > 1024 || strings.ContainsAny(password, "\r\n\x00") {
			return invalid
		}
		if password == "" {
			delete(patch, "ice_credential")
		} else {
			c.ICECredential = password
		}
	}
	if patch["ice_servers"] != nil || patch["ice_username"] != nil || patch["ice_credential"] != nil {
		if len(c.ICEServers) > 32 || len(c.ICEUsername) > 256 || strings.ContainsAny(c.ICEUsername, "\r\n\x00") {
			return invalid
		}
		for _, raw := range c.ICEServers {
			if !validICEURL(raw) {
				return invalid
			}
			if strings.HasPrefix(strings.ToLower(raw), "turn") && (strings.TrimSpace(c.ICEUsername) == "" || c.ICECredential == "") {
				return errors.New("TURN requires a username and password. Remove TURN URLs before clearing the password.")
			}
		}
	}
	if patch["ice_candidates"] != nil {
		if len(c.ICECandidates) > 32 {
			return invalid
		}
		for _, addr := range c.ICECandidates {
			if !validCandidate(addr) {
				return invalid
			}
		}
	}
	return nil
}
