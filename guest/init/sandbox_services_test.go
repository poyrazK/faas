package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func serviceRequest(op, name string) sandboxproto.Request {
	req := sandboxproto.Request{Op: op, ServiceName: name}
	if op == sandboxproto.OpServiceStart || op == sandboxproto.OpServiceRestart {
		req.TimeoutMillis, req.MaxOutputBytes = 60_000, 4096
	}
	if op == sandboxproto.OpServiceStart {
		req.Argv, req.Background = []string{"cat"}, true
	}
	return req
}

func serviceCall(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxService {
	t.Helper()
	resp := f.call(t, req, nil, nil)
	got, err := api.DecodeSandboxService(resp.raw, req.ServiceName)
	if resp.err != nil || err != nil || strings.Contains(string(resp.raw), "private") || resp.stdout.Len()+resp.stderr.Len() != 0 {
		t.Fatalf("%s: %s %v %v", req.Op, resp.raw, resp.err, err)
	}
	return got
}

func TestSandboxServiceCheckpointEnv(t *testing.T) {
	f := newSandboxFixture(t)
	req := serviceRequest(sandboxproto.OpServiceStart, "api")
	req.Env = map[string]string{"SECRET": "private-service"}
	serviceCall(t, f, req)
	check := func(want int) {
		t.Helper()
		r := f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionState}, nil, nil)
		var state sandboxproto.SessionStateResult
		r.decode(t, &state)
		if state.EnvCount != want || strings.Contains(string(r.raw), "SECRET") || strings.Contains(string(r.raw), "private-service") {
			t.Fatalf("session_state %s", r.raw)
		}
	}
	check(1)
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "api"))
	check(1)
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "api"))
	check(0)
}

func TestSandboxServiceLifecycle(t *testing.T) {
	f := newSandboxFixture(t)
	req := serviceRequest(sandboxproto.OpServiceStart, "api")
	req.Env = map[string]string{"SECRET": "private-value"}
	req.Argv = []string{"sh", "-c", "printf private-log; exec cat"}
	started := serviceCall(t, f, req)
	if started.State != "running" || started.StartedAtUnix == 0 {
		t.Fatalf("start %+v", started)
	}
	var log sandboxproto.ExecOutput
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: started.Handle, WaitFor: "output", WaitMillis: 5000}, nil, nil).decode(t, &log)
	if string(log.Stdout) != "private-log" {
		t.Fatalf("logs %q", log.Stdout)
	}
	small := serviceRequest(sandboxproto.OpServiceRestart, "api")
	small.TimeoutMillis--
	if r := f.call(t, small, nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatalf("reduced cap: %v", r.err)
	}
	other := req
	other.Env = map[string]string{"SECRET": "other"}
	if r := f.call(t, other, nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatalf("conflicting start: %v", r.err)
	}
	get := serviceRequest(sandboxproto.OpServiceGet, "api")
	if got := serviceCall(t, f, get); got.Handle != started.Handle || got.State != "running" {
		t.Fatalf("changed original %+v", got)
	}
	next := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "api"))
	if next.Handle == started.Handle || next.State != "running" {
		t.Fatalf("restart %+v", next)
	}
	var stats api.SandboxCommandStats
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: started.Handle}, nil, nil).decode(t, &stats)
	if stats.Running || stats.ExitCode == nil || stats.SandboxCommandUsage == nil {
		t.Fatalf("previous stats %+v", stats)
	}
	for range 2 {
		stopped := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "api"))
		if stopped.Handle != next.Handle || stopped.State != "stopped" || stopped.ExitCode == nil {
			t.Fatalf("stop %+v", stopped)
		}
	}
	if got := serviceCall(t, f, req); got.State != "stopped" || got.Handle != next.Handle {
		t.Fatalf("PUT restarted a stopped service: %+v", got)
	}
	final := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "api"))
	removed := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "api"))
	if removed.State != "removed" || removed.Handle != final.Handle || removed.ExitCode == nil {
		t.Fatalf("delete %+v", removed)
	}
	if r := f.call(t, get, nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatalf("deleted %v", r.err)
	}
}

