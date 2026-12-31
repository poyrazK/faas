//go:build metal && linux

package fcvm

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// adr: 20261227150000 — the kernel gate against real files: needs root and a
// filesystem with pre-access events (XFS or ext4, Linux 6.14).
func TestMetalVolumeGateHoldsAccessesUntilLoaded(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	root := os.Getenv("FAAS_TEST_VOLUME_DIR")
	if root == "" {
		root = "/srv/fc"
	}
	dir, err := os.MkdirTemp(root, "volgate-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx := context.Background()
	v, store, src, write := volumeFixture(t)
	for i := range int64(8) {
		write(i*loadChunk+4096, "chunk"+string(rune('0'+i)))
	}
	b, err := v.Backup(ctx, store, backupAccount, backupSandbox, "b1")
	if err != nil {
		t.Fatal(err)
	}
	held := newHeldStore(store)
	node := NewSandboxVolumes(dir)
	if err := node.EnableLoads(SandboxVolumeLoads{Store: held}); err != nil {
		t.Fatalf("this kernel should gate volumes: %v", err)
	}
	t.Cleanup(func() { _ = node.loader.gate.Close() })
	const other = "33333333-3333-3333-3333-333333333333"
	var paths []string
	for _, id := range []string{backupSandbox, other} { // two marks on one filesystem
		p, err := node.RestoreBackupFrom(ctx, held, backupAccount, backupSandbox, id, "b1")
		if err != nil {
			t.Fatal(err)
		}
		if !node.Loading(backupAccount, id) {
			t.Fatal("restored whole: the gate was not used")
		}
		paths = append(paths, p)
	}
	path := paths[0]
	dd := func(args ...string) *exec.Cmd { return exec.Command("dd", append([]string{"status=none"}, args...)...) }

	var out bytes.Buffer
	reader := dd("if="+path, "bs=4096", "skip=3073", "count=1") // chunk 3
	reader.Stdout = &out
	if err := reader.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- reader.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("a read of an unloaded chunk returned: %v, %q", err, out.String()[:8])
	case <-time.After(300 * time.Millisecond):
	}
	// A clone does not wait for the load, nor hang behind the held read.
	p, err := node.PrepareBackup(backupAccount, backupSandbox, "b2")
	if err != nil {
		t.Fatal(err)
	}
	held.let(b.Manifest.Chunks[3], b.Manifest.Chunks[5])
	if err := <-done; err != nil || !bytes.HasPrefix(out.Bytes(), []byte("chunk3")) {
		t.Fatalf("read %v %q", err, out.String()[:8])
	}
	// A partial write keeps the rest of its chunk.
	w := dd("of="+path, "bs=1", "seek=20971520", "count=3", "conv=notrunc") // chunk 5, offset 0
	w.Stdin = bytes.NewReader([]byte("new"))
	if out, err := w.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := readString(t, path, 5*loadChunk+4096, 6); got != "chunk5" {
		t.Fatalf("after a partial write the chunk reads %q", got)
	}
	held.let()
	waitLoaded(t, node, backupSandbox)
	waitLoaded(t, node, other)
	if _, err := p.Upload(ctx, held); err != nil {
		t.Fatal(err)
	}
	fresh := NewSandboxVolumes(filepath.Join(dir, "fresh"))
	for id, want := range map[string]string{"b2": src, "b3": path} {
		if id == "b3" {
			if _, err := node.Backup(ctx, held, backupAccount, backupSandbox, id); err != nil {
				t.Fatal(err)
			}
		}
		got, err := fresh.RestoreBackup(ctx, held, backupAccount, backupSandbox, id)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmp", want, got).CombinedOutput(); err != nil {
			t.Fatalf("%s differs: %s", id, out)
		}
	}
	if out, err := exec.Command("cmp", src, paths[1]).CombinedOutput(); err != nil {
		t.Fatalf("the second volume differs: %s", out)
	}
}
