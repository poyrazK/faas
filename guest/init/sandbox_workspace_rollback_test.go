package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func guardedEditBatch() sandboxproto.Request {
	req := editServiceBatch()
	req.Apply.WaitServicesMillis = 9000
	req.Apply.RollbackOnFailure = true
	req.Apply.IdempotencyKey = "guarded-write"
	return req
}

// This probe follows the actual workspace bytes and fails while the edits
// are live. The hook simulates another writer during the startup check.
func rollbackWorker(t *testing.T, f *sandboxFixture, mode string, during func()) api.SandboxService {
	t.Helper()
	var once sync.Once
	// The worker that exits on the edited file must have read the original
	// before it counts as ready, or an edit can end it instead of restarting it.
	started := filepath.Join(t.TempDir(), "started")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		content, err := os.ReadFile(filepath.Join(f.workspace, "src/a"))
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		if string(content) != "old" {
			if during != nil {
				once.Do(during)
			}
			w.WriteHeader(503)
			return
		}
		if _, err := os.Stat(started); mode == "exit" && err != nil {
			w.WriteHeader(503)
		}
	}))
	t.Cleanup(server.Close)
	req := supervisedRequest("on_edit", "cat")
	if mode == "exit" {
		req.Argv = []string{"sh", "-c", `if [ "$(cat src/a)" = new ]; then exit 9; fi; : > "$0"; exec cat`, started}
	}
	if mode == "budget" {
		req.RestartPolicy.MaxRestarts = 1
	}
	if mode == "shared" {
		req.RestartPolicy.BackoffMillis = 10000
	}
	req.RestartOnEdit = []string{"src"}
	req.Ready = &api.SandboxCommandReadyRequest{Port: server.Listener.Addr().(*net.TCPAddr).Port, Path: "/health", ExpectedStatus: 200, TimeoutMillis: 750}
	first := serviceCall(t, f, req)
	t.Cleanup(func() { serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker")) })
	if first.State != "ready" {
		t.Fatal(first)
	}
	return first
}

func TestSandboxWorkspaceRollbackRecovery(t *testing.T) {
	for _, mode := range []string{"probe", "exit", "budget", "launch"} {
		t.Run(mode, func(t *testing.T) {
			f := editServiceFixture(t)
			first := rollbackWorker(t, f, mode, nil)
			if mode == "launch" {
				c := f.srv.commands
				c.mu.Lock()
				c.runner = unavailableServiceRunner{}
				c.mu.Unlock()
			}
			req := guardedEditBatch()
			if mode == "probe" {
				p := workspacePlanRequest("src/a", "src/b")
				p.Plan.RequireUndo = true
				plan := callWorkspacePlan(t, f, p)
				req = plannedBatch(p, plan.Plan)
				req.Apply.RollbackOnFailure = true
				req.Apply.WaitServicesMillis = 9000
			}
			out := callBatch(t, f, req)
			r := out.ServiceRollback
			if out.Success() || out.State != "applied" || out.ServiceVerification.Outcome != "failed" || r == nil || r.State != "restored" || len(r.ServiceRestarts) != 1 {
				t.Fatal(out, r)
			}
			for _, name := range []string{"src/a", "src/b"} {
				assertEditedFile(t, filepath.Join(f.workspace, name), "old")
			}
			if (api.SandboxWorkspaceUndoRequest{Receipt: out}).Validate() == nil {
				t.Fatal("restored receipt remained undoable")
			}
			v := r.ServiceVerification
			current := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker"))
			switch mode {
			case "budget":
				if v.Outcome != "failed" || v.Items[0].Reason != "budget_exhausted" || current.RestartCount != 1 {
					t.Fatal(v, current)
				}
			case "launch":
				if v.Outcome != "failed" || v.Items[0].Reason != "start_failed" || current.RestartCount != 0 {
					t.Fatal(v, current)
				}
			default:
				reason := "timeout"
				if mode == "exit" {
					reason = "exited"
				}
				if out.ServiceVerification.Items[0].Reason != reason || v.Outcome != "ready" || v.Items[0].Replacement != current.Handle || current.Handle == first.Handle || current.RestartCount != 2 {
					t.Fatal(out.ServiceVerification, v, current)
				}
			}
			if len(current.EditRestartHistory) != 2 || current.EditRestartHistory[1].Operation != "undo" {
				t.Fatal(current)
			}
			req.Apply.WaitServicesMillis = 1
			replayed := callBatch(t, f, req)
			out.Replayed = true
			if !reflect.DeepEqual(out, replayed) {
				t.Fatal("replay lost the original diagnostics", replayed)
			}
			req.Apply.RollbackOnFailure = false
			if result := f.call(t, req, nil, nil); result.code() != sandboxproto.CodeFileConflict {
				t.Fatal("changed policy reused key", result.err)
			}
		})
	}
}

func TestSandboxWorkspaceRollbackGuards(t *testing.T) {
	t.Run("plan without undo protection", func(t *testing.T) {
		f := editServiceFixture(t)
		p := workspacePlanRequest("src/a", "src/b")
		plan := callWorkspacePlan(t, f, p)
		req := plannedBatch(p, plan.Plan)
		req.Apply.WaitServicesMillis = 5000
		req.Apply.RollbackOnFailure = true
		if req.Apply.Validate() == nil {
			t.Fatal("accepted a plan that did not require undo")
		}
	})
	t.Run("no retained baseline", func(t *testing.T) {
		f := newSandboxFixture(t)
		writeSearchFile(t, f, "src/a", "old")
		writeSearchFile(t, f, "src/b", "old")
		out := callBatch(t, f, guardedEditBatch())
		if out.State != "rejected" || out.Items[0].Reason != "text_not_retained" || out.ServiceRollback != nil {
			t.Fatal(out)
		}
		assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "old")
	})
	t.Run("later writer", func(t *testing.T) {
		f := editServiceFixture(t)
		rollbackWorker(t, f, "probe", func() {
			if err := os.WriteFile(filepath.Join(f.workspace, "src/b"), []byte("later"), 0600); err != nil {
				t.Error(err)
			}
		})
		out := callBatch(t, f, guardedEditBatch())
		r := out.ServiceRollback
		if r.State != "rejected" || len(r.Failures) != 1 || r.Failures[0].Index != 1 || r.Failures[0].Reason != "sha256_mismatch" {
			t.Fatal(r)
		}
		assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "new")
		assertEditedFile(t, filepath.Join(f.workspace, "src/b"), "later")
	})
	t.Run("wait timeout", func(t *testing.T) {
		f := editServiceFixture(t)
		rollbackWorker(t, f, "probe", nil)
		req := guardedEditBatch()
		req.Apply.WaitServicesMillis = 1
		out := callBatch(t, f, req)
		if out.ServiceRollback.Reason != "wait_timeout" || out.ServiceVerification.Outcome != "timeout" {
			t.Fatal(out)
		}
		assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "new")
		if undo := callUndo(t, f, undoRequest(out)); !undo.Success() {
			t.Fatal(undo)
		}
	})
	t.Run("blocked restart", func(t *testing.T) {
		f := editServiceFixture(t)
		first := rollbackWorker(t, f, "probe", nil)
		c := f.srv.commands
		c.mu.Lock()
		c.services["worker"].restarts = []time.Time{c.now(), c.now()}
		c.mu.Unlock()
		out := callBatch(t, f, guardedEditBatch())
		if out.Success() || out.ServiceRollback.State != "skipped" || out.ServiceRollback.Reason != "unconfirmed" || out.ServiceVerification.Items[0].Reason != "budget_exhausted" {
			t.Fatal(out)
		}
		if got := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceGet, "worker")); got.Handle != first.Handle {
			t.Fatal(got)
		}
		assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "new")
	})
	t.Run("no services", func(t *testing.T) {
		f := editServiceFixture(t)
		out := callBatch(t, f, guardedEditBatch())
		if !out.Success() || out.ServiceRollback.State != "not_needed" {
			t.Fatal(out)
		}
		if undo := callUndo(t, f, undoRequest(out)); !undo.Success() {
			t.Fatal(undo)
		}
	})
}

