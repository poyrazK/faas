package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func monitoredService(port int) sandboxproto.Request {
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	req.Ready = &api.SandboxCommandReadyRequest{Port: port, TimeoutMillis: 1000}
	req.HealthCheck = &api.SandboxServiceHealthCheck{IntervalMillis: 5000, FailureThreshold: 1}
	return req
}

func waitServiceHealth(t *testing.T, f *sandboxFixture, match func(api.SandboxService) bool) api.SandboxService {
	t.Helper()
	deadline := time.Now().Add(9 * time.Second)
	for {
		got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker"))
		if got.Health == nil {
			t.Fatal("missing health status")
		}
		if match(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("last service %+v, health %+v", got, got.Health)
		}
		time.Sleep(80 * time.Millisecond)
	}
}

func TestSandboxServiceHealthThreshold(t *testing.T) {
	now := time.Now()
	v := &namedService{spec: monitoredService(3000)}
	v.spec.HealthCheck.FailureThreshold = 2
	v.view = api.SandboxService{Handle: newCommandHandle(), Health: &api.SandboxServiceHealth{State: "unknown"}}
	record := func(status int, category, state string, failures int) {
		t.Helper()
		now = now.Add(time.Second)
		if v.recordHealthLocked(now, 20, status, category) {
			t.Fatal("monitoring alone requested a restart")
		}
		h := v.view.Health
		if h.State != state || h.ConsecutiveFailures != failures || h.LastStatus != status ||
			h.LastError != category || h.LatencyMillis != 20 || h.CheckedAtUnix != now.UnixMilli() {
			t.Fatal(h)
		}
	}
	record(0, "probe_timeout", "unknown", 1)
	record(200, "", "healthy", 0)
	saved := v.view.Health
	record(503, "unexpected_status", "healthy", 1)
	record(0, "http_error", "unhealthy", 2)
	record(0, "connection_failed", "unhealthy", 3)
	record(200, "", "healthy", 0)
	if len(v.view.Health.History) != 3 {
		t.Fatal(v.view.Health)
	}
	for range api.SandboxServiceHealthHistoryLimit {
		record(0, "probe_timeout", "healthy", 1)
		record(0, "probe_timeout", "unhealthy", 2)
		record(200, "", "healthy", 0)
	}
	if len(v.view.Health.History) != api.SandboxServiceHealthHistoryLimit || len(saved.History) != 1 || saved.State != "healthy" || saved.History[0].State != "healthy" {
		t.Fatal("history was not bounded or an earlier response was mutated")
	}
	v.spec.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "on_failure", RestartOnUnhealthy: true, MaxRestarts: 1, BackoffMillis: 500, MaxBackoffMillis: 500}
	v.deadline = now.Add(2500 * time.Millisecond)
	record(0, "probe_timeout", "healthy", 1)
	record(0, "probe_timeout", "unhealthy", 2)
	if v.view.Health.RecoveryBlockedReason != "timeout" {
		t.Fatal(v.view.Health)
	}
}

func TestSandboxServiceHealthHTTPRecovery(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/live" || r.Method != http.MethodGet {
			t.Errorf("unexpected probe %v", r.URL)
		}
		switch hits.Add(1) {
		case 2, 4:
			http.Error(w, "private-body", http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	defer f.srv.commands.closeServiceRestarts()
	req := monitoredService(srv.Listener.Addr().(*net.TCPAddr).Port)
	req.Ready.Path, req.Ready.ExpectedStatus = "/live", 204
	req.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "on_failure", RestartOnUnhealthy: true, MaxRestarts: 1, BackoffMillis: 250}
	first := serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	if first.State != "ready" || first.Health == nil || first.Health.State != "unknown" || first.HealthCheck.TimeoutMillis != 3000 {
		t.Fatal(first)
	}
	req.HealthCheck = first.HealthCheck
	if retry := serviceCall(t, f, req); retry.Handle != first.Handle || hits.Load() != 1 {
		t.Fatal(retry)
	}
	req.HealthCheck.FailureThreshold++
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal("accepted a different health policy")
	}
	next := waitServiceHealth(t, f, func(s api.SandboxService) bool { return s.Handle != first.Handle && s.State == "ready" })
	if next.RestartCount != 1 || len(next.RestartHistory) != 1 || !next.RestartHistory[0].RestartedUnhealthy ||
		!next.RestartHistory[0].Automatic || next.Health.State != "unknown" || len(next.Health.History) != 1 ||
		next.Health.History[0].Handle != first.Handle || next.Health.History[0].State != "unhealthy" || hits.Load() != 3 {
		t.Fatalf("restart %+v, health %+v, hits %d", next, next.Health, hits.Load())
	}
	blocked := waitServiceHealth(t, f, func(s api.SandboxService) bool { return s.Health.State == "unhealthy" })
	if blocked.Health.RecoveryBlockedReason != "budget_exhausted" || blocked.Health.LastStatus != 503 ||
		blocked.Health.LastError != "unexpected_status" || blocked.ExitCode != nil || blocked.Handle != next.Handle {
		t.Fatal(blocked, blocked.Health)
	}
	healthy := waitServiceHealth(t, f, func(s api.SandboxService) bool { return s.Health.State == "healthy" })
	if healthy.Health.RecoveryBlockedReason != "" || healthy.Health.ConsecutiveFailures != 0 || healthy.Health.LastStatus != 204 ||
		healthy.RestartCount != 1 || healthy.Handle != next.Handle || len(healthy.Health.History) != 3 {
		t.Fatal(healthy, healthy.Health)
	}
	page := eventPage(t, f, api.SandboxEventQuery{Service: "worker"})
	expectEventTypes(t, page, api.EventCommandStarted, api.EventServiceReady, api.EventServiceUnhealthy,
		api.EventCommandExited, api.EventServiceRestarting, api.EventCommandStarted, api.EventServiceReady,
		api.EventServiceUnhealthy, api.EventServiceRestartBlocked, api.EventServiceRecovered)
	if page.Items[2].HTTPStatus != 503 || page.Items[8].Reason != "budget_exhausted" || page.Items[9].HTTPStatus != 204 {
		t.Fatal(page)
	}
}

