package sched_test

// adr: 171 — amendment 2: Run templates are node-local, so catalog keys name the node.

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

func TestRuntimeSnapshotIdentityNodeScope(t *testing.T) {
	req := sched.RuntimeSnapshotRequest{
		FCVersion: "1.17.0", Architecture: "amd64",
		Shape:        api.ExecutionSnapshotShape{Runtime: api.ExecutionRuntimeNode24, MemoryMB: 512, EphemeralDiskMB: 512},
		KernelDigest: strings.Repeat("a", 64), GuestExecutorDigest: strings.Repeat("b", 64), BaseImageDigest: strings.Repeat("c", 64),
		FormatVersion: 2,
	}
	fleet, err := req.Identity().Key()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fleet, "/node-") {
		t.Fatalf("unscoped identity changed its key: %s", fleet)
	}
	req.NodeID = "0b6a3c1e-1f2d-4c5b-9a8e-7d6c5b4a3f2e"
	bhs2, err := req.Identity().Key()
	if err != nil {
		t.Fatal(err)
	}
	if bhs2 != fleet+"/node-"+req.NodeID {
		t.Fatalf("node-scoped key = %s", bhs2)
	}
	req.NodeID = "7f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b"
	bhs3, _ := req.Identity().Key()
	if bhs3 == bhs2 {
		t.Fatal("two nodes share one template catalog key")
	}
	for _, bad := range []string{"a/b", "..", strings.Repeat("x", 65), "node 1"} {
		req.NodeID = bad
		if err := req.Identity().Validate(); !errors.Is(err, sched.ErrRuntimeSnapshotInvalid) {
			t.Fatalf("node scope %q accepted: %v", bad, err)
		}
	}
}
