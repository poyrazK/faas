package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type unavailableServiceRunner struct{}

func (unavailableServiceRunner) start(sandboxCommandSpec) (sandboxProcess, error) {
	return nil, errors.New("private-start-failure")
}

func TestSandboxServiceRestartBlocked(t *testing.T) {
	for _, reason := range []string{"capacity", "start_failed", "previous_group_running"} {
		t.Run(reason, func(t *testing.T) {
			f := newSandboxFixture(t)
			c := f.srv.commands
			t.Cleanup(c.closeServiceRestarts)
			c.max = 1
			req := supervisedRequest("always", "true")
			req.RestartPolicy.BackoffMillis = 10000
			first := serviceCall(t, f, req)
			pollUntilExit(t, f, first.Handle)
			waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.State == "restarting" })
			if reason == "capacity" {
				other := startBackground(t, f, execReq("cat"))
				defer func() {
					f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecKill, Handle: other}, nil, nil)
					pollUntilExit(t, f, other)
				}()
			}
			c.mu.Lock()
			v := c.services["worker"]
			if v.timer != nil {
				v.timer.Stop()
			}
			if reason == "start_failed" {
				c.runner = unavailableServiceRunner{}
			}
			c.mu.Unlock()
			f.srv.restartService(v, first.Handle, func() bool { return reason == "previous_group_running" })
			got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker"))
			if got.State != "failed" || got.Handle != first.Handle || got.RestartCount != 0 || got.NextRestartAtUnix != 0 || got.RestartBlockedReason != reason {
				t.Fatal(got)
			}
		})
	}
}

func TestSandboxServiceRestartHistoryBound(t *testing.T) {
	v := namedService{}
	for i := range api.SandboxServiceHistoryLimit + 3 {
		previous := v.view
		previous.Handle, previous.ExitCode, previous.TerminationReason = newCommandHandle(), new(i), "exited"
		v.view = api.SandboxService{}
		v.recordLaunchLocked(previous, time.Now(), false)
		if len(previous.RestartHistory) > 0 && previous.RestartHistory[len(previous.RestartHistory)-1].ExitCode != i-1 {
			t.Fatal("a previous receipt was mutated")
		}
	}
	history := v.view.RestartHistory
	if len(history) != api.SandboxServiceHistoryLimit || history[0].ExitCode != 3 || history[len(history)-1].ExitCode != api.SandboxServiceHistoryLimit+2 {
		t.Fatal(history)
	}
}

func supervisedRequest(mode string, args ...string) sandboxproto.Request {
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	req.Argv = args
	req.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: mode, MaxRestarts: 2, BackoffMillis: 250}
	return req
}

func waitServiceStatus(t *testing.T, f *sandboxFixture, match func(api.SandboxService) bool) api.SandboxService {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		s := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker"))
		if match(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for service, last status %+v", s)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestSandboxServiceAutomaticRestartProbesNewHandle(t *testing.T) {
	f := newSandboxFixture(t)
	t.Cleanup(f.srv.commands.closeServiceRestarts)
	var probes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.WriteHeader(204)
	}))
	defer server.Close()
	req := supervisedRequest("on_failure", "sh", "-c", `if [ ! -e ran ]; then read x; echo yes > ran; exit 7; fi; exec cat`)
	req.Env = map[string]string{"SECRET": "private-value"}
	req.Ready = &api.SandboxCommandReadyRequest{Port: server.Listener.Addr().(*net.TCPAddr).Port, Path: "/health", ExpectedStatus: 204, TimeoutMillis: 3000}
	first := serviceCall(t, f, req)
	if first.State != "ready" || first.RestartPolicy == nil || first.RestartPolicy.WindowMillis != 60000 {
		t.Fatal(first)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: first.Handle, CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	next := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.Handle != first.Handle && s.State == "ready" })
	if next.RestartCount != 1 || len(next.RestartHistory) != 1 || next.Readiness == nil || next.Readiness.Handle != next.Handle || probes.Load() != 2 || next.NextRestartAtUnix != 0 {
		t.Fatalf("replacement %+v, probes %d", next, probes.Load())
	}
	prev := next.RestartHistory[0]
	if prev.Handle != first.Handle || prev.TerminationReason != "exited" || prev.ExitCode != 7 || !prev.Automatic {
		t.Fatal(prev)
	}
	// Defaulted and explicit policies are the same definition.
	req.RestartPolicy = next.RestartPolicy
	if retry := serviceCall(t, f, req); retry.Handle != next.Handle || retry.RestartCount != 1 {
		t.Fatal(retry)
	}
	req.RestartPolicy.MaxRestarts++
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatalf("policy change: %v", r.err)
	}
	stopped := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	if stopped.State != "stopped" || stopped.NextRestartAtUnix != 0 {
		t.Fatal(stopped)
	}
}

