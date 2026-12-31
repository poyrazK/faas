// adr: 20261228053000 — a rollback stores the chosen version's manifest
// again, later than the newest; a volume's uploads go to its node in the
// order they came and become one version, those it refuses fail with its
// reason, and a node that cannot be reached is tried again.
package agentd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// WriteSandboxVolumeFiles answers with f.volumeAnswer.
func (f *fakeSandboxSchedd) WriteSandboxVolumeFiles(_ context.Context, req *scheddpb.WriteSandboxVolumeFilesRequest) (*scheddpb.WriteSandboxVolumeFilesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.volumeWrites = append(f.volumeWrites, req)
	if f.volumeAnswer == nil {
		return nil, status.Error(codes.Unavailable, "no node")
	}
	return f.volumeAnswer(req), nil
}

// PlaceSandboxVolumeWrite picks the preferred node and agents-7, or is an
// older schedd's.
func (f *fakeSandboxSchedd) PlaceSandboxVolumeWrite(_ context.Context, req *scheddpb.PlaceSandboxVolumeWriteRequest) (*scheddpb.PlaceSandboxVolumeWriteResponse, error) {
	if f.volumePlaceless {
		return nil, status.Error(codes.Unimplemented, "unknown method")
	}
	return &scheddpb.PlaceSandboxVolumeWriteResponse{NodeIds: []string{req.GetPreferredNodeId(), "agents-7"}}, nil
}

func (f *fakeSandboxSchedd) lastVolumeWrite() *scheddpb.WriteSandboxVolumeFilesRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.volumeWrites) == 0 {
		return nil
	}
	return f.volumeWrites[len(f.volumeWrites)-1]
}

// volumeWithVersions has one stored version per chunk hash, oldest first, the
// last its newest.
func volumeWithVersions(t *testing.T, pool *pgxpool.Pool, store *agentstore.Store, blobs *memStore, taken time.Time, hashes ...string) (agentstore.SandboxNamedVolume, []string) {
	t.Helper()
	ctx := context.Background()
	vol, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i, h := range hashes {
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state,
			size_bytes, data_chunks, stored_at) VALUES ($1, $2, $3, 'agents-1', 'end', 'stored', $4, 1, now())`,
			id, vol.ID, account, int64(volbackup.ChunkBytes)); err != nil {
			t.Fatal(err)
		}
		blobs.blob[volbackup.ManifestKey(account, vol.ID, id)], _ = json.Marshal(volbackup.Manifest{Version: 1, ID: id,
			SizeBytes: volbackup.ChunkBytes, ChunkBytes: volbackup.ChunkBytes, Chunks: []string{h}, CreatedAt: taken.Add(time.Duration(i) * time.Second)})
		ids = append(ids, id)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volumes SET latest_version_id=$2, node_id='agents-1' WHERE id=$1`, vol.ID, ids[len(ids)-1]); err != nil {
		t.Fatal(err)
	}
	return vol, ids
}

func TestSandboxVolumeRollback(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	blobs := &memStore{blob: map[string][]byte{}}
	// The node that took the newest version has a clock an hour ahead.
	taken := time.Now().Add(time.Hour)
	vol, ids := volumeWithVersions(t, pool, store, blobs, taken, "ab", "cd")
	sbx := newSandboxes(t, store, &fakeSandboxSchedd{scripts: map[string]string{}}, agentd.SandboxConfig{Workspaces: blobs})
	latest, seen := ids[1], map[string]bool{}
	for _, tc := range []struct{ to, chunk string }{{ids[0], "ab"}, {ids[1], "cd"}, {ids[0], "ab"}} {
		if _, err := store.RollbackSandboxNamedVolume(ctx, account, "data", tc.to); err != nil {
			t.Fatal(err)
		}
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
		v, _ := store.SandboxNamedVolume(ctx, account, vol.ID)
		if v.CopyFromVersionID != "" || v.LatestVersion == nil || seen[v.LatestVersion.ID] || slices.Contains(ids, v.LatestVersion.ID) {
			t.Fatalf("after the rollback to %s = %+v", tc.to, v)
		}
		before, err := volbackup.ReadManifest(ctx, blobs, account, vol.ID, latest)
		if err != nil {
			t.Fatal(err)
		}
		m, err := volbackup.ReadManifest(ctx, blobs, account, vol.ID, v.LatestVersion.ID)
		if err != nil || !slices.Equal(m.Chunks, []string{tc.chunk}) || !m.CreatedAt.After(before.CreatedAt) {
			t.Fatalf("manifest = %+v, %v; want chunk %s, later than %v", m, err, tc.chunk, before.CreatedAt)
		}
		latest = v.LatestVersion.ID
		seen[latest] = true
	}
}

