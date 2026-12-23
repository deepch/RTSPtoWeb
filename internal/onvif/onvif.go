// Package onvif adapts camera discovery, media profiles, JPEG posters
// and PTZ commands to the RTSPtoWeb API.
package onvif

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/deepch/onvif"
)

// Defaults of Options.
const (
	// DefaultTimeout bounds one whole operation: connect, profiles and
	// stream URIs, or connect, snapshot URI and the image download.
	DefaultTimeout = 15 * time.Second
	// DefaultLimit is the largest answer read from a camera, a poster
	// included.
	DefaultLimit = 4 << 20
	// maxProfiles is how many profiles Profiles asks a stream URI for.
	maxProfiles = 16
)

var (
	// ErrBadHost means the onvif host is not a host[:port] or an absolute
	// http or https URL without user information.
	ErrBadHost = errors.New("onvif host must be a host or an absolute http or https URL without user information")
	// ErrOffHost means the camera pointed a media service or the snapshot
	// URI at another host than the configured one; it is not fetched.
	ErrOffHost = errors.New("camera points to another host")
	// ErrNoProfiles means the camera has no media profile.
	ErrNoProfiles = errors.New("camera has no media profile")
	// ErrNotJPEG means the snapshot is not a JPEG image.
	ErrNotJPEG = errors.New("snapshot is not a JPEG image")
	// ErrTooLarge means an answer is larger than the limit.
	ErrTooLarge = errors.New("camera answer is larger than the limit")
	// ErrNotAuthorized means the camera refused the credentials.
	ErrNotAuthorized = onvif.ErrNotAuthorized
)

// Camera credentials: the device host and the ONVIF user.
type Credentials struct {
	Host     string
	User     string
	Password string
}

// Options bound the calls to a camera. Zero values take the defaults.
type Options struct {
	Timeout time.Duration
	// Limit is the largest answer in bytes.
	Limit int64
	// Transport sends the requests; nil uses a clone of
	// http.DefaultTransport. Tests set it.
	Transport http.RoundTripper
}

func (o Options) timeout() time.Duration {
	if o.Timeout <= 0 {
		return DefaultTimeout
	}
	return o.Timeout
}

func (o Options) limit() int64 {
	if o.Limit <= 0 {
		return DefaultLimit
	}
	return o.Limit
}

// Profile is one media profile and its RTSP stream URI as the camera gave
// it. The URI may carry user information; the caller decides what to show.
type Profile struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	URI   string `json:"uri,omitempty"`
}

// DeviceEndpoint turns the onvif host into the device service URL. A host
// or IP, with an optional port, becomes http://host/onvif/device_service.
// An absolute http or https URL is returned unchanged. User information is
// refused in both forms: credentials go in user and password.
func DeviceEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ErrBadHost
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || !u.IsAbs() || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(raw, " \t\r\n") {
			return "", ErrBadHost
		}
		return raw, nil
	}
	if strings.ContainsAny(raw, " \t\r\n/?#@\\") {
		return "", ErrBadHost
	}
	endpoint := "http://" + bracketHost(raw) + "/onvif/device_service"
	u, err := url.Parse(endpoint)
	if err != nil || !u.IsAbs() || u.Hostname() == "" {
		return "", ErrBadHost
	}
	return endpoint, nil
}

func bracketHost(host string) string {
	if strings.HasPrefix(host, "[") || strings.Count(host, ":") <= 1 {
		return host
	}
	return "[" + host + "]"
}

// SameHost reports whether two onvif hosts name the same device endpoint
// (scheme, host and port, without case). Invalid hosts never match.
func SameHost(a, b string) bool {
	ea, errA := DeviceEndpoint(a)
	eb, errB := DeviceEndpoint(b)
	if errA != nil || errB != nil {
		return false
	}
	ua, _ := url.Parse(ea)
	ub, _ := url.Parse(eb)
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// Profiles connects to the camera and returns its media profiles with the
// RTSP stream URI of each, at most 16. A profile whose GetStreamUri fails
// is returned without a URI.
func Profiles(ctx context.Context, c Credentials, o Options) ([]Profile, error) {
	ctx, cancel := context.WithTimeout(ctx, o.timeout())
	defer cancel()
	s, base, err := connect(ctx, c, o, maxProfiles)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	profiles, err := mediaProfiles(ctx, s, base)
	if err != nil {
		return nil, err
	}
	out := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		item := Profile{Token: p.Token, Name: p.Name}
		if st, err := s.Stream(ctx, p); err == nil {
			// The editor adds camera credentials to this URI.
			u, parseErr := url.Parse(st.Uri)
			if parseErr == nil && (u.Scheme == "rtsp" || u.Scheme == "rtsps") && strings.EqualFold(u.Hostname(), base.Hostname()) {
				item.URI = st.Uri
			}
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out = append(out, item)
	}
	return out, nil
}

// Poster returns a JPEG still of the camera's first profile from its
// snapshot URI. The media service and the snapshot URI must be on the
// configured host; redirects to another host are not followed (session
// rule of the library) and the image is limited to o.Limit bytes.
func Poster(ctx context.Context, c Credentials, o Options) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, o.timeout())
	defer cancel()
	s, base, err := connect(ctx, c, o, 1)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	profiles, err := mediaProfiles(ctx, s, base)
	if err != nil {
		return nil, err
	}
	image, kind, err := s.SnapshotForProfile(ctx, profiles[0])
	if err != nil {
		switch {
		case errors.Is(err, onvif.ErrSnapshotTooLarge):
			return nil, ErrTooLarge
		case errors.Is(err, onvif.ErrDestination), errors.Is(err, onvif.ErrInvalidSnapshotURI):
			return nil, ErrOffHost
		}
		return nil, err
	}
	if kind != "image/jpeg" {
		return nil, ErrNotJPEG
	}
	return image, nil
}

