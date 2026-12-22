package sched_test

// adr: 20261218142233 §8 — a checkpoint start prefers its capture's node and
// the nodes that lately started the same checkpoint; a resume pinned to its
// capture's node prefers that node alone.

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
)

func TestSandboxResumePreferredNodes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		resume sched.SandboxResume
		want   []string
	}{
		{"capture node", sched.SandboxResume{NodeID: "n1"}, []string{"n1"}},
		{"warm nodes", sched.SandboxResume{NodeID: "n1", WarmNodeIDs: []string{"n2", "n1", "", "n3"}}, []string{"n1", "n2", "n3"}},
		{"pinned", sched.SandboxResume{NodeID: "n1", RequireNode: true, WarmNodeIDs: []string{"n2"}}, []string{"n1"}},
	} {
		if got := sched.SandboxResumePreferredNodes(&tc.resume); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
