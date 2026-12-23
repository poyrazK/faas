package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// Start a real protocol call so disconnecting a reader closes its inbound
// stream independently of the sandbox server context.
func startOutputWait(t *testing.T, f *sandboxFixture, req sandboxproto.Request) *sandboxproto.Client {
	t.Helper()
	host, guest := net.Pipe()
	t.Cleanup(func() { _ = host.Close() })
	go f.srv.serve(t.Context(), guest)
	c, err := sandboxproto.Start(t.Context(), host, req)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func waitForReaderCount(t *testing.T, f *sandboxFixture, n int32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for f.srv.commands.waits.Load() != n {
		if time.Now().After(deadline) {
			t.Fatalf("got %d command waits, want %d", f.srv.commands.waits.Load(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func finishOutputWait(t *testing.T, c *sandboxproto.Client) sandboxproto.ExecOutput {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	raw, err := c.Wait(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var page sandboxproto.ExecOutput
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestSandboxExecWaitBroadcastAndExit(t *testing.T) {
	f := newSandboxFixture(t)
	bg := execReq("cat")
	bg.TimeoutMillis = 30_000
	handle := startBackground(t, f, bg)
	req := sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: handle, WaitFor: "output", WaitMillis: 15_000}
	first, second := startOutputWait(t, f, req), startOutputWait(t, f, req)
	exitReq := req
	exitReq.WaitFor = "exit"
	exit := startOutputWait(t, f, exitReq)
	waitForReaderCount(t, f, 3)
	send := func(data string, closeInput bool) {
		t.Helper()
		f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, Input: []byte(data), CloseInput: closeInput}, nil, nil).decode(t, &sandboxproto.Command{})
	}
	send("abc", false)
	for _, c := range []*sandboxproto.Client{first, second} {
		out := finishOutputWait(t, c)
		if out.WaitedFor != "output" || !out.Running || string(out.Stdout) != "abc" || out.StdoutOffset != 3 {
			t.Fatalf("broadcast %+v", out)
		}
	}
	waitForReaderCount(t, f, 1)
	// Already retained bytes must be available to a late reader immediately.
	req.StdoutOffset, req.MaxBytes = 1, 1
	out := finishOutputWait(t, startOutputWait(t, f, req))
	if string(out.Stdout) != "b" || out.StdoutOffset != 2 {
		t.Fatalf("retained page %+v", out)
	}
	req.StdoutOffset, req.MaxBytes = 3, 0
	tail := startOutputWait(t, f, req)
	waitForReaderCount(t, f, 2)
	send("final", true)
	if got := finishOutputWait(t, tail); string(got.Stdout) != "final" || got.StdoutOffset != 8 {
		t.Fatalf("resumed page %+v", got)
	}
	ended := finishOutputWait(t, exit)
	if !exitedZero(ended.Command) || ended.WaitedFor != "exit" || string(ended.Stdout) != "abcfinal" || ended.StdoutOffset != 8 {
		t.Fatalf("exit lost final bytes: %+v", ended)
	}
	req.StdoutOffset = 8
	if got := finishOutputWait(t, startOutputWait(t, f, req)); got.Running || !exitedZero(got.Command) || len(got.Stdout) != 0 {
		t.Fatalf("already exited %+v", got)
	}
}

func TestSandboxExecWaitStderrAndSkippedOutput(t *testing.T) {
	f := newSandboxFixture(t)
	bg := execReq("sh", "-c", "cat >&2")
	bg.MaxOutputBytes = 4
	handle := startBackground(t, f, bg)
	req := sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: handle, WaitFor: "output", WaitMillis: 5000}
	reader := startOutputWait(t, f, req)
	waitForReaderCount(t, f, 1)
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, Input: []byte("123456")}, nil, nil).decode(t, &sandboxproto.Command{})
	for i := 0; i < 2; i++ {
		got := finishOutputWait(t, reader)
		if !got.Running || !got.SkippedOutput || string(got.Stderr) != "3456" || got.StderrOffset != 6 || got.StdoutOffset != 0 {
			t.Fatalf("stderr %+v", got)
		}
		if i == 0 {
			reader = startOutputWait(t, f, req)
		}
	}
	req.StderrOffset = 6
	exit := startOutputWait(t, f, req)
	waitForReaderCount(t, f, 1)
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	if got := finishOutputWait(t, exit); !exitedZero(got.Command) || len(got.Stderr) != 0 {
		t.Fatalf("silent exit %+v", got)
	}
}

func TestSandboxExecWaitBoundsAndCancellation(t *testing.T) {
	f := newSandboxFixture(t)
	bg := execReq("cat")
	bg.TimeoutMillis = 30_000
	handle := startBackground(t, f, bg)
	req := sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: handle, WaitFor: "output", WaitMillis: 50}
	start := time.Now()
	var out sandboxproto.ExecOutput
	f.call(t, req, nil, nil).decode(t, &out)
	if !out.Running || out.WaitedFor != "output" || len(out.Stdout) != 0 || time.Since(start) < 50*time.Millisecond {
		t.Fatalf("quiet timeout %+v", out)
	}
	req.WaitFor, req.WaitMillis = "exit", 15000
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.handle(ctx, req, &sandboxproto.Call{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait: %v", err)
	}
	var clients []*sandboxproto.Client
	for range maxCommandWaits {
		clients = append(clients, startOutputWait(t, f, req))
	}
	waitForReaderCount(t, f, maxCommandWaits)
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeLimit {
		t.Fatalf("excess wait: %v", r.err)
	}
	var immediate sandboxproto.ExecOutput
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: handle}, nil, nil).decode(t, &immediate)
	if !immediate.Running || immediate.WaitedFor != "" {
		t.Fatalf("ordinary read %+v", immediate)
	}
	for _, client := range clients {
		_ = client.Close()
	}
	waitForReaderCount(t, f, 0)
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, Input: []byte("still running"), CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	if got := finishOutputWait(t, startOutputWait(t, f, req)); !exitedZero(got.Command) || string(got.Stdout) != "still running" {
		t.Fatalf("disconnect affected process %+v", got)
	}
}
