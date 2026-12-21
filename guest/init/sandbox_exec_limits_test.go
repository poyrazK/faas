package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxExecLimitsUnavailable(t *testing.T) {
	f := newSandboxFixture(t)
	bg := execReq("touch", "ran")
	bg.Background = true
	for _, req := range []sandboxproto.Request{execReq("touch", "ran"), bg, serviceRequest(sandboxproto.OpServiceStart, "api")} {
		req.Argv = []string{"touch", "ran"}
		req.Limits = &api.SandboxCommandLimits{MemoryMB: 128}
		if got := f.call(t, req, nil, nil); got.code() != sandboxproto.CodeUnsupported {
			t.Fatalf("%s: %v", req.Op, got.err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.workspace, "ran")); !os.IsNotExist(err) {
		t.Fatalf("command ran: %v", err)
	}
	if len(f.srv.commands.list().Commands) != 0 || len(f.srv.commands.services) != 0 {
		t.Fatal("failed launch saved a handle or service")
	}
	var result sandboxproto.ExecResult
	f.call(t, execReq("true"), nil, nil).decode(t, &result)
	if result.ExitCode != 0 {
		t.Fatal(result)
	}
}

func TestSandboxExecLimitsLifecycle(t *testing.T) {
	f := newSandboxFixture(t)
	want := api.SandboxCommandLimits{CPUMillicores: 500, MemoryMB: 256, PIDs: 64}
	var starts, cleanups atomic.Int32
	r := execRunner{uid: -1, startLimited: func(cmd *exec.Cmd, got api.SandboxCommandLimits) (sandboxCommandCleanup, error) {
		if got != want {
			t.Errorf("launch with limits %+v", got)
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		starts.Add(1)
		return func() *api.SandboxCommandDiagnostics {
			cleanups.Add(1)
			return &api.SandboxCommandDiagnostics{PeakMemoryMB: new(uint64(24)), OOMKills: new(uint64(0))}
		}, nil
	}}
	f.srv.runner, f.srv.commands.runner = r, r
	req := execReq("true")
	req.Limits = &want
	var done sandboxproto.ExecResult
	f.call(t, req, nil, nil).decode(t, &done)
	if done.ExitCode != 0 || cleanups.Load() != 1 || done.TerminationReason != "exited" || done.Diagnostics == nil || *done.Diagnostics.PeakMemoryMB != 24 {
		t.Fatalf("foreground %+v, cleanup count %d", done, cleanups.Load())
	}

	req.Background, req.CommandKey = true, strings.Repeat("a", 64)
	keyed := keyedStart(t, f, req)
	pollUntilExit(t, f, keyed.Handle)
	if retry := keyedStart(t, f, req); !retry.Replayed || retry.Handle != keyed.Handle {
		t.Fatalf("retry %+v", retry)
	}
	req.Limits = &api.SandboxCommandLimits{PIDs: 2}
	if resp := f.call(t, req, nil, nil); resp.code() != sandboxproto.CodeCommandConflict {
		t.Fatalf("changed command caps: %v", resp.err)
	}

	svc := serviceRequest(sandboxproto.OpServiceStart, "api")
	svc.Limits = &want
	original := serviceCall(t, f, svc)
	if original.Limits == nil || *original.Limits != want {
		t.Fatalf("service: %+v", original)
	}
	svc.Limits = nil
	if resp := f.call(t, svc, nil, nil); resp.code() != sandboxproto.CodeCommandConflict {
		t.Fatalf("changed service caps: %v", resp.err)
	}
	next := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "api"))
	if next.Handle == original.Handle || next.Limits == nil || *next.Limits != want {
		t.Fatalf("restart: %+v", next)
	}
	for handle, running := range map[string]bool{original.Handle: false, next.Handle: true, keyed.Handle: false} {
		resp := f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: handle}, nil, nil)
		got, err := api.DecodeSandboxCommandStats(resp.raw, handle)
		if err != nil || got.Running != running || got.Limits == nil || *got.Limits != want {
			t.Fatalf("stats: %s %v", resp.raw, err)
		}
		if running && (got.TerminationReason != "" || got.Diagnostics != nil) {
			t.Fatalf("premature final report %s", resp.raw)
		}
		if !running && (got.Diagnostics == nil || got.Diagnostics.PeakMemoryMB == nil || *got.Diagnostics.PeakMemoryMB != 24) {
			t.Fatalf("missing counters %s", resp.raw)
		}
	}
	removed := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "api"))
	if removed.TerminationReason != "canceled" || removed.Diagnostics == nil {
		t.Fatalf("deleted service %+v", removed)
	}
	if starts.Load() != 4 || cleanups.Load() != 4 {
		t.Fatalf("starts %d, cleanups %d", starts.Load(), cleanups.Load())
	}
}
