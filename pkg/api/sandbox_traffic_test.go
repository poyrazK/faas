// adr: 20261228185458 §6 — what a policy would have refused, from a log entry.
package api

import (
	"strings"
	"testing"
)

func TestSandboxEgressWouldRefuse(t *testing.T) {
	for _, tc := range []struct {
		allow, deny []string
		host        string
		port        int
		protocol    string
		addresses   []string
		want        bool
	}{
		{[]string{"example.com"}, nil, "www.example.com", 443, "tcp", nil, false},
		{[]string{"example.com"}, nil, "example.com", 5432, "tcp", nil, true},
		{[]string{"db.example.com:5432"}, nil, "db.example.com", 5432, "tcp", nil, false},
		{[]string{"db.example.com:5432"}, nil, "db.example.com", 443, "tcp", nil, true},
		{[]string{"example.com"}, nil, "other.com", 443, "tcp", nil, true},
		{[]string{"example.com"}, []string{"admin.example.com"}, "admin.example.com", 443, "tcp", nil, true},
		{nil, []string{"other.com"}, "example.com", 443, "tcp", nil, false},
		{nil, []string{"other.com"}, "example.com", 22, "tcp", nil, true},
		{[]string{"203.0.113.0/24:22"}, nil, "203.0.113.7", 22, "tcp", nil, false},
		{[]string{"203.0.113.0/24:22"}, nil, "198.51.100.7", 22, "tcp", nil, true},
		{[]string{"203.0.113.0/24:22"}, []string{"203.0.113.7"}, "203.0.113.7", 22, "tcp", nil, true},
		{[]string{"203.0.113.7:3478/udp"}, nil, "203.0.113.7", 3478, "udp", nil, false},
		{[]string{"203.0.113.7:3478/udp"}, nil, "203.0.113.7", 3478, "tcp", nil, true},
		// The name's address may be in the range, so it is not marked.
		{[]string{"203.0.113.0/24:22"}, nil, "git.example.com", 22, "tcp", nil, false},
		{[]string{"203.0.113.0/24:22"}, nil, "git.example.com", 22, "tcp", []string{"203.0.113.9"}, false},
		{[]string{"203.0.113.0/24:22"}, nil, "git.example.com", 22, "tcp", []string{"203.0.113.9", "198.51.100.7"}, true},
		{[]string{"203.0.113.0/24:22"}, nil, "git.example.com", 23, "tcp", []string{"203.0.113.9"}, true},
		// A denied range refuses a name whose address is in it.
		{[]string{"example.com"}, []string{"203.0.113.0/24"}, "example.com", 443, "tcp", []string{"203.0.113.9"}, true},
		{[]string{"example.com"}, []string{"203.0.113.0/24"}, "example.com", 443, "tcp", []string{"198.51.100.7", "bad"}, false},
		// An address may stand for the name a domain rule opens.
		{[]string{"db.example.com:5432"}, nil, "203.0.113.7", 5432, "tcp", nil, false},
		{[]string{"db.example.com:5432"}, []string{"203.0.113.7"}, "203.0.113.7", 5432, "tcp", nil, true},
		{[]string{"db.example.com:5432"}, nil, "203.0.113.7", 5432, "udp", nil, true},
		{[]string{"db.example.com:5432"}, nil, "203.0.113.7", 22, "tcp", nil, true},
		{[]string{"example.com"}, nil, "", 443, "tcp", nil, false},
	} {
		if got := SandboxEgressWouldRefuse(tc.allow, tc.deny, tc.host, tc.port, tc.protocol, tc.addresses); got != tc.want {
			t.Errorf("allow %v deny %v: %s:%d/%s at %v refused = %v", tc.allow, tc.deny, tc.host, tc.port, tc.protocol, tc.addresses, got)
		}
	}
}

func TestSandboxTrafficHost(t *testing.T) {
	for host, keep := range map[string]bool{"api.example.com": true, "_dmarc.Example.com": true, "2001:db8::1": true, "": true,
		"a b": false, "a\x00": false, "a\xff": false, "bücher.example": false, "a/b": false, strings.Repeat("a", 254): false} {
		if got := SandboxTrafficHost(host); (got == host) != keep || (!keep && got != "") {
			t.Errorf("%q = %q", host, got)
		}
	}
}
