package onvif

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/deepch/onvif"
)

// Discovery limits, as in onvif tools/ui discover.go.
const (
	discoverBudget    = 20 * time.Second
	discoverMcastWait = 3 * time.Second
	discoverSweepWait = 2 * time.Second
)

var (
	prefixLoopback  = netip.MustParsePrefix("127.0.0.0/8")
	prefixLinkLocal = netip.MustParsePrefix("169.254.0.0/16")
)

// Camera is one device found by Discover.
type Camera struct {
	// Name is the ONVIF name scope, or Address when there is none.
	Name  string `json:"name"`
	Model string `json:"model,omitempty"`
	// Address is the IP that answered the probe.
	Address string `json:"address"`
	// Endpoint is the WS-Addressing endpoint reference of the device.
	Endpoint string `json:"endpoint,omitempty"`
	// XAddr is the device service URL, with its host rewritten to
	// Address (NAT rewrite of the library), for Profiles and the
	// channel's onvif host.
	XAddr string `json:"xaddr,omitempty"`
	named bool
}

// Discoverer finds cameras on the LAN with WS-Discovery. The zero value
// opens a UDP socket on an ephemeral port and sweeps the local IPv4
// networks; tests set Listen and Prefixes.
type Discoverer struct {
	// Listen opens the one UDP socket a search uses. Nil uses udp4 :0.
	Listen func() (onvif.PacketConn, error)
	// Prefixes returns the local networks to sweep. Nil uses the up,
	// non-loopback interfaces.
	Prefixes func() ([]netip.Prefix, error)
	// Now is the clock of the budget. Nil uses time.Now.
	Now func() time.Time
}

// Discover probes the multicast address, then sweeps each local network
// on the same socket, within a 20 s budget. Replies are merged by
// endpoint. The devices and their addresses come from the network: they
// are shown to the user, never fetched by the server on their own.
func (d Discoverer) Discover(ctx context.Context) ([]Camera, error) {
	listen := d.Listen
	if listen == nil {
		listen = listenUDP4
	}
	prefixes := d.Prefixes
	if prefixes == nil {
		prefixes = hostIPv4Prefixes
	}
	conn, err := listen()
	if err != nil {
		return nil, err
	}
	defer closePacket(conn)
	local, err := prefixes()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, discoverBudget)
	defer cancel()
	return discoverCameras(ctx, conn, local, d.Now)
}

func listenUDP4() (onvif.PacketConn, error) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, err
	}
	pc, ok := conn.(onvif.PacketConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("onvif: udp4 listener cannot probe")
	}
	return pc, nil
}

func closePacket(conn onvif.PacketConn) {
	if c, ok := conn.(io.Closer); ok {
		_ = c.Close()
	}
}

// discoverCameras probes once on the WS-Discovery multicast address, then
// sweeps each allowed local prefix on the same socket. It stops when
// discoverBudget has passed since the search started, and it merges
// replies by endpoint.
func discoverCameras(ctx context.Context, conn onvif.PacketConn, prefixes []netip.Prefix, now func() time.Time) ([]Camera, error) {
	if conn == nil {
		return nil, errors.New("onvif: nil packet connection")
	}
	if now == nil {
		now = time.Now
	}
	deadline := now().Add(discoverBudget)
	var all []onvif.Device

	found, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{
		NAT:  true,
		Wait: discoverMcastWait,
	})
	all = append(all, found...)
	if err != nil && ctx.Err() == nil {
		return mergeCameras(all), err
	}

	for _, prefix := range filterPrefixes(prefixes) {
		if deadline.Sub(now()) < discoverSweepWait || ctx.Err() != nil {
			break
		}
		found, err = onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{
			SubnetSweep: true,
			Subnet:      prefix,
			NAT:         true,
			Wait:        discoverSweepWait,
		})
		all = append(all, found...)
		if err != nil && ctx.Err() == nil {
			return mergeCameras(all), err
		}
	}
	return mergeCameras(all), nil
}

func hostIPv4Prefixes() ([]netip.Prefix, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var raw []netip.Prefix
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if prefix, ok := prefixFromIPNet(ipnet); ok {
				raw = append(raw, prefix)
			}
		}
	}
	return filterPrefixes(raw), nil
}