func TestSandboxServiceRestartBudgetAndEviction(t *testing.T) {
	f := newSandboxFixture(t)
	t.Cleanup(f.srv.commands.closeServiceRestarts)
	f.srv.commands.max = 1
	req := supervisedRequest("always", "true")
	req.RestartPolicy.MaxRestarts = 1
	first := serviceCall(t, f, req)
	done := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.RestartBlockedReason == "budget_exhausted" })
	if done.RestartCount != 1 || done.Handle == first.Handle || done.NextRestartAtUnix != 0 || done.State != "exited" || len(done.RestartHistory) != 1 || done.RestartHistory[0].Handle != first.Handle {
		t.Fatalf("exhausted %+v", done)
	}
	if _, err := f.srv.commands.find(first.Handle); err == nil {
		t.Fatal("history pinned old output")
	}
	if retry := serviceCall(t, f, req); retry.Handle != done.Handle || retry.RestartBlockedReason != "budget_exhausted" {
		t.Fatal(retry)
	}
	manual := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "worker"))
	if manual.Handle == done.Handle || len(manual.RestartHistory) != 2 || manual.RestartHistory[1].Automatic {
		t.Fatal(manual)
	}
	again := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.RestartBlockedReason == "budget_exhausted" })
	if again.RestartCount != 2 || len(again.RestartHistory) != 3 {
		t.Fatal(again)
	}
}

func TestSandboxServiceCancelPendingRestart(t *testing.T) {
	for _, action := range []string{"stop", "delete", "restart", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			f := newSandboxFixture(t)
			c := f.srv.commands
			t.Cleanup(c.closeServiceRestarts)
			req := supervisedRequest("always", "true")
			req.RestartPolicy.BackoffMillis = 10000
			first := serviceCall(t, f, req)
			pending := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.State == "restarting" })
			if pending.NextRestartAtUnix <= pending.StartedAtUnix || serviceCall(t, f, req).Handle != first.Handle {
				t.Fatal(pending)
			}
			c.mu.Lock()
			v := c.services["worker"]
			c.mu.Unlock()
			switch action {
			case "stop":
				if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker")); got.State != "stopped" || got.NextRestartAtUnix != 0 {
					t.Fatal(got)
				}
			case "delete":
				if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker")); got.State != "removed" || got.NextRestartAtUnix != 0 {
					t.Fatal(got)
				}
				other := serviceRequest(sandboxproto.OpServiceStart, "worker")
				other.Argv = []string{"true"}
				serviceCall(t, f, other)
			case "restart":
				if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "worker")); got.Handle == first.Handle || got.RestartCount != 0 {
					t.Fatal(got)
				}
			case "shutdown":
				c.closeServiceRestarts()
			}
			// Exercise the race where the timer fired but did not yet get the lock.
			f.srv.restartService(v, first.Handle, func() bool { t.Fatal("stale timer passed the generation check"); return false })
			if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker")); got.RestartCount != 0 {
				t.Fatal(got)
			}
		})
	}
}

func TestSandboxServiceRestartDecisions(t *testing.T) {
	now := time.Now()
	p := &api.SandboxServiceRestartPolicy{Mode: "on_failure", MaxRestarts: 3, WindowMillis: 60000, BackoffMillis: 1000, MaxBackoffMillis: 3000}
	for _, tc := range []struct {
		reason   string
		code     int
		allowOOM bool
		block    string
		delay    int
	}{
		{"exited", 0, false, "", 0}, {"exited", 1, false, "", 1}, {"signal", 137, false, "", 1},
		{"timeout", 143, false, "timeout", 0}, {"canceled", 137, false, "", 0},
		{"oom_killed", 137, false, "oom_killed", 0}, {"oom_killed", 137, true, "", 1},
	} {
		p.RestartOnOOM = tc.allowOOM
		v := namedService{spec: sandboxproto.Request{RestartPolicy: p}, deadline: now.Add(time.Hour)}
		v.view.ExitCode, v.view.TerminationReason, v.view.TimedOut = &tc.code, tc.reason, tc.reason == "timeout"
		v.planRestartLocked(now)
		want := time.Time{}
		if tc.delay > 0 {
			want = now.Add(time.Second * time.Duration(tc.delay))
		}
		if v.view.RestartBlockedReason != tc.block || !v.next.Equal(want) {
			t.Errorf("%+v: %+v", tc, v.view)
		}
	}
	for i, delay := range []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 0} {
		v := namedService{spec: sandboxproto.Request{RestartPolicy: p}, deadline: now.Add(time.Hour)}
		v.view.ExitCode = new(1)
		v.restarts = []time.Time{now.Add(-time.Minute)}
		for range i {
			v.restarts = append(v.restarts, now.Add(-time.Second))
		}
		v.planRestartLocked(now)
		if len(v.restarts) != i || (delay > 0 && v.next.Sub(now) != delay) || (delay == 0 && v.view.RestartBlockedReason != "budget_exhausted") {
			t.Errorf("after %d starts: %+v", i, v)
		}
	}
}

func TestSandboxServiceRestartSharesTimeout(t *testing.T) {
	f := newSandboxFixture(t)
	t.Cleanup(f.srv.commands.closeServiceRestarts)
	req := supervisedRequest("always", "true")
	req.TimeoutMillis = 150
	serviceCall(t, f, req)
	done := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.ExitCode != nil })
	if done.RestartCount != 0 || done.RestartBlockedReason != "timeout" || done.NextRestartAtUnix != 0 {
		t.Fatal(done)
	}
}
