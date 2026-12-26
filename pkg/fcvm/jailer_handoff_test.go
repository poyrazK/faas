package fcvm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// fakeJail lays out a jail as the jailer leaves it just before its mknod
// calls (chroot, helper, /dev and the copied binary all exist), plus a proc
// directory whose exe is still the jailer.
func fakeJail(t *testing.T) (procDir, root string, startFirecracker func()) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "firecracker-v1", "inst", "root")
	procDir = filepath.Join(base, "proc")
	for _, dir := range []string{filepath.Join(root, "dev", "net"), procDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	jailer, jailed := filepath.Join(base, "jailer"), filepath.Join(root, "firecracker-v1")
	for _, file := range []string{jailer, jailed, filepath.Join(root, "faas-mount-helper")} {
		if err := os.WriteFile(file, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(procDir, "exe")
	if err := os.Symlink(jailer, exe); err != nil {
		t.Fatal(err)
	}
	return procDir, root, func() {
		next := exe + ".next"
		if err := os.Symlink(jailed, next); err != nil {
			t.Error(err)
		}
		if err := os.Rename(next, exe); err != nil {
			t.Error(err)
		}
	}
}

// spec: §6.1 — vmmd replaces the jail's /dev only after the jailer is done
// with it. /dev existing is not enough: the jailer still has to create its
// nodes there, and exits if vmmd's /dev/kvm is already in place.
func TestWaitForJailedFirecrackerOutlastsJailerDeviceSetup(t *testing.T) {
	procDir, root, startFirecracker := fakeJail(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := waitForJailedFirecracker(ctx, procDir, root, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait while the jailer still runs = %v, want deadline exceeded", err)
	}
	startFirecracker()
	if err := waitForJailedFirecracker(t.Context(), procDir, root, nil, nil); err != nil {
		t.Fatalf("wait after the jailer's exec: %v", err)
	}
}

func TestWaitForJailedFirecrackerFailures(t *testing.T) {
	procDir, root, _ := fakeJail(t)
	exited := make(chan struct{})
	close(exited)
	if err := waitForJailedFirecracker(t.Context(), procDir, root, exited, nil); !errors.Is(err, errVMProcessExitedEarly) {
		t.Fatalf("wait for a dead jailer = %v, want %v", err, errVMProcessExitedEarly)
	}
	if err := waitForJailedFirecracker(t.Context(), procDir, root, nil, time.After(5*time.Millisecond)); err == nil {
		t.Fatal("wait outlived its deadline")
	}
}

// spec: §6.1 — a boot whose VM process died fails at once; it used to hold
// the request until the caller's deadline, about 30 s.
func TestWriteConfigFIFOStopsWhenVMProcessExits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker-config.fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	exited := make(chan struct{})
	time.AfterFunc(20*time.Millisecond, func() { close(exited) })
	started := time.Now()
	if err := writeConfigFIFO(ctx, path, nil, exited); !errors.Is(err, errVMProcessExitedEarly) {
		t.Fatalf("write config to a dead process = %v, want %v", err, errVMProcessExitedEarly)
	}
	if waited := time.Since(started); waited > 5*time.Second {
		t.Fatalf("gave up after %s, want at once", waited)
	}
}

func TestInstanceExited(t *testing.T) {
	done := make(chan struct{})
	v := &JailerVMM{recs: map[string]*instanceRecord{"live": {done: done}}}
	select {
	case <-v.instanceExited("live"):
		t.Fatal("a running instance reads as exited")
	default:
	}
	close(done)
	<-v.instanceExited("live")
	<-v.instanceExited("unknown")
}
