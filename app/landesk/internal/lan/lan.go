// Package lan selects routes and validates addresses for private IPv4 desktop sessions.
package lan

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
)

const Port uint16 = 32107

// Endpoint accepts the default port for a bare IP. DNS and IPv6 are outside
// the direct-IPv4 policy, including for previously saved devices.
func Endpoint(value string) (netip.AddrPort, error) {
	if ip, err := netip.ParseAddr(value); err == nil && ip.Is4() {
		return netip.AddrPortFrom(ip, Port), nil
	}
	endpoint, err := netip.ParseAddrPort(value)
	if err != nil || !endpoint.Addr().Is4() || endpoint.Port() == 0 {
		return netip.AddrPort{}, errors.New("enter an IPv4 address, optionally followed by :port")
	}
	return endpoint, nil
}
func Label(endpoint netip.AddrPort) string {
	if endpoint.Port() == Port {
		return endpoint.Addr().String()
	}
	return endpoint.String()
}

func private(a netip.Addr) bool { return a.Is4() && (a.IsPrivate() || a.IsLinkLocalUnicast()) }

func Interfaces() ([]netip.Prefix, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range addresses {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && private(p.Addr()) && p.Bits() > 0 {
				out = append(out, p)
			}
		}
	}
	return out, nil
}
func Allowed(local, peer netip.Addr) bool {
	interfaces, err := Interfaces()
	return err == nil && allowedOn(local, peer, interfaces)
}

func allowedOn(local, peer netip.Addr, interfaces []netip.Prefix) bool {
	if !private(local) || !private(peer) {
		return false
	}
	allowed := false
	for _, p := range interfaces {
		if p.Addr() == peer {
			return false
		}
		if p.Addr() != local {
			continue
		}
		if !p.Contains(peer) {
			// Link-local addresses can only communicate on their own link.
			if local.IsPrivate() && peer.IsPrivate() {
				allowed = true
			}
			continue
		}
		if p.Bits() < 31 {
			base := p.Masked().Addr().As4()
			last := base
			mask := net.CIDRMask(p.Bits(), 32)
			for i := range last {
				last[i] |= ^mask[i]
			}
			if ip := peer.As4(); ip == base || ip == last {
				return false
			}
		}
		allowed = true
	}
	return allowed
}

func Source(peer netip.Addr) (netip.Addr, error) {
	var zero netip.Addr
	if !private(peer) {
		return zero, errors.New("enter a private LAN IPv4 address")
	}
	// UDP connect selects a route without transmitting a datagram.
	s, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(peer, Port)))
	if err != nil {
		return zero, fmt.Errorf("select IPv4 route to %s: %w", peer, err)
	}
	defer s.Close()
	local := s.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	if !Allowed(local, peer) {
		return zero, fmt.Errorf("route from %s to %s is outside the supported LAN address range", local, peer)
	}
	return local, nil
}
