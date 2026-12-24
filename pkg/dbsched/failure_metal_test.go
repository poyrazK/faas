//go:build metal && linux

// adr: 1027 — what a database node must survive on real VMs without losing
// an acknowledged commit: a full archive disk, a full volume disk, a bucket
// outage before and during a restore, a crash inside a major upgrade or a
// base backup, and every database of a node dying and waking at once. They
// share one process and run side by side.
package dbsched

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/onebox-faas/faas/pkg/dbarchive"
	"github.com/onebox-faas/faas/pkg/dbvm"
)

var (
	faultLeases  = &topLeaser{} // one host, so one set of jail identities
	faultNodesMu sync.Mutex     // guards metalNodeDisks
)

// flakyBucket is a bucket that can go away, whole or for keys from
// downFrom on.
type flakyBucket struct {
	dbarchive.Remote
	down     atomic.Bool
	downFrom atomic.Pointer[string]
	refused  atomic.Int64
}

var errBucketDown = errors.New("bucket: 503 service unavailable")

func (b *flakyBucket) refuses(key string) error {
	if from := b.downFrom.Load(); b.down.Load() || from != nil && key >= *from {
		b.refused.Add(1)
		return errBucketDown
	}
	return nil
}

func (b *flakyBucket) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	if err := b.refuses(key); err != nil {
		return err
	}
	return b.Remote.Put(ctx, key, body, size)
}

func (b *flakyBucket) Get(ctx context.Context, key string, w io.Writer) error {
	if err := b.refuses(key); err != nil {
		return err
	}
	return b.Remote.Get(ctx, key, w)
}

func (b *flakyBucket) List(ctx context.Context, prefix string) ([]string, error) {
	if b.down.Load() {
		return nil, errBucketDown
	}
	return b.Remote.List(ctx, prefix)
}

type faultCluster struct {
	t        *testing.T
	s        *Scheduler
	store    *MemStore
	nodes    map[string]*metalNode
	bucket   *flakyBucket
	password string
}

// newFaultCluster runs a scheduler over nodes; disks, by node name and
// subdirectory ("volumes", "archive"), are their sizes in MiB.
func newFaultCluster(t *testing.T, ctx context.Context, majors []int, disks map[string]map[string]int, names ...string) *faultCluster {
	t.Helper()
	workdir, guestInit := os.Getenv("FAAS_DBVM_WORKDIR"), os.Getenv("FAAS_GUEST_INIT")
	if workdir == "" || guestInit == "" {
		t.Skip("set FAAS_DBVM_WORKDIR and FAAS_GUEST_INIT to run the failure metal tests")
	}
	faultNodesMu.Lock()
	defer faultNodesMu.Unlock()
	bases := map[int]string{}
	for _, major := range majors {
		bases[major] = metalBase(ctx, t, workdir, guestInit, major)
	}
	dir := filepath.Join(workdir, names[0]+"bucket")
	_ = os.RemoveAll(dir)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	c := &faultCluster{t: t, store: NewMemStore(), nodes: map[string]*metalNode{}, password: uuid.NewString(),
		bucket: &flakyBucket{Remote: &dbarchive.FileRemote{Dir: dir}}}
	for _, name := range names {
		metalNodeDisks = func(dir string) {
			for sub, mib := range disks[name] {
				mountSmallDisk(t, filepath.Join(dir, sub), mib)
			}
		}
		n := newMetalNode(t, workdir, bases, name, 40<<30, faultLeases, c.bucket)
		metalNodeDisks = nil
		n.node.Majors, n.node.AdmissionCeilingMB = majors, 4096
		seedNodes(t, c.store, n.node)
		c.nodes[name] = n
	}
	vmm := NewGRPCVMMWithDial(nil, func(_ context.Context, target string, _ *tls.Config) (*grpc.ClientConn, error) {
		return grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	})
	t.Cleanup(func() { _ = vmm.Close() })
	c.s = New(c.store, vmm, Config{IdleTimeout: 30 * time.Minute, ReadyTimeout: 2 * time.Minute, SharedArchive: true, UpgradeLease: 5 * time.Second}, nil)
	return c
}