func TestSandboxWorkspaceRollbackSharedRestart(t *testing.T) {
	f := editServiceFixture(t)
	rollbackWorker(t, f, "shared", nil)
	// Hold the first restart until both writes have joined it. Even though
	// each file is individually undoable, neither write owns this failure.
	first := callBatch(t, f, batchRequest(workspaceEditRequest("src/b", "old", "old", "new")))
	c := f.srv.commands
	c.mu.Lock()
	v := c.services["worker"]
	task := v.edit
	stopped := task != nil && task.timer.Stop()
	c.mu.Unlock()
	if !stopped {
		t.Fatal("expected a pending edit restart")
	}
	second := callBatch(t, f, batchRequest(workspaceEditRequest("src/a", "old", "old", "new")))
	if len(second.ServiceRestarts) != 1 || second.ServiceRestarts[0].State != "coalesced" || second.ServiceRestarts[0].RestartID != first.ServiceRestarts[0].RestartID {
		t.Fatal(first, second)
	}
	f.srv.restartEditedService(v, task)
	for _, receipt := range []api.SandboxWorkspaceApplyResult{first, second} {
		out, err := f.srv.verifyAndRecoverWorkspace(t.Context(), "sbx-1", receipt, 3000)
		if err != nil || !out.ServiceVerification.StartupFailed() || out.ServiceRollback.State != "skipped" || out.ServiceRollback.Reason != "service_changed" {
			t.Fatal(out, err)
		}
	}
	for _, name := range []string{"src/a", "src/b"} {
		assertEditedFile(t, filepath.Join(f.workspace, name), "new")
	}
}

func TestSandboxWorkspaceRollbackAfterDisconnect(t *testing.T) {
	f := editServiceFixture(t)
	host, guest := net.Pipe()
	defer host.Close()
	rollbackWorker(t, f, "probe", func() { _ = host.Close() })
	req := guardedEditBatch()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.serve(ctx, guest)
	}()
	if _, err := sandboxproto.Start(ctx, host, req); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("guest did not finish after disconnect")
	}
	out := callBatch(t, f, req)
	if !out.Replayed || out.ServiceRollback.State != "restored" || out.ServiceRollback.ServiceVerification.Outcome != "ready" {
		t.Fatal(out)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "old")
}

func TestSandboxWorkspaceRollbackConcurrentRetry(t *testing.T) {
	f := editServiceFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	rollbackWorker(t, f, "probe", func() { close(started); <-release })
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	req := guardedEditBatch()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.srv.runWorkspaceBatch(ctx, req, &sandboxproto.Call{}); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("startup probe did not run")
	}
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatal("pending replay", r.err)
	}
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	out := callBatch(t, f, req)
	if !out.Replayed || out.ServiceRollback.Reason != "baseline_changed" {
		t.Fatal(out)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "new")
}
