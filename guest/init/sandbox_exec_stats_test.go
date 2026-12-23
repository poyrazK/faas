package main

import (
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecStatsUnits(t *testing.T) {
	ru := syscall.Rusage{Utime: syscall.NsecToTimeval(1_234_000_000), Stime: syscall.NsecToTimeval(23_000_000), Maxrss: 4096}
	exit := exitFromStatus(syscall.WaitStatus(9), &ru)
	peak := int64(4096)
	if runtime.GOOS == "linux" {
		peak *= 1024
	}
	if exit.signal != 9 || exit.code != 137 || exit.usage == nil || exit.usage.CPUUserMillis != 1234 ||
		exit.usage.CPUSystemMillis != 23 || exit.usage.PeakMemoryBytes != peak {
		t.Fatalf("converted usage %+v, exit %+v", exit.usage, exit)
	}
	if exitFromStatus(0, nil).usage != nil {
		t.Fatal("invented missing usage")
	}
}

func TestSandboxExecStatsForeground(t *testing.T) {
	f := newSandboxFixture(t)
	var out sandboxproto.ExecResult
	f.call(t, execReq("sh", "-c", "echo ok; exit 3"), nil, nil).decode(t, &out)
	if out.ExitCode != 3 || out.Usage == nil || out.Usage.PeakMemoryBytes <= 0 || out.Usage.WallTimeMillis != out.WallTimeMillis ||
		out.Usage.CPUUserMillis < 0 || out.Usage.CPUSystemMillis < 0 {
		t.Fatalf("foreground usage %+v: %+v", out.Usage, out)
	}
}

func TestSandboxExecStatsBackground(t *testing.T) {
	f := newSandboxFixture(t)
	handle := startBackground(t, f, execReq("cat"))
	query := sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: handle}
	stats := func() api.SandboxCommandStats {
		t.Helper()
		r := f.call(t, query, nil, nil)
		if r.err != nil || r.stdout.Len() != 0 || r.stderr.Len() != 0 || strings.Contains(string(r.raw), "argv") || strings.Contains(string(r.raw), "private-output") {
			t.Fatalf("unexpected stats response %s %v", r.raw, r.err)
		}
		got, err := api.DecodeSandboxCommandStats(r.raw, handle)
		if err != nil {
			t.Fatalf("stats %s: %v", r.raw, err)
		}
		return got
	}
	if got := stats(); !got.Running || got.SandboxCommandUsage != nil || got.ExitCode != nil {
		t.Fatalf("live %+v", got)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: handle, Input: []byte("private-output"), CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	out := pollUntilExit(t, f, handle)
	final := stats()
	if final.Running || final.ExitCode == nil || *final.ExitCode != 0 || final.TimedOut || final.SandboxCommandUsage == nil ||
		out.Usage == nil || *out.Usage != *final.SandboxCommandUsage || string(out.Stdout) != "private-output" {
		t.Fatalf("final %+v output %+v", final, out)
	}
	var list sandboxproto.ExecList
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecList}, nil, nil).decode(t, &list)
	if len(list.Commands) != 1 || list.Commands[0].Usage == nil || *list.Commands[0].Usage != *out.Usage {
		t.Fatalf("command list %+v", list)
	}
	time.Sleep(15 * time.Millisecond)
	if again := stats(); again.SandboxCommandUsage == nil || *again.SandboxCommandUsage != *out.Usage {
		t.Fatal("usage changed after exit")
	}
	query.Handle = "c0000000000000000"
	if r := f.call(t, query, nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatalf("unknown handle: %v", r.err)
	}
}

func TestSandboxExecStatsTimeout(t *testing.T) {
	f := newSandboxFixture(t)
	req := execReq("sleep", "30")
	req.TimeoutMillis = 150
	handle := startBackground(t, f, req)
	out := pollUntilExit(t, f, handle)
	var got api.SandboxCommandStats
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: handle}, nil, nil).decode(t, &got)
	if got.TerminationReason != "timeout" || out.TerminationReason != "timeout" || !got.TimedOut || !out.TimedOut || got.Signal != 15 || got.ExitCode == nil || *got.ExitCode != 143 ||
		got.SandboxCommandUsage == nil || got.WallTimeMillis < req.TimeoutMillis {
		t.Fatalf("timeout %+v: %+v", got, got.SandboxCommandUsage)
	}
}
