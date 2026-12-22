package server

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// errCrossSite refuses a state-changing GET sent by a page on another site.
var errCrossSite = errors.New("cross-site request refused")

// sameSite guards the GET delete and reload routes, kept for master
// clients. A browser on another site can send a GET with the viewer's
// Basic Auth (an <img> tag is enough), so a request from a browser is
// refused with 403 when
//
//   - Sec-Fetch-Site is "cross-site", or
//   - there is no Sec-Fetch-Site and Origin, or else Referer, names
//     another host.
//
// A host of cross_origin_domains counts as our own. A request without
// these headers (curl, scripts, Home Assistant) is let through as in
// master. Ports are not compared: Sec-Fetch-Site "same-site" lets another
// port of the same host through as well.
func (s *Server) sameSite(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.crossSite(r) {
			writeJSON(w, http.StatusForbidden, message{Status: 0, Payload: errCrossSite.Error()})
			return
		}
		h(w, r)
	}
}

func (s *Server) crossSite(r *http.Request) bool {
	source := r.Header.Get("Origin")
	if source == "" {
		source = r.Header.Get("Referer")
	}
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "cross-site":
		// Allowed only for a page of cross_origin_domains.
		return !s.listedHost(hostOfURL(source))
	case "same-origin", "same-site", "none":
		return false
	}
	if source == "" {
		return false // not a browser, or one that sends nothing: as master
	}
	host := hostOfURL(source)
	if host == "" {
		return true // "null" origin of a sandboxed page, or garbage
	}
	return !s.ownHost(r, host) && !s.listedHost(host)
}

// ownHost reports whether host is the one the request was sent to. Behind
// a trusted proxy that rewrites Host, X-Forwarded-Host names it.
func (s *Server) ownHost(r *http.Request, host string) bool {
	if strings.EqualFold(host, stripPort(r.Host)) {
		return true
	}
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" && s.fromTrustedProxy(r) {
		first, _, _ := strings.Cut(fh, ",")
		return strings.EqualFold(host, stripPort(strings.TrimSpace(first)))
	}
	return false
}

// listedHost reports whether host is the host of a cross_origin_domains
// entry ("*" is not a host and lists nobody here).
func (s *Server) listedHost(host string) bool {
	if host == "" {
		return false
	}
	for _, d := range s.opts.Config.Server.CrossOriginDomains {
		h := hostOfURL(d)
		if h == "" {
			h = stripPort(strings.TrimSpace(d)) // a bare host name
		}
		if h != "*" && strings.EqualFold(h, host) {
			return true
		}
	}
	return false
}

func (s *Server) fromTrustedProxy(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	return err == nil && isTrusted(a.Unmap(), s.sec.proxies)
}

// hostOfURL is the host name, without port, of an Origin or Referer value.
func hostOfURL(v string) string {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Hostname()
}

func stripPort(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}
