package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecStatsLiveProc(t *testing.T) {
	root := t.TempDir()
	write := func(name, stat string) {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Include an embedded closing parenthesis, whitespace and large cutime
	// and cstime fields to catch offset and child double-counting mistakes.
	const leader = "40 (node ) app\n) S 1 40 1 0 0 0 0 0 0 0 11 4 900 800 20 0 1 0 50 8192 2 0\n"
	write("40", leader)
	write("41", "41 (worker) R 40 40 1 0 0 0 0 0 0 0 2 1 0 0 20 0 1 0 60 16384 3 0\n")
	write("42", "42 (detached) S 40 42 1 0 0 0 0 0 0 0 5 9 0 0 20 0 1 0 70 8192 2 0\n")
	write("43", "43 (zombie) Z 40 40 1 0 0 0 0 0 0 0 7 4 0 0 20 0 1 0 80 8192 2 0\n")
	write("self", "ignored")
	got, err := sampleProcessGroup(t.Context(), root, 40, 32)
	want := api.SandboxCommandLiveStats{ProcessCount: 2, CPUUserMillis: 130, CPUSystemMillis: 50, RSSBytes: 5 * int64(os.Getpagesize())}
	if err != nil || got == nil || *got != want {
		t.Fatalf("group %+v: %v", got, err)
	}
	got, err = sampleProcessGroup(t.Context(), root, 40, 1)
	if err != nil || got == nil || !got.Partial || got.ProcessCount < 1 || got.CPUUserMillis < 110 {
		t.Fatalf("bounded scan %+v: %v", got, err)
	}
	write("44", "44 (bad) R 1 40")
	if err := os.Mkdir(filepath.Join(root, "45"), 0700); err != nil {
		t.Fatal(err)
	}
	want.Partial = true
	got, err = sampleProcessGroup(t.Context(), root, 40, 32)
	if err != nil || got == nil || *got != want {
		t.Fatalf("incomplete scan %+v: %v", got, err)
	}
	for _, bad := range []string{
		strings.Replace(leader, "40 (", "4 (", 1),
		strings.Replace(leader, "S 1 40", "S 1 5", 1),
		strings.Replace(leader, "11 4", "-1 4", 1),
		strings.Replace(leader, "11 4", "9223372036854775807 4", 1),
		strings.Repeat("x", 4097), "",
	} {
		write("40", bad)
		if sample, err := sampleProcessGroup(t.Context(), root, 40, 32); err == nil || sample != nil {
			t.Fatalf("accepted broken leader: %+v", sample)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := sampleProcessGroup(ctx, root, 40, 32); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

type liveTestProcess struct {
	sandboxProcess
	sample func() (*api.SandboxCommandLiveStats, error)
}

func (p liveTestProcess) liveStats(context.Context) (*api.SandboxCommandLiveStats, error) {
	return p.sample()
}

func TestSandboxExecStatsLiveState(t *testing.T) {
	f := newSandboxFixture(t)
	c := f.srv.commands
	req := sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: "c1111111111111111", Live: true}
	started := time.Unix(100, 0)
	c.now = func() time.Time { return started.Add(147 * time.Millisecond) }
	cmd := &backgroundCommand{handle: req.Handle, started: started, exited: make(chan struct{}), done: make(chan struct{})}
	c.byID[req.Handle] = cmd
	c.samples.Store(2)
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeLimit || c.samples.Load() != 2 {
		t.Fatalf("limit: %v", r.err)
	}
	c.samples.Store(0)
	cmd.proc = liveTestProcess{sample: func() (*api.SandboxCommandLiveStats, error) {
		return nil, os.ErrNoHandle
	}}
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeUnsupported || c.samples.Load() != 0 {
		t.Fatalf("unavailable: %v", r.err)
	}
	cmd.proc = liveTestProcess{sample: func() (*api.SandboxCommandLiveStats, error) {
		return &api.SandboxCommandLiveStats{ProcessCount: 2, Partial: true}, nil
	}}
	var got api.SandboxCommandStats
	f.call(t, req, nil, nil).decode(t, &got)
	if !got.Running || got.Live == nil || got.Live.ElapsedMillis != 147 || !got.Live.Partial || got.SandboxCommandUsage != nil {
		t.Fatalf("sample %+v", got)
	}
	// The command exits during the scan, while output is still draining.
	cmd.proc = liveTestProcess{sample: func() (*api.SandboxCommandLiveStats, error) {
		cmd.exit = sandboxExit{code: 4, usage: &api.SandboxCommandUsage{WallTimeMillis: 148}}
		close(cmd.exited)
		return &api.SandboxCommandLiveStats{ProcessCount: 1}, nil
	}}
	for range 2 {
		var final api.SandboxCommandStats
		f.call(t, req, nil, nil).decode(t, &final)
		if final.Running || final.Live != nil || final.ExitCode == nil || *final.ExitCode != 4 || final.SandboxCommandUsage == nil || final.WallTimeMillis != 148 {
			t.Fatalf("exit %+v", final)
		}
	}
}

// PID 1 uses wait4 outside os/exec. The original pidfd must disqualify a
// stale PID even though Cmd.Wait has never seen the exit.
func TestSandboxExecStatsLiveReaped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux pidfds")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Release()
	for {
		_, err := syscall.Wait4(cmd.Process.Pid, nil, 0, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	p := &execProcess{cmd: cmd}
	if got, err := p.liveStats(t.Context()); got != nil || !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("reaped process: %+v %v", got, err)
	}
}

// The same test binary acts as a wrapper and a worker in its process group.
// This also works in a minimal Linux guest with no shell or process tools.
func TestSandboxExecStatsLiveGroup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux procfs and pidfds")
	}
	const run = "-test.run=^TestSandboxExecStatsLiveGroup$"
	switch os.Getenv("SANDBOX_STATS_TEST_ROLE") {
	case "worker":
		fmt.Println("worker ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	case "wrapper":
		child := exec.CommandContext(t.Context(), os.Args[0], run)
		child.Env = []string{"SANDBOX_STATS_TEST_ROLE=worker"}
		child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := child.Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	f := newSandboxFixture(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	req := execReq(bin, run)
	req.TimeoutMillis = 60_000
	req.Env = map[string]string{"SANDBOX_STATS_TEST_ROLE": "wrapper"}
	handle := startBackground(t, f, req)
	t.Cleanup(func() { _, _ = f.srv.commands.kill(sandboxproto.Request{Handle: handle}) })
	var output sandboxproto.ExecOutput
	// Starting two copies of the guest test binary can take several
	// seconds under emulation. Wait for the worker's own readiness line.
	wait := sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: handle, WaitFor: sandboxproto.ExecWaitOutput, WaitMillis: 15_000}
	for range 3 {
		f.call(t, wait, nil, nil).decode(t, &output)
		if !output.Running || len(output.Stdout)+len(output.Stderr) > 0 {
			break
		}
	}
	if !strings.Contains(string(output.Stdout), "worker ready") {
		t.Fatalf("worker not ready: %q %q", output.Stdout, output.Stderr)
	}
	query := sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: handle, Live: true}
	r := f.call(t, query, nil, nil)
	if r.err != nil || strings.Contains(string(r.raw), "worker") || strings.Contains(string(r.raw), "argv") {
		t.Fatalf("unexpected stats: %s %v", r.raw, r.err)
	}
	opts := api.SandboxCommandStatsOptions{Live: true}
	got, err := opts.Decode(r.raw, handle)
	if err != nil || got.Live == nil || got.Live.ProcessCount != 2 || got.Live.RSSBytes <= 0 {
		t.Fatalf("group %s: %v", r.raw, err)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	done := pollUntilExit(t, f, handle)
	final, err := opts.Decode(f.call(t, query, nil, nil).raw, handle)
	if err != nil || final.Running || final.Live != nil || final.ExitCode == nil || *final.ExitCode != 0 || final.SandboxCommandUsage == nil || done.Usage == nil || *done.Usage != *final.SandboxCommandUsage {
		t.Fatalf("final %+v: %v", final, err)
	}
}
