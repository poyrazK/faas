// adr: 20261224140700 §1, §4 — a sandbox port's allowlist is stored in
// canonical form, refuses the whole internet, and fails closed.
package api

import (
	"net/netip"
	"slices"
	"testing"
)

func TestParseSandboxAllowedIPs(t *testing.T) {
	got, err := ParseSandboxAllowedIPs([]string{"203.0.113.9/24", "198.51.100.7", "203.0.113.0/24", "2001:DB8::1", "10.0.0.0/8"})
	want := []string{"10.0.0.0/8", "198.51.100.7/32", "2001:db8::1/128", "203.0.113.0/24"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
	for _, bad := range []string{"", "0.0.0.0/0", "::/0", "203.0.113.5/0", "example.com", "203.0.113.0/33", "203.0.113.7:443",
		"::ffff:203.0.113.7", "fe80::1%eth0", " 203.0.113.7"} {
		if got, err := ParseSandboxAllowedIPs([]string{bad}); err == nil {
			t.Errorf("%q was admitted as %v", bad, got)
		}
	}
}

func TestSandboxAllowlists(t *testing.T) {
	lists := map[int][]netip.Prefix{
		3000: {netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32")},
		4000: {},
	}
	for _, tc := range []struct {
		port   int
		client string
		want   bool
	}{
		{3000, "203.0.113.7", true},
		{3000, "::ffff:203.0.113.7", true},
		{3000, "2001:db8::9", true},
		{3000, "198.51.100.7", false},
		{3000, "2001:db9::9", false},
		{3000, "", false},
		{4000, "203.0.113.7", false},
		{5000, "198.51.100.7", true},
		{5000, "", true},
	} {
		var client netip.Addr
		if tc.client != "" {
			client = netip.MustParseAddr(tc.client)
		}
		if got := (SandboxAllowlists{Ports: lists}).Allows(tc.port, client); got != tc.want {
			t.Errorf("port %d from %q = %v, want %v", tc.port, tc.client, got, tc.want)
		}
	}
}

// A client must be on the account's list and on the port's.
func TestSandboxAllowlistsAccount(t *testing.T) {
	l := SandboxAllowlists{Account: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")},
		Ports: map[int][]netip.Prefix{3000: {netip.MustParsePrefix("203.0.113.7/32"), netip.MustParsePrefix("198.51.100.0/24")}}}
	for _, tc := range []struct {
		port   int
		client string
		want   bool
	}{
		{3000, "203.0.113.7", true},
		{3000, "203.0.113.8", false},
		{3000, "198.51.100.7", false},
		{8080, "203.0.113.8", true},
		{8080, "198.51.100.7", false},
	} {
		if got := l.Allows(tc.port, netip.MustParseAddr(tc.client)); got != tc.want {
			t.Errorf("port %d from %s = %v, want %v", tc.port, tc.client, got, tc.want)
		}
	}
	if l.Allows(8080, netip.Addr{}) || (SandboxAllowlists{Account: []netip.Prefix{}}).Allows(8080, netip.MustParseAddr("203.0.113.7")) {
		t.Error("an unknown client or an unreadable account list was admitted")
	}
}
