// adr: 20261209094558 §2 — a named volume has one writer at a time, taken
// with the session's admission; readers attach a stored version fixed at
// create; a volume in use is neither grown nor deleted; a session holding
// named volumes is neither forked nor checkpointed.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxNamedVolumes(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()

	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 4,
		Labels: map[string]string{"team": "ml"}, Max: 2})
	if err != nil || vol.Name != "data" || vol.SizeGB != 4 || vol.Labels["team"] != "ml" || vol.LatestVersion != nil || vol.WriterSessionID != "" {
		t.Fatalf("create = %+v, %v", vol, err)
	}
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 1, Max: 2}); !errors.Is(err, agents.ErrNamedVolumeExists) {
		t.Fatalf("same name = %v", err)
	}
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "weights", SizeGB: 1, Max: 2}); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "third", SizeGB: 1, Max: 2}); !errors.As(err, &limit) || limit.Limit != "SandboxNamedVolumesMax" {
		t.Fatalf("over the cap = %v", err)
	}
	if list, err := s.SandboxNamedVolumes(ctx, account, 10); err != nil || len(list) != 2 || list[0].Name != "weights" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// The writer takes the lease with its admission.
	writer := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}})
	if got, _ := s.SandboxNamedVolume(ctx, account, vol.ID); got.WriterSessionID != writer.ID {
		t.Fatalf("writer = %q, want %q", got.WriterSessionID, writer.ID)
	}
	_, err = s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: vol.ID, MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}}))
	var inUse *agents.NamedVolumeInUseError
	if !errors.As(err, &inUse) || inUse.Writer != writer.ID || !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("second writer = %v", err)
	}
	// A refused writer admits nothing: a batch is all or nothing.
	if _, err := s.CreateSandboxes(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "weights", MountPath: "/w", Mode: agents.SandboxVolumeRW},
	}}), 2); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("two writers in a batch = %v", err)
	}
	if got, _ := s.SandboxNamedVolume(ctx, account, "weights"); got.WriterSessionID != "" {
		t.Fatalf("refused batch kept the lease: %+v", got)
	}

	// Readers attach the newest stored version, or the one they name.
	reader := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO},
		{Volume: "weights", MountPath: "/models/w", Mode: agents.SandboxVolumeRO},
	}})
	atts, err := s.SandboxVolumeAttachments(ctx, reader.ID)
	if err != nil || len(atts) != 2 || atts[0].VolumeID != vol.ID || atts[0].VersionID != "" || atts[1].Position != 1 ||
		atts[1].MountPath != "/models/w" || atts[1].Mode != agents.SandboxVolumeRO {
		t.Fatalf("attachments = %+v, %v", atts, err)
	}
	version := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at)
		VALUES ($1, $2, $3, 'node', 'requested', 'stored', now())`, version, vol.ID, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volumes SET latest_version_id=$1 WHERE id=$2`, version, vol.ID); err != nil {
		t.Fatal(err)
	}
	pinned := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO},
	}})
	if atts, _ := s.SandboxVolumeAttachments(ctx, pinned.ID); len(atts) != 1 || atts[0].VersionID != version {
		t.Fatalf("newest version = %+v", atts)
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO, Version: uuid.NewString()},
	}})); !errors.Is(err, agents.ErrNamedVolumeVersionNotFound) {
		t.Fatalf("unknown version = %v", err)
	}
	if versions, err := s.SandboxNamedVolumeVersions(ctx, account, "data", 10); err != nil || len(versions) != 1 || versions[0].ID != version {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	if got, _ := s.SandboxNamedVolume(ctx, account, "data"); got.LatestVersion == nil || got.LatestVersion.ID != version {
		t.Fatalf("latest version = %+v", got.LatestVersion)
	}

	// In use: no grow, no delete.
	if _, err := s.GrowSandboxNamedVolume(ctx, account, "data", 8); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("grow with a writer = %v", err)
	}
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "weights"); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("delete while read = %v", err)
	}
	if _, err := s.GrowSandboxNamedVolume(ctx, account, "weights", 0); !errors.Is(err, agents.ErrNamedVolumeShrink) {
		t.Fatalf("shrink = %v", err)
	}
	if got, err := s.GrowSandboxNamedVolume(ctx, account, "weights", 3); err != nil || got.SizeGB != 3 {
		t.Fatalf("grow = %+v, %v", got, err)
	}

	// A session holding named volumes is neither forked nor checkpointed.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node', instance_id='instance',
		lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, reader.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: reader.ID, Count: 1,
		Kind: reader.Kind, QueuedMax: 100, ExpiresAt: time.Now().Add(time.Hour)}); !errors.Is(err, agents.ErrSandboxVolumeAttached) {
		t.Fatalf("fork = %v", err)
	}
	if _, err := s.CreateSandboxCheckpoint(ctx, agents.SandboxCheckpointCreate{AccountID: account, SessionID: reader.ID,
		Name: "ckpt", Max: 10}); !errors.Is(err, agents.ErrSandboxVolumeAttached) {
		t.Fatalf("checkpoint = %v", err)
	}

	// Once the readers end, the volume deletes and frees its name.
	for _, id := range []string{reader.ID} {
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	if id, err := s.DeleteSandboxNamedVolume(ctx, account, "weights"); err != nil || id == "" {
		t.Fatalf("delete = %q, %v", id, err)
	}
	if _, err := s.SandboxNamedVolume(ctx, account, "weights"); !errors.Is(err, agents.ErrNamedVolumeNotFound) {
		t.Fatalf("deleted volume = %v", err)
	}
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "weights", SizeGB: 1, Max: 2}); err != nil {
		t.Fatalf("name reuse = %v", err)
	}
}
