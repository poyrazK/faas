package fcvm

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ext4read"
	"github.com/onebox-faas/faas/pkg/guestdisk"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// adr: 20261228053000 §3 — uploads are written into a copy of the volume's
// newest version, stored as a new version and read back from the store; a
// file that cannot be written fails alone, and no copy is left behind.

// fileVolumes is a node whose WriteFiles runs the real e2fsprogs.
func fileVolumes(t *testing.T) *SandboxVolumes {
	t.Helper()
	realE2fsTool(t, "debugfs")
	mke2fs := realE2fsTool(t, "mke2fs")
	t.Setenv("PATH", filepath.Dir(mke2fs)+string(os.PathListSeparator)+os.Getenv("PATH"))
	helper := ""
	if runtime.GOOS == "linux" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		helper = exe
	}
	root := realDriveRoot(t)
	ed, err := guestdisk.New(guestdisk.Config{Helper: helper, Debugfs: realE2fsTool(t, "debugfs"), E2fsck: realE2fsTool(t, "e2fsck"),
		ScratchRoot: filepath.Join(root, "scratch"), AllowOwner: func(uid, gid int) bool { return uid == volumeEditUID && gid == uid }})
	if err != nil {
		t.Fatal(err)
	}
	v := NewSandboxVolumes(filepath.Join(root, "volumes"))
	v.editor = func() (*guestdisk.Editor, error) { return ed, nil }
	return v
}

func upload(id, path string, data []byte) SandboxVolumeFile {
	return SandboxVolumeFile{UploadID: id, Path: path, Mode: 0o640, Read: func(context.Context) ([]byte, error) { return data, nil }}
}

func volumeWrite(base, version string, files ...SandboxVolumeFile) SandboxVolumeWrite {
	return SandboxVolumeWrite{AccountID: backupAccount, VolumeID: backupSandbox, BaseID: base, VersionID: version, SizeGB: 1, Files: files}
}

func readVersion(t *testing.T, store storage.StorageBackend, version string) *ext4read.FS {
	t.Helper()
	vol, err := volbackup.OpenVolume(context.Background(), store, volbackup.NewChunkCache(8), backupAccount, backupSandbox, version)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vol.Close)
	fs, err := ext4read.Open(context.Background(), vol)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func versionFile(t *testing.T, fs *ext4read.FS, p string) []byte {
	t.Helper()
	f, err := fs.OpenFile(context.Background(), p)
	if err != nil {
		t.Fatalf("open %s: %v", p, err)
	}
	b := make([]byte, f.Size)
	if n, err := f.ReadAt(context.Background(), b, 0); int64(n) != f.Size {
		t.Fatalf("read %s: %d of %d, %v", p, n, f.Size, err)
	}
	return b
}

func noEditLeft(t *testing.T, v *SandboxVolumes) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(v.Root, backupAccount, SandboxVolumeEditPrefix+"*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("copies left: %v, %v", left, err)
	}
}

