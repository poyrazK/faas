package main

// adr: 20261227143703 amendment 1 — a keep_awake command holds the session
// awake while it runs, a quiet one until it prints or is sent input again,
// an ordinary one never, and a fork's copy not at all.

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func askSandboxAwake(t *testing.T, f *sandboxFixture, wait time.Duration) sandboxproto.AwakeResult {
	t.Helper()
	var out sandboxproto.AwakeResult
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpAwakeWait, WaitMillis: wait.Milliseconds()}, nil, nil).decode(t, &out)
	return out
}

func TestSandboxKeepAwake(t *testing.T) {
	old := sandboxAwakePoll
	sandboxAwakePoll = 5 * time.Millisecond
	t.Cleanup(func() { sandboxAwakePoll = old })
	start := func(t *testing.T, quiet time.Duration) (*sandboxFixture, string) {
		f := newSandboxFixture(t)
		startBackground(t, f, execReq("sleep", "5"))
		if got := askSandboxAwake(t, f, time.Second); got.Awake || got.Commands != 0 {
			t.Fatalf("an ordinary command counts: %+v", got)
		}
		req := execReq("cat")
		req.KeepAwake, req.KeepAwakeQuietMillis, req.TimeoutMillis = true, quiet.Milliseconds(), 2*sandboxproto.MaxTimeoutMillis
		return f, startBackground(t, f, req)
	}
	t.Run("until it exits", func(t *testing.T) {
		f, handle := start(t, 0)
		if got := askSandboxAwake(t, f, 50*time.Millisecond); !got.Awake || got.Commands != 1 {
			t.Fatalf("while it runs: %+v", got)
		}
		time.AfterFunc(50*time.Millisecond, func() {
			_, _ = f.srv.commands.input(sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, CloseInput: true})
		})
		started := time.Now()
		if got := askSandboxAwake(t, f, 30*time.Second); got.Awake || got.Commands != 0 || time.Since(started) > 10*time.Second {
			t.Fatalf("after it exits: %+v in %s", got, time.Since(started))
		}
	})
	t.Run("while it is not quiet", func(t *testing.T) {
		f, handle := start(t, time.Minute)
		quiet := func() {
			long := time.Now().Add(-time.Hour)
			f.srv.commands.byID[handle].awake.touched.Store(&long)
		}
		if got := askSandboxAwake(t, f, 10*time.Millisecond); !got.Awake {
			t.Fatalf("just started: %+v", got)
		}
		quiet()
		if got := askSandboxAwake(t, f, 10*time.Second); got.Awake || got.Commands != 1 {
			t.Fatalf("quiet: %+v", got)
		}
		f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, Input: []byte("x")}, nil, nil).decode(t, &sandboxproto.Command{})
		if got := askSandboxAwake(t, f, 10*time.Millisecond); !got.Awake {
			t.Fatalf("after input: %+v", got)
		}
	})
	t.Run("not in a fork", func(t *testing.T) {
		f, _ := start(t, 0)
		f.call(t, sandboxproto.Request{Op: sandboxproto.OpForked, ForkedFrom: "6f1c1c0e-1111-4222-8333-944444444444"}, nil, nil).decode(t, &sandboxproto.ForkedResult{})
		if got := askSandboxAwake(t, f, time.Second); got.Awake || got.Commands != 0 {
			t.Fatalf("a fork's copy counts: %+v", got)
		}
	})
}
