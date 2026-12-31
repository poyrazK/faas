//go:build metal && linux

// adr: 1027 — with the source's node and the bucket both gone, a
// point-in-time restore onto another node recovers from the off-site
// mirror alone, including what the lost node never mirrored itself:
// schedd's lost-node sweep has another node copy it across.
package dbsched

import (
	"context"
	"crypto/tls"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/onebox-faas/faas/pkg/dbarchive"
)

// promotedMirror is a mirror made the bucket: its keys keep the mirror's
// prefix.
type promotedMirror struct{ dbarchive.Remote }

func promotedKey(key string) string { return "dr" + strings.TrimPrefix(key, "native") }

func (m promotedMirror) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	return m.Remote.Put(ctx, promotedKey(key), body, size)
}

func (m promotedMirror) Get(ctx context.Context, key string, w io.Writer) error {
	return m.Remote.Get(ctx, promotedKey(key), w)
}

func (m promotedMirror) Delete(ctx context.Context, key string) error {
	return m.Remote.Delete(ctx, promotedKey(key))
}

func (m promotedMirror) List(ctx context.Context, prefix string) ([]string, error) {
	keys, err := m.Remote.List(ctx, promotedKey(prefix))
	for i, key := range keys {
		keys[i] = "native" + strings.TrimPrefix(key, "dr")
	}
	return keys, err
}

func (m promotedMirror) Sizes(ctx context.Context, prefix string) (map[string]int64, error) {
	sizes, err := m.Remote.Sizes(ctx, promotedKey(prefix))
	out := make(map[string]int64, len(sizes))
	for key, size := range sizes {
		out["native"+strings.TrimPrefix(key, "dr")] = size
	}
	return out, err
}

func TestMetalRestoreFromTheMirrorAfterLosingTheBucket(t *testing.T) {
	workdir, base, guestInit := os.Getenv("FAAS_DBVM_WORKDIR"), os.Getenv("FAAS_DBVM_BASE"), os.Getenv("FAAS_GUEST_INIT")
	if workdir == "" || base == "" && guestInit == "" {
		t.Skip("set FAAS_DBVM_WORKDIR and FAAS_DBVM_BASE or FAAS_GUEST_INIT to run the scheduler metal test")
	}
	if base == "" {
		base = metalBase(context.Background(), t, workdir, guestInit, 17)
	}
	bucket, mirror := &dbarchive.FileRemote{Dir: filepath.Join(workdir, "mrbucket")}, &dbarchive.FileRemote{Dir: filepath.Join(workdir, "mrmirror")}
	for _, dir := range []string{bucket.Dir, mirror.Dir} {
		_ = os.RemoveAll(dir)
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	leases := &topLeaser{}
	a := newMirroredMetalNode(t, workdir, map[int]string{17: base}, "ma", 20<<30, leases, bucket, mirror)
	// The bucket is gone with its account, and node B's bucket is now the
	// mirror (runbook, "Losing the bucket"). Until then a restore that may
	// end with the archive waits: only the lost bucket could say whether it
	// held more than the mirror.
	b := newMetalNode(t, workdir, map[int]string{17: base}, "mb", 10<<30, leases, promotedMirror{mirror})
	store := NewMemStore()
	seedNodes(t, store, a.node, b.node)
	vmm := NewGRPCVMMWithDial(nil, func(ctx context.Context, target string, _ *tls.Config) (*grpc.ClientConn, error) {
		return grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	})
	t.Cleanup(func() { _ = vmm.Close() })
	s := New(store, vmm, Config{IdleTimeout: time.Minute, ReadyTimeout: time.Minute, SharedArchive: true}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	source, restored := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		cleanup := context.Background()
		_ = b.rt.Stop(cleanup, restored)
		_ = b.rt.DeleteVolume(cleanup, restored)
		_ = a.rt.Stop(cleanup, source)
		_ = a.rt.DeleteVolume(cleanup, source)
	})
	if vm, err := s.Provision(ctx, ProvisionRequest{DatabaseID: source, Major: 17, VcpuCount: 1, MemMiB: 384, VolumeBytes: 1 << 30}); err != nil || vm.NodeID != "ma" {
		t.Fatalf("provision = %+v, %v", vm, err)
	}
	password := uuid.NewString()
	for _, sql := range []string{"CREATE ROLE app LOGIN PASSWORD '" + password + "'", "CREATE DATABASE app OWNER app"} {
		if resp, err := s.Admin(ctx, source, sql); err != nil || resp.Error != "" {
			t.Fatalf("admin: %+v %v", resp, err)
		}
	}
	query(ctx, t, a.rt, source, password, "CREATE TABLE kept(v text); INSERT INTO kept SELECT 'row ' || g FROM generate_series(1, 3000) g")
	// Parking drains the archive; both uploaders ship it off the node.
	if err := s.Park(ctx, source); err != nil {
		t.Fatal(err)
	}
	if _, err := (&dbarchive.Uploader{Store: a.archive, Remote: bucket, Prefix: "native"}).RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := a.offsite.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	target := time.Now()

	// Node A is lost, archive disk and all.
	lostNode := a.node
	lostNode.Lifecycle = NodeUnavailable
	seedNodes(t, store, lostNode)
	if err := os.RemoveAll(filepath.Join(a.archiveDir, source)); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	vm, err := s.Restore(ctx, RestoreRequest{
		ProvisionRequest: ProvisionRequest{DatabaseID: restored, Major: 17, VcpuCount: 1, MemMiB: 384, VolumeBytes: 1 << 30, RestoreWindowSeconds: 3600},
		Source:           source, Target: target,
	})
	if err != nil || vm.NodeID != "mb" {
		t.Fatalf("restore = %+v, %v; want placement on mb", vm, err)
	}
	s.restoreWG.Wait()
	if vm, err = store.Get(ctx, restored); err != nil || vm.State != StateParked || !vm.Bootstrapped {
		t.Fatalf("restored = %+v, %v", vm, err)
	}
	took := time.Since(started)
	if _, err := s.Wake(ctx, restored); err != nil {
		t.Fatal(err)
	}
	if n := query(ctx, t, b.rt, restored, password, "SELECT count(*)::text FROM kept"); n != "3000" {
		t.Fatalf("rows restored from the mirror = %s", n)
	}
	t.Logf("restored onto mb from the off-site mirror alone in %v", took.Round(time.Millisecond))
}

