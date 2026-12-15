// adr: 20261209094558 §2.4 — a writer that records a version on another
// node learns the node holding the stale copy; one volume named twice in a
// session's attachments, by name and by ID, is a validation error, not a
// broken key.
package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxNamedVolumeWriterMoves(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	writer := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node-a', instance_id='i',
		lease_token='tok', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	record := func(node string) string {
		t.Helper()
		ok, previous, err := s.RecordSandboxNamedVolumeVersion(ctx, writer.ID, "tok", agents.SandboxNamedVolumeVersionRecord{
			VolumeID: vol.ID, VersionID: uuid.NewString(), NodeID: node, SizeBytes: 2 << 30, DataChunks: 1})
		if err != nil || !ok {
			t.Fatalf("record on %s = %v, %v", node, ok, err)
		}
		return previous
	}
	if prev := record("node-a"); prev != "" {
		t.Fatalf("first version: previous %q", prev)
	}
	if prev := record("node-a"); prev != "" {
		t.Fatalf("same node: previous %q", prev)
	}
	if prev := record("node-b"); prev != "node-a" {
		t.Fatalf("moved to node-b: previous %q, want node-a", prev)
	}

	_, err = s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/a", Mode: agents.SandboxVolumeRO},
		{Volume: vol.ID, MountPath: "/b", Mode: agents.SandboxVolumeRO},
	}}))
	if !errors.Is(err, agents.ErrNamedVolumeTwice) {
		t.Fatalf("one volume twice = %v", err)
	}
}