func prefixFromIPNet(n *net.IPNet) (netip.Prefix, bool) {
	if n == nil {
		return netip.Prefix{}, false
	}
	ip4 := n.IP.To4()
	if ip4 == nil {
		return netip.Prefix{}, false
	}
	addr, ok := netip.AddrFromSlice(ip4)
	if !ok {
		return netip.Prefix{}, false
	}
	ones, bits := n.Mask.Size()
	if bits == 128 {
		if ones < 96 {
			return netip.Prefix{}, false
		}
		ones -= 96
		bits = 32
	}
	if bits != 32 || ones < 0 || ones > 32 {
		return netip.Prefix{}, false
	}
	prefix := netip.PrefixFrom(addr, ones)
	if !prefix.IsValid() {
		return netip.Prefix{}, false
	}
	return prefix.Masked(), true
}

// filterPrefixes keeps local IPv4 unicast prefixes a sweep can finish.
// Loopback and 169.254.0.0/16 are dropped. A prefix with fewer than four
// usable hosts, or more than 1024, is dropped.
func filterPrefixes(in []netip.Prefix) []netip.Prefix {
	seen := make(map[netip.Prefix]struct{}, len(in))
	out := make([]netip.Prefix, 0, len(in))
	for _, prefix := range in {
		if !prefix.IsValid() {
			continue
		}
		prefix = prefix.Masked()
		if !keepPrefix(prefix) {
			continue
		}
		if _, ok := seen[prefix]; ok {
			continue
		}
		seen[prefix] = struct{}{}
		out = append(out, prefix)
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		return strings.Compare(a.String(), b.String())
	})
	return out
}

func keepPrefix(prefix netip.Prefix) bool {
	prefix = prefix.Masked()
	addr := prefix.Addr()
	if !addr.Is4() {
		return false
	}
	if addr.IsLoopback() || prefix.Overlaps(prefixLoopback) {
		return false
	}
	if addr.IsLinkLocalUnicast() || prefix.Overlaps(prefixLinkLocal) {
		return false
	}
	if !addr.IsGlobalUnicast() {
		return false
	}
	hosts := usableHosts(prefix)
	return hosts >= 4 && hosts <= 1024
}

func usableHosts(prefix netip.Prefix) uint64 {
	bits := prefix.Addr().BitLen() - prefix.Bits()
	if bits < 0 || bits > 32 {
		return 0
	}
	n := uint64(1) << uint(bits)
	if bits >= 2 {
		n -= 2
	}
	return n
}

func mergeCameras(devices []onvif.Device) []Camera {
	out := make([]Camera, 0, len(devices))
	index := make(map[string]int, len(devices))
	for _, dev := range devices {
		key := strings.TrimSpace(dev.Endpoint)
		if key == "" {
			continue
		}
		cam := cameraFrom(dev)
		if i, ok := index[key]; ok {
			prev := &out[i]
			if prev.Model == "" {
				prev.Model = cam.Model
			}
			if !prev.named && cam.named {
				prev.Name = cam.Name
				prev.named = true
			}
			if prev.Address == "" {
				prev.Address = cam.Address
			}
			if prev.XAddr == "" {
				prev.XAddr = cam.XAddr
			}
			if prev.Name == "" {
				prev.Name = cam.Name
			}
			continue
		}
		index[key] = len(out)
		out = append(out, cam)
	}
	return out
}

func cameraFrom(dev onvif.Device) Camera {
	addr := ""
	if dev.Source.IsValid() {
		addr = dev.Source.String()
	}
	name := scopeValue(dev.Scopes, "name")
	named := name != ""
	if !named {
		name = addr
	}
	if name == "" {
		name = strings.TrimSpace(dev.Endpoint)
	}
	xaddr := firstXAddr(dev.XAddrs)
	if xaddr == "" && addr != "" {
		xaddr = "http://" + bracketHost(addr) + "/onvif/device_service"
	}
	return Camera{
		Name:     name,
		Model:    scopeValue(dev.Scopes, "hardware"),
		Address:  addr,
		Endpoint: dev.Endpoint,
		XAddr:    xaddr,
		named:    named,
	}
}

// firstXAddr returns the first absolute http or https XAddr without user
// information; anything else a device sends is dropped.
func firstXAddr(addrs []string) string {
	for _, raw := range addrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, err := DeviceEndpoint(raw); err == nil {
			return raw
		}
	}
	return ""
}

// scopeValue reads percent-decoded name or hardware information.
func scopeValue(scopes []string, kind string) string {
	for _, scope := range scopes {
		if name := oneScope(scope, kind); name != "" {
			return name
		}
	}
	return ""
}

func oneScope(scope, kind string) string {
	u, err := url.Parse(strings.TrimSpace(scope))
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i < len(parts); i++ {
		if parts[i] != kind || i+1 >= len(parts) {
			continue
		}
		name := strings.TrimSpace(strings.Join(parts[i+1:], "/"))
		if name != "" {
			return name
		}
	}
	return ""
}
