// adr: 20261228185458 §6 — what a policy would have refused, from a log entry.
package api

import "testing"

func TestSandboxEgressWouldRefuse(t *testing.T) {
	for _, tc := range []struct {
		allow, deny []string
		host        string
		port        int
		protocol    string
		want        bool
	}{
		{[]string{"example.com"}, nil, "www.example.com", 443, "tcp", false},
		{[]string{"example.com"}, nil, "example.com", 5432, "tcp", true},
		{[]string{"db.example.com:5432"}, nil, "db.example.com", 5432, "tcp", false},
		{[]string{"db.example.com:5432"}, nil, "db.example.com", 443, "tcp", true},
		{[]string{"example.com"}, nil, "other.com", 443, "tcp", true},
		{[]string{"example.com"}, []string{"admin.example.com"}, "admin.example.com", 443, "tcp", true},
		{nil, []string{"other.com"}, "example.com", 443, "tcp", false},
		{nil, []string{"other.com"}, "example.com", 22, "tcp", true},
		{[]string{"203.0.113.0/24:22"}, nil, "203.0.113.7", 22, "tcp", false},
		{[]string{"203.0.113.0/24:22"}, nil, "198.51.100.7", 22, "tcp", true},
		{[]string{"203.0.113.0/24:22"}, []string{"203.0.113.7"}, "203.0.113.7", 22, "tcp", true},
		{[]string{"203.0.113.7:3478/udp"}, nil, "203.0.113.7", 3478, "udp", false},
		{[]string{"203.0.113.7:3478/udp"}, nil, "203.0.113.7", 3478, "tcp", true},
		// The name's address may be in the range, so it is not marked.
		{[]string{"203.0.113.0/24:22"}, nil, "git.example.com", 22, "tcp", false},
		{[]string{"example.com"}, nil, "", 443, "tcp", false},
	} {
		if got := SandboxEgressWouldRefuse(tc.allow, tc.deny, tc.host, tc.port, tc.protocol); got != tc.want {
			t.Errorf("allow %v deny %v: %s:%d/%s refused = %v", tc.allow, tc.deny, tc.host, tc.port, tc.protocol, got)
		}
	}
}
