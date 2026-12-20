package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func stackMember(cmd ...string) api.SandboxStackService {
	return api.SandboxStackService{SandboxServiceStartRequest: api.SandboxServiceStartRequest{Command: cmd}}
}

func stackChild(name, condition string) api.SandboxStackService {
	d := stackMember("cat")
	d.DependsOn = map[string]string{name: condition}
	return d
}

func stackUp(services map[string]api.SandboxStackService) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpStackUp, TimeoutMillis: 60000, MaxOutputBytes: 4096, Stack: &api.SandboxStackRequest{Services: services}}
}

func stackCall(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxStack {
	t.Helper()
	res := f.call(t, req, nil, nil)
	out, err := api.DecodeSandboxStack(res.raw)
	if res.err != nil || err != nil || strings.Contains(string(res.raw), "private") {
		t.Fatalf("%s: %s %v %v", req.Op, res.raw, res.err, err)
	}
	return out
}

func awaitStackItem(t *testing.T, f *sandboxFixture, name, state string) api.SandboxStackItem {
	t.Helper()
	end := time.Now().Add(9 * time.Second)
	for {
		got := stackCall(t, f, sandboxproto.Request{Op: sandboxproto.OpStackStatus})
		for _, item := range got.Items {
			if item.Name == name && item.State == state {
				return item
			}
		}
		if time.Now().After(end) {
			t.Fatalf("expected %s %s, got %+v", name, state, got)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestSandboxStackCompletionReplayAndShutdown(t *testing.T) {
	f := newSandboxFixture(t)
	outside := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStart, "outside"))
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "outside"))
	down := sandboxproto.Request{Op: sandboxproto.OpStackDown}
	defer stackCall(t, f, down)
	migrate := stackMember("sh", "-c", "read x; echo private-output; exit 0")
	app := stackChild("migrate", "completed_successfully")
	app.Env = map[string]string{"API_TOKEN": "private-value"}
	req := stackUp(map[string]api.SandboxStackService{"migrate": migrate, "api": app, "worker": stackChild("api", "running")})
	if got := stackCall(t, f, req); got.State != "starting" || got.Items[0].Name != "migrate" {
		t.Fatal(got)
	}
	first := awaitStackItem(t, f, "migrate", "running")
	// Pending definitions already count toward checkpoint restrictions.
	var session sandboxproto.SessionStateResult
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionState}, nil, nil).decode(t, &session)
	if session.EnvCount != 1 {
		t.Fatal(session)
	}
	if r := f.call(t, serviceRequest(sandboxproto.OpServiceStart, "api"), nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal(r.err)
	}
	migrate.TimeoutMillis = 60000
	req.Stack.Services["migrate"] = migrate
	again := stackCall(t, f, req)
	if again.Items[0].Service.Handle != first.Service.Handle || again.Items[1].State != "pending" || again.Items[1].BlockedBy != "migrate" {
		t.Fatal(again)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: first.Service.Handle, CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	worker := awaitStackItem(t, f, "worker", "running")
	if r := f.call(t, serviceRequest(sandboxproto.OpServiceDelete, "api"), nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal(r.err)
	}
	if got := stackCall(t, f, req); got.State != "running" || got.Items[2].Service.Handle != worker.Service.Handle {
		t.Fatal(got)
	}
	if done := awaitStackItem(t, f, "migrate", "exited"); done.StartupMillis == nil || *done.StartupMillis < *again.Items[0].StartupMillis {
		t.Fatal("setup timing ended before exit", done)
	}
	req.Stack.Services["worker"] = stackMember("true")
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal(r.err)
	}
	for range 2 {
		if got := stackCall(t, f, down); got.State != "stopped" || len(got.Items) != 0 {
			t.Fatal(got)
		}
	}
	if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "outside")); got.Handle != outside.Handle || got.State != "running" {
		t.Fatal(got)
	}
	page := eventPage(t, f, api.SandboxEventQuery{Type: api.EventCommandExited})
	var order []string
	for _, e := range page.Items {
		order = append(order, e.Service)
	}
	if !slices.Equal(order, []string{"migrate", "worker", "api"}) {
		t.Fatal(order)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionState}, nil, nil).decode(t, &session)
	if session.EnvCount != 0 {
		t.Fatal(session)
	}
}

