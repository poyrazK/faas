// adr: 20261209094558 §2.5 — a pause that stored no version of a written
// volume pins the resume to the pause's node, and a paused writer answers no
// version request; the sweep deletes no version a create attached after it
// listed the version.
package agents_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxNamedVolumePauseVersions(t *testing.T) {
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
	setState := func(state string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state=$2, node_id='node-a', instance_id='i',
			lease_token='tok', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, writer.ID, state); err != nil {
			t.Fatal(err)
		}
	}
	setState("ready")
	if _, requested, err := s.RequestSandboxNamedVolumeVersion(ctx, account, "data"); err != nil || !requested {
		t.Fatalf("request from a running writer = %v, %v", requested, err)
	}
	setState("pausing")
	// The pause stored no version: the request is answered by the newest
	// version, and the resume stays on the pause's node.
	if err := s.MarkSandboxPauseVersions(ctx, writer.ID, nil); err != nil {
		t.Fatal(err)
	}
	atts, err := s.SandboxVolumeAttachments(ctx, writer.ID)
	if err != nil || len(atts) != 1 || atts[0].PauseVersionMissingAt.IsZero() {
		t.Fatalf("attachments after a pause without a version = %+v, %v", atts, err)
	}
	v, requested, err := s.RequestSandboxNamedVolumeVersion(ctx, account, "data")
	if err != nil || requested || v.VersionRequestedAt != nil {
		t.Fatalf("request from a pausing writer = %v %v, %v", requested, v.VersionRequestedAt, err)
	}
	if err := s.MarkSandboxPauseVersions(ctx, writer.ID, []string{vol.ID}); err != nil {
		t.Fatal(err)
	}
	if atts, _ := s.SandboxVolumeAttachments(ctx, writer.ID); len(atts) != 1 || !atts[0].PauseVersionMissingAt.IsZero() {
		t.Fatalf("attachments after a pause with its version = %+v", atts)
	}
}

func TestSandboxNamedVolumeSweepKeepsAttached(t *testing.T) {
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
	old, newest := uuid.NewString(), uuid.NewString()
	for _, id := range []string{old, newest} {
		if ok, _, err := s.RecordSandboxNamedVolumeVersion(ctx, writer.ID, "tok", agents.SandboxNamedVolumeVersionRecord{
			VolumeID: vol.ID, VersionID: id, NodeID: "node-a", SizeBytes: 2 << 30, DataChunks: 1}); err != nil || !ok {
			t.Fatalf("record %s = %v, %v", id, ok, err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volume_versions SET created_at=now()-interval '48 hours' WHERE id=$1`, old); err != nil {
		t.Fatal(err)
	}
	// The sweep listed the old version; a reader attaches it before the
	// sweep marks it.
	reader := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO, Version: old},
	}})
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, old); err != nil || marked {
		t.Fatalf("mark an attached version = %v, %v", marked, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, reader.ID); err != nil {
		t.Fatal(err)
	}
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, old); err != nil || !marked {
		t.Fatalf("mark a version no live reader attaches = %v, %v", marked, err)
	}
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, newest); err != nil || marked {
		t.Fatalf("mark the newest version = %v, %v", marked, err)
	}
}
