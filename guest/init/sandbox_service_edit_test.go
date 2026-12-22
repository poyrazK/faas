package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func editServiceFixture(t *testing.T) *sandboxFixture {
	t.Helper()
	f := newSandboxFixture(t)
	t.Cleanup(f.srv.commands.closeServiceRestarts)
	writeSearchFile(t, f, "src/a", "old")
	writeSearchFile(t, f, "src/b", "old")
	writeSearchFile(t, f, "src-old/c", "old")
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	return f
}

func editServiceBatch() sandboxproto.Request {
	return batchRequest(workspaceEditRequest("src/a", "old", "old", "new"), workspaceEditRequest("src/b", "old", "old", "new"))
}

func TestSandboxServiceEditApplyAndUndo(t *testing.T) {
	f := editServiceFixture(t)
	var probes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.WriteHeader(204)
	}))
	defer server.Close()
	req := supervisedRequest("on_failure", "cat")
	req.RestartOnEdit = []string{"src/b", "src"}
	req.Ready = &api.SandboxCommandReadyRequest{Port: server.Listener.Addr().(*net.TCPAddr).Port, Path: "/health", ExpectedStatus: 204, TimeoutMillis: 3000}
	first := serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	if first.State != "ready" || !slices.Equal(first.RestartOnEdit, []string{"src", "src/b"}) {
		t.Fatal(first)
	}
	req.RestartOnEdit = []string{"src", "src/b"}
	if retry := serviceCall(t, f, req); retry.Handle != first.Handle {
		t.Fatal(retry)
	}
	other := serviceRequest(sandboxproto.OpServiceStart, "other")
	other.RestartOnEdit = []string{"src-old"}
	unaffected := serviceCall(t, f, other)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "other"))
	planReq := workspacePlanRequest("src/a", "src/b")
	planReq.Plan.RequireUndo = true
	p := callWorkspacePlan(t, f, planReq)
	if p.Plan == nil || len(p.ServiceRestarts) != 0 {
		t.Fatal(p)
	}
	apply := plannedBatch(planReq, p.Plan)
	apply.Apply.WaitServicesMillis = 8000
	written := callBatch(t, f, apply)
	if written.UndoID == "" || len(written.ServiceRestarts) != 1 || written.ServiceRestarts[0].Name != "worker" || written.ServiceRestarts[0].State != "scheduled" || !written.Success() || written.ServiceVerification.Outcome != "ready" {
		t.Fatal(written)
	}
	next := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.Handle != first.Handle && s.State == "ready" })
	if next.RestartCount != 1 || len(next.EditRestartHistory) != 1 || len(next.RestartHistory) != 1 || !next.RestartHistory[0].RestartedOnEdit || !next.RestartHistory[0].Automatic {
		t.Fatal(next)
	}
	h := next.EditRestartHistory[0]
	if h.RestartID == "" || h.RestartID != written.ServiceRestarts[0].RestartID || written.ServiceVerification.Items[0].Replacement != next.Handle || written.ServiceVerification.Items[0].State != "ready" {
		t.Fatal(h, written.ServiceVerification)
	}
	if h.Operation != "apply" || !slices.Equal(h.Paths, []string{"src/a", "src/b"}) || h.State != "ready" || h.Replacement != next.Handle || h.Handle != first.Handle || probes.Load() != 2 {
		t.Fatal(next)
	}
	apply.Apply.WaitServicesMillis = 0
	if replay := callBatch(t, f, apply); !replay.Replayed || replay.ServiceVerification != nil || !slices.Equal(written.ServiceRestarts, replay.ServiceRestarts) {
		t.Fatal(replay)
	}
	undo := undoRequest(written)
	undo.Undo.DryRun = true
	if preview := callUndo(t, f, undo); len(preview.ServiceRestarts) > 0 || !preview.Success() {
		t.Fatal(preview)
	}
	undo.Undo.DryRun = false
	undo.Undo.IdempotencyKey = "undo-1"
	undo.Undo.WaitServicesMillis = 8000
	if out := callUndo(t, f, undo); len(out.ServiceRestarts) != 1 || out.ServiceRestarts[0].State != "scheduled" || out.ServiceRestarts[0].RestartID == h.RestartID || out.ServiceVerification.Outcome != "ready" {
		t.Fatal(out)
	}
	final := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.Handle != next.Handle && s.State == "ready" })
	if final.RestartCount != 2 || len(final.EditRestartHistory) != 2 || final.EditRestartHistory[1].Operation != "undo" || probes.Load() != 3 {
		t.Fatal(final)
	}
	undo.Undo.Receipt.ServiceVerification = nil
	undo.Undo.WaitServicesMillis = 0
	if replay := callUndo(t, f, undo); !replay.Replayed || replay.ServiceVerification != nil {
		t.Fatal(replay)
	}
	if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "other")); got.Handle != unaffected.Handle || len(got.EditRestartHistory) != 0 {
		t.Fatal(got)
	}
	// The exhausted shared budget must leave the current worker alive.
	blocked := callBatch(t, f, editServiceBatch())
	if !blocked.Success() || len(blocked.ServiceRestarts) != 1 || blocked.ServiceRestarts[0].Reason != "budget_exhausted" {
		t.Fatal(blocked)
	}
	if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker")); got.State != "ready" || got.Handle != final.Handle || got.EditRestartHistory[2].State != "blocked" {
		t.Fatal(got)
	}
}