// mediaProfiles checks the service addresses before the library sends
// authenticated requests to either Media2 or its Media1 fallback.
func mediaProfiles(ctx context.Context, s *onvif.Session, base *url.URL) ([]onvif.Profile, error) {
	for _, ns := range []string{onvif.NamespaceMedia2, onvif.NamespaceMedia} {
		if xaddr, ok := s.XAddr(ns); ok && !onHost(xaddr, base) {
			return nil, ErrOffHost
		}
	}
	list, err := s.Profiles(ctx)
	if err != nil {
		return nil, err
	}
	if len(list.Profiles) == 0 {
		return nil, ErrNoProfiles
	}
	return list.Profiles, nil
}

// connect opens and connects a session to the device endpoint of c.Host.
func connect(ctx context.Context, c Credentials, o Options, profileLimit int) (*onvif.Session, *url.URL, error) {
	endpoint, err := DeviceEndpoint(c.Host)
	if err != nil {
		return nil, nil, err
	}
	base, err := url.Parse(endpoint)
	if err != nil {
		return nil, nil, ErrBadHost
	}
	next := o.Transport
	if next == nil {
		next = defaultTransport
	}
	client := &http.Client{Transport: next}
	s, err := onvif.Open(onvif.Config{
		Endpoint: endpoint,
		Username: c.User,
		Password: c.Password,
	},
		onvif.WithTimeout(o.timeout()),
		onvif.WithHTTPClient(client),
		onvif.WithMaxResponseSize(min(o.limit(), onvif.DefaultMaxResponseSize)),
		onvif.WithSnapshotLimit(o.limit()),
		onvif.WithProfileLimit(profileLimit),
		onvif.WithDestinationPolicy(func(u *url.URL) bool { return allowedDestination(u, base) }),
	)
	if err != nil {
		return nil, nil, ErrBadHost
	}
	if err := s.Connect(ctx); err != nil {
		s.Close()
		return nil, nil, err
	}
	return s, base, nil
}

// onHost reports whether raw is an http or https URL on the host name of
// base. The port may differ: cameras serve snapshots on other ports.
func onHost(raw string, base *url.URL) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && allowedDestination(u, base)
}

func allowedDestination(u, base *url.URL) bool {
	return u.User == nil && (u.Scheme == "http" || u.Scheme == "https") &&
		strings.EqualFold(u.Hostname(), base.Hostname())
}

var defaultTransport = func() http.RoundTripper {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return http.DefaultTransport
}()

// Describe maps an error of this package to a short text that is safe to
// return to a client: no URL, no camera answer, no password.
func Describe(err error) string {
	switch {
	case errors.Is(err, ErrBadHost):
		return ErrBadHost.Error()
	case errors.Is(err, ErrNotAuthorized):
		return "camera refused the credentials"
	case errors.Is(err, context.DeadlineExceeded):
		return "camera did not answer in time"
	case errors.Is(err, ErrOffHost), errors.Is(err, onvif.ErrDestination):
		return ErrOffHost.Error()
	case errors.Is(err, onvif.ErrEmptySnapshotURI):
		return "camera returned an empty snapshot URI"
	case errors.Is(err, ErrNoProfiles):
		return ErrNoProfiles.Error()
	case errors.Is(err, ErrNotJPEG), errors.Is(err, onvif.ErrNotImage):
		return ErrNotJPEG.Error()
	case errors.Is(err, ErrTooLarge), errors.Is(err, onvif.ErrSnapshotTooLarge), errors.Is(err, onvif.ErrResponseTooLarge):
		return ErrTooLarge.Error()
	}
	return "camera request failed"
}