// receive records an upload of path and stores its bytes.
func receive(t *testing.T, store *agentstore.Store, blobs *memStore, path string) agentstore.SandboxVolumeUpload {
	t.Helper()
	ctx := context.Background()
	u, err := store.BeginSandboxVolumeUpload(ctx, account, "data", path, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := blobs.Put(ctx, volbackup.UploadKey(account, u.ID), strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if u, err = store.ReceiveSandboxVolumeUpload(ctx, account, u.VolumeID, u.ID, 1, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSandboxVolumeUploads(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	blobs := &memStore{blob: map[string][]byte{}}
	vol, ids := volumeWithVersions(t, pool, store, blobs, time.Now(), "ab")
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	if wrote, err := sbx.WriteVolumeUploadsOnce(ctx); wrote || err != nil {
		t.Fatalf("nothing to write = %v, %v", wrote, err)
	}
	a, b := receive(t, store, blobs, "/a"), receive(t, store, blobs, "/b")

	// No node: they wait, bytes and all.
	if wrote, err := sbx.WriteVolumeUploadsOnce(ctx); !wrote || err == nil {
		t.Fatalf("without a node = %v, %v", wrote, err)
	}
	if u, _ := store.SandboxVolumeUpload(ctx, account, vol.ID, a.ID); u.State != "pending" {
		t.Fatalf("after a failed try = %+v", u)
	}
	if wrote, _ := sbx.WriteVolumeUploadsOnce(ctx); wrote {
		t.Fatal("tried again at once")
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET retry_at=NULL`); err != nil {
		t.Fatal(err)
	}

	fake.mu.Lock()
	var writers []string
	fake.volumeAnswer = func(req *scheddpb.WriteSandboxVolumeFilesRequest) *scheddpb.WriteSandboxVolumeFilesResponse {
		// Recorded before the node is asked: secretd grants it by them.
		if err := pool.QueryRow(ctx, `SELECT writer_node_ids FROM sandbox_volume_uploads WHERE id=$1`, a.ID).Scan(&writers); err != nil {
			t.Error(err)
		}
		return &scheddpb.WriteSandboxVolumeFilesResponse{NodeId: "agents-2", Stored: true, SizeBytes: 1 << 30, DataChunks: 2, UploadedBytes: 9,
			Failures: []*scheddpb.SandboxVolumeFileFailure{{UploadId: b.ID, Message: "the volume is full"}}}
	}
	fake.mu.Unlock()
	if wrote, err := sbx.WriteVolumeUploadsOnce(ctx); !wrote || err != nil {
		t.Fatalf("write = %v, %v", wrote, err)
	}
	req := fake.lastVolumeWrite()
	if req.GetVolumeId() != vol.ID || req.GetBaseVersionId() != ids[0] || req.GetPreferredNodeId() != "agents-1" || req.GetSizeGb() != 2 ||
		len(req.GetFiles()) != 2 || req.GetFiles()[0].GetPath() != "/a" || req.GetFiles()[0].GetMode() != 0o600 || req.GetFiles()[1].GetUploadId() != b.ID {
		t.Fatalf("request = %+v", req)
	}
	if want := []string{"agents-1", "agents-7"}; !slices.Equal(writers, want) || !slices.Equal(req.GetNodeIds(), want) {
		t.Fatalf("recorded %v, asked %v", writers, req.GetNodeIds())
	}
	v, _ := store.SandboxNamedVolume(ctx, account, vol.ID)
	if v.PendingUploads != 0 || v.LatestVersion == nil || v.LatestVersion.ID != req.GetVersionId() {
		t.Fatalf("after = %+v", v)
	}
	if u, _ := store.SandboxVolumeUpload(ctx, account, vol.ID, a.ID); u.State != "applied" || u.VersionID != req.GetVersionId() {
		t.Fatalf("a = %+v", u)
	}
	if u, _ := store.SandboxVolumeUpload(ctx, account, vol.ID, b.ID); u.State != "failed" || u.Error != "the volume is full" {
		t.Fatalf("b = %+v", u)
	}
	for _, id := range []string{a.ID, b.ID} {
		if blobs.blob[volbackup.UploadKey(account, id)] != nil {
			t.Fatalf("upload %s's bytes were kept", id)
		}
	}

	// The sweep forgets old uploads and one apid gave up on, bytes first.
	left, err := store.BeginSandboxVolumeUpload(ctx, account, "data", "/c", 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_ = blobs.Put(ctx, volbackup.UploadKey(account, left.ID), strings.NewReader("x"))
	if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET updated_at=now()-interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_volume_uploads`).Scan(&rows); err != nil || rows != 0 ||
		blobs.blob[volbackup.UploadKey(account, left.ID)] != nil {
		t.Fatalf("after the sweep: %d rows, %v", rows, err)
	}
}

// An answer that names neither a version nor every file's failure is not
// taken for one.
func TestSandboxVolumeUploadsUnexplainedAnswer(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	blobs := &memStore{blob: map[string][]byte{}}
	vol, ids := volumeWithVersions(t, pool, store, blobs, time.Now(), "ab")
	fake := &fakeSandboxSchedd{scripts: map[string]string{}, volumeAnswer: func(*scheddpb.WriteSandboxVolumeFilesRequest) *scheddpb.WriteSandboxVolumeFilesResponse {
		return &scheddpb.WriteSandboxVolumeFilesResponse{NodeId: "agents-1"}
	}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	u := receive(t, store, blobs, "/a")
	if wrote, err := sbx.WriteVolumeUploadsOnce(ctx); !wrote || err == nil {
		t.Fatalf("write = %v, %v", wrote, err)
	}
	got, _ := store.SandboxVolumeUpload(ctx, account, vol.ID, u.ID)
	if v, _ := store.SandboxNamedVolume(ctx, account, vol.ID); got.State != "pending" || v.LatestVersion.ID != ids[0] {
		t.Fatalf("upload %+v, volume %+v", got, v)
	}
}

// A damaged newest version does not keep a volume from being rolled back; a
// damaged target ends the rollback instead of holding the volume.
func TestSandboxVolumeRollbackOfADamagedVolume(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	blobs := &memStore{blob: map[string][]byte{}}
	vol, ids := volumeWithVersions(t, pool, store, blobs, time.Now(), "ab", "cd")
	blobs.blob[volbackup.ManifestKey(account, vol.ID, ids[1])] = []byte("{")
	sbx := newSandboxes(t, store, &fakeSandboxSchedd{scripts: map[string]string{}}, agentd.SandboxConfig{Workspaces: blobs})
	back := func(to string) agentstore.SandboxNamedVolume {
		t.Helper()
		if _, err := store.RollbackSandboxNamedVolume(ctx, account, "data", to); err != nil {
			t.Fatal(err)
		}
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
		v, _ := store.SandboxNamedVolume(ctx, account, vol.ID)
		if v.CopyFromVersionID != "" || v.LatestVersion == nil {
			t.Fatalf("after the rollback to %s = %+v", to, v)
		}
		return v
	}
	good := back(ids[0]).LatestVersion.ID
	if m, err := volbackup.ReadManifest(ctx, blobs, account, vol.ID, good); err != nil || !slices.Equal(m.Chunks, []string{"ab"}) {
		t.Fatalf("over a damaged version = %+v, %v", m, err)
	}
	if v := back(ids[1]); v.LatestVersion.ID != good {
		t.Fatalf("to a damaged version = %+v", v.LatestVersion)
	}
}

// The volume was deleted while a node stored its version: nothing of it stays.
func TestSandboxVolumeUploadsUnrecordedVersion(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	blobs := &memStore{blob: map[string][]byte{}}
	vol, _ := volumeWithVersions(t, pool, store, blobs, time.Now(), "ab")
	var key string
	fake := &fakeSandboxSchedd{scripts: map[string]string{}, volumeAnswer: func(req *scheddpb.WriteSandboxVolumeFilesRequest) *scheddpb.WriteSandboxVolumeFilesResponse {
		key = volbackup.ManifestKey(account, vol.ID, req.GetVersionId())
		_ = blobs.Put(ctx, key, strings.NewReader("{}"))
		if _, err := store.DeleteSandboxNamedVolume(ctx, account, "data"); err != nil {
			t.Error(err)
		}
		return &scheddpb.WriteSandboxVolumeFilesResponse{NodeId: "agents-1", Stored: true, SizeBytes: 1, DataChunks: 1}
	}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	receive(t, store, blobs, "/a")
	if wrote, err := sbx.WriteVolumeUploadsOnce(ctx); !wrote || err != nil {
		t.Fatalf("write = %v, %v", wrote, err)
	}
	if err := sbx.SweepOnce(ctx); err != nil || blobs.blob[key] == nil {
		t.Fatalf("swept while it may still be written: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET claimed_until=now()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if err := sbx.SweepOnce(ctx); err != nil || blobs.blob[key] != nil {
		t.Fatalf("the unrecorded version was kept (%v)", err)
	}
}

// adr: 20261228053000 amendment 1 — deletes, moves and new directories go to
// the node with the uploads, in order; a schedd that cannot place the write
// picks its node as it did.
func TestSandboxVolumeEdits(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	blobs := &memStore{blob: map[string][]byte{}}
	volumeWithVersions(t, pool, store, blobs, time.Now(), "ab")
	fake := &fakeSandboxSchedd{scripts: map[string]string{}, volumePlaceless: true, volumeAnswer: func(*scheddpb.WriteSandboxVolumeFilesRequest) *scheddpb.WriteSandboxVolumeFilesResponse {
		return &scheddpb.WriteSandboxVolumeFilesResponse{NodeId: "agents-1", Stored: true, SizeBytes: 1, DataChunks: 1}
	}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	receive(t, store, blobs, "/a")
	for _, e := range []agentstore.SandboxVolumeEdit{{Operation: "move", Path: "/a", ToPath: "/b"}, {Operation: "delete", Path: "/d", Recursive: true}, {Operation: "mkdir", Path: "/e"}} {
		if _, err := store.EditSandboxVolumeFiles(ctx, account, "data", e); err != nil {
			t.Fatal(err)
		}
	}
	if wrote, err := sbx.WriteVolumeUploadsOnce(ctx); !wrote || err != nil {
		t.Fatalf("write = %v, %v", wrote, err)
	}
	var got []string
	for _, f := range fake.lastVolumeWrite().GetFiles() {
		got = append(got, fmt.Sprintf("%s %s %s %v", f.GetOperation(), f.GetPath(), f.GetToPath(), f.GetRecursive()))
	}
	if want := []string{"upload /a  false", "move /a /b false", "delete /d  true", "mkdir /e  false"}; !slices.Equal(got, want) || len(fake.lastVolumeWrite().GetNodeIds()) != 0 {
		t.Fatalf("sent %q", got)
	}
}