func TestSandboxServiceHealthTCPMonitoringOnly(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	req := monitoredService(ln.Addr().(*net.TCPAddr).Port)
	req.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "always"}
	first := serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	got := waitServiceHealth(t, f, func(s api.SandboxService) bool { return s.Health.State == "unhealthy" })
	if got.State != "ready" || got.Health.LastError != "connection_failed" || got.Handle != first.Handle || got.RestartCount != 0 {
		t.Fatal(got, got.Health)
	}
}

func TestSandboxServiceHealthTimeout(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) > 1 {
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	req := monitoredService(srv.Listener.Addr().(*net.TCPAddr).Port)
	req.Ready.Path = "/live"
	req.HealthCheck.TimeoutMillis = 150
	serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	got := waitServiceHealth(t, f, func(s api.SandboxService) bool { return s.Health.State == "unhealthy" })
	if got.Health.LastError != "probe_timeout" || got.Health.LatencyMillis < 150 || hits.Load() != 2 {
		t.Fatal(got.Health, hits.Load())
	}
}

func TestSandboxServiceHealthSlotsAndShutdown(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	var hits atomic.Int32
	started, canceled := make(chan struct{}, 3), make(chan struct{}, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// All three startup probes succeed. Block the periodic checks.
		if hits.Add(1) > 3 {
			started <- struct{}{}
			<-r.Context().Done()
			canceled <- struct{}{}
		}
	}))
	defer srv.Close()
	req := monitoredService(srv.Listener.Addr().(*net.TCPAddr).Port)
	req.Ready.Path = "/health"
	req.HealthCheck.TimeoutMillis = 5000
	for _, name := range []string{"one", "two", "three"} {
		req.ServiceName = name
		if got := serviceCall(t, f, req); got.State != "ready" {
			t.Fatal(got)
		}
		defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, name))
	}
	defer f.srv.commands.closeServiceRestarts()
	for range 2 {
		select {
		case <-started:
		case <-time.After(8 * time.Second):
			t.Fatal("checks did not start")
		}
	}
	select {
	case <-started:
		t.Fatal("third simultaneous periodic probe")
	case <-time.After(250 * time.Millisecond):
	}
	if f.srv.readyWaits.Load() != 0 {
		t.Fatal("periodic checks occupied startup wait slots")
	}
	f.srv.commands.closeServiceRestarts()
	for range 2 {
		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("in-flight probe survived shutdown")
		}
	}
	var list api.SandboxServiceList
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpServiceList}, nil, nil).decode(t, &list)
	if len(list.Items) != 3 || hits.Load() != 5 {
		t.Fatal(list, hits.Load())
	}
	for _, item := range list.Items {
		if item.Health == nil || item.Health.State != "unknown" || item.Health.CheckedAtUnix != 0 {
			t.Fatal("cancellation recorded as a health result", item)
		}
	}
}

func TestSandboxServiceHealthManualStopWins(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	defer f.srv.commands.closeServiceRestarts()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	req := monitoredService(ln.Addr().(*net.TCPAddr).Port)
	req.Argv = []string{"sh", "-c", `trap '' TERM; exec cat`}
	req.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "on_failure", RestartOnUnhealthy: true, BackoffMillis: 250}
	first := serviceCall(t, f, req)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	waitServiceHealth(t, f, func(s api.SandboxService) bool { return s.State == "stopping" })
	got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	if got.State != "stopped" || got.NextRestartAtUnix != 0 || got.Handle != first.Handle || got.RestartCount != 0 {
		t.Fatal(got)
	}
}
