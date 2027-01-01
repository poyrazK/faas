package agentd

// adr: 20261218142233 §8 — a session from a checkpoint prefers the nodes
// that lately started the same checkpoint besides the capture's node, and
// its start counts as node, warm, remote or cold; a tool version's
// checkpoint labels its start source tool.

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type warmthStore struct {
	SandboxStore
	nodes  []string
	tool   bool
	err    error
	window time.Duration
	max    int
}

func (w *warmthStore) SandboxCheckpointWarmth(_ context.Context, _, _ string, window time.Duration, maxNodes int) (agentstore.SandboxCheckpointWarmth, error) {
	w.window, w.max = window, maxNodes
	return agentstore.SandboxCheckpointWarmth{Nodes: w.nodes, Tool: w.tool}, w.err
}

func TestCheckpointWarmthLeavesOutTheCaptureNode(t *testing.T) {
	claim := agentstore.SandboxClaim{ID: "sb-1", CheckpointID: "kp-1", ForkOf: "src", Resume: &agentstore.SandboxCapture{NodeID: "n1"}}
	st := &warmthStore{nodes: []string{"n2", "n1", "n3", "n4", "n5"}, tool: true}
	s := &Sandboxes{store: st, log: slog.Default()}
	w := s.checkpointWarmth(t.Context(), claim)
	if !slices.Equal(w.Nodes, []string{"n2", "n3", "n4"}) || !w.Tool {
		t.Fatalf("warmth = %+v", w)
	}
	if st.window != time.Duration(api.SandboxCheckpointWarmWindowSec)*time.Second || st.max != api.SandboxCheckpointWarmNodesMax+1 {
		t.Fatalf("asked window %v max %d", st.window, st.max)
	}
	st.err = errors.New("db down")
	if w := s.checkpointWarmth(t.Context(), claim); len(w.Nodes) != 0 || w.Tool {
		t.Fatalf("a failed read = %+v, want nothing preferred", w)
	}
}

func TestCheckpointStartOutcome(t *testing.T) {
	claim := agentstore.SandboxClaim{CheckpointID: "kp-1", ForkOf: "src", Resume: &agentstore.SandboxCapture{NodeID: "n1"}}
	warm := agentstore.SandboxCheckpointWarmth{Nodes: []string{"n2"}}
	for _, tc := range []struct {
		node, method, want string
	}{
		{"n1", vmmdWakeRestore, forkNode},
		{"n2", vmmdWakeRestore, checkpointStartWarm},
		{"n3", vmmdWakeRestore, forkRemote},
		{"n2", "COLD_BOOT", forkCold},
	} {
		if got := checkpointStartOutcome(claim, warm, tc.node, tc.method); got != tc.want {
			t.Errorf("%s/%s = %s, want %s", tc.node, tc.method, got, tc.want)
		}
	}
	claim.DiskOnly = true
	if got := checkpointStartOutcome(claim, warm, "n1", "COLD_BOOT"); got != checkpointStartDiskOnly {
		t.Errorf("a disk-only start = %s, want %s", got, checkpointStartDiskOnly)
	}
}
