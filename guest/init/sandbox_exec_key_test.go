package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func keyedStart(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxCommandStartResult {
	t.Helper()
	result := f.call(t, req, nil, nil)
	if result.err != nil {
		t.Fatal(result.err)
	}
	out, err := api.DecodeSandboxCommandStart(result.raw, true)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSandboxExecKeyConcurrentStart(t *testing.T) {
	f := newSandboxFixture(t)
	f.srv.commands.max = 1
	req := execReq("sh", "-c", "printf x >> launches; cat; exit 7")
	req.Background, req.CommandKey = true, strings.Repeat("a", 64)
	req.Env = map[string]string{"A": "one", "B": "two"}
	req.TimeoutMillis = 30_000
	const n = 16
	var results [n]api.SandboxCommandStartResult
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			result, err := f.srv.exec(t.Context(), req, &sandboxproto.Call{})
			if err != nil {
				t.Errorf("start %d: %v", i, err)
				return
			}
			results[i] = result.(api.SandboxCommandStartResult)
		})
	}
	close(start)
	wg.Wait()
	handle := results[0].Handle
	first := 0
	for _, got := range results {
		if !got.Running || got.Handle != handle || got.ExitCode != nil {
			t.Fatalf("concurrent start %+v", got)
		}
		if !got.Replayed {
			first++
		}
	}
	if first != 1 || len(f.srv.commands.list().Commands) != 1 {
		t.Fatalf("%d original launches", first)
	}
	// A retry still names the original process after the session environment
	// changes, and map insertion order does not affect the fingerprint.
	f.srv.setSessionEnv(map[string]string{"EXTRA": "new"})
	req.Env = map[string]string{"B": "two", "A": "one"}
	if got := keyedStart(t, f, req); !got.Replayed || got.Handle != handle || !got.Running {
		t.Fatalf("live replay %+v", got)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, Input: []byte("hello"), CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	if output := pollUntilExit(t, f, handle); string(output.Stdout) != "hello" {
		t.Fatalf("original stream %+v", output)
	}
	if got := keyedStart(t, f, req); !got.Replayed || got.Handle != handle || got.Running || got.ExitCode == nil || *got.ExitCode != 7 {
		t.Fatalf("finished replay %+v", got)
	}
	if launches, err := os.ReadFile(filepath.Join(f.workspace, "launches")); err != nil || string(launches) != "x" {
		t.Fatalf("side effects %q: %v", launches, err)
	}
}

func TestSandboxExecKeyLostResponse(t *testing.T) {
	f := newSandboxFixture(t)
	req := execReq("sh", "-c", "printf x >> launches")
	req.Background, req.CommandKey = true, strings.Repeat("1", 64)
	host, guest := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.serve(t.Context(), guest)
	}()
	client, err := sandboxproto.Start(t.Context(), host, req)
	if err != nil {
		t.Fatal(err)
	}
	// Lose the first response after the complete request has crossed the wire.
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("first call did not finish after disconnect")
	}
	got := keyedStart(t, f, req)
	if !got.Replayed || !exitedZero(pollUntilExit(t, f, got.Handle).Command) {
		t.Fatalf("lost response retry %+v", got)
	}
	if launches, err := os.ReadFile(filepath.Join(f.workspace, "launches")); err != nil || string(launches) != "x" {
		t.Fatalf("side effects %q: %v", launches, err)
	}
}

func TestSandboxExecKeyConflictsAndEviction(t *testing.T) {
	f := newSandboxFixture(t)
	f.srv.commands.max = 1
	req := execReq("true")
	req.Background, req.CommandKey = true, strings.Repeat("b", 64)
	orig := keyedStart(t, f, req)
	pollUntilExit(t, f, orig.Handle)
	for name, change := range map[string]func(*sandboxproto.Request){
		"argv":    func(r *sandboxproto.Request) { r.Argv = []string{"false"} },
		"env":     func(r *sandboxproto.Request) { r.Env = map[string]string{"SECRET": "private-value"} },
		"workdir": func(r *sandboxproto.Request) { r.Workdir = "sub" },
		"user":    func(r *sandboxproto.Request) { r.RunAs = sandboxproto.RunAsRoot },
		"timeout": func(r *sandboxproto.Request) { r.TimeoutMillis++ },
		"output":  func(r *sandboxproto.Request) { r.MaxOutputBytes++ },
		"tty":     func(r *sandboxproto.Request) { r.TTY = true; r.Rows = 24; r.Cols = 80 },
		"fork":    func(r *sandboxproto.Request) { r.ReseedOnFork = true },
	} {
		other := req
		change(&other)
		if result := f.call(t, other, nil, nil); result.code() != sandboxproto.CodeCommandConflict || strings.Contains(result.err.Error(), "private-value") {
			t.Errorf("%s should conflict without echoing the command: %v", name, result.err)
		}
	}
	next := req
	next.CommandKey = strings.Repeat("c", 64)
	next.Argv = []string{"/does/not/exist"}
	if r := f.call(t, next, nil, nil); r.code() != sandboxproto.CodeStartFailed {
		t.Fatal("expected a failed launch")
	}
	if got := keyedStart(t, f, req); !got.Replayed || got.Handle != orig.Handle || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("failed start evicted the original %+v", got)
	}
	next.Argv = req.Argv
	replacement := keyedStart(t, f, next)
	if replacement.Replayed || replacement.Handle == orig.Handle {
		t.Fatalf("failed start reserved key %+v", replacement)
	}
	pollUntilExit(t, f, replacement.Handle)
	// The replacement evicted the original handle. A late retry still
	// replays its final status instead of launching the command again.
	if got := keyedStart(t, f, req); !got.Replayed || got.Handle != orig.Handle || got.Running || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("evicted key relaunched %+v", got)
	}
	if got := keyedStart(t, f, req); !got.Replayed || got.Handle != orig.Handle {
		t.Fatalf("second late retry %+v", got)
	}
	// The replayed handle still answers: final status, output gone.
	if out := pollUntilExit(t, f, orig.Handle); !exitedZero(out.Command) || len(out.Stdout) != 0 {
		t.Fatalf("evicted handle read %+v", out)
	}
	// Killing a retired handle signals nothing: its PID may be reused.
	var killed sandboxproto.Command
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecKill, Handle: orig.Handle}, nil, nil).decode(t, &killed)
	if !exitedZero(killed) {
		t.Fatalf("retired kill %+v", killed)
	}
	evicted := req
	evicted.Argv = []string{"false"}
	if result := f.call(t, evicted, nil, nil); result.code() != sandboxproto.CodeCommandConflict {
		t.Fatalf("evicted key reused for a different command: %v", result.err)
	}
	if got := len(f.srv.commands.list().Commands); got != 1 {
		t.Fatalf("late retries launched commands: %d listed", got)
	}
	// Only the most recent evicted keys are remembered.
	for i := range sandboxRetiredKeys {
		other := req
		other.CommandKey = fmt.Sprintf("%064x", i+1)
		pollUntilExit(t, f, keyedStart(t, f, other).Handle)
	}
	fresh := keyedStart(t, f, req)
	if fresh.Replayed || fresh.Handle == orig.Handle {
		t.Fatalf("key outlived its retired record %+v", fresh)
	}
	pollUntilExit(t, f, fresh.Handle)
	req.CommandKey = ""
	first := startBackground(t, f, req)
	pollUntilExit(t, f, first)
	second := startBackground(t, f, req)
	pollUntilExit(t, f, second)
	if first == second {
		t.Fatal("unkeyed starts were deduplicated")
	}
}
