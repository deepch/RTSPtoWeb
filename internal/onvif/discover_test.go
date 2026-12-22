package onvif

import (
	"context"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif"
)

// fakeConn answers the first Probe with ProbeMatches from 192.0.2.15
// and then times out. It does not bind a UDP port.
type fakeConn struct {
	mu      sync.Mutex
	writes  []net.Addr
	msgID   string
	replied bool
	reply   func(msgID string) string
}

var messageID = regexp.MustCompile(`<[^>]*MessageID>([^<]+)<`)

func (f *fakeConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, addr)
	if m := messageID.FindSubmatch(p); m != nil && f.msgID == "" {
		f.msgID = string(m[1])
	}
	return len(p), nil
}

func (f *fakeConn) ReadFrom(p []byte) (int, net.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.replied && f.msgID != "" && f.reply != nil {
		f.replied = true
		n := copy(p, f.reply(f.msgID))
		return n, &net.UDPAddr{IP: net.ParseIP("192.0.2.15"), Port: 3702}, nil
	}
	return 0, nil, timeoutErr{}
}

func (f *fakeConn) SetReadDeadline(time.Time) error { return nil }

func (f *fakeConn) addrs() []net.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]net.Addr(nil), f.writes...)
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func probeMatches(relatesTo, xaddrs string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <env:Header>
    <a:MessageID>urn:uuid:e32e6863-ea5e-4ee4-997e-69539d1ff2cc</a:MessageID>
    <a:RelatesTo>` + relatesTo + `</a:RelatesTo>
    <a:To>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:To>
    <a:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/ProbeMatches</a:Action>
    <d:AppSequence InstanceId="1" MessageNumber="1"/>
  </env:Header>
  <env:Body>
    <d:ProbeMatches>
      <d:ProbeMatch>
        <a:EndpointReference><a:Address>urn:uuid:cam-1</a:Address></a:EndpointReference>
        <d:Types>dn:NetworkVideoTransmitter tds:Device</d:Types>
        <d:Scopes>onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/name/Front%20Door onvif://www.onvif.org/hardware/Cam%202</d:Scopes>
        <d:XAddrs>` + xaddrs + `</d:XAddrs>
        <d:MetadataVersion>1</d:MetadataVersion>
      </d:ProbeMatch>
      <d:ProbeMatch>
        <a:EndpointReference><a:Address>urn:uuid:cam-2</a:Address></a:EndpointReference>
        <d:Types>tds:Device</d:Types>
        <d:Scopes>onvif://www.onvif.org/type/video_encoder</d:Scopes>
        <d:XAddrs>http://admin:pw@192.0.2.15/onvif/device_service</d:XAddrs>
        <d:MetadataVersion>1</d:MetadataVersion>
      </d:ProbeMatch>
    </d:ProbeMatches>
  </env:Body>
</env:Envelope>`
}

func TestDiscoverParsesProbeMatches(t *testing.T) {
	fake := &fakeConn{reply: func(id string) string {
		// The camera writes a private address of its own; NAT rewrite
		// puts the address that answered instead.
		return probeMatches(id, "http://10.9.9.9:8000/onvif/device_service")
	}}
	d := Discoverer{
		Listen:   func() (onvif.PacketConn, error) { return fake, nil },
		Prefixes: func() ([]netip.Prefix, error) { return nil, nil },
	}
	cams, err := d.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cams) != 2 {
		t.Fatalf("cameras = %+v", cams)
	}
	c := cams[0]
	if c.Endpoint != "urn:uuid:cam-1" || c.Name != "Front Door" || c.Model != "Cam 2" || c.Address != "192.0.2.15" || c.XAddr != "http://192.0.2.15:8000/onvif/device_service" {
		t.Fatalf("camera 1 = %+v", c)
	}
	// An XAddr with user information is dropped and replaced by the
	// device service URL on the address that answered.
	c = cams[1]
	if c.Name != "192.0.2.15" || c.XAddr != "http://192.0.2.15/onvif/device_service" || strings.Contains(c.XAddr, "pw") {
		t.Fatalf("camera 2 = %+v", c)
	}
	if a := fake.addrs(); len(a) != 1 || a[0].String() != "239.255.255.250:3702" {
		t.Fatalf("probes sent to %v", a)
	}
}

func TestDiscoverNothing(t *testing.T) {
	fake := &fakeConn{}
	d := Discoverer{
		Listen:   func() (onvif.PacketConn, error) { return fake, nil },
		Prefixes: func() ([]netip.Prefix, error) { return []netip.Prefix{netip.MustParsePrefix("192.0.2.0/29")}, nil },
	}
	cams, err := d.Discover(context.Background())
	if err != nil || len(cams) != 0 {
		t.Fatalf("cameras %v, err %v", cams, err)
	}
	// Multicast, then a sweep of the six hosts of 192.0.2.0/29.
	if n := len(fake.addrs()); n != 7 {
		t.Fatalf("probes %d, want 7", n)
	}
}

func TestFilterPrefixes(t *testing.T) {
	in := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/8"),
		netip.MustParsePrefix("169.254.12.1/16"),
		netip.MustParsePrefix("192.0.2.10/24"),
		netip.MustParsePrefix("192.0.2.20/24"),
		netip.MustParsePrefix("10.8.0.1/22"),
		netip.MustParsePrefix("10.4.0.1/21"),
		netip.MustParsePrefix("10.0.0.1/31"),
		netip.MustParsePrefix("224.0.0.1/24"),
		netip.MustParsePrefix("2001:db8::/64"),
	}
	var got []string
	for _, p := range filterPrefixes(in) {
		got = append(got, p.String())
	}
	if strings.Join(got, ",") != "10.8.0.0/22,192.0.2.0/24" {
		t.Fatalf("prefixes = %v", got)
	}
}

func TestMergeCameras(t *testing.T) {
	src := netip.MustParseAddr("192.0.2.15")
	got := mergeCameras([]onvif.Device{
		{Endpoint: "urn:a", Source: src},
		{Endpoint: "urn:a", Source: src, Scopes: []string{"onvif://www.onvif.org/name/Gate"}},
		{Endpoint: ""},
	})
	if len(got) != 1 || got[0].Name != "Gate" || got[0].XAddr != "http://192.0.2.15/onvif/device_service" {
		t.Fatalf("merged = %+v", got)
	}
}
