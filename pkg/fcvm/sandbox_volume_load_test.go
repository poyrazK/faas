package fcvm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// adr: 20261227150000 — a volume loads on demand; until it is whole, no
// backup, fork or restart may take a chunk it lacks for zeros.

const loadChunk = int64(volbackup.ChunkBytes)

// openGate lets every access through: these tests ask for chunks themselves.
type openGate struct {
	mu      sync.Mutex
	watched map[string]bool
}

func (g *openGate) Watch(p string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.watched == nil {
		g.watched = map[string]bool{}
	}
	g.watched[p] = true
	return nil
}
func (g *openGate) Unwatch(string) error { return nil }
func (g *openGate) Close() error         { return nil }

// heldStore holds chunk reads until released, and can fail them.
type heldStore struct {
	storage.StorageBackend
	mu      sync.Mutex
	open    map[string]bool // chunk hashes let through
	all     bool
	fail    error
	changed chan struct{}
}

func newHeldStore(b storage.StorageBackend) *heldStore {
	return &heldStore{StorageBackend: b, open: map[string]bool{}, changed: make(chan struct{})}
}

func (s *heldStore) let(hashes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hashes {
		s.open[h] = true
	}
	s.all = s.all || len(hashes) == 0
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *heldStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	_, hash, chunk := strings.Cut(key, "/chunks/")
	for chunk {
		s.mu.Lock()
		ok, fail, changed := s.all || s.open[hash], s.fail, s.changed
		s.mu.Unlock()
		if ok {
			break
		}
		if fail != nil {
			return nil, fail
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.StorageBackend.Get(ctx, key)
}

func withLoader(v *SandboxVolumes, store storage.StorageBackend, boot string) *volumeLoader {
	v.loader = &volumeLoader{SandboxVolumeLoads: SandboxVolumeLoads{Store: store}, gate: &openGate{}, bootID: boot,
		byPath: map[string]*volumeLoad{}, byFile: map[volumeFileID]*volumeLoad{}}
	return v.loader
}

// loadingFixture is a volume with data in chunks 0, 1 and 3, backed up as
// b1, and a second node loading it with its chunk downloads held.
func loadingFixture(t *testing.T) (node *SandboxVolumes, held *heldStore, m volbackup.Manifest, path string) {
	t.Helper()
	v, store, _, write := volumeFixture(t)
	write(0, "zero")
	write(loadChunk+100, "one")
	write(3*loadChunk, "three")
	b, err := v.Backup(context.Background(), store, backupAccount, backupSandbox, "b1")
	if err != nil {
		t.Fatal(err)
	}
	node, held = NewSandboxVolumes(t.TempDir()), newHeldStore(store)
	node.run = (&volumeRuns{}).run
	withLoader(node, held, "boot-1")
	// Without on-demand loading this waits for the held chunks.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path, err = node.RestoreBackupFrom(ctx, held, backupAccount, backupSandbox, backupSandbox, "b1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { node.loader.stop(path) })
	return node, held, b.Manifest, path
}

func readString(t *testing.T, path string, off int64, n int) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, n)
	if _, err := f.ReadAt(b, off); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func waitLoaded(t *testing.T, v *SandboxVolumes, sandbox string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); v.Loading(backupAccount, sandbox); {
		if time.Now().After(deadline) {
			t.Fatal("the volume did not finish loading")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The journal of a loading volume is replayed by the real e2fsck, with no
// terminal and without loading the rest.
func TestReplayJournalOfALoadingVolume(t *testing.T) {
	for _, tool := range []string{"mkfs.ext4", "e2fsck"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	node := NewSandboxVolumes(t.TempDir())
	path, err := node.Path(backupAccount, backupSandbox)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mkfs.ext4", "-q", "-F", path, "64M").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.WriteFile(path+volumeLoadingSuffix, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run, args := node.run, ""
	node.run = func(ctx context.Context, name string, a ...string) ([]byte, error) {
		args = strings.Join(a, " ")
		return run(ctx, name, a...)
	}
	for _, loading := range []bool{true, false} {
		if err := node.ReplayJournal(context.Background(), backupAccount, backupSandbox); err != nil {
			t.Fatalf("loading %v: %v", loading, err)
		}
		if strings.Contains(args, "journal_only") != loading {
			t.Fatalf("loading %v: e2fsck %s", loading, args)
		}
		_ = os.Remove(path + volumeLoadingSuffix)
	}
}

func TestVolumeLoadStartsAtOnceAndLoadsWhatIsTouched(t *testing.T) {
	node, held, m, path := loadingFixture(t)
	if !node.Loading(backupAccount, backupSandbox) {
		t.Fatal("the volume is not loading")
	}
	if info, err := os.Stat(path); err != nil || info.Size() != m.SizeBytes {
		t.Fatalf("placed volume: %v, %v", info, err)
	}
	ld := node.loader.at(path)
	touched := make(chan error, 1)
	go func() { touched <- node.loader.ensure(ld.id, loadChunk+100, 3) }()
	select {
	case err := <-touched:
		t.Fatalf("an access went through before its chunk was there: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	held.let(m.Chunks[1])
	if err := <-touched; err != nil {
		t.Fatal(err)
	}
	if got := readString(t, path, loadChunk+100, 3); got != "one" {
		t.Fatalf("read %q", got)
	}
	// A chunk of zeros in the backup is never waited for.
	if err := node.loader.ensure(ld.id, 2*loadChunk, 4096); err != nil {
		t.Fatal(err)
	}
	held.let()
	waitLoaded(t, node, backupSandbox)
	if got := readString(t, path, 3*loadChunk, 5); got != "three" {
		t.Fatalf("read %q", got)
	}
	if err := node.loader.ensure(ld.id, 0, 0); err != nil {
		t.Fatalf("an access held as the load ended: %v", err)
	}
}

func TestVolumeLoadBackupNamesUnloadedChunks(t *testing.T) {
	ctx := context.Background()
	node, held, m, path := loadingFixture(t)
	ld := node.loader.at(path)
	held.let(m.Chunks[1])
	if err := node.loader.ensure(ld.id, loadChunk, 1); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("ONE"), loadChunk+100); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	p, err := node.PrepareBackup(backupAccount, backupSandbox, "b2")
	if err != nil {
		t.Fatal(err)
	}
	// The load ends between the clone and its upload: the clone still lacks
	// what it lacked.
	held.let()
	waitLoaded(t, node, backupSandbox)
	b2, err := p.Upload(ctx, held)
	if err != nil {
		t.Fatal(err)
	}
	if b2.Manifest.Chunks[0] != m.Chunks[0] || b2.Manifest.Chunks[3] != m.Chunks[3] || b2.Manifest.Chunks[1] == m.Chunks[1] {
		t.Fatalf("b2 chunks = %.8v, b1 = %.8v", b2.Manifest.Chunks[:4], m.Chunks[:4])
	}
	// The next one compares with a clone that has holes.
	b3, err := node.Backup(ctx, held, backupAccount, backupSandbox, "b3")
	if err != nil {
		t.Fatal(err)
	}
	for i := range b2.Manifest.Chunks {
		if b2.Manifest.Chunks[i] != b3.Manifest.Chunks[i] {
			t.Fatalf("chunk %d differs between b2 and b3 of an unchanged volume", i)
		}
	}
	if left := backupFiles(t, path, volumeLoadingPartialInfix+"*"); len(left) != 0 {
		t.Fatalf("partial records left: %v", left)
	}
	fresh := NewSandboxVolumes(t.TempDir())
	out, err := fresh.RestoreBackup(ctx, held, backupAccount, backupSandbox, "b3")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(path)
	if got, _ := os.ReadFile(out); !bytes.Equal(want, got) {
		t.Fatal("the restored backup differs from the volume")
	}
}

func TestVolumeLoadForkOfALoadingVolume(t *testing.T) {
	const fork = "33333333-3333-3333-3333-333333333333"
	node, held, m, path := loadingFixture(t)
	held.let(m.Chunks[0])
	if err := node.loader.ensure(node.loader.at(path).id, 0, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := node.PrepareBackup(backupAccount, backupSandbox, "b2"); err != nil {
		t.Fatal(err)
	}
	// b2 is not uploaded: the fork starts from the node's clone alone.
	forked, err := node.RestoreBackupFrom(context.Background(), held, backupAccount, backupSandbox, fork, "b2")
	if err != nil {
		t.Fatal(err)
	}
	if got := readString(t, forked, 0, 4); got != "zero" {
		t.Fatalf("the fork lost a loaded chunk: %q", got)
	}
	if !node.Loading(backupAccount, fork) {
		t.Fatal("the fork takes the chunks its clone lacks for zeros")
	}
	held.let()
	waitLoaded(t, node, fork)
	if got := readString(t, forked, 3*loadChunk, 5); got != "three" {
		t.Fatalf("read %q", got)
	}
}

func TestVolumeLoadGoesOnAfterARestart(t *testing.T) {
	restart := func(t *testing.T, boot string) (*SandboxVolumes, *heldStore, string, int, int) {
		node, held, m, path := loadingFixture(t)
		held.let(m.Chunks[1])
		if err := node.loader.ensure(node.loader.at(path).id, loadChunk, 1); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte("ONE"), loadChunk+100); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		old := node.loader.at(path)
		old.cancel() // the process ends: nothing is cleaned up
		<-old.done
		next := NewSandboxVolumes(node.Root)
		withLoader(next, held, boot)
		held.let()
		resumed, dropped := next.RecoverLoads()
		return next, held, path, resumed, dropped
	}
	t.Run("same boot", func(t *testing.T) {
		next, _, path, resumed, dropped := restart(t, "boot-1")
		if resumed != 1 || dropped != 0 {
			t.Fatalf("resumed %d, dropped %d", resumed, dropped)
		}
		waitLoaded(t, next, backupSandbox)
		if got := readString(t, path, loadChunk+100, 3); got != "ONE" {
			t.Fatalf("the guest's write is %q: its chunk was loaded over it", got)
		}
		if got := readString(t, path, 3*loadChunk, 5); got != "three" {
			t.Fatalf("read %q", got)
		}
	})
	t.Run("host restarted", func(t *testing.T) {
		next, _, path, resumed, dropped := restart(t, "boot-2")
		if resumed != 0 || dropped != 1 || next.Exists(backupAccount, backupSandbox) {
			t.Fatalf("resumed %d, dropped %d", resumed, dropped)
		}
		if left := backupFiles(t, path, "*"); len(left) != 0 {
			t.Fatalf("files left: %v", left)
		}
	})
}

func TestVolumeLoadFailsAnAccessItCannotServe(t *testing.T) {
	node, held, m, path := loadingFixture(t)
	held.mu.Lock()
	held.fail = storage.ErrNotFound
	held.mu.Unlock()
	node.loader.absentWait = 200 * time.Millisecond
	held.let(m.Chunks[1])
	ld := node.loader.at(path)
	if err := node.loader.ensure(ld.id, 0, 1); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("ensure = %v, want the chunk's absence", err)
	}
	<-ld.done
	if !node.Loading(backupAccount, backupSandbox) {
		t.Fatal("a volume that lacks chunks counts as whole")
	}
	if err := node.Remove(backupAccount, backupSandbox); err != nil {
		t.Fatal(err)
	}
	if left := backupFiles(t, path, "*"); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

// A vmmd from before on-demand loading knows the .backup… files only: beside
// a volume that lacks data it must find none.
func TestVolumeLoadIsInvisibleToAnOlderVmmd(t *testing.T) {
	ctx := context.Background()
	node, held, _, path := loadingFixture(t)
	check := func(when string) {
		t.Helper()
		if files := backupFiles(t, path, ".backup*"); len(files) != 0 {
			t.Fatalf("%s: %v", when, files)
		}
	}
	check("placed")
	if m, ok := node.LastBackup(backupAccount, backupSandbox); !ok || m.ID != "b1" {
		t.Fatalf("last backup = %v, %v", m.ID, ok)
	}
	p, err := node.PrepareBackup(backupAccount, backupSandbox, "b2")
	if err != nil {
		t.Fatal(err)
	}
	check("cloned")
	// The backup confirms the chunks it names by probing them, not reading.
	if _, err := p.Upload(ctx, held.StorageBackend); err != nil {
		t.Fatal(err)
	}
	check("backed up")
	held.let()
	waitLoaded(t, node, backupSandbox)
	if m, ok := node.LastBackup(backupAccount, backupSandbox); !ok || m.ID != "b2" || !node.TookBackup(backupAccount, backupSandbox, "b2") {
		t.Fatalf("once whole, last backup = %v, %v", m.ID, ok)
	}
	if len(backupFiles(t, path, volumeBackupManifestSuffix)) != 1 || len(backupFiles(t, path, volumeLoadingManifestSuffix)) != 0 {
		t.Fatal("a whole volume keeps its backup under the loading name")
	}
}

// After a rollback the older vmmd restored the volume whole; the load record
// left beside it says nothing about that file.
func TestVolumeLoadRecordOfAReplacedVolume(t *testing.T) {
	node, held, _, path := loadingFixture(t)
	ld := node.loader.at(path)
	ld.cancel()
	<-ld.done
	if err := os.WriteFile(path+".restore", []byte("whole"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".restore", path); err != nil {
		t.Fatal(err)
	}
	next := NewSandboxVolumes(node.Root)
	withLoader(next, held, "boot-1")
	if resumed, dropped := next.RecoverLoads(); resumed != 0 || dropped != 0 {
		t.Fatalf("resumed %d, dropped %d", resumed, dropped)
	}
	if got := readString(t, path, 0, 5); got != "whole" || next.Loading(backupAccount, backupSandbox) {
		t.Fatalf("the volume is %q, loading %v", got, next.Loading(backupAccount, backupSandbox))
	}
}

// A host restart drops a loading volume, but not the pause's backup of it
// that was still uploading.
func TestVolumeLoadDropKeepsPendingBackups(t *testing.T) {
	ctx := context.Background()
	node, held, m, path := loadingFixture(t)
	held.let(m.Chunks[1])
	ld := node.loader.at(path)
	if err := node.loader.ensure(ld.id, loadChunk, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := ld.file.WriteAt([]byte("ONE"), loadChunk+100); err != nil {
		t.Fatal(err)
	}
	if _, err := node.PrepareBackup(backupAccount, backupSandbox, "pause"); err != nil {
		t.Fatal(err)
	}
	ld.cancel()
	<-ld.done
	next := NewSandboxVolumes(node.Root)
	next.run = node.run
	if _, dropped := next.RecoverLoads(); dropped != 1 || next.Exists(backupAccount, backupSandbox) {
		t.Fatalf("dropped %d", dropped)
	}
	pending := next.PendingBackups()
	if len(pending) != 1 || pending[0].ID != "pause" {
		t.Fatalf("pending = %+v", pending)
	}
	if _, err := pending[0].Upload(ctx, held.StorageBackend); err != nil {
		t.Fatal(err)
	}
	out, err := NewSandboxVolumes(t.TempDir()).RestoreBackup(ctx, held.StorageBackend, backupAccount, backupSandbox, "pause")
	if err != nil {
		t.Fatal(err)
	}
	if readString(t, out, loadChunk+100, 3) != "ONE" || readString(t, out, 3*loadChunk, 5) != "three" {
		t.Fatal("the pause's backup lost data")
	}
}

// A removed volume takes the backups taken while it loaded with it.
func TestVolumeLoadRemoveDropsItsBackups(t *testing.T) {
	ctx := context.Background()
	node, held, _, path := loadingFixture(t)
	if _, err := node.Backup(ctx, held, backupAccount, backupSandbox, "b2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + volumeLoadingBaseInfix + "b2"); err != nil {
		t.Fatalf("setup: the backup of a loading volume kept no base: %v", err)
	}
	if err := node.Remove(backupAccount, backupSandbox); err != nil {
		t.Fatal(err)
	}
	if left, err := filepath.Glob(path + "*"); err != nil || len(left) != 0 {
		t.Fatalf("left behind: %v, %v", left, err)
	}
}

// placedGate records whether the volume's old file was still there when the
// new one was about to take its place.
type placedGate struct {
	openGate
	path string
	old  bool
}

func (g *placedGate) Watch(p string) error {
	_, err := os.Stat(g.path)
	g.old = g.old || err == nil
	return g.openGate.Watch(p)
}

func TestVolumeLoadRemovesTheOldFileFirst(t *testing.T) {
	v, store, path, write := volumeFixture(t)
	write(0, "old")
	if _, err := v.Backup(context.Background(), store, backupAccount, backupSandbox, "b1"); err != nil {
		t.Fatal(err)
	}
	gate := &placedGate{path: path}
	withLoader(v, store, "boot-1").gate = gate
	if _, err := v.RestoreBackup(context.Background(), store, backupAccount, backupSandbox, "b1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.loader.stop(path) })
	if len(gate.watched) == 0 || gate.old {
		t.Fatalf("watched %v, old file present %v", gate.watched, gate.old)
	}
	waitLoaded(t, v, backupSandbox)
}
