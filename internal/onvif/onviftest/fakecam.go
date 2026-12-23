// Package onviftest is a scripted ONVIF device on an httptest loopback
// server for the tests of internal/onvif and internal/server, after onvif
// tools/ui fakecam_test.go. It answers the device and Media2 calls that
// Profiles and Poster send, and GET /snapshot.jpg.
package onviftest

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Cam is the fake device. Set its fields before the first request, or
// with Set while it serves.
type Cam struct {
	srv *httptest.Server

	mu sync.Mutex
	// MediaBase is the base URL of the Media2 XAddr; empty is srv.URL.
	MediaBase  string
	StreamHost string
	// TokenPaths returns /main and /sub for the browser fixture.
	TokenPaths bool
	// Fallback advertises Media1 and rejects Media2 GetProfiles.
	Fallback      bool
	MainToken     string
	ExtraProfiles int
	PTZBase       string
	MoveDelay     time.Duration
	// SnapshotURI is the GetSnapshotUri answer; empty is
	// srv.URL/snapshot.jpg.
	SnapshotURI string
	// Image and ImageType are what GET /snapshot.jpg answers.
	Image     []byte
	ImageType string
	// Redirect, when set, answers GET /snapshot.jpg with 302 there.
	Redirect string
	// Delay holds GET /snapshot.jpg.
	Delay time.Duration
	// WrongProfilesReply simulates a camera returning another operation's reply.
	WrongProfilesReply bool
	// Refuse answers 401 to every call.
	Refuse bool
	calls  map[string]int
	bodies []string
}

// JPEG is a minimal JPEG file.
var JPEG = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0xff, 0xd9}

// PNG is the start of a PNG file.
var PNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

const (
	soapEnv  = "http://www.w3.org/2003/05/soap-envelope"
	nsDevice = "http://www.onvif.org/ver10/device/wsdl"
	nsSchema = "http://www.onvif.org/ver10/schema"
	nsMedia2 = "http://www.onvif.org/ver20/media/wsdl"
)

// New starts a camera with two Media2 profiles and a JPEG snapshot.
func New(t testing.TB) *Cam {
	t.Helper()
	c := &Cam{Image: JPEG, ImageType: "image/jpeg", calls: map[string]int{}}
	c.srv = httptest.NewServer(c)
	t.Cleanup(c.srv.Close)
	return c
}

// Host is the onvif host of the camera, 127.0.0.1:port.
func (c *Cam) Host() string { return strings.TrimPrefix(c.srv.URL, "http://") }

// Set changes the fields of a camera that is serving.
func (c *Cam) Set(f func(c *Cam)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
}

// Count is how many times op was called.
func (c *Cam) Count(op string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[op]
}

// Bodies are the SOAP requests the camera got.
func (c *Cam) Bodies() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.bodies, "\n")
}

// ServeHTTP answers SOAP and the snapshot.
func (c *Cam) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	refuse, delay, redirect := c.Refuse, c.Delay, c.Redirect
	image, kind := c.Image, c.ImageType
	c.mu.Unlock()
	if refuse {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/snapshot.jpg" {
		c.mu.Lock()
		c.calls["SnapshotGET"]++
		c.mu.Unlock()
		if redirect != "" {
			http.Redirect(w, r, redirect, http.StatusFound)
			return
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", kind)
		w.Write(image)
		return
	}
	body, _ := io.ReadAll(r.Body)
	op := opName(body)
	c.mu.Lock()
	c.calls[op]++
	c.bodies = append(c.bodies, string(body))
	fallback, moveDelay := c.Fallback, c.MoveDelay
	c.mu.Unlock()
	if op == "ContinuousMove" && moveDelay > 0 {
		select {
		case <-time.After(moveDelay):
		case <-r.Context().Done():
			return
		}
	}
	if fallback && r.URL.Path == "/onvif/media2" && op == "GetProfiles" {
		w.Header().Set("Content-Type", "application/soap+xml")
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `<s:Envelope xmlns:s="`+soapEnv+`" xmlns:ter="http://www.onvif.org/ver10/error"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">Unsupported</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		return
	}
	payload, ok := c.answer(op, r.URL.Path, string(body))
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="`+soapEnv+`"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code><s:Reason><s:Text xml:lang="en">not supported</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		return
	}
	io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="`+soapEnv+`" xmlns:tds="`+nsDevice+`" xmlns:tt="`+nsSchema+`" xmlns:tr2="`+nsMedia2+`"><s:Body>`+payload+`</s:Body></s:Envelope>`)
}