func mountSmallDisk(t *testing.T, path string, mib int) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mount", "-t", "tmpfs", "-o", fmt.Sprintf("size=%dm,mode=0700", mib), "tmpfs", path).CombinedOutput(); err != nil {
		t.Fatalf("mount: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("umount", "-l", path).Run() })
}

// fillDisk leaves about freeMiB on the disk under dir until the returned
// function runs.
func fillDisk(t *testing.T, dir string, freeMiB int64) func() {
	t.Helper()
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	fill := int64(st.Bavail)*st.Bsize - freeMiB<<20 //nolint:unconvert // Bsize's type differs by platform
	path := filepath.Join(dir, ".filler")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Fallocate(int(f.Fd()), 0, 0, fill); err != nil {
		t.Fatalf("fill %d MiB: %v", fill>>20, err)
	}
	return func() { _ = os.Remove(path) }
}

// database provisions one with an app role and an empty table, and logs the
// consoles its VMs left behind when the test fails.
func (c *faultCluster) database(ctx context.Context, major int, alwaysOn bool) string {
	c.t.Helper()
	id := uuid.NewString()
	c.t.Cleanup(func() { _ = c.s.Delete(context.WithoutCancel(ctx), id) })
	c.t.Cleanup(func() {
		if c.t.Failed() {
			c.logFailures(id)
		}
	})
	if _, err := c.s.Provision(ctx, ProvisionRequest{DatabaseID: id, Major: major, VcpuCount: 1, MemMiB: 384, VolumeBytes: 1 << 30,
		RestoreWindowSeconds: 3600, AlwaysOn: alwaysOn}); err != nil {
		c.t.Fatalf("provision: %v", err)
	}
	for _, sql := range []string{"CREATE ROLE app LOGIN PASSWORD '" + c.password + "'", "CREATE DATABASE app OWNER app"} {
		if resp, err := c.s.Admin(ctx, id, sql); err != nil || resp.Error != "" {
			c.t.Fatalf("admin: %+v %v", resp, err)
		}
	}
	if err := c.exec(ctx, id, "CREATE TABLE kept(n int PRIMARY KEY, pad text)"); err != nil {
		c.t.Fatal(err)
	}
	return id
}

func (c *faultCluster) logFailures(id string) {
	for name, n := range c.nodes {
		paths, _ := filepath.Glob(filepath.Join(n.rt.FailureDir(), id+"-*.log"))
		for _, path := range paths {
			body, _ := os.ReadFile(path)
			head, _, _ := strings.Cut(string(body), "\n\n")
			c.t.Logf("node %s %s: %s\n...%s", name, filepath.Base(path), head, body[max(0, len(body)-3000):])
		}
	}
}

func (c *faultCluster) runtime(ctx context.Context, id string) *dbvm.Runtime {
	c.t.Helper()
	vm, err := c.store.Get(ctx, id)
	if err != nil || c.nodes[vm.NodeID] == nil {
		c.t.Errorf("%s on node %q: %v", id, vm.NodeID, err)
		for _, n := range c.nodes {
			return n.rt
		}
	}
	return c.nodes[vm.NodeID].rt
}

func (c *faultCluster) connect(ctx context.Context, id string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig("host=dbvm user=app dbname=app sslmode=disable password=" + c.password)
	if err != nil {
		return nil, err
	}
	rt := c.runtime(ctx, id)
	cfg.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	cfg.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) { return rt.Dial(ctx, id) }
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return pgx.ConnectConfig(ctx, cfg)
}

func (c *faultCluster) exec(ctx context.Context, id, sql string, args ...any) error {
	conn, err := c.connect(ctx, id)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	_, err = conn.Exec(ctx, sql, args...)
	return err
}