func TestSandboxStackBlockedBranches(t *testing.T) {
	f := newSandboxFixture(t)
	defer stackCall(t, f, sandboxproto.Request{Op: sandboxproto.OpStackDown})
	req := stackUp(map[string]api.SandboxStackService{
		"migrate": stackMember("sh", "-c", "exit 7"), "api": stackChild("migrate", "completed_successfully"),
		"worker": stackChild("api", "running"), "other": stackMember("cat"),
		"missing": stackMember("/missing-private-command"), "web": stackChild("missing", "running"),
	})
	stackCall(t, f, req)
	for name, dep := range map[string]string{"api": "migrate", "worker": "api", "web": "missing"} {
		item := awaitStackItem(t, f, name, "blocked")
		if item.BlockedBy != dep || item.Service != nil || item.Reason != "dependency_failed" {
			t.Fatal(item)
		}
		page := eventPage(t, f, api.SandboxEventQuery{Service: name})
		expectEventTypes(t, page, api.EventServiceBlocked)
		if page.Items[0].Dependency != dep || page.Items[0].Handle != "" {
			t.Fatal(page)
		}
	}
	awaitStackItem(t, f, "other", "running")
	if item := awaitStackItem(t, f, "missing", "failed"); item.Reason != "start_failed" {
		t.Fatal(item)
	}
	if got := stackCall(t, f, req); got.State != "degraded" {
		t.Fatal(got)
	}
	if page := eventPage(t, f, api.SandboxEventQuery{Type: api.EventCommandStarted}); len(page.Items) != 2 {
		t.Fatal(page)
	}
}

func TestSandboxStackRunningReadyHealthy(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
			w.WriteHeader(204)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer stackCall(t, f, sandboxproto.Request{Op: sandboxproto.OpStackDown})
	db := stackMember("cat")
	db.Readiness = &api.SandboxCommandReadyRequest{Port: server.Listener.Addr().(*net.TCPAddr).Port, Path: "/live", ExpectedStatus: 204, TimeoutMillis: 10000}
	db.HealthCheck = &api.SandboxServiceHealthCheck{IntervalMillis: 5000}
	req := stackUp(map[string]api.SandboxStackService{"db": db, "early": stackChild("db", "running"), "api": stackChild("db", "ready"), "worker": stackChild("db", "healthy")})
	stackCall(t, f, req)
	awaitStackItem(t, f, "early", "running")
	awaitStackItem(t, f, "db", "starting")
	awaitStackItem(t, f, "api", "pending")
	close(release)
	awaitStackItem(t, f, "api", "running")
	awaitStackItem(t, f, "worker", "pending")
	worker := awaitStackItem(t, f, "worker", "running")
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "db"))
	if got := awaitStackItem(t, f, "worker", "running"); got.Service.Handle != worker.Service.Handle {
		t.Fatal("unwanted cascade", got)
	}
}

func TestSandboxStackParallelismAndCancel(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	hits := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	down := sandboxproto.Request{Op: sandboxproto.OpStackDown}
	defer stackCall(t, f, down)
	member := stackMember("cat")
	member.Readiness = &api.SandboxCommandReadyRequest{Port: server.Listener.Addr().(*net.TCPAddr).Port, Path: "/live", TimeoutMillis: 20000}
	services := map[string]api.SandboxStackService{}
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		services[name] = member
	}
	stackCall(t, f, stackUp(services))
	for range api.SandboxReadyMaxConcurrent {
		select {
		case <-hits:
		case <-time.After(4 * time.Second):
			t.Fatal("independent starts did not overlap")
		}
	}
	if got := eventPage(t, f, api.SandboxEventQuery{Type: api.EventCommandStarted}); len(got.Items) != api.SandboxReadyMaxConcurrent {
		t.Fatal(got)
	}
	if got := stackCall(t, f, down); got.State != "stopped" {
		t.Fatal(got)
	}
	if got := eventPage(t, f, api.SandboxEventQuery{Type: api.EventCommandStarted}); len(got.Items) != api.SandboxReadyMaxConcurrent {
		t.Fatal("late launch", got)
	}
	if len(f.srv.commands.list().Commands) != api.SandboxReadyMaxConcurrent {
		t.Fatal("unexpected command count")
	}
}

func TestSandboxStackAdmissionAndCanceledBackoff(t *testing.T) {
	f := newSandboxFixture(t)
	c := f.srv.commands
	defer c.closeServiceRestarts()
	defer stackCall(t, f, sandboxproto.Request{Op: sandboxproto.OpStackDown})
	c.max = 1
	job := stackMember("false")
	job.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "on_failure", BackoffMillis: 10000}
	req := stackUp(map[string]api.SandboxStackService{"job": job, "api": stackChild("job", "completed_successfully")})
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeLimit {
		t.Fatal(r.err)
	}
	c.max = 3
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStart, "api"))
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal(r.err)
	}
	if got := eventPage(t, f, api.SandboxEventQuery{Service: "job"}); len(got.Items) != 0 {
		t.Fatal(got)
	}
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "api"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.stack(ctx, req, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	stackCall(t, f, req)
	awaitStackItem(t, f, "job", "restarting")
	awaitStackItem(t, f, "api", "pending")
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "job"))
	awaitStackItem(t, f, "api", "blocked")
}