func (c *Cam) answer(op, path, body string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	base := c.srv.URL
	media := c.MediaBase
	if media == "" {
		media = base
	}
	const nsMedia = "http://www.onvif.org/ver10/media/wsdl"
	if c.Fallback && path == "/onvif/media" {
		switch op {
		case "GetProfiles":
			return `<GetProfilesResponse xmlns="` + nsMedia + `"><Profiles token="legacy"><tt:Name>Legacy</tt:Name></Profiles></GetProfilesResponse>`, true
		case "GetStreamUri", "GetSnapshotUri":
			if !strings.Contains(body, ">legacy<") {
				return "", false
			}
			uri := base + "/snapshot.jpg"
			if op == "GetStreamUri" {
				uri = "rtsp://" + c.Host() + "/legacy"
			}
			return `<` + op + `Response xmlns="` + nsMedia + `"><MediaUri><tt:Uri>` + uri + `</tt:Uri></MediaUri></` + op + `Response>`, true
		}
	}
	switch op {
	case "GetSystemDateAndTime":
		return `<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings><tt:UTCDateTime><tt:Time><tt:Hour>1</tt:Hour><tt:Minute>2</tt:Minute><tt:Second>3</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>1</tt:Month><tt:Day>2</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`, true
	case "GetServices":
		svc := func(ns, url string) string {
			return `<tds:Service><tds:Namespace>` + ns + `</tds:Namespace><tds:XAddr>` + url + `</tds:XAddr><tds:Version><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tds:Version></tds:Service>`
		}
		extra := ""
		if c.Fallback {
			extra = svc(nsMedia, media+"/onvif/media")
		}
		ptzBase := c.PTZBase
		if ptzBase == "" {
			ptzBase = base
		}
		return `<tds:GetServicesResponse>` + svc(nsDevice, base+"/onvif/device_service") + svc(nsMedia2, media+"/onvif/media2") + svc("http://www.onvif.org/ver20/ptz/wsdl", ptzBase+"/ptz") + extra + `</tds:GetServicesResponse>`, true
	case "ContinuousMove", "GotoPreset", "Stop":
		return `<` + op + `Response xmlns="http://www.onvif.org/ver20/ptz/wsdl"/>`, true
	case "GetPresets":
		return `<GetPresetsResponse xmlns="http://www.onvif.org/ver20/ptz/wsdl"><Preset token="1"><tt:Name>Home</tt:Name></Preset></GetPresetsResponse>`, true
	case "GetCapabilities":
		return `<tds:GetCapabilitiesResponse><tds:Capabilities><tt:Device><tt:XAddr>` + base + `/onvif/device_service</tt:XAddr></tt:Device></tds:Capabilities></tds:GetCapabilitiesResponse>`, true
	case "GetProfiles":
		if c.WrongProfilesReply {
			return "<tr2:GetStreamUriResponse/>", true
		}
		token := c.MainToken
		if token == "" {
			token = "main"
		}
		var extra strings.Builder
		for i := range c.ExtraProfiles {
			fmt.Fprintf(&extra, `<tr2:Profiles token="extra%d"><tr2:Name>Extra %d</tr2:Name></tr2:Profiles>`, i, i)
		}
		return `<tr2:GetProfilesResponse>` +
			`<tr2:Profiles token="` + token + `" fixed="true"><tr2:Name>Main</tr2:Name></tr2:Profiles>` +
			`<tr2:Profiles token="sub" fixed="true"><tr2:Name>Sub</tr2:Name></tr2:Profiles>` +
			extra.String() + `</tr2:GetProfilesResponse>`, true
	case "GetStreamUri":
		if c.StreamHost != "" {
			base = "http://" + c.StreamHost
		}
		if c.TokenPaths {
			path := "/main"
			if strings.Contains(body, ">sub<") {
				path = "/sub"
			}
			return `<tr2:GetStreamUriResponse><tr2:Uri>rtsp://` + c.Host() + path + `</tr2:Uri></tr2:GetStreamUriResponse>`, true
		}
		return `<tr2:GetStreamUriResponse><tr2:Uri>rtsp://` + strings.TrimPrefix(base, "http://") + `/Streaming/Channels/101?a=1&amp;b=2</tr2:Uri></tr2:GetStreamUriResponse>`, true
	case "GetSnapshotUri":
		uri := c.SnapshotURI
		if uri == "" {
			uri = base + "/snapshot.jpg"
		}
		return `<tr2:GetSnapshotUriResponse><tr2:Uri>` + uri + `</tr2:Uri></tr2:GetSnapshotUriResponse>`, true
	}
	return "", false
}

// opName is the local name of the first element inside the SOAP Body.
func opName(body []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(body))
	inBody := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok {
			if inBody {
				return se.Name.Local
			}
			inBody = se.Name.Local == "Body"
		}
	}
}

// Other is a server on "localhost": another host name than the
// camera's 127.0.0.1. It counts the requests it gets.
type Other struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits int
}

// NewOther starts a server on "localhost", another host name than the
// camera's 127.0.0.1, that counts its requests.
func NewOther(t testing.TB) *Other {
	t.Helper()
	o := &Other{}
	o.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.hits++
		o.mu.Unlock()
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(JPEG)
	}))
	t.Cleanup(o.srv.Close)
	return o
}

// URL is path on the localhost name of the server.
func (o *Other) URL(path string) string {
	return strings.Replace(o.srv.URL, "127.0.0.1", "localhost", 1) + path
}

// Count is how many requests the server got.
func (o *Other) Count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.hits
}