func TestSandboxServiceEditCoalescingAndStop(t *testing.T) {
	f := editServiceFixture(t)
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	req.RestartOnEdit = []string{"src"}
	first := serviceCall(t, f, req)
	if first.RestartPolicy.Mode != "on_edit" {
		t.Fatal(first)
	}
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	preview := editServiceBatch()
	preview.Apply.DryRun = true
	if out := callBatch(t, f, preview); len(out.ServiceRestarts) != 0 {
		t.Fatal(out)
	}
	preview.Apply.DryRun = false
	preview.Apply.Edits[1].ExpectedSHA256 = strings.Repeat("a", 64)
	if out := callBatch(t, f, preview); out.State != "rejected" || len(out.ServiceRestarts) != 0 {
		t.Fatal(out)
	}
	if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker")); len(got.EditRestartHistory) != 0 {
		t.Fatal(got)
	}
	out := callBatch(t, f, editServiceBatch())
	c := f.srv.commands
	c.mu.Lock()
	v := c.services["worker"]
	task := v.edit
	if task != nil {
		task.timer.Stop()
	}
	c.mu.Unlock()
	if task == nil {
		t.Fatal("no timer")
	}
	undo := callUndo(t, f, undoRequest(out))
	if len(undo.ServiceRestarts) != 1 || undo.ServiceRestarts[0].State != "coalesced" {
		t.Fatal(undo)
	}
	before := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker"))
	if len(before.EditRestartHistory) != 1 || before.EditRestartHistory[0].Operation != "mixed" || len(before.EditRestartHistory[0].Paths) != 2 {
		t.Fatal(before)
	}
	stopped := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	f.srv.restartEditedService(v, task)
	if stopped.State != "stopped" || stopped.EditRestartHistory[0].State != "canceled" || before.EditRestartHistory[0].State != "scheduled" {
		t.Fatal(stopped, before)
	}
	if out := callBatch(t, f, editServiceBatch()); len(out.ServiceRestarts) != 0 {
		t.Fatal(out)
	}
	if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker")); got.State != "stopped" || got.Handle != first.Handle {
		t.Fatal(got)
	}
}

func TestSandboxServiceEditReadinessFailure(t *testing.T) {
	f := editServiceFixture(t)
	var unavailable atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if unavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	req := supervisedRequest("on_edit", "cat")
	req.RestartOnEdit = []string{"src/a"}
	req.Ready = &api.SandboxCommandReadyRequest{Port: server.Listener.Addr().(*net.TCPAddr).Port, Path: "/health", ExpectedStatus: 200, TimeoutMillis: 1000}
	first := serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	if first.State != "ready" {
		t.Fatal(first)
	}
	unavailable.Store(true)
	batch := editServiceBatch()
	batch.Apply.WaitServicesMillis = 8000
	receipt := callBatch(t, f, batch)
	if receipt.Success() || receipt.State != "applied" || len(receipt.ServiceRestarts) != 1 || receipt.ServiceVerification.Outcome != "failed" || receipt.ServiceVerification.Items[0].State != "unready" || receipt.ServiceVerification.Items[0].Reason != "timeout" {
		t.Fatal(receipt)
	}
	got := waitServiceStatus(t, f, func(s api.SandboxService) bool { return s.Handle != first.Handle && s.State == "unready" })
	if got.Readiness == nil || got.Readiness.Reason != "timeout" || len(got.EditRestartHistory) != 1 || got.EditRestartHistory[0].State != "unready" || !slices.Equal(got.EditRestartHistory[0].Paths, []string{"src/a"}) {
		t.Fatal(got)
	}
	unavailable.Store(false)
	undo := undoRequest(receipt)
	undo.Undo.WaitServicesMillis = 8000
	if out := callUndo(t, f, undo); !out.Success() || out.ServiceVerification.Outcome != "ready" {
		t.Fatal(out)
	}
}