func TestWriteVolumeFiles(t *testing.T) {
	ctx := context.Background()
	v := fileVolumes(t)
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("0123456789abcdef"), 6<<20/16)
	b, refused, err := v.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/a.txt", []byte("first")), upload("b", "/models/m/w.bin", big)))
	if err != nil || len(refused) != 0 || b.Manifest.ID != "v1" {
		t.Fatalf("empty volume: %+v, %v, %v", b, refused, err)
	}
	noEditLeft(t, v)
	fs := readVersion(t, store, "v1")
	if got := versionFile(t, fs, "/models/m/w.bin"); !bytes.Equal(got, big) {
		t.Fatal("the large file reads back different")
	}
	for p, mode := range map[string]uint32{"/a.txt": 0o640, "/models/m": 0o755} {
		if i, err := fs.Stat(ctx, p); err != nil || i.UID != sandboxVolumeOwnerUID || i.GID != sandboxVolumeOwnerUID || i.Mode != mode {
			t.Fatalf("%s = %+v, %v; want the session user's, mode %o", p, i, err, mode)
		}
	}

	// Over it: a later upload of a path wins, and three bad ones fail alone.
	b, refused, err = v.WriteFiles(ctx, store, volumeWrite("v1", "v2",
		upload("c", "/a.txt", []byte("second")), upload("d", "/a.txt", []byte("third")),
		upload("e", "/a.txt/below", []byte("x")), upload("f", "/models", []byte("x")), upload("g", "/empty", nil)))
	if err != nil || len(refused) != 2 || refused["e"] != volumeFileParent || refused["f"] != volumeFileDirectory {
		t.Fatalf("second version: %v, %v", refused, err)
	}
	noEditLeft(t, v)
	fs = readVersion(t, store, "v2")
	if got := versionFile(t, fs, "/a.txt"); string(got) != "third" {
		t.Fatalf("a.txt = %q", got)
	}
	if got := versionFile(t, fs, "/empty"); len(got) != 0 {
		t.Fatalf("empty = %q", got)
	}
	if got := versionFile(t, fs, "/models/m/w.bin"); !bytes.Equal(got, big) {
		t.Fatal("the base's file changed")
	}
	if b.Stats.BytesUploaded > 8<<20 {
		t.Fatalf("uploaded %d bytes for a few small files", b.Stats.BytesUploaded)
	}
	old, err := volbackup.ReadManifest(ctx, store, backupAccount, backupSandbox, "v1")
	if err != nil || !b.Manifest.CreatedAt.After(old.CreatedAt) {
		t.Fatalf("taken at %v, the base at %v (%v)", b.Manifest.CreatedAt, old.CreatedAt, err)
	}
	if got := versionFile(t, readVersion(t, store, "v1"), "/a.txt"); string(got) != "first" {
		t.Fatalf("the base version's a.txt = %q", got)
	}

	// Every one refused: no version.
	_, refused, err = v.WriteFiles(ctx, store, volumeWrite("v2", "v3", upload("h", "/models", nil)))
	if err != nil || len(refused) != 1 {
		t.Fatalf("all refused: %v, %v", refused, err)
	}
	if _, err := volbackup.ReadManifest(ctx, store, backupAccount, backupSandbox, "v3"); !storage.IsNotFound(err) {
		t.Fatalf("a version without files: %v", err)
	}

	// The restored version is clean and is what a session starts from.
	node := NewSandboxVolumes(filepath.Join(t.TempDir(), "other"))
	path, err := node.RestoreBackupFrom(ctx, store, backupAccount, backupSandbox, backupSandbox, "v2")
	if err != nil {
		t.Fatal(err)
	}
	fsckDrive(t, path)
}

func TestWriteVolumeFilesThatFail(t *testing.T) {
	ctx := context.Background()
	v := fileVolumes(t)
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	broken := errors.New("the store is away")
	bad := upload("b", "/b", nil)
	bad.Read = func(context.Context) ([]byte, error) { return nil, broken }
	if _, _, err := v.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/a", []byte("a")), bad)); !errors.Is(err, broken) {
		t.Fatalf("a read that failed: %v", err)
	}
	noEditLeft(t, v)
	if _, _, err := v.WriteFiles(ctx, store, volumeWrite("gone", "v1", upload("a", "/a", nil))); err == nil {
		t.Fatal("wrote over a version that is not stored")
	}
	noEditLeft(t, v)
	if _, err := volbackup.ReadManifest(ctx, store, backupAccount, backupSandbox, "v1"); !storage.IsNotFound(err) {
		t.Fatalf("a failed write stored a version: %v", err)
	}
}

// smallVolumes gives new volumes a filesystem of 16 MiB: full soon.
func smallVolumes(v *SandboxVolumes) {
	run := v.run
	v.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.Contains(name, "mkfs") || strings.Contains(name, "mke2fs") {
			args = append(slices.Clone(args), "16M")
		}
		if strings.Contains(name, "resize2fs") {
			return nil, nil
		}
		return run(ctx, name, args...)
	}
}

// A file that does not fit is left out; those that fit are in the version.
func TestWriteFilesToAFullVolume(t *testing.T) {
	ctx := context.Background()
	v := fileVolumes(t)
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	smallVolumes(v)
	big := bytes.Repeat([]byte{7}, 7<<20)
	_, refused, err := v.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/a", []byte("fits")), upload("b", "/big1", big),
		upload("c", "/big2", big), upload("d", "/d", []byte("fits too"))))
	if err != nil {
		t.Fatal(err)
	}
	if len(refused) != 1 || refused["c"] != volumeFileFull {
		t.Fatalf("refused = %v", refused)
	}
	fs := readVersion(t, store, "v1")
	if string(versionFile(t, fs, "/a")) != "fits" || string(versionFile(t, fs, "/d")) != "fits too" || !bytes.Equal(versionFile(t, fs, "/big1"), big) {
		t.Fatal("a file that fits is wrong")
	}
	if _, err := fs.Stat(ctx, "/big2"); !errors.Is(err, ext4read.ErrNotFound) {
		t.Fatalf("the refused file is there: %v", err)
	}
	noEditLeft(t, v)
}