// write commits rows first..last one by one, each with pad KiB of text that
// does not compress, and returns the last one acknowledged.
func (c *faultCluster) write(ctx context.Context, id string, first, last, pad int) (int, error) {
	conn, err := c.connect(ctx, id)
	if err != nil {
		return first - 1, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	for n := first; n <= last; n++ {
		stmt, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err := conn.Exec(stmt, "INSERT INTO kept SELECT $1, string_agg(md5(random()::text), '') FROM generate_series(1, $2 * 32)", n, pad)
		cancel()
		if err != nil {
			return n - 1, err
		}
	}
	return last, nil
}

// holds fails unless rows 1..acked are all there; one more may be, whose
// acknowledgement the failure cut off.
func (c *faultCluster) holds(ctx context.Context, id string, acked int) {
	c.t.Helper()
	conn, err := c.connect(ctx, id)
	if err != nil {
		c.t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var have, highest int
	if err := conn.QueryRow(ctx, "SELECT count(*) FILTER (WHERE n <= $1), coalesce(max(n), 0) FROM kept", acked).Scan(&have, &highest); err != nil {
		c.t.Fatalf("count: %v", err)
	}
	if have != acked || highest > acked+1 {
		c.t.Fatalf("%d of %d acknowledged rows, highest %d", have, acked, highest)
	}
}

// recover does what schedd's sweep and a retrying client do until the
// database serves, and returns how many wakes failed.
func (c *faultCluster) recover(ctx context.Context, id string, within time.Duration) int {
	c.t.Helper()
	failed := 0
	for deadline := time.Now().Add(within); ; time.Sleep(200 * time.Millisecond) {
		_, _ = c.s.KeepWarm(ctx)
		_, err := c.s.Wake(ctx, id)
		if err == nil {
			if err = c.exec(ctx, id, "SELECT 1"); err == nil {
				return failed
			}
		} else {
			failed++
			c.t.Logf("wake %s: %v", id[:8], err)
		}
		if time.Now().After(deadline) {
			vm, _ := c.store.Get(ctx, id)
			c.t.Fatalf("%s not back within %v: %v (record %s, %s)", id[:8], within, err, vm.State, vm.LastError)
		}
	}
}

// kill SIGKILLs a database's Firecracker, if it runs.
func (c *faultCluster) kill(ctx context.Context, id string) bool {
	vm, err := c.store.Get(ctx, id)
	if err != nil {
		return false
	}
	procs, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", "dbsched-metal-"+vm.NodeID, "db-"+id, "cgroup.procs"))
	killed := false
	for _, field := range strings.Fields(string(procs)) {
		if pid, convErr := strconv.Atoi(field); convErr == nil && err == nil {
			killed = syscall.Kill(pid, syscall.SIGKILL) == nil || killed
		}
	}
	return killed
}

func (c *faultCluster) upload(ctx context.Context, node string) (int, error) {
	return (&dbarchive.Uploader{Store: c.nodes[node].archive, Remote: c.bucket, Prefix: "native"}).RunOnce(ctx)
}

// restored starts a restore of source to target and waits for its end.
func (c *faultCluster) restored(ctx context.Context, source string, target time.Time) VM {
	c.t.Helper()
	id := uuid.NewString()
	c.t.Cleanup(func() { _ = c.s.Delete(context.WithoutCancel(ctx), id) })
	c.t.Cleanup(func() {
		if c.t.Failed() {
			c.logFailures(id)
		}
	})
	if _, err := c.s.Restore(ctx, RestoreRequest{ProvisionRequest: ProvisionRequest{DatabaseID: id, Major: 17, VcpuCount: 1, MemMiB: 384,
		VolumeBytes: 1 << 30, RestoreWindowSeconds: 3600}, Source: source, Target: target}); err != nil {
		c.t.Fatalf("restore: %v", err)
	}
	c.s.restoreWG.Wait()
	vm, err := c.store.Get(ctx, id)
	if err != nil {
		c.t.Fatal(err)
	}
	return vm
}

// The archive disk fills: writes, parks and wakes go on, a backup fails
// without a trace, and once there is space the archive has no hole.
func TestMetalFullArchiveDisk(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	c := newFaultCluster(t, ctx, []int{17}, map[string]map[string]int{"fa": {"archive": 700}}, "fa")
	n := c.nodes["fa"]
	id := c.database(ctx, 17, false)
	free := fillDisk(t, n.archiveDir, 4)
	acked, err := c.write(ctx, id, 1, 60, 1024)
	if err != nil {
		t.Fatalf("a full archive disk failed write %d: %v", acked+1, err)
	}
	if c.s.takeBackup(ctx, n.node, id) {
		t.Fatal("a backup onto a full disk was reported stored")
	}
	began := time.Now()
	if err := c.s.Park(ctx, id); err != nil {
		t.Fatalf("park: %v", err)
	}
	t.Logf("parked in %v with the archive disk full", time.Since(began).Round(time.Millisecond))
	c.recover(ctx, id, time.Minute)
	c.holds(ctx, id, acked)
	time.Sleep(time.Second)
	target, atTarget := time.Now(), acked
	time.Sleep(time.Second)
	if acked, err = c.write(ctx, id, acked+1, acked+10, 1024); err != nil {
		t.Fatal(err)
	}
	free()
	if !c.s.takeBackup(ctx, n.node, id) {
		t.Fatal("no backup once the disk had space")
	}
	vm := c.restored(ctx, id, target)
	if vm.State != StateParked {
		t.Fatalf("restore to a point inside the outage = %s, %s", vm.State, vm.LastError)
	}
	c.recover(ctx, vm.DatabaseID, time.Minute)
	c.holds(ctx, vm.DatabaseID, atTarget)
	if left, _ := filepath.Glob(filepath.Join(n.archiveDir, id, "*", ".*.tmp")); len(left) != 0 {
		t.Fatalf("unfinished files left: %v", left)
	}
}

// The disk under the volumes fills while a database has room of its own
// left: its writes fail, and once there is space it serves every row it had
// acknowledged.
func TestMetalFullVolumeDisk(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	c := newFaultCluster(t, ctx, []int{17}, map[string]map[string]int{"fv": {"volumes": 900}}, "fv")
	id := c.database(ctx, 17, true)
	acked, err := c.write(ctx, id, 1, 20, 256)
	if err != nil {
		t.Fatal(err)
	}
	free := fillDisk(t, filepath.Dir(c.nodes["fv"].rt.VolumePath(id)), 24)
	for err == nil && acked < 400 {
		acked, err = c.write(ctx, id, acked+1, acked+20, 1024)
	}
	if err == nil {
		t.Fatal("400 MiB written to a full disk")
	}
	t.Logf("the full disk stopped writes after row %d: %v", acked, err)
	// schedd keeps sweeping while the disk is full.
	for range 5 {
		_, _ = c.s.KeepWarm(ctx)
		time.Sleep(time.Second)
	}
	vm, _ := c.store.Get(ctx, id)
	t.Logf("while full: %s %s", vm.State, vm.LastError)
	free()
	began := time.Now()
	failed := c.recover(ctx, id, 2*time.Minute)
	c.holds(ctx, id, acked)
	if last, err := c.write(ctx, id, acked+2, acked+5, 256); err != nil {
		t.Fatalf("write %d once there was space: %v", last+1, err)
	}
	t.Logf("back %v after space returned, %d failed wakes", time.Since(began).Round(time.Millisecond), failed)
}

// The bucket is away: databases go on, uploads wait and then catch up, and
// a restore that needs the bucket fails rather than ends short of its data.
func TestMetalBucketOutage(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	c := newFaultCluster(t, ctx, []int{17}, nil, "ba", "bb")
	id := c.database(ctx, 17, false)
	home, _ := c.store.Get(ctx, id)
	if _, err := c.upload(ctx, home.NodeID); err != nil {
		t.Fatal(err)
	}
	c.bucket.down.Store(true)
	acked, err := c.write(ctx, id, 1, 40, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.s.Park(ctx, id); err != nil {
		t.Fatal(err)
	}
	c.recover(ctx, id, time.Minute)
	if err := c.s.Park(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n, err := c.upload(ctx, home.NodeID); err == nil || n != 0 {
		t.Fatalf("uploaded %d files to a bucket that is away: %v", n, err)
	}
	c.bucket.down.Store(false)
	if n, err := c.upload(ctx, home.NodeID); err != nil || n == 0 {
		t.Fatalf("caught up with %d files, %v", n, err)
	}
	target := time.Now()

	// The node is lost with its archive: only the bucket has the data.
	lost := c.nodes[home.NodeID].node
	lost.Lifecycle = NodeUnavailable
	seedNodes(t, c.store, lost)
	if err := os.RemoveAll(filepath.Join(c.nodes[home.NodeID].archiveDir, id)); err != nil {
		t.Fatal(err)
	}
	// The bucket goes away partway: the backup and its first WAL are
	// readable, which is enough to promote, the rest is not. The restore
	// must not call that the end of the archive.
	keys, err := c.bucket.List(ctx, "native/"+id+"/wal/")
	if err != nil || len(keys) < 4 {
		t.Fatalf("bucket WAL %v, %v", keys, err)
	}
	slices.Sort(keys)
	c.bucket.downFrom.Store(&keys[len(keys)-2])
	short := make(chan VM, 1)
	go func() { short <- c.restored(ctx, id, target) }()
	select {
	case vm := <-short:
		t.Logf("restore during the outage ended %s %s", vm.State, vm.LastError)
		if vm.State == StateParked {
			c.recover(ctx, vm.DatabaseID, time.Minute)
			c.holds(ctx, vm.DatabaseID, acked)
		}
	case <-time.After(30 * time.Second):
		t.Logf("restore waits out the outage; %d reads refused", c.bucket.refused.Load())
		c.bucket.downFrom.Store(nil)
		vm := <-short
		if vm.State != StateParked {
			t.Fatalf("restore after a short outage = %s %s", vm.State, vm.LastError)
		}
		c.recover(ctx, vm.DatabaseID, time.Minute)
		c.holds(ctx, vm.DatabaseID, acked)
	}
	c.bucket.downFrom.Store(nil)
	vm := c.restored(ctx, id, target)
	if vm.State != StateParked {
		t.Fatalf("restore with the bucket back = %s %s", vm.State, vm.LastError)
	}
	c.recover(ctx, vm.DatabaseID, time.Minute)
	c.holds(ctx, vm.DatabaseID, acked)
}

// A VM killed at any point of a major upgrade: the upgrade carries on and
// ends on the new major with every row.
func TestMetalCrashDuringUpgrade(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	c := newFaultCluster(t, ctx, []int{15, 17}, nil, "cu")
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
				_ = c.s.ResumeUpgrades(ctx)
			}
		}
	}()
	delays := []time.Duration{time.Second, 2500 * time.Millisecond, 4 * time.Second, 6 * time.Second, 8 * time.Second, 10 * time.Second}
	// pg_upgrade links for a moment only; FAAS_DBVM_UPGRADE_KILLS="8000 250 12"
	// tries 12 kills 250 ms apart from 8 s on.
	var from, step, tries int
	if n, _ := fmt.Sscan(os.Getenv("FAAS_DBVM_UPGRADE_KILLS"), &from, &step, &tries); n == 3 {
		delays = nil
		for i := range tries {
			delays = append(delays, time.Duration(from+i*step)*time.Millisecond)
		}
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for _, delay := range delays {
		id := c.database(ctx, 15, false)
		acked, err := c.write(ctx, id, 1, 50, 16)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.s.Park(ctx, id); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			began := time.Now()
			if _, err := c.s.StartUpgrade(ctx, id, 17, uuid.NewString()); err != nil {
				t.Errorf("start: %v", err)
				return
			}
			time.Sleep(delay)
			killed := c.kill(ctx, id)
			var vm VM
			for vm, _ = c.store.Get(ctx, id); vm.State == StateUpgrading && ctx.Err() == nil; vm, _ = c.store.Get(ctx, id) {
				time.Sleep(200 * time.Millisecond)
			}
			t.Logf("killed %v at %v: ended %s on %d (%s) after %v", killed, delay, vm.State, vm.Major, vm.LastError, time.Since(began).Round(time.Millisecond))
			if vm.Major != 17 {
				t.Errorf("killed at %v: still on %d, %s %s", delay, vm.Major, vm.State, vm.LastError)
				return
			}
			// A kill after the upgrade ended is an ordinary crash.
			for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
				_, _ = c.s.KeepWarm(ctx)
				if _, err := c.s.Wake(ctx, id); err == nil && c.exec(ctx, id, "SELECT 1") == nil {
					break
				}
			}
			conn, err := c.connect(ctx, id)
			if err != nil {
				t.Errorf("connect: %v", err)
				return
			}
			defer func() { _ = conn.Close(ctx) }()
			consoles, _ := filepath.Glob(filepath.Join(os.Getenv("FAAS_DBVM_WORKDIR"), "cuj", "*", "db-"+id, "console.log"))
			for _, path := range consoles {
				if body, _ := os.ReadFile(path); strings.Contains(string(body), "stopped after linking") {
					t.Logf("killed at %v: linked, went back and started over", delay)
				}
			}
			var rows int
			if err := conn.QueryRow(ctx, "SELECT count(*) FROM kept").Scan(&rows); err != nil || rows != acked {
				t.Errorf("killed at %v: %d of %d rows, %v", delay, rows, acked, err)
			}
			_ = c.s.Park(ctx, id)
		}()
	}
	wg.Wait()
}