func stackRetry(service, key string, wait int64) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpStackRetry, TimeoutMillis: 60000, MaxOutputBytes: 4096,
		StackRetry: &api.SandboxStackRetryRequest{Service: service, Failed: service == "", IdempotencyKey: key, WaitMillis: wait}}
}

func stackWait(ms int64) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpStackWait, WaitMillis: ms}
}

func TestSandboxStackSelectiveRecovery(t *testing.T) {
	f := newSandboxFixture(t)
	defer stackCall(t, f, sandboxproto.Request{Op: sandboxproto.OpStackDown})
	setup := stackMember("sh", "-c", "echo run >> migrations")
	app := stackMember("sh", "-c", "test -f fixed || exit 9; exec cat")
	app.DependsOn = map[string]string{"setup": "completed_successfully"}
	req := stackUp(map[string]api.SandboxStackService{
		"setup": setup, "db": stackMember("cat"), "api": app,
		"worker": stackChild("api", "completed_successfully"), "child": stackChild("worker", "running"),
		"other": stackMember("sh", "-c", "test -f fixed || exit 1; exec cat"),
	})
	stackCall(t, f, req)
	first := awaitStackItem(t, f, "api", "failed")
	other := awaitStackItem(t, f, "other", "failed")
	awaitStackItem(t, f, "child", "blocked")
	db := awaitStackItem(t, f, "db", "running")
	migration := awaitStackItem(t, f, "setup", "exited")
	if out := stackCall(t, f, stackWait(1000)); out.WaitOutcome != "failed" {
		t.Fatal(out)
	}
	bad := stackRetry("api", "", 0)
	bad.MaxOutputBytes--
	if r := f.call(t, bad, nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal(r.err)
	}
	if r := f.call(t, stackRetry("missing", "", 0), nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatal(r.err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "fixed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	stackCall(t, f, stackRetry("api", "try-1", 0))
	second := awaitStackItem(t, f, "api", "running")
	if second.Attempt != 2 || second.StartupMillis == nil || second.Service.Handle == first.Service.Handle {
		t.Fatal(second)
	}
	if got := awaitStackItem(t, f, "other", "failed"); got.Service.Handle != other.Service.Handle || got.Attempt != 1 {
		t.Fatal(got)
	}
	if got := awaitStackItem(t, f, "worker", "pending"); got.BlockedBy != "api" || got.Attempt != 2 {
		t.Fatal(got)
	}
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: second.Service.Handle, CloseInput: true}, nil, nil).decode(t, &sandboxproto.Command{})
	awaitStackItem(t, f, "child", "running")
	out := stackCall(t, f, stackRetry("", "try-all", 4000))
	if out.WaitOutcome != "ready" || out.Replayed {
		t.Fatal(out)
	}
	if got := awaitStackItem(t, f, "db", "running"); got.Service.Handle != db.Service.Handle || got.Attempt != 1 {
		t.Fatal(got)
	}
	if got := awaitStackItem(t, f, "setup", "exited"); got.Service.Handle != migration.Service.Handle || got.Attempt != 1 {
		t.Fatal(got)
	}
	if got := awaitStackItem(t, f, "other", "running"); got.Service.Handle == other.Service.Handle || got.Attempt != 2 {
		t.Fatal(got)
	}
	req.Stack.WaitMillis = 5000
	if got := stackCall(t, f, req); got.WaitOutcome != "ready" {
		t.Fatal(got)
	}
	if got := stackCall(t, f, stackRetry("setup", "", 3000)); got.WaitOutcome != "ready" {
		t.Fatal(got)
	}
	if data, err := os.ReadFile(filepath.Join(f.workspace, "migrations")); err != nil || string(data) != "run\n" {
		t.Fatal(string(data), err)
	}
}

