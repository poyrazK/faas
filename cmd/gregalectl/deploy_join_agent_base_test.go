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

// The sandbox preset images a release manifest pins name the platform's
// published images; an unpinned one leaves group_vars' pin in force.
func TestReleaseImageRef(t *testing.T) {
	const digest = "7291e82de8980aeb33ff27e8d0c4a9f14fec23b6533db7d04fd81d088ee2b84a"
	cases := []struct{ image, in, want string }{
		{"sandbox-desktop", "", ""},
		{"sandbox-desktop", digest, "ghcr.io/poyrazk/sandbox-desktop@sha256:" + digest},
		{"sandbox-ubuntu", " sha256:" + digest + " ", "ghcr.io/poyrazk/sandbox-ubuntu@sha256:" + digest},
		{"sandbox-code-interpreter", digest, "ghcr.io/poyrazk/sandbox-code-interpreter@sha256:" + digest},
	}
	for _, tc := range cases {
		if got := releaseImageRef(tc.image, tc.in); got != tc.want {
			t.Errorf("releaseImageRef(%q, %q) = %q, want %q", tc.image, tc.in, got, tc.want)
		}
	}
}
