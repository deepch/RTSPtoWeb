package config

import (
	"net/url"
	"strings"
)

// ONVIF is the "onvif" section of a channel (stage 10). The password is
// stored as is; the API masks it like a camera password.
type ONVIF struct {
	// Host is the camera, "192.168.1.10", "192.168.1.10:8080" or the
	// device service URL "http://192.168.1.10/onvif/device_service".
	Host     string `json:"host"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

// validONVIFHost accepts what internal/onvif DeviceEndpoint accepts.
func validONVIFHost(h string) bool {
	h = strings.TrimSpace(h)
	if h == "" || strings.ContainsAny(h, " \t\r\n") {
		return false
	}
	if strings.Contains(h, "://") {
		u, err := url.Parse(h)
		return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
	}
	return !strings.ContainsAny(h, "/?#@\\")
}

// HasPoster reports whether the UI can request an ONVIF still for this channel.
func (c Channel) HasPoster() bool { return c.ONVIF != nil && c.ONVIF.Host != "" }