func TestSandboxStackRetryKeyAndLaunchFailure(t *testing.T) {
	f := newSandboxFixture(t)
	defer stackCall(t, f, sandboxproto.Request{Op: sandboxproto.OpStackDown})
	req := stackUp(map[string]api.SandboxStackService{"init": stackMember("./bootstrap"), "api": stackChild("init", "completed_successfully")})
	req.Stack.WaitMillis = 2000
	if got := stackCall(t, f, req); got.WaitOutcome != "failed" {
		t.Fatal(got)
	}
	awaitStackItem(t, f, "api", "blocked")
	retry := stackRetry("init", "private-key", 2000)
	if got := stackCall(t, f, retry); got.WaitOutcome != "failed" || got.Replayed || got.Items[0].Attempt != 2 {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "bootstrap"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := stackCall(t, f, retry); got.WaitOutcome != "failed" || !got.Replayed || got.Items[0].Attempt != 2 {
		t.Fatal(got)
	}
	if r := f.call(t, stackRetry("", "private-key", 0), nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal(r.err)
	}
	results := make(chan api.SandboxStack, maxStackWaiters)
	for range maxStackWaiters {
		go func() {
			out, err := f.srv.stack(t.Context(), stackRetry("init", "new", 4000), nil)
			if err != nil {
				results <- api.SandboxStack{}
				return
			}
			results <- out.(api.SandboxStack)
		}()
	}
	started := 0
	for range maxStackWaiters {
		got := <-results
		if got.WaitOutcome != "ready" || got.Items[0].Attempt != 3 {
			t.Fatal(got)
		}
		if !got.Replayed {
			started++
		}
	}
	if started != 1 {
		t.Fatal(started)
	}
	if page := eventPage(t, f, api.SandboxEventQuery{Type: api.EventCommandStarted}); len(page.Items) != 2 {
		t.Fatal(page)
	}
}

func TestSandboxStackReprobePreservesProcess(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	var healthy atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()
	defer stackCall(t, f, sandboxproto.Request{Op: sandboxproto.OpStackDown})
	db := stackMember("cat")
	db.Readiness = &api.SandboxCommandReadyRequest{Port: server.Listener.Addr().(*net.TCPAddr).Port, Path: "/ready", TimeoutMillis: 700}
	req := stackUp(map[string]api.SandboxStackService{"db": db, "web": stackChild("db", "ready")})
	req.Stack.WaitMillis = 10
	if got := stackCall(t, f, req); got.WaitOutcome != "timeout" {
		t.Fatal(got)
	}
	first := awaitStackItem(t, f, "db", "unready")
	awaitStackItem(t, f, "web", "blocked")
	healthy.Store(true)
	got := stackCall(t, f, stackRetry("db", "", 3000))
	if got.WaitOutcome != "ready" || got.Items[0].Service.Handle != first.Service.Handle || got.Items[0].Attempt != 2 || got.Items[1].State != "running" {
		t.Fatal(got)
	}
}

func TestSandboxStackWaitBoundCancelAndDown(t *testing.T) {
	f := newSandboxFixture(t)
	down := sandboxproto.Request{Op: sandboxproto.OpStackDown}
	defer stackCall(t, f, down)
	if got := stackCall(t, f, stackWait(30)); got.WaitOutcome != "stopped" {
		t.Fatal(got)
	}
	if r := f.call(t, stackRetry("", "", 0), nil, nil); r.code() != sandboxproto.CodeCommandConflict {
		t.Fatal(r.err)
	}
	req := stackUp(map[string]api.SandboxStackService{"init": stackMember("cat"), "api": stackChild("init", "completed_successfully")})
	stackCall(t, f, req)
	first := awaitStackItem(t, f, "init", "running")
	if out := stackCall(t, f, stackWait(25)); out.WaitOutcome != "timeout" || out.Items[1].BlockedBy != "init" || *out.Items[1].StartupMillis < 20 {
		t.Fatal(out)
	}
	c := f.srv.commands
	awaitWaiters := func(want int) {
		t.Helper()
		end := time.Now().Add(3 * time.Second)
		for {
			c.mu.Lock()
			n := c.stack.waiters
			c.mu.Unlock()
			if n == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("waiters %d, want %d", n, want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	inbound := make(chan sandboxproto.Frame)
	results := make(chan string, maxStackWaiters)
	for i := 0; i < maxStackWaiters; i++ {
		var ch <-chan sandboxproto.Frame
		if i == 0 {
			ch = inbound
		}
		go func() {
			got, err := f.srv.stack(t.Context(), stackWait(8000), ch)
			if err != nil {
				results <- err.Error()
				return
			}
			results <- got.(api.SandboxStack).WaitOutcome
		}()
	}
	awaitWaiters(maxStackWaiters)
	if r := f.call(t, stackWait(10), nil, nil); r.code() != sandboxproto.CodeLimit {
		t.Fatal(r.err)
	}
	close(inbound)
	if got := <-results; got != context.Canceled.Error() {
		t.Fatal(got)
	}
	awaitWaiters(maxStackWaiters - 1)
	if got := awaitStackItem(t, f, "init", "running"); got.Service.Handle != first.Service.Handle {
		t.Fatal(got)
	}
	stackCall(t, f, down)
	for range maxStackWaiters - 1 {
		if got := <-results; got != "stopped" {
			t.Fatal(got)
		}
	}
}
