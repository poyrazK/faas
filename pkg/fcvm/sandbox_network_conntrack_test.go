// adr: 20261210094342 §4 — a revoked address with no open flow is not an
// error: conntrack's own summary line is not a flow, even when a runner
// captures stderr with stdout.
package fcvm

import "testing"

func TestConntrackHasEntries(t *testing.T) {
	for _, tc := range []struct {
		out  string
		want bool
	}{
		{"", false},
		{"conntrack v1.4.8 (conntrack-tools): 0 flow entries have been shown.\n", false},
		{"\nconntrack v1.4.6 (conntrack-tools): 0 flow entries have been shown.\n\n", false},
		{"tcp      6 431999 ESTABLISHED src=10.0.0.2 dst=1.1.1.1 sport=40000 dport=443 [ASSURED] mark=0 use=1\n" +
			"conntrack v1.4.8 (conntrack-tools): 1 flow entries have been shown.\n", true},
	} {
		if got := conntrackHasEntries([]byte(tc.out)); got != tc.want {
			t.Errorf("conntrackHasEntries(%q) = %v, want %v", tc.out, got, tc.want)
		}
	}
}
