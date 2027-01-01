// adr: 20261027090013 §4 — a customer's call waits a few seconds for a guest
// too busy to accept its connection, and gives up at once when nothing is
// left to wait for.
package fcvm

import (
	"context"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestDialSandboxSessionPatiently(t *testing.T) {
	// A unix socket path is at most 103 bytes on macOS.
	base, err := os.MkdirTemp("/tmp", "spd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	v := NewJailerVMM(base, time.Second)
	m := &Manager{vmm: v, live: map[string]*Instance{}}
	for _, id := range []string{"slow", "dead", "hung", "none"} {
		m.live[id] = &Instance{SandboxID: "sbx-" + id}
	}
	slow := slowGuest(t, v, "slow", 2, 2*appTaskDialTimeout, nil)
	dead := slowGuest(t, v, "dead", 1<<30, 0, nil)
	slowGuest(t, v, "hung", 0, time.Minute, nil)

	// The subtests run together: one waits out the whole limit.
	t.Run("a slow guest", func(t *testing.T) {
		t.Parallel()
		conn, err := m.DialSandboxSessionPatiently(t.Context(), "slow", "sbx-slow")
		if err != nil || slow.Load() != 3 {
			t.Fatalf("%v after %d dials, want the third to connect", err, slow.Load())
		}
		defer func() { _ = conn.Close() }()
		if err := sandboxproto.Do(t.Context(), conn, sandboxproto.Request{Op: sandboxproto.OpFsUsage},
			func(uint32, []byte) error { return nil }, nil); err != nil {
			t.Fatalf("a request on the connection: %v", err)
		}
	})
	t.Run("a dead guest", func(t *testing.T) {
		t.Parallel()
		begun := time.Now()
		ctx := WithSandboxConnectBudget(t.Context())
		_, err := m.DialSandboxSessionPatiently(ctx, "dead", "sbx-dead")
		took, limit := time.Since(begun), api.SandboxCallConnectSec*time.Second
		if err == nil || errors.Is(err, context.DeadlineExceeded) || dead.Load() < 2 {
			t.Fatalf("%v after %d dials, want the guest's refusal after several", err, dead.Load())
		}
		if took < limit || took > limit+5*time.Second {
			t.Fatalf("gave up after %s, want %s", took, limit)
		}
		// The action's next connection does not wait as long again.
		begun = time.Now()
		if _, err := m.DialSandboxSessionPatiently(ctx, "dead", "sbx-dead"); err == nil || time.Since(begun) > 3*time.Second {
			t.Fatalf("the action's second dial: %v after %s, want one short try", err, time.Since(begun))
		}
	})
	// ADR-20261215080439 amendment 11: a wait for a quiet screen that cannot
	// connect leaves the action's connect time alone.
	t.Run("a command with its own connect time", func(t *testing.T) {
		t.Parallel()
		ctx := WithSandboxConnectBudget(t.Context())
		before := ctx.Value(connectBudgetKey{}).(*atomic.Int64).Load()
		begun := time.Now()
		_, err := m.DialSandboxSessionPatiently(WithSandboxConnectWithin(ctx, time.Second), "dead", "sbx-dead")
		if took := time.Since(begun); err == nil || took < time.Second || took > 4*time.Second {
			t.Fatalf("%v after %s, want it given up after 1s", err, took)
		}
		if left := ctx.Value(connectBudgetKey{}).(*atomic.Int64).Load(); left != before {
			t.Fatalf("the action has %s left to connect, want %s", time.Duration(left), time.Duration(before))
		}
	})
	for _, tc := range []struct {
		name, instance, sandboxID string
		want                      func(error) bool
	}{
		{"no Firecracker listens", "none", "sbx-none", func(err error) bool { return errors.Is(err, os.ErrNotExist) }},
		{"another session's VM", "slow", "sbx-other", func(err error) bool { return errors.Is(err, ErrSandboxNotFound) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			begun := time.Now()
			_, err := m.DialSandboxSessionPatiently(t.Context(), tc.instance, tc.sandboxID)
			if !tc.want(err) || time.Since(begun) > 3*time.Second {
				t.Fatalf("%v after %s, want it refused at once", err, time.Since(begun))
			}
		})
	}
	t.Run("the caller gives up", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		begun := time.Now()
		conn, err := m.DialSandboxSessionPatiently(ctx, "hung", "sbx-hung")
		if !errors.Is(err, context.Canceled) || conn != nil || time.Since(begun) > 1500*time.Millisecond {
			t.Fatalf("%v after %s, want it cancelled in the middle of a try", err, time.Since(begun))
		}
	})
}

// A Firecracker that exits leaves its socket behind, which refuses.
func TestDialSandboxSessionPatientlyAfterFirecrackerExits(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "spd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	v := NewJailerVMM(base, time.Second)
	m := &Manager{vmm: v, live: map[string]*Instance{"gone": {SandboxID: "sbx-gone"}}}
	slowGuest(t, v, "gone", 0, 0, nil) // Makes the directory.
	sock := v.vsockUDSSock("gone")
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	lis, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	lis.SetUnlinkOnClose(false)
	_ = lis.Close()
	begun := time.Now()
	if _, err := m.DialSandboxSessionPatiently(t.Context(), "gone", "sbx-gone"); err == nil || time.Since(begun) > 3*time.Second {
		t.Fatalf("%v after %s, want it refused at once", err, time.Since(begun))
	}
}

// slowDialVMM takes wait to connect and records the command it is sent.
type slowDialVMM struct {
	*JailerVMM
	wait time.Duration
	got  chan sandboxproto.Request
}

func (v *slowDialVMM) dialSandboxWithin(ctx context.Context, _ string, _ time.Duration) (net.Conn, error) {
	time.Sleep(v.wait)
	host, guest := net.Pipe()
	go func() {
		_ = sandboxproto.Serve(context.WithoutCancel(ctx), guest, func(_ context.Context, req sandboxproto.Request, _ *sandboxproto.Call) (any, error) {
			v.got <- req
			return sandboxproto.ExecResult{}, nil
		})
	}()
	return host, nil
}

// An action's command has what the connect left of its time, so an action
// that counts down to a deadline keeps to it.
func TestRunSandboxTaskTimeoutCoversTheConnect(t *testing.T) {
	v := &slowDialVMM{JailerVMM: NewJailerVMM(t.TempDir(), time.Second), wait: 300 * time.Millisecond, got: make(chan sandboxproto.Request, 1)}
	m := &Manager{vmm: v, live: map[string]*Instance{"vm": {SandboxID: "sbx"}}}
	if _, err := m.RunSandboxTask(t.Context(), "vm", "sbx", []string{"true"}, 20*time.Second, 1024); err != nil {
		t.Fatal(err)
	}
	if got := (<-v.got).TimeoutMillis; got > 19_700 || got <= 0 {
		t.Fatalf("the command had %d ms after a 300 ms connect, want at most 19700", got)
	}
}
