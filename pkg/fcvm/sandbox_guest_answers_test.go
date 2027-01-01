// adr: 20261214155209 §2 — before a silent guest's VM is ended, the guest is
// asked again with more patience than a disk reading has.
package fcvm

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// slowGuest listens where Firecracker does for instance. It drops the first
// drops connections, as Firecracker does when the guest does not accept in
// time, and accepts later ones after a delay.
func slowGuest(t *testing.T, v *JailerVMM, instance string, drops int64, delay time.Duration, answer error) *atomic.Int64 {
	t.Helper()
	sock := v.vsockUDSSock(instance)
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lis.Close() })
	var dials atomic.Int64
	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			n := dials.Add(1)
			go func() {
				line, err := bufio.NewReaderSize(conn, 16).ReadString('\n')
				if n <= drops || err != nil || !strings.HasPrefix(line, "CONNECT ") {
					_ = conn.Close()
					return
				}
				time.Sleep(delay)
				if _, err := conn.Write([]byte("OK 1024\n")); err != nil {
					_ = conn.Close()
					return
				}
				_ = sandboxproto.Serve(context.Background(), conn, func(context.Context, sandboxproto.Request, *sandboxproto.Call) (any, error) {
					return sandboxproto.FsUsageResult{TotalBytes: 1}, answer
				})
			}()
		}
	}()
	return &dials
}

func TestSandboxGuestAnswers(t *testing.T) {
	// A unix socket path is at most 103 bytes on macOS.
	base, err := os.MkdirTemp("/tmp", "sga")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	v := NewJailerVMM(base, time.Second)
	m := &Manager{vmm: v, live: map[string]*Instance{}}
	for _, id := range []string{"slow", "old", "dead"} {
		m.live[id] = &Instance{SandboxID: "sbx-" + id}
	}
	ask := func(id, sandboxID string, within time.Duration) error {
		ctx, cancel := context.WithTimeout(t.Context(), within)
		defer cancel()
		return m.SandboxGuestAnswers(ctx, id, sandboxID)
	}

	// Slower to accept than a disk reading waits, and dropped twice first.
	dials := slowGuest(t, v, "slow", 2, 2*appTaskDialTimeout, nil)
	if err := ask("slow", "sbx-slow", 20*time.Second); err != nil || dials.Load() != 3 {
		t.Fatalf("a slow guest: %v after %d dials, want an answer to the third", err, dials.Load())
	}
	if _, err := m.SandboxFsUsage(t.Context(), "slow", "sbx-slow"); err == nil {
		t.Fatal("a disk reading waited for the slow guest: this test does not show the difference")
	}
	// An error of the guest's own is an answer.
	slowGuest(t, v, "old", 0, 0, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest})
	if err := ask("old", "sbx-old", 20*time.Second); err != nil {
		t.Fatalf("a guest that answers with an error: %v", err)
	}
	dials = slowGuest(t, v, "dead", 1<<30, 0, nil)
	if err := ask("dead", "sbx-dead", time.Second); err == nil || dials.Load() < 2 {
		t.Fatalf("a dead guest: %v after %d dials", err, dials.Load())
	}
	if err := ask("slow", "sbx-other", 20*time.Second); !errors.Is(err, ErrSandboxNotFound) {
		t.Fatalf("another session's VM: %v", err)
	}
}
