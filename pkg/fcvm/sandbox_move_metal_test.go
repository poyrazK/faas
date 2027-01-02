//go:build metal

// adr: 20270101161500 — a live move over a real VM: rounds are taken while it
// runs, its pause capture reaches another node's cache without the shared
// store, and it restores there with its memory. A command stream open all
// the while continues on the restored VM with no line lost or repeated.
package fcvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxLiveMove(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	shared, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	nodeCache := func() *storage.LocalCacheBackend {
		c, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	ctx := context.Background()
	clean := []byte(`{"image":"metal-sandbox-move","findings":{"CRITICAL":0}}`)
	if err := shared.Put(ctx, wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	source := nodeCache()
	// A move counts on dirty tracking: without it every round stops the guest
	// for its whole memory.
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(source).WithSandboxDiffSnapshots(true, os.Getenv("FAAS_TEST_FC_VERSION"))
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(source)
	const instance = "sandbox-move-1" // the prefix vmmd tracks dirty pages for
	req := SandboxWakeRequest{Instance: instance, SandboxID: moveTestSandbox, AccountID: moveTestAccount, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: metalSandboxMemMiB(t), CPUMillicores: 1000,
		Network: api.SandboxNetworkNone}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
	if out, code := userExec(t, m, instance, moveTestSandbox, `echo kept-in-memory > /tmp/mem.txt && echo ok`); code != 0 {
		t.Fatalf("prepare: %q exit %d", out, code)
	}

	lines := startMetalCounter(t, m, instance)
	lines.reach(t, 10)
	from, to := NewSandboxMoves(t.TempDir(), nil), NewSandboxMoves(t.TempDir(), nil)
	prevMem := ""
	for round := 1; round <= 2; round++ {
		if round > 1 {
			parent, err := vmm.sandboxDiff.beginCapture(instance, "")
			if err != nil || parent == nil {
				t.Fatalf("round %d has no parent to differ from: %v", round, err)
			}
			_ = parent.Close()
		}
		release := lines.hold()
		begun := time.Now()
		got, err := m.CaptureSandboxMove(ctx, SandboxMoveRound{Instance: instance, SandboxID: moveTestSandbox, AccountID: moveTestAccount,
			CaptureID: uuid.NewString(), Moves: from, Resumed: func() {
				t.Logf("round %d: the guest ran again after %d ms", round, time.Since(begun).Milliseconds())
				time.Sleep(50 * time.Millisecond) // vmmd's sandboxRoundSettle
				release()
			}})
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		t.Logf("round %d: %d MB memory in %d ms", round, got.MemBytes>>20, time.Since(begun).Milliseconds())
		mem, err := m.SandboxMoveObject(from, moveTestAccount, moveTestSandbox, got.StorageKey, SandboxMoveMem)
		if err != nil {
			t.Fatalf("round %d is not on the node: %v", round, err)
		}
		end, err := storage.SendNodeCopy(ctx, prevMem, mem, func(storage.NodeCopyChunk) error { return nil })
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		t.Logf("round %d sends %d MB", round, end.DataBytes>>20)
		if prevMem != "" && end.DataBytes > got.MemBytes/2 {
			t.Errorf("round %d sends %d of %d bytes; want only what changed", round, end.DataBytes, got.MemBytes)
		}
		prevMem = mem
		lines.reach(t, 10+20*round)
	}

	release := lines.hold()
	begun := time.Now()
	paused, kept, err := m.PauseSandbox(ctx, SandboxPause{Instance: instance, SandboxID: moveTestSandbox, AccountID: moveTestAccount, CaptureID: uuid.NewString()})
	if err != nil || kept {
		t.Fatalf("pause: %v (vm kept %v)", err, kept)
	}
	key := paused.Snapshot.StorageKey
	dir, err := to.Make(moveTestAccount, moveTestSandbox, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range []string{SandboxMoveMem, SandboxMoveVMState, SandboxMoveDrive, SandboxMoveBacking} {
		file, err := m.SandboxMoveObject(from, moveTestAccount, moveTestSandbox, key, object)
		if errors.Is(err, ErrSandboxMoveObject) && object == SandboxMoveBacking {
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", object, err)
		}
		metalCopy(t, filepath.Join(dir, object), file)
	}
	// The other node: an empty cache, and a shared store without the capture.
	target := nodeCache()
	vmm.WithStorage(target)
	m.WithStorage(target)
	if err := m.InstallSandboxMove(ctx, to, moveTestAccount, moveTestSandbox, key); err != nil {
		t.Fatalf("install: %v", err)
	}
	if rc, err := shared.Get(ctx, key); err == nil {
		_ = rc.Close()
		t.Fatal("the shared store has the capture; this test would not notice a move that needs it")
	}
	resume := req
	resume.Snapshot, resume.SessionCapture = paused.Snapshot, true
	restored, err := m.WakeSandbox(ctx, resume)
	release()
	if err != nil {
		t.Fatalf("resume on the other node: %v", err)
	}
	if restored.Method != WakeRestore {
		t.Fatalf("resumed by %s, want a restore: %q (%s)", restored.Method, restored.RestoreError, restored.RestoreFallbackReason)
	}
	t.Logf("paused, copied and resumed in %d ms", time.Since(begun).Milliseconds())
	if out, code := userExec(t, m, instance, moveTestSandbox, `cat /tmp/mem.txt`); code != 0 || !strings.Contains(out, "kept-in-memory") {
		t.Fatalf("memory after the move: %q exit %d", out, code)
	}
	// It counts on from where it was, on the restored VM, until it is stopped.
	lines.more(t, 10)
	if out, code := userExec(t, m, instance, moveTestSandbox, `touch /tmp/stop`); code != 0 {
		t.Fatalf("stop: %q exit %d", out, code)
	}
	lines.finish(t)
}

func metalCopy(t *testing.T, dst, src string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// metalCounter reads a command that prints 1, 2, 3, one line each 100 ms, as a
// resumable call continued each time the VM's connections break.
//
// As vmmd does, it closes its connection before each snapshot and opens none
// during one: the guest drops its end without a word, so a caller that only
// reads would wait forever.
type metalCounter struct {
	gate sync.Mutex
	conn *sandboxproto.Conn
	link *sandboxproto.Link
	seen chan int
	last int // the newest line taken from seen
	done chan error
}

// hold cuts the stream until the returned func is called.
func (c *metalCounter) hold() (release func()) {
	c.gate.Lock()
	_ = c.conn.Close()
	return c.gate.Unlock
}

func startMetalCounter(t *testing.T, m *Manager, instance string) *metalCounter {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	id := uuid.NewString()
	open := func(req sandboxproto.Request) (*sandboxproto.Conn, error) {
		conn, err := m.DialSandboxSession(ctx, instance, moveTestSandbox)
		if err != nil {
			return nil, err
		}
		c := sandboxproto.NewConn(conn)
		if err := c.WriteJSON(ctx, sandboxproto.FrameRequest, req); err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	}
	counter := &metalCounter{seen: make(chan int, 10_000), done: make(chan error, 1)}
	resume := func(link *sandboxproto.Link) error {
		counter.gate.Lock()
		defer counter.gate.Unlock()
		c, err := open(sandboxproto.Request{Op: sandboxproto.OpCallResume, CallID: id, Received: link.Received()})
		if err != nil {
			return err
		}
		typ, body, err := c.Read(ctx)
		if err != nil {
			_ = c.Close()
			return err
		}
		var resumed sandboxproto.ResumedFrame
		if typ != sandboxproto.FrameResumed || json.Unmarshal(body, &resumed) != nil {
			_ = c.Close()
			return fmt.Errorf("call_resume answered frame %d: %s", typ, body)
		}
		counter.conn = c
		return link.Attach(ctx, c, resumed.Received, nil)
	}
	conn, err := open(sandboxproto.Request{Op: sandboxproto.OpExec, CallID: id, TimeoutMillis: 600_000, MaxOutputBytes: 1 << 20,
		Argv: []string{"/bin/sh", "-c", "i=1; while [ ! -e /tmp/stop ]; do echo $i; i=$((i+1)); sleep 0.1; done; echo over"}})
	if err != nil {
		t.Fatal(err)
	}
	c := counter
	c.conn = conn
	ready := make(chan struct{})
	c.link = sandboxproto.AdoptLink(ctx, conn, nil, 2*time.Minute, func() {
		<-ready
		for ctx.Err() == nil {
			if resume(c.link) == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	close(ready)
	go func() { c.done <- c.read(ctx) }()
	return c
}

func (c *metalCounter) read(ctx context.Context) error {
	var partial string
	next, over := 1, false
	for {
		typ, body, err := c.link.Read(ctx)
		if err != nil {
			return err
		}
		switch typ {
		case sandboxproto.FrameStdout:
			partial += string(body)
			for {
				line, rest, ok := strings.Cut(partial, "\n")
				if !ok {
					break
				}
				if line == "over" {
					over, partial = true, rest
					continue
				}
				if over || line != fmt.Sprint(next) {
					return fmt.Errorf("line %q, want %d", line, next)
				}
				partial = rest
				c.seen <- next
				next++
			}
		case sandboxproto.FrameResult:
			if !over {
				return fmt.Errorf("the command ended after line %d without its last one", next-1)
			}
			return nil
		case sandboxproto.FrameError:
			return fmt.Errorf("the guest refused the command: %s", body)
		}
	}
}

// more waits for n lines beyond those already read.
func (c *metalCounter) more(t *testing.T, n int) {
	t.Helper()
	for len(c.seen) > 0 {
		c.last = <-c.seen
	}
	c.reach(t, c.last+n)
}

// reach waits for line n.
func (c *metalCounter) reach(t *testing.T, n int) {
	t.Helper()
	timeout := time.After(time.Minute)
	for {
		select {
		case c.last = <-c.seen:
			if c.last >= n {
				return
			}
		case err := <-c.done:
			t.Fatalf("the command's stream ended before line %d: %v", n, err)
		case <-timeout:
			t.Fatalf("no line %d within a minute", n)
		}
	}
}

func (c *metalCounter) finish(t *testing.T) {
	t.Helper()
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatalf("the command's stream: %v", err)
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("the command did not finish on the other node")
	}
}
