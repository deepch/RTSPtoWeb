package rtsp

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const publicMethods = "OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN"

const (
	statusOK                   = 200
	statusBadRequest           = 400
	statusUnauthorized         = 401
	statusNotFound             = 404
	statusSessionNotFound      = 454
	statusInvalidState         = 455
	statusUnsupportedTransport = 461
	statusInternal             = 500
	statusNotImplemented       = 501
	statusVersion              = 505
)

func statusText(code int) string {
	switch code {
	case statusOK:
		return "OK"
	case statusBadRequest:
		return "Bad Request"
	case statusUnauthorized:
		return "Unauthorized"
	case statusNotFound:
		return "Not Found"
	case statusSessionNotFound:
		return "Session Not Found"
	case statusInvalidState:
		return "Method Not Valid in This State"
	case statusUnsupportedTransport:
		return "Unsupported transport"
	case statusInternal:
		return "Internal Server Error"
	case statusNotImplemented:
		return "Not Implemented"
	case statusVersion:
		return "RTSP Version not supported"
	default:
		return "Unknown"
	}
}

type rtspHeader struct {
	key, value string
}

func writeRTSP(w io.Writer, status int, cseq string, hdr []rtspHeader, body []byte) error {
	var b bytes.Buffer
	fmt.Fprintf(&b, "RTSP/1.0 %d %s\r\n", status, statusText(status))
	if cseq != "" {
		fmt.Fprintf(&b, "CSeq: %s\r\n", cseq)
	}
	b.WriteString("Server: RTSPtoWeb\r\n")
	for _, h := range hdr {
		fmt.Fprintf(&b, "%s: %s\r\n", h.key, h.value)
	}
	if body != nil {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
	}
	b.WriteString("\r\n")
	b.Write(body)
	_, err := w.Write(b.Bytes())
	return err
}

type request struct {
	method  string
	uri     string
	proto   string
	cseq    string
	header  map[string]string
	stream  string
	channel string
	token   string
	track   int
	star    bool
	bad     string
}

func headerValue(h map[string]string, key string) string {
	if h == nil {
		return ""
	}
	return h[strings.ToLower(key)]
}

func sessionID(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ';'); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// readRequest reads one RTSP request. Interleaved frames that arrive
// before the request, such as client RTCP, are discarded.
func readRequest(r *bufio.Reader) (request, error) {
	for {
		b, err := r.ReadByte()
		if err != nil {
			return request{}, err
		}
		if b != '$' {
			if err := r.UnreadByte(); err != nil {
				return request{}, err
			}
			break
		}
		var hdr [3]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return request{}, err
		}
		n := int(hdr[1])<<8 | int(hdr[2])
		if _, err := io.CopyN(io.Discard, r, int64(n)); err != nil {
			return request{}, err
		}
	}

	var buf bytes.Buffer
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return request{}, err
		}
		buf.Write(line)
		if buf.Len() > 65536 {
			return request{}, errors.New("rtsp: request header too large")
		}
		if len(line) <= 2 && (bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n"))) {
			break
		}
	}
	req := parseRequest(buf.String())
	if n := contentLength(req.header); n > 0 {
		if n > 1<<20 {
			return request{}, errors.New("rtsp: request body too large")
		}
		if _, err := io.CopyN(io.Discard, r, int64(n)); err != nil {
			return request{}, err
		}
	}
	return req, nil
}

func contentLength(h map[string]string) int {
	v := headerValue(h, "Content-Length")
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func parseRequest(raw string) request {
	raw = strings.TrimRight(raw, "\r\n")
	lines := strings.Split(raw, "\n")
	req := request{header: make(map[string]string), track: -1}
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		req.bad = "empty request"
		return req
	}
	parts := strings.SplitN(strings.TrimRight(lines[0], "\r"), " ", 3)
	if len(parts) != 3 {
		req.bad = "bad request line"
		return req
	}
	req.method = strings.ToUpper(parts[0])
	req.uri = parts[1]
	req.proto = strings.ToUpper(parts[2])
	for _, line := range lines[1:] {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if _, exists := req.header[key]; !exists {
			req.header[key] = value
		}
	}
	req.cseq = headerValue(req.header, "CSeq")
	if req.cseq == "" {
		req.bad = "missing CSeq"
		return req
	}
	stream, channel, token, track, star, err := parseTarget(req.uri)
	if err != nil {
		req.bad = err.Error()
		return req
	}
	req.stream = stream
	req.channel = channel
	req.token = token
	req.track = track
	req.star = star
	return req
}

