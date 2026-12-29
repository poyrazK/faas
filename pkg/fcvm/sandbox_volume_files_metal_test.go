//go:build metal && linux

package fcvm

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
)

// adr: 20261228053000 §3 — as root: debugfs runs in the vmmd-guestdisk
// sandbox under the edit uid, replays a journal the last session left, and
// waits at the kernel's gate only for the chunks it reads.
func TestMetalVolumeFilesOverALoadingVolume(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	ctx := context.Background()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := fileVolumes(t)
	big := bytes.Repeat([]byte("abcdefgh"), 14<<20/8)
	if _, refused, err := first.WriteFiles(ctx, store, volumeWrite("", "v1", upload("a", "/big", big), upload("b", "/a", []byte("a")))); err != nil || len(refused) != 0 {
		t.Fatalf("%v, %v", refused, err)
	}
	// A session that ended without unmounting: its journal needs a replay.
	path, err := first.RestoreBackup(ctx, store, backupAccount, backupSandbox, "v1")
	if err != nil {
		t.Fatal(err)
	}
	dirty := exec.Command(realE2fsTool(t, "debugfs"), "-w", "-f", "-", path)
	dirty.Stdin = strings.NewReader("jo\njw -b 200000 /dev/zero\njc\n")
	if out, err := dirty.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := exec.Command(realE2fsTool(t, "dumpe2fs"), "-h", path).CombinedOutput(); err != nil || !bytes.Contains(out, []byte("needs_recovery")) {
		t.Fatalf("the journal is clean: %v, %s", err, out)
	}
	b, err := first.Backup(ctx, store, backupAccount, backupSandbox, "v2")
	if err != nil {
		t.Fatal(err)
	}

	// Every chunk but those full of /big's data, which are all the same.
	held, count := newHeldStore(store), map[string]int{}
	for _, h := range b.Manifest.Chunks {
		if h != "" {
			count[h]++
		}
	}
	repeated := 0
	for h, n := range count {
		if n > 1 {
			repeated++
			continue
		}
		held.let(h)
	}
	if repeated == 0 {
		t.Fatalf("no chunk holds only /big: %v", b.Manifest.Chunks)
	}
	node := fileVolumes(t)
	if err := node.EnableLoads(SandboxVolumeLoads{Store: held}); err != nil {
		t.Fatalf("this kernel should gate volumes: %v", err)
	}
	t.Cleanup(func() { _ = node.loader.gate.Close() })
	if _, refused, err := node.WriteFiles(ctx, held, volumeWrite("v2", "v3", upload("c", "/new/c", []byte("c")))); err != nil || len(refused) != 0 {
		t.Fatalf("with /big's chunks held: %v, %v", refused, err)
	}
	noEditLeft(t, node)
	fs := readVersion(t, store, "v3")
	if string(versionFile(t, fs, "/new/c")) != "c" || string(versionFile(t, fs, "/a")) != "a" || !bytes.Equal(versionFile(t, fs, "/big"), big) {
		t.Fatal("the new version is wrong")
	}
	// The edits run in the same sandbox: each is one debugfs script.
	if _, refused, err := first.WriteFiles(ctx, store, volumeWrite("v3", "v4",
		SandboxVolumeFile{UploadID: "d", Operation: api.SandboxVolumeMakeDirectory, Path: "/deep/er"},
		SandboxVolumeFile{UploadID: "e", Operation: api.SandboxVolumeMoveFile, Path: "/a", ToPath: "/deep/er/a"},
		SandboxVolumeFile{UploadID: "f", Operation: api.SandboxVolumeDeleteFile, Path: "/new", Recursive: true},
	)); err != nil || len(refused) != 0 {
		t.Fatalf("the edits: %v, %v", refused, err)
	}
	noEditLeft(t, first)
	fs = readVersion(t, store, "v4")
	if string(versionFile(t, fs, "/deep/er/a")) != "a" || !bytes.Equal(versionFile(t, fs, "/big"), big) {
		t.Fatal("the edited version is wrong")
	}
	for _, gone := range []string{"/a", "/new"} {
		if _, err := fs.Stat(ctx, gone); err == nil {
			t.Fatalf("%s is still there", gone)
		}
	}
	last, err := NewSandboxVolumes(t.TempDir()).RestoreBackup(ctx, store, backupAccount, backupSandbox, "v4")
	if err != nil {
		t.Fatal(err)
	}
	fsckDrive(t, last)
}