func TestSandboxServiceEditStackCoalescingAndShutdown(t *testing.T) {
	f := editServiceFixture(t)
	down := sandboxproto.Request{Op: sandboxproto.OpStackDown}
	defer stackCall(t, f, down)
	apiService := stackMember("cat")
	apiService.RestartOnEdit = []string{"src"}
	apiService.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "on_edit", BackoffMillis: 10000}
	stackCall(t, f, stackUp(map[string]api.SandboxStackService{"api": apiService, "worker": stackChild("api", "running")}))
	child := awaitStackItem(t, f, "worker", "running").Service
	first := awaitStackItem(t, f, "api", "running").Service
	c := f.srv.commands
	pending := func() (*namedService, *serviceEditTimer) {
		t.Helper()
		c.mu.Lock()
		defer c.mu.Unlock()
		v := c.services["api"]
		if v.edit == nil || !v.edit.timer.Stop() {
			t.Fatal("expected a pending edit restart")
		}
		return v, v.edit
	}
	out := callBatch(t, f, editServiceBatch())
	if len(out.ServiceRestarts) != 1 || out.ServiceRestarts[0].Name != "api" || out.ServiceRestarts[0].State != "scheduled" || out.ServiceRestarts[0].RestartID == "" {
		t.Fatal(out)
	}
	v, task := pending()
	if undo := callUndo(t, f, undoRequest(out)); len(undo.ServiceRestarts) != 1 || undo.ServiceRestarts[0].State != "coalesced" || undo.ServiceRestarts[0].RestartID != out.ServiceRestarts[0].RestartID {
		t.Fatal(undo)
	}
	f.srv.restartEditedService(v, task)
	current := awaitStackItem(t, f, "api", "running").Service
	if current.Handle == first.Handle || current.RestartCount != 1 || len(current.EditRestartHistory) != 1 || current.EditRestartHistory[0].Operation != "mixed" || current.EditRestartHistory[0].State != "running" {
		t.Fatal(current)
	}
	if got := awaitStackItem(t, f, "worker", "running").Service; got.Handle != child.Handle {
		t.Fatal(got)
	}
	callBatch(t, f, editServiceBatch())
	v, task = pending()
	stackCall(t, f, down)
	f.srv.restartEditedService(v, task)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.services) != 0 || v.edit != nil || v.view.EditRestartHistory[1].State != "canceled" {
		t.Fatal(v.view)
	}
}

func TestSandboxServiceEditOnlyAndDeadline(t *testing.T) {
	f := editServiceFixture(t)
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	req.RestartOnEdit = []string{"src"}
	serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	c := f.srv.commands
	c.mu.Lock()
	c.services["worker"].deadline = c.now().Add(100 * time.Millisecond)
	c.mu.Unlock()
	if got := callBatch(t, f, editServiceBatch()); len(got.ServiceRestarts) != 1 || got.ServiceRestarts[0].Reason != "timeout" {
		t.Fatal(got)
	}
	other := serviceRequest(sandboxproto.OpServiceStart, "other")
	other.RestartOnEdit = []string{"src"}
	other.Argv = []string{"sh", "-c", "exit 7"}
	started := serviceCall(t, f, other)
	pollUntilExit(t, f, started.Handle)
	if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "other")); got.State != "failed" || got.NextRestartAtUnix != 0 {
		t.Fatal(got)
	}
}

func TestSandboxServiceEditLaunchFailureAndCancellation(t *testing.T) {
	for _, action := range []string{"launch", "shutdown", "manual", "fork"} {
		t.Run(action, func(t *testing.T) {
			f := editServiceFixture(t)
			req := supervisedRequest("on_edit", "cat")
			req.RestartOnEdit = []string{"src"}
			req.RestartPolicy.BackoffMillis = 10000
			initial := serviceCall(t, f, req)
			defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
			callBatch(t, f, editServiceBatch())
			c := f.srv.commands
			c.mu.Lock()
			v := c.services["worker"]
			task := v.edit
			task.timer.Stop()
			if action == "launch" {
				c.runner = unavailableServiceRunner{}
			}
			c.mu.Unlock()
			want := initial.Handle
			switch action {
			case "shutdown":
				c.closeServiceRestarts()
			case "manual":
				want = serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "worker")).Handle
			case "fork":
				f.srv.forked("sbx-1")
			}
			f.srv.restartEditedService(v, task)
			got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker"))
			if got.Handle != want || len(got.EditRestartHistory) != 1 {
				t.Fatal(got)
			}
			if action == "launch" {
				if got.State != "failed" || got.EditRestartHistory[0].Reason != "start_failed" {
					t.Fatal(got)
				}
			} else if got.State != "running" || got.EditRestartHistory[0].State != "canceled" {
				t.Fatal(got)
			}
		})
	}
}

func TestSandboxServiceEditHistoryBounds(t *testing.T) {
	f := editServiceFixture(t)
	req := serviceRequest(sandboxproto.OpServiceStart, "worker")
	req.RestartOnEdit = []string{"src"}
	serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	c := f.srv.commands
	c.mu.Lock()
	c.services["worker"].deadline = c.now()
	c.mu.Unlock()
	var items []api.SandboxWorkspaceApplyItem
	for _, p := range []string{"src/" + strings.Repeat("x", 530), "src/a", "src/b", "src/c", "src/d", "src/e"} {
		items = append(items, api.SandboxWorkspaceApplyItem{SandboxFileEditResult: api.SandboxFileEditResult{Path: p}})
	}
	for range api.SandboxEditHistoryLimit + 3 {
		f.srv.scheduleServiceEdits("apply", items)
	}
	got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker"))
	h := got.EditRestartHistory
	if len(h) != api.SandboxEditHistoryLimit || !h[0].Truncated || len(h[0].Paths) != api.SandboxEditHistoryPaths {
		t.Fatal(got)
	}
}