// A VM killed while its base backup streams: no backup appears, and the
// next one restores.
func TestMetalCrashDuringBackup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	c := newFaultCluster(t, ctx, []int{17}, nil, "cb")
	n := c.nodes["cb"]
	id := c.database(ctx, 17, false)
	acked, err := c.write(ctx, id, 1, 150, 1024)
	if err != nil {
		t.Fatal(err)
	}
	backups := func() int {
		got, err := n.archive.ListBackups(id)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	before := backups()
	interrupted := 0
	for _, delay := range []time.Duration{100 * time.Millisecond, 400 * time.Millisecond, 900 * time.Millisecond} {
		done := make(chan bool, 1)
		go func() { done <- c.s.takeBackup(ctx, n.node, id) }()
		time.Sleep(delay)
		c.kill(ctx, id)
		if stored := <-done; !stored {
			interrupted++
		}
		c.recover(ctx, id, time.Minute)
		c.holds(ctx, id, acked)
	}
	time.Sleep(time.Second) // the relay ends a cut stream on its own
	if got := backups(); got != before+3-interrupted || interrupted == 0 {
		t.Fatalf("%d backups after %d, %d of 3 interrupted", got, before, interrupted)
	}
	if left, _ := filepath.Glob(filepath.Join(n.archiveDir, id, "base", ".*")); len(left) != 0 {
		t.Fatalf("interrupted backups left %v", left)
	}
	if !c.s.takeBackup(ctx, n.node, id) {
		t.Fatal("backup after the crashes failed")
	}
	time.Sleep(time.Second)
	vm := c.restored(ctx, id, time.Now())
	if vm.State != StateParked {
		t.Fatalf("restore = %s %s", vm.State, vm.LastError)
	}
	c.recover(ctx, vm.DatabaseID, time.Minute)
	c.holds(ctx, vm.DatabaseID, acked)
}