// A delete is made on a volume that took no more uploads, and one after it
// has its room.
func TestDeleteOnAFullVolume(t *testing.T) {
	ctx := context.Background()
	v := fileVolumes(t)
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	smallVolumes(v)
	big := bytes.Repeat([]byte{7}, 7<<20)
	if _, _, err := v.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/old", big))); err != nil {
		t.Fatal(err)
	}
	_, refused, err := v.WriteFiles(ctx, store, volumeWrite("v1", "v2", upload("b", "/b", append(big, big...)), upload("c", "/c", append(big, big...)), upload("d", "/d", big[:1]),
		SandboxVolumeFile{UploadID: "e", Operation: api.SandboxVolumeDeleteFile, Path: "/old"}, upload("f", "/f", big)))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"b": volumeFileFull, "c": volumeFileFull, "d": volumeFileFull}; !maps.Equal(refused, want) {
		t.Fatalf("refused = %v", refused)
	}
	fs := readVersion(t, store, "v2")
	if _, err := fs.Stat(ctx, "/old"); !errors.Is(err, ext4read.ErrNotFound) || !bytes.Equal(versionFile(t, fs, "/f"), big) {
		t.Fatalf("after the delete: %v", err)
	}
	noEditLeft(t, v)
}

// Where volumes load on demand, the copy is one of those.
func TestWriteFilesToALoadingVolume(t *testing.T) {
	ctx := context.Background()
	v := fileVolumes(t)
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("abcdefgh"), 1<<20)
	if _, refused, err := v.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/big", big))); err != nil || len(refused) != 0 {
		t.Fatalf("%v, %v", refused, err)
	}
	node := fileVolumes(t)
	held := newHeldStore(store)
	held.let()
	withLoader(node, held, "boot-1")
	// This gate cannot hold another program's reads; the metal test's does.
	run := node.run
	node.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		waitLoaded(t, node, SandboxVolumeEditPrefix+"v2")
		return run(ctx, name, args...)
	}
	if _, refused, err := node.WriteFiles(ctx, held, volumeWrite("v1", "v2", upload("b", "/b", []byte("b")))); err != nil || len(refused) != 0 {
		t.Fatalf("%v, %v", refused, err)
	}
	fs := readVersion(t, store, "v2")
	if string(versionFile(t, fs, "/b")) != "b" || !bytes.Equal(versionFile(t, fs, "/big"), big) {
		t.Fatal("the version written from a loading volume is wrong")
	}
	noEditLeft(t, node)
}

