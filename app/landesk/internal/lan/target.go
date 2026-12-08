package lan

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Target keeps the user's DNS name even if its LAN address changes.
type Target struct {
	Host string
	Port uint16
}

func ParseTarget(value string) (Target, error) {
	value = strings.TrimSpace(value)
	name, port, explicit := strings.Cut(value, ":")
	n := uint64(Port)
	if explicit {
		var err error
		n, err = strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return Target{}, errors.New("invalid TCP port")
		}
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if ip, err := netip.ParseAddr(name); err == nil && ip.Is4() {
		return Target{ip.String(), uint16(n)}, nil
	}
	invalid := errors.New("enter an IPv4 address or DNS name, optionally followed by :port")
	if name == "" || len(name) > 253 || strings.Trim(name, "0123456789.") == "" {
		return Target{}, invalid
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return Target{}, invalid
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return Target{}, invalid
			}
		}
	}
	return Target{name, uint16(n)}, nil
}
func (t Target) String() string {
	if t.Port == Port {
		return t.Host
	}
	return net.JoinHostPort(t.Host, strconv.Itoa(int(t.Port)))
}
func (t Target) Route(ctx context.Context) (netip.AddrPort, netip.Addr, error) {
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(t.Host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var err error
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip4", t.Host)
		if err != nil {
			return netip.AddrPort{}, netip.Addr{}, fmt.Errorf("resolve IPv4 address for %s: %w", t.Host, err)
		}
	}
	var routeErr error
	for _, ip := range ips {
		ip = ip.Unmap()
		if !private(ip) {
			continue
		}
		local, err := Source(ip)
		if err == nil {
			return netip.AddrPortFrom(ip, t.Port), local, nil
		}
		routeErr = err
	}
	if routeErr != nil {
		return netip.AddrPort{}, netip.Addr{}, routeErr
	}
	return netip.AddrPort{}, netip.Addr{}, fmt.Errorf("%s has no supported private or link-local IPv4 address", t.Host)
}
