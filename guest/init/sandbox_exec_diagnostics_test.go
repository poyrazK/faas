package main

import (
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecDiagnosticsCounters(t *testing.T) {
	leaf := t.TempDir()
	write := func(name, raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(leaf, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("memory.current", "524288\n")
	write("memory.events", "oom 3\noom_group_kill 7\noom_kill -1\n")
	write("cpu.stat", "nr_periods 99\nnr_throttled junk\nthrottled_usec 18446744073709551616")
	if d := readSandboxDiagnostics(leaf); d != nil {
		t.Fatalf("invented diagnostics: %+v", d)
	}
	write("pids.events", "max 0\n")
	if d := readSandboxDiagnostics(leaf); !reflect.DeepEqual(d, &api.SandboxCommandDiagnostics{PIDsLimitHits: new(uint64(0))}) {
		t.Fatalf("measured zero: %+v", d)
	}
	write("memory.peak", "267386881\n")
	write("memory.events", "oom 3\noom_kill\t1\noom_group_kill 2")
	write("cpu.stat", "nr_throttled 42\nthrottled_usec 1240999\n")
	write("pids.events", "max 5\n")
	want := &api.SandboxCommandDiagnostics{OOMKills: new(uint64(1)), PeakMemoryMB: new(uint64(256)), CPUThrottledPeriods: new(uint64(42)), CPUThrottledMillis: new(uint64(1240)), PIDsLimitHits: new(uint64(5))}
	if got := readSandboxDiagnostics(leaf); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected readings %+v", got)
	}
}

func TestSandboxExecTerminationEvidence(t *testing.T) {
	oom := &api.SandboxCommandDiagnostics{OOMKills: new(uint64(1))}
	for _, tc := range []struct {
		signal  int
		sent    syscall.Signal
		d       *api.SandboxCommandDiagnostics
		timeout bool
		want    string
	}{
		{9, 0, nil, false, "signal"},
		{9, 0, &api.SandboxCommandDiagnostics{OOMKills: new(uint64(0))}, false, "signal"},
		{9, 0, oom, false, "oom_killed"},
		{0, 0, oom, false, "exited"},
		{15, 0, oom, false, "signal"},
		{9, syscall.SIGKILL, oom, false, "canceled"},
		{9, syscall.SIGKILL, oom, true, "timeout"},
		{0, syscall.SIGTERM, nil, true, "timeout"},
	} {
		exit := sandboxExit{termination: sandboxTermination(tc.signal, tc.sent, tc.d)}
		if got := exit.report(tc.timeout); got.TerminationReason != tc.want || got.Diagnostics != tc.d {
			t.Errorf("%+v got %+v", tc, got)
		}
	}
}

func TestSandboxExecDiagnosticsExitAndCancel(t *testing.T) {
	f := newSandboxFixture(t)
	for cmd, reason := range map[string]string{"exit 137": "exited", "kill -KILL $$": "signal"} {
		var result sandboxproto.ExecResult
		f.call(t, execReq("sh", "-c", cmd), nil, nil).decode(t, &result)
		if result.ExitCode != 137 || result.TerminationReason != reason || result.Diagnostics != nil {
			t.Errorf("%s: %+v", cmd, result)
		}
	}
	handle := startBackground(t, f, execReq("cat"))
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecKill, Handle: handle}, nil, nil).decode(t, &sandboxproto.Command{})
	if out := pollUntilExit(t, f, handle); out.TerminationReason != "canceled" || out.Signal != 9 {
		t.Fatalf("killed command %+v", out)
	}
	var stats api.SandboxCommandStats
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: handle}, nil, nil).decode(t, &stats)
	if stats.TerminationReason != "canceled" {
		t.Fatalf("final stats %+v", stats)
	}
}
