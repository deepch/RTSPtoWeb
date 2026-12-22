package server

// ice.go is taken from RTSPtoWebRTC internal/server/server.go
// (github.com/deepch/RTSPtoWebRTC 46e6452): ListenICE and configureICE,
// the single WebRTC port of config webrtc_port, UDP and ICE-TCP.

import (
	"fmt"
	"net"

	"github.com/pion/ice/v4"
	pion "github.com/pion/webrtc/v4"
)

// ListenICE opens the single WebRTC port (config webrtc_port): UDP on every
// interface, and TCP for ICE-TCP, so a browser can connect where UDP is
// blocked. Close both when done.
func ListenICE(port int) (ice.UDPMux, ice.TCPMux, error) {
	udp, err := ice.NewMultiUDPMuxFromPort(port)
	if err != nil {
		return nil, nil, fmt.Errorf("webrtc_port %d/udp: %w", port, err)
	}
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{Port: port})
	if err != nil {
		udp.Close()
		return nil, nil, fmt.Errorf("webrtc_port %d/tcp: %w", port, err)
	}
	return udp, pion.NewICETCPMux(nil, ln, 32), nil
}

// configureICE puts the peer on the shared port, if there is one.
func (s *Server) configureICE(se *pion.SettingEngine) {
	// An explicit loopback-only candidate list is useful for isolated demos.
	if ips := s.opts.Config.Server.ICECandidates; len(ips) == 1 && net.ParseIP(ips[0]).IsLoopback() {
		se.SetIncludeLoopbackCandidate(true)
		se.SetIPFilter(func(ip net.IP) bool { return ip.Equal(net.ParseIP(ips[0])) })
		se.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	}
	o := s.opts.WebRTC
	if o.ICEUDPMux == nil && o.ICETCPMux == nil {
		return
	}
	var nets []pion.NetworkType
	if o.ICEUDPMux != nil {
		se.SetICEUDPMux(o.ICEUDPMux)
		nets = append(nets, pion.NetworkTypeUDP4, pion.NetworkTypeUDP6)
	}
	if o.ICETCPMux != nil {
		se.SetICETCPMux(o.ICETCPMux)
		nets = append(nets, pion.NetworkTypeTCP4, pion.NetworkTypeTCP6)
	}
	se.SetNetworkTypes(nets)
}
