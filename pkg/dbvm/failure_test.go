package dbvm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func deadVM(t *testing.T, rt *Runtime, console string) *databaseVM {
	t.Helper()
	vm, err := rt.reserve(testID)
	if err != nil {
		t.Fatal(err)
	}
	vm.volume = rt.VolumePath(testID)
	if err := os.MkdirAll(vm.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vm.dir, "console.log"), []byte(console), 0o600); err != nil {
		t.Fatal(err)
	}
	close(vm.exited)
	return vm
}

// A VM that died leaves its reason and console on the node, for root only,
// until its database is deleted.
func TestAFailedVMKeepsItsConsole(t *testing.T) {
	rt := testRuntime(t, &fakeLeaser{})
	vm := deadVM(t, rt, strings.Repeat("noise\n", 100_000)+"FATAL:  could not open file")
	if err := rt.Stop(context.Background(), testID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(vm.dir); !os.IsNotExist(err) {
		t.Fatalf("the jail stayed: %v", err)
	}
	kept, err := rt.failures(testID)
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept %v, %v", kept, err)
	}
	info, err := os.Stat(kept[0])
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() > failureTailBytes+1024 {
		t.Fatalf("kept file %+v, %v", info, err)
	}
	body, err := os.ReadFile(kept[0])
	if err != nil || !strings.HasPrefix(string(body), "reason: the VM exited on its own\n") || !strings.HasSuffix(string(body), "could not open file") {
		t.Fatalf("kept %.80q ... %v", body, err)
	}
	if vols, err := rt.ListVolumes(); err != nil || len(vols) != 0 {
		t.Fatalf("kept consoles listed as volumes: %v, %v", vols, err)
	}
	if err := rt.DeleteVolume(context.Background(), testID); err != nil {
		t.Fatal(err)
	}
	if kept, _ := rt.failures(testID); len(kept) != 0 {
		t.Fatalf("a deleted database's console stayed: %v", kept)
	}
}

func TestKeptConsolesAreBounded(t *testing.T) {
	rt := testRuntime(t, &fakeLeaser{})
	start := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	var last string
	for i := range failuresKept + 3 {
		path, err := rt.writeFailure(testID, "reason: test", "/nonexistent", start.Add(time.Duration(i)*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		last = path
	}
	kept, err := rt.failures(testID)
	if err != nil || len(kept) != failuresKept || kept[len(kept)-1] != last {
		t.Fatalf("kept %d (%v), %v; want the newest %d", len(kept), kept, err, failuresKept)
	}
}

func TestACleanVMKeepsNothing(t *testing.T) {
	rt := testRuntime(t, &fakeLeaser{})
	vm := deadVM(t, rt, "all well")
	rt.teardown(testID, vm)
	if kept, _ := rt.failures(testID); len(kept) != 0 {
		t.Fatalf("kept %v", kept)
	}
}

// Only a regular console is kept: a link must not copy another file and a
// pipe must not block vmmd (spec §11).
func TestReadTailRefusesAReplacedConsole(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("host secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link, fifo := filepath.Join(dir, "link.log"), filepath.Join(dir, "fifo.log")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, fifo} {
		if got, err := readTail(path, failureTailBytes); err == nil || len(got) != 0 {
			t.Errorf("%s = %q, %v; want a refusal", filepath.Base(path), got, err)
		}
	}
	if got, err := readTail(secret, 6); err != nil || string(got) != "secret" {
		t.Errorf("a plain file = %q, %v", got, err)
	}
}