// Every database of a node dies in the middle of writes and wakes at once,
// again and again: each wake works the first time and no commit is lost.
func TestMetalCrashStorm(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	c := newFaultCluster(t, ctx, []int{17}, nil, "cs")
	const count = 6
	rounds := 5
	if v, err := strconv.Atoi(os.Getenv("FAAS_DBVM_STORM_ROUNDS")); err == nil {
		rounds = v
	}
	ids, acked := make([]string, count), make([]int, count)
	for i := range ids {
		ids[i] = c.database(ctx, 17, false)
	}
	var slowest time.Duration
	for round := range rounds {
		var wg sync.WaitGroup
		for i, id := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				last, err := c.write(ctx, id, acked[i]+1, acked[i]+100_000, 4)
				if err == nil {
					t.Errorf("round %d: writes outlived the crash", round)
				}
				acked[i] = last
			}()
		}
		time.Sleep(1500 * time.Millisecond)
		for _, id := range ids {
			c.kill(ctx, id)
		}
		wg.Wait()
		if _, err := c.s.KeepWarm(ctx); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		for i, id := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				began := time.Now()
				if _, err := c.s.Wake(ctx, id); err != nil {
					t.Errorf("round %d: wake %d: %v", round, i, err)
					return
				}
				mu.Lock()
				slowest = max(slowest, time.Since(began))
				mu.Unlock()
			}()
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		for i, id := range ids {
			c.holds(ctx, id, acked[i])
			conn, err := c.connect(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if err := conn.QueryRow(ctx, "SELECT max(n) FROM kept").Scan(&acked[i]); err != nil {
				t.Fatal(err)
			}
			_ = conn.Close(ctx)
		}
	}
	t.Logf("%d crash recoveries, slowest wake %v", count*rounds, slowest.Round(time.Millisecond))
}
