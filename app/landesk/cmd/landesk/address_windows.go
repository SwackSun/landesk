package main

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"golang.org/x/sys/windows"
)

// Prefer the last address actually used to share, then the source address
// Windows would use on its default IPv4 route. A UDP connect sends no packet.
func preferredAddress(choices []netip.Prefix) netip.Addr {
	var last, route netip.Addr
	if dir, err := hostDirectory(); err == nil {
		b, _ := os.ReadFile(filepath.Join(dir, "sharing-address"))
		last, _ = netip.ParseAddr(strings.TrimSpace(string(b)))
	}
	if preferred := availableAddress(choices, last); preferred.IsValid() {
		return preferred
	}
	// A previous LAN peer also identifies the interface used to reach it,
	// including when the default route is on a VPN or another adapter.
	if dir, err := devices(); err == nil {
		names, _ := nodes.Store(dir).List()
		var common netip.Addr
		for _, name := range names {
			target, err := lan.ParseTarget(name)
			if err != nil {
				continue
			}
			peer, err := netip.ParseAddr(target.Host)
			if err != nil {
				continue
			}
			source, err := lan.Source(peer)
			if err != nil {
				continue
			}
			if common.IsValid() && common != source {
				common = netip.Addr{}
				break
			}
			common = source
		}
		if addr := availableAddress(choices, common); addr.IsValid() {
			return addr
		}
	}
	probe := netip.MustParseAddr("192.0.2.1")
	if conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(probe, 9))); err == nil {
		route = conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		conn.Close()
	}
	if preferred := availableAddress(choices, route); preferred.IsValid() {
		return preferred
	}
	var index uint32
	if err := windows.GetBestInterfaceEx(&windows.SockaddrInet4{Addr: probe.As4()}, &index); err == nil {
		if iface, err := net.InterfaceByIndex(int(index)); err == nil {
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if prefix, err := netip.ParsePrefix(a.String()); err == nil {
					if addr := availableAddress(choices, prefix.Addr()); addr.IsValid() {
						return addr
					}
				}
			}
		}
	}
	return netip.Addr{}
}

func availableAddress(choices []netip.Prefix, preferences ...netip.Addr) netip.Addr {
	for _, candidate := range preferences {
		for _, p := range choices {
			if p.Addr() == candidate {
				return candidate
			}
		}
	}
	return netip.Addr{}
}