func TestMetalLostNodesUnmirroredArchiveIsBackfilled(t *testing.T) {
	workdir, base, guestInit := os.Getenv("FAAS_DBVM_WORKDIR"), os.Getenv("FAAS_DBVM_BASE"), os.Getenv("FAAS_GUEST_INIT")
	if workdir == "" || base == "" && guestInit == "" {
		t.Skip("set FAAS_DBVM_WORKDIR and FAAS_DBVM_BASE or FAAS_GUEST_INIT to run the scheduler metal test")
	}
	if base == "" {
		base = metalBase(context.Background(), t, workdir, guestInit, 17)
	}
	bucket, mirror := &dbarchive.FileRemote{Dir: filepath.Join(workdir, "bfbucket")}, &dbarchive.FileRemote{Dir: filepath.Join(workdir, "bfmirror")}
	for _, dir := range []string{bucket.Dir, mirror.Dir} {
		_ = os.RemoveAll(dir)
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	leases := &topLeaser{}
	// ba runs the database and is lost before its mirror pass; bb prunes
	// its bucket archive for schedd and backfills the mirror; bc, whose
	// bucket is now the mirror, restores from it.
	a := newMirroredMetalNode(t, workdir, map[int]string{17: base}, "ba", 20<<30, leases, bucket, mirror)
	b := newMirroredMetalNode(t, workdir, map[int]string{17: base}, "bb", 10<<30, leases, bucket, mirror)
	c := newMetalNode(t, workdir, map[int]string{17: base}, "bc", 10<<30, leases, promotedMirror{mirror})
	store := NewMemStore()
	seedNodes(t, store, a.node, b.node, c.node)
	vmm := NewGRPCVMMWithDial(nil, func(ctx context.Context, target string, _ *tls.Config) (*grpc.ClientConn, error) {
		return grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	})
	t.Cleanup(func() { _ = vmm.Close() })
	s := New(store, vmm, Config{IdleTimeout: time.Minute, ReadyTimeout: time.Minute, SharedArchive: true}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	source, restored := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		cleanup := context.Background()
		for _, n := range []*metalNode{a, c} {
			for _, id := range []string{source, restored} {
				_ = n.rt.Stop(cleanup, id)
				_ = n.rt.DeleteVolume(cleanup, id)
			}
		}
	})
	if vm, err := s.Provision(ctx, ProvisionRequest{DatabaseID: source, Major: 17, VcpuCount: 1, MemMiB: 384, VolumeBytes: 1 << 30, RestoreWindowSeconds: 3600}); err != nil || vm.NodeID != "ba" {
		t.Fatalf("provision = %+v, %v", vm, err)
	}
	password := uuid.NewString()
	for _, sql := range []string{"CREATE ROLE app LOGIN PASSWORD '" + password + "'", "CREATE DATABASE app OWNER app"} {
		if resp, err := s.Admin(ctx, source, sql); err != nil || resp.Error != "" {
			t.Fatalf("admin: %+v %v", resp, err)
		}
	}
	query(ctx, t, a.rt, source, password, "CREATE TABLE kept(v text); INSERT INTO kept SELECT 'row ' || g FROM generate_series(1, 3000) g")
	if err := s.Park(ctx, source); err != nil {
		t.Fatal(err)
	}
	if _, err := (&dbarchive.Uploader{Store: a.archive, Remote: bucket, Prefix: "native"}).RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	target := time.Now()

	// ba is lost before it mirrored anything.
	lostNode := a.node
	lostNode.Lifecycle = NodeUnavailable
	seedNodes(t, store, lostNode)
	if err := os.RemoveAll(filepath.Join(a.archiveDir, source)); err != nil {
		t.Fatal(err)
	}
	if keys, _ := mirror.List(ctx, "dr/"+source+"/"); len(keys) != 0 {
		t.Fatalf("the mirror already holds %d objects", len(keys))
	}
	if n, err := s.PruneLostArchives(ctx); err != nil || n != 1 {
		t.Fatalf("lost-node sweep = %d, %v", n, err)
	}
	if _, err := b.offsite.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	bucketKeys, _ := bucket.List(ctx, "native/"+source+"/")
	mirrorKeys, _ := mirror.List(ctx, "dr/"+source+"/")
	if len(bucketKeys) == 0 || len(mirrorKeys) != len(bucketKeys) {
		t.Fatalf("mirror holds %d objects, bucket %d; want all of them backfilled", len(mirrorKeys), len(bucketKeys))
	}

	// The bucket is gone too: bc restores from the mirror alone.
	seedNodes(t, store, Node{ID: "bb", TargetURL: b.node.TargetURL, AdmissionCeilingMB: 2048, VolumeCapacityBytes: 10 << 30, Lifecycle: NodeDraining})
	vm, err := s.Restore(ctx, RestoreRequest{
		ProvisionRequest: ProvisionRequest{DatabaseID: restored, Major: 17, VcpuCount: 1, MemMiB: 384, VolumeBytes: 1 << 30, RestoreWindowSeconds: 3600},
		Source:           source, Target: target,
	})
	if err != nil || vm.NodeID != "bc" {
		t.Fatalf("restore = %+v, %v; want placement on bc", vm, err)
	}
	s.restoreWG.Wait()
	if vm, err = store.Get(ctx, restored); err != nil || vm.State != StateParked {
		t.Fatalf("restored = %+v, %v", vm, err)
	}
	if _, err := s.Wake(ctx, restored); err != nil {
		t.Fatal(err)
	}
	if n := query(ctx, t, c.rt, restored, password, "SELECT count(*)::text FROM kept"); n != "3000" {
		t.Fatalf("rows restored from the backfilled mirror = %s", n)
	}
	t.Logf("backfilled %d objects of a lost node's archive into the mirror; restored all 3000 rows from it", len(mirrorKeys))
}