func parseTarget(raw string) (stream, channel, token string, track int, star bool, err error) {
	track = -1
	if raw == "*" {
		return "", "", "", -1, true, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", -1, false, errors.New("rtsp: bad url")
	}
	token = u.Query().Get("token")
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", token, -1, false, errors.New("rtsp: path must be /{uuid}/{channel}")
	}
	stream, channel = parts[0], parts[1]
	if len(parts) >= 3 && parts[2] != "" {
		track = parseTrack(parts[2])
	}
	return stream, channel, token, track, false, nil
}

func parseTrack(seg string) int {
	s := seg
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "trackid="):
		s = s[len("trackid="):]
	case strings.HasPrefix(lower, "track"):
		s = s[len("track"):]
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func contentBase(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.RawQuery = ""
	u.Fragment = ""
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) > 2 {
		parts = parts[:2]
	}
	u.Path = "/" + strings.Join(parts, "/") + "/"
	if u.Scheme == "" {
		return u.Path
	}
	// Content-Base is echoed to the client. Drop userinfo first so a
	// password in the request URL is not written into the header.
	u.User = nil
	return u.String()
}

type interleavedKind int

const (
	interleavedAbsent interleavedKind = iota
	interleavedAuto
	interleavedNumber
	interleavedBad
)

// parseInterleaved reads the Transport header.
// Only RTP/AVP/TCP interleaved is accepted. Anything else is absent or bad,
// and the server answers 461. Interleaved on a profile other than
// RTP/AVP/TCP, including RTP/AVP;unicast;interleaved=0-1, is bad.
func parseInterleaved(transport string) (channel int, kind interleavedKind) {
	spec := interleavedTransport(transport)
	if spec == "" {
		return 0, interleavedAbsent
	}
	proto, _, _ := strings.Cut(spec, ";")
	if !strings.EqualFold(strings.TrimSpace(proto), "RTP/AVP/TCP") {
		return 0, interleavedBad
	}
	lower := strings.ToLower(spec)
	i := strings.Index(lower, "interleaved")
	if i < 0 {
		return 0, interleavedAbsent
	}
	rest := strings.TrimLeft(spec[i+len("interleaved"):], " \t")
	if rest == "" || rest[0] == ';' {
		return 0, interleavedAuto
	}
	if rest[0] != '=' {
		return 0, interleavedBad
	}
	rest = strings.TrimLeft(rest[1:], " \t")
	n1, rest, ok := leadingInt(rest)
	if !ok || !strings.HasPrefix(rest, "-") {
		return 0, interleavedBad
	}
	n2, _, ok := leadingInt(rest[1:])
	if !ok || n2 != n1+1 || n1 < 0 || n1 > 254 || n1%2 != 0 {
		return 0, interleavedBad
	}
	return n1, interleavedNumber
}

// interleavedTransport returns the transport alternative that carries
// the interleaved parameter. An empty result means the header has none.
func interleavedTransport(transport string) string {
	for _, spec := range strings.Split(transport, ",") {
		if strings.Contains(strings.ToLower(spec), "interleaved") {
			return spec
		}
	}
	return ""
}

func leadingInt(s string) (int, string, bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, s, false
	}
	n, err := strconv.Atoi(s[:i])
	if err != nil {
		return 0, s, false
	}
	return n, s[i:], true
}

func newSession() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		binary.BigEndian.PutUint64(b[:], uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

func randomUint32() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return uint32(time.Now().UnixNano())
	}
	return binary.BigEndian.Uint32(b[:])
}