func TestSandboxServiceConcurrentPut(t *testing.T) {
	f := newSandboxFixture(t)
	f.srv.commands.max = 1
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	var wg sync.WaitGroup
	var handles [12]string
	for i := range handles {
		wg.Go(func() {
			v, err := f.srv.service(t.Context(), req, nil)
			if err != nil {
				t.Errorf("start: %v", err)
				return
			}
			handles[i] = v.(api.SandboxService).Handle
		})
	}
	wg.Wait()
	for _, h := range handles {
		if h == "" || h != handles[0] {
			t.Fatalf("handles %v", handles)
		}
	}
	if len(f.srv.commands.list().Commands) != 1 {
		t.Fatal("duplicate commands")
	}
	if r := f.call(t, serviceRequest(sandboxproto.OpServiceStart, "another"), nil, nil); r.code() != sandboxproto.CodeLimit {
		t.Fatalf("limit %v", r.err)
	}
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
}

func TestSandboxServiceRetention(t *testing.T) {
	f := newSandboxFixture(t)
	f.srv.commands.max = 1
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	req.Argv = []string{"/no-such-binary"}
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeStartFailed {
		t.Fatalf("start failure: %v", r.err)
	}
	req.Argv = []string{"sh", "-c", "exit 7"}
	started := serviceCall(t, f, req)
	pollUntilExit(t, f, started.Handle)
	other := startBackground(t, f, execReq("sh", "-c", "exit 0"))
	pollUntilExit(t, f, other)
	if _, err := f.srv.commands.find(started.Handle); err == nil {
		t.Fatal("service pinned logs")
	}
	got := serviceCall(t, f, req)
	if got.Handle != started.Handle || got.State != "failed" || got.ExitCode == nil || *got.ExitCode != 7 {
		t.Fatalf("retained %+v", got)
	}
	restarted := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "worker"))
	if restarted.Handle == started.Handle {
		t.Fatal("failed to restart after eviction")
	}
	pollUntilExit(t, f, restarted.Handle)
}

func TestSandboxServiceReadiness(t *testing.T) {
	f := newSandboxFixture(t)
	var healthy atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() || r.URL.Path != "/health" {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	req := serviceRequest(sandboxproto.OpServiceStart, "web")
	req.Ready = &api.SandboxCommandReadyRequest{Port: srv.Listener.Addr().(*net.TCPAddr).Port, Path: "/health", ExpectedStatus: 204, TimeoutMillis: 500}
	first := serviceCall(t, f, req)
	if first.State != "unready" || first.Readiness == nil || first.Readiness.Reason != "timeout" {
		t.Fatalf("timeout %+v", first)
	}
	healthy.Store(true)
	next := serviceCall(t, f, req)
	if next.State != "ready" || next.Readiness == nil || next.Handle != first.Handle || next.Readiness.LastStatus != 204 {
		t.Fatalf("ready %+v", next)
	}
	list := f.call(t, sandboxproto.Request{Op: sandboxproto.OpServiceList}, nil, nil)
	items, err := api.DecodeSandboxServiceList(list.raw)
	if err != nil || len(items.Items) != 1 || items.Items[0].State != "ready" {
		t.Fatalf("list %s %v", list.raw, err)
	}
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "web"))
}

func TestSandboxServiceStopsSurvivingWorker(t *testing.T) {
	f := newSandboxFixture(t)
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	req.Argv = []string{"sh", "-c", `(trap '' TERM; echo ready; exec sleep 30) & wait`}
	got := serviceCall(t, f, req)
	cmd, err := f.srv.commands.find(got.Handle)
	if err != nil {
		t.Fatal(err)
	}
	var output sandboxproto.ExecOutput
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: got.Handle, WaitFor: "output", WaitMillis: 5000}, nil, nil).decode(t, &output)
	if !strings.Contains(string(output.Stdout), "ready") {
		t.Fatalf("worker did not start %q", output.Stderr)
	}
	stop := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	if stop.State != "stopped" || cmd.proc.remainingGroup() {
		t.Fatalf("worker left running: %+v", stop)
	}
}

func TestSandboxServiceStopWhileStarting(t *testing.T) {
	f := newSandboxFixture(t)
	entered := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-r.Context().Done()
	}))
	defer srv.Close()
	req := serviceRequest(sandboxproto.OpServiceStart, "web")
	req.Ready = &api.SandboxCommandReadyRequest{Port: srv.Listener.Addr().(*net.TCPAddr).Port, Path: "/health", ExpectedStatus: 200, TimeoutMillis: 10000}
	done := make(chan *callResult, 1)
	go func() { done <- f.call(t, req, nil, nil) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not start")
	}
	got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "web"))
	if got.State != "starting" {
		t.Fatalf("status %+v", got)
	}
	if stop := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "web")); stop.State != "stopped" {
		t.Fatalf("stop %+v", stop)
	}
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not interrupt startup")
	}
}
