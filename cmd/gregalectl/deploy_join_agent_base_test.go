package main

// adr: 20261027090010 §2 — compute join stages the agent base the release
// manifest pins, and leaves group_vars' pin in force when it pins none.

import "testing"

func TestJoinAgentBaseRef(t *testing.T) {
	const digest = "dedc4f2fd5781ad3591bce3943af806fe75902d48b498c3b6a1c98317ef52229"
	cases := []struct{ in, want string }{
		{"", ""},
		{"  ", ""},
		{digest, "ghcr.io/poyrazk/agent-base@sha256:" + digest},
		{"sha256:" + digest, "ghcr.io/poyrazk/agent-base@sha256:" + digest},
	}
	for _, tc := range cases {
		if got := joinAgentBaseRef(tc.in); got != tc.want {
			t.Errorf("joinAgentBaseRef(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
