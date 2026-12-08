package lan

import (
	"net/netip"
	"testing"
)

func TestLANAddressPolicy(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		peer   string
		want   bool
	}{
		{"10.23.1.2/24", "10.23.2.166", true},
		{"10.23.2.166/24", "10.23.1.2", true},
		{"10.8.0.2/32", "10.23.2.166", true},
		{"10.23.1.2/24", "10.23.1.100", true},
		{"10.23.1.2/24", "10.23.1.0", false},
		{"10.23.1.2/24", "10.23.1.255", false},
		{"10.23.1.2/31", "10.23.1.3", true},
		{"10.23.1.2/24", "10.23.1.2", false},
		{"10.23.1.2/24", "10.42.0.1", false}, // Another local interface.
		{"10.23.1.2/24", "203.0.113.2", false},
		{"10.23.1.2/24", "100.64.1.2", false},
		{"10.23.1.2/24", "127.0.0.1", false},
		{"10.23.1.2/24", "169.254.1.2", false},
		{"169.254.1.2/16", "169.254.5.7", true},
		{"169.254.1.2/16", "10.0.0.2", false},
	} {
		local := netip.MustParsePrefix(tc.prefix)
		ifaces := []netip.Prefix{local, netip.MustParsePrefix("10.42.0.1/24")}
		if got := allowedOn(local.Addr(), netip.MustParseAddr(tc.peer), ifaces); got != tc.want {
			t.Errorf("%s to %s: got %v, want %v", tc.prefix, tc.peer, got, tc.want)
		}
	}
}