// A write a crash ended has no version to publish at the next start.
func TestPendingBackupsLeaveOutFileWrites(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	dir := filepath.Join(v.Root, backupAccount)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{SandboxVolumeEditPrefix + "v1.ext4" + volumeBackupPendingInfix + "v1",
		SandboxVolumeEditPrefix + "v2.ext4" + volumeLoadingPendingInfix + "v2", backupSandbox + ".ext4" + volumeBackupPendingInfix + "b1"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := v.PendingBackups(); len(got) != 1 || got[0].SandboxID != backupSandbox || got[0].ID != "b1" {
		t.Fatalf("pending = %+v", got)
	}
}

// A path that cannot be read is damage in a whole copy, and in one still
// loading maybe a store that is away: that write is tried again.
func TestWriteFilesToAnUnreadablePath(t *testing.T) {
	ctx := context.Background()
	v := fileVolumes(t)
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := v.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/dir/a", []byte("a")))); err != nil {
		t.Fatal(err)
	}
	// The directory's one block is outside the filesystem.
	damage := func(path string) {
		t.Helper()
		cmd := exec.Command(realE2fsTool(t, "debugfs"), "-w", "-f", "-", path)
		cmd.Stdin = strings.NewReader("sif /dir flags 0\nsif /dir block[0] 4000000000\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("debugfs: %v: %s", err, out)
		}
	}
	for _, loading := range []bool{false, true} {
		w := volumeWrite("v1", "v2", upload("b", "/dir/b", []byte("b")))
		scratch := SandboxVolumeEditPrefix + w.VersionID
		if _, err := v.placeVolumeEdit(ctx, store, w, scratch); err != nil {
			t.Fatal(err)
		}
		path, _ := v.Path(w.AccountID, scratch)
		damage(path)
		if loading {
			if err := os.WriteFile(path+volumeLoadingSuffix, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		refused := map[string]string{}
		_, err := v.writeVolumeFiles(ctx, w, scratch, refused)
		if loading && (!errors.Is(err, guestdisk.ErrUnreadable) || len(refused) != 0) || !loading && (err != nil || refused["b"] != volumeFileDamaged) {
			t.Fatalf("loading %v: refused %v, %v", loading, refused, err)
		}
		if err := v.Remove(w.AccountID, scratch); err != nil {
			t.Fatal(err)
		}
	}
}

// adr: 20261228053000 amendment 1 — uploads, moves, deletes and directories of
// one version happen in order; one that cannot be made fails alone and says
// why.
func TestChangeVolumeFiles(t *testing.T) {
	ctx := context.Background()
	v := fileVolumes(t)
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, refused, err := v.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/a", []byte("a")), upload("x", "/dir/sub/x", []byte("x")),
		upload("y", "/old/y", []byte("y")), upload("s", "/same", []byte("1")))); err != nil || len(refused) != 0 {
		t.Fatal(refused, err)
	}
	remove := func(id, p string, recursive bool) SandboxVolumeFile {
		return SandboxVolumeFile{UploadID: id, Operation: api.SandboxVolumeDeleteFile, Path: p, Recursive: recursive}
	}
	move := func(id, from, to string) SandboxVolumeFile {
		return SandboxVolumeFile{UploadID: id, Operation: api.SandboxVolumeMoveFile, Path: from, ToPath: to}
	}
	mkdir := func(id, p string) SandboxVolumeFile {
		return SandboxVolumeFile{UploadID: id, Operation: api.SandboxVolumeMakeDirectory, Path: p}
	}
	_, refused, err := v.WriteFiles(ctx, store, volumeWrite("v1", "v2",
		move("1", "/a", "/new/b"), upload("2", "/a", []byte("a2")), // the name is free again
		remove("3", "/old", false), remove("4", "/old", true), mkdir("5", "/old"),
		move("6", "/dir/sub", "/dir/renamed"), move("7", "/dir/renamed", "/top"), move("8", "/none", "/n"), move("9", "/a", "/new/b"),
		remove("10", "/none", true), mkdir("11", "/a/b"), upload("12", "/same", []byte("2"))))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"3": volumeFileNotEmpty, "7": volumeFileMoveDir, "8": volumeFileMissing, "9": volumeFileExists, "10": volumeFileMissing, "11": volumeFileParent}
	if !maps.Equal(refused, want) {
		t.Fatalf("refused = %v, want %v", refused, want)
	}
	noEditLeft(t, v)
	fs := readVersion(t, store, "v2")
	for p, data := range map[string]string{"/new/b": "a", "/a": "a2", "/dir/renamed/x": "x"} {
		if got := versionFile(t, fs, p); string(got) != data {
			t.Errorf("%s = %q, want %q", p, got, data)
		}
	}
	if left, _, err := fs.Entries(ctx, "/old", "", 10); err != nil || len(left) != 0 {
		t.Errorf("/old = %v, %v", left, err)
	}
	// What a comparison of the two says, one byte rewritten in place among it.
	var changes []string
	whole, err := ext4read.Diff(ctx, readVersion(t, store, "v1"), fs, "/", 1000, time.Now().Add(time.Minute), func(c ext4read.Change) bool {
		changes = append(changes, c.Path)
		return true
	})
	if want := []string{"/a", "/dir/renamed", "/dir/sub", "/new", "/old/y", "/same"}; err != nil || !whole || !slices.Equal(changes, want) {
		t.Errorf("changes = %v, %v, %v; want %v", changes, whole, err, want)
	}

	// All refused: no version.
	b, refused, err := v.WriteFiles(ctx, store, volumeWrite("v2", "v3", remove("1", "/none", false)))
	if err != nil || len(refused) != 1 || b.Manifest.ID != "" {
		t.Fatalf("nothing to change = %+v, %v, %v", b, refused, err)
	}
}
