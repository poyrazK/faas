package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxWorkspaceVerificationRetry(t *testing.T) {
	f := editServiceFixture(t)
	req := supervisedRequest("on_edit", "cat")
	req.RestartOnEdit = []string{"src"}
	req.RestartPolicy.BackoffMillis = 1000
	first := serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	batch := editServiceBatch()
	batch.Apply.IdempotencyKey = "edit"
	batch.Apply.WaitServicesMillis = 1
	timed := callBatch(t, f, batch)
	if timed.State != "applied" || timed.Success() || timed.ServiceVerification.Outcome != "timeout" || timed.ServiceVerification.Items[0].State != "scheduled" || timed.UndoID == "" {
		t.Fatal(timed)
	}
	batch.Apply.WaitServicesMillis = 8000
	replay := callBatch(t, f, batch)
	if !replay.Replayed || !replay.Success() || !slices.Equal(replay.ServiceRestarts, timed.ServiceRestarts) || replay.ServiceVerification.Items[0].State != "running" || replay.ServiceVerification.Items[0].Replacement == first.Handle {
		t.Fatal(replay)
	}
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceRestart, "worker"))
	if got := callBatch(t, f, batch); got.Success() || got.ServiceVerification.Items[0].State != "superseded" {
		t.Fatal(got)
	}
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	serviceCall(t, f, req)
	if got := callBatch(t, f, batch); got.Success() || got.ServiceVerification.Items[0].State != "unavailable" {
		t.Fatal(got)
	}
}

func TestSandboxWorkspaceVerificationCapacityAndNoMatches(t *testing.T) {
	f := editServiceFixture(t)
	batch := editServiceBatch()
	batch.Apply.WaitServicesMillis = 2000
	c := f.srv.commands
	c.editWaits.Store(maxWorkspaceServiceWaiters)
	if r := f.call(t, batch, nil, nil); r.code() != sandboxproto.CodeLimit {
		t.Fatal(r.err)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "old")
	c.editWaits.Store(0)
	if out := callBatch(t, f, batch); !out.Success() || out.ServiceVerification.Outcome != "no_matches" || len(out.ServiceVerification.Items) != 0 {
		t.Fatal(out)
	}
	if out := callBatch(t, f, batch); out.State != "rejected" || out.ServiceVerification != nil || c.editWaits.Load() != 0 {
		t.Fatal(out)
	}
}

func TestSandboxWorkspaceVerificationMixedResults(t *testing.T) {
	f := editServiceFixture(t)
	for _, name := range []string{"api", "worker"} {
		req := supervisedRequest("on_edit", "cat")
		req.ServiceName = name
		req.RestartOnEdit = []string{"src"}
		serviceCall(t, f, req)
		defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, name))
	}
	c := f.srv.commands
	c.mu.Lock()
	c.services["api"].restarts = []time.Time{c.now(), c.now()}
	c.mu.Unlock()
	batch := editServiceBatch()
	batch.Apply.WaitServicesMillis = 8000
	out := callBatch(t, f, batch)
	v := out.ServiceVerification
	if out.Success() || out.State != "applied" || v.Outcome != "failed" || len(v.Items) != 2 ||
		v.Items[0].Name != "api" || v.Items[0].State != "blocked" || v.Items[0].Reason != "budget_exhausted" ||
		v.Items[1].Name != "worker" || v.Items[1].State != "running" || v.Items[1].Replacement == "" || v.Items[1].RestartID == v.Items[0].RestartID {
		t.Fatal(out, v)
	}
}

func TestSandboxWorkspaceVerificationDisconnect(t *testing.T) {
	f := editServiceFixture(t)
	req := supervisedRequest("on_edit", "cat")
	req.RestartOnEdit = []string{"src"}
	req.RestartPolicy.BackoffMillis = 10000
	serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	batch := editServiceBatch()
	batch.Apply.IdempotencyKey = "disconnected"
	out := callBatch(t, f, batch)
	c := f.srv.commands
	inbound := make(chan sandboxproto.Frame)
	close(inbound)
	if _, err := c.waitWorkspaceServices(t.Context(), inbound, out.ServiceRestarts, 1000); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.waitWorkspaceServices(ctx, nil, out.ServiceRestarts, 1000); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.mu.Lock()
	v := c.services["worker"]
	pending := v.edit
	if pending != nil {
		pending.timer.Stop()
	}
	c.runner = unavailableServiceRunner{}
	c.mu.Unlock()
	if pending == nil {
		t.Fatal("disconnect canceled the restart")
	}
	f.srv.restartEditedService(v, pending)
	batch.Apply.WaitServicesMillis = 1000
	retry := callBatch(t, f, batch)
	if !retry.Replayed || retry.Success() || retry.ServiceVerification.Items[0].Reason != "start_failed" {
		t.Fatal(retry)
	}
}

func TestSandboxWorkspaceVerificationReleasesLock(t *testing.T) {
	f := editServiceFixture(t)
	req := supervisedRequest("on_edit", "cat")
	req.RestartOnEdit = []string{"src"}
	req.RestartPolicy.BackoffMillis = 10000
	serviceCall(t, f, req)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	batch := editServiceBatch()
	batch.Apply.WaitServicesMillis = 8000
	batch.Apply.IdempotencyKey = "pending"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		out any
		err error
	}
	done := make(chan result, 1)
	go func() {
		got, err := f.srv.runWorkspaceBatch(ctx, batch, &sandboxproto.Call{})
		done <- result{got, err}
	}()
	c := f.srv.commands
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		subscribed := c.events.changed != nil
		c.mu.Unlock()
		if subscribed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("verification did not subscribe")
		}
		time.Sleep(time.Millisecond)
	}
	// The pending wait must not own workspaceWrites. A second client can
	// retrieve the receipt immediately, then undo before the timer fires.
	retry := *batch.Apply
	retry.WaitServicesMillis = 0
	again := batch
	again.Apply = &retry
	receipt := callBatch(t, f, again)
	if !receipt.Replayed || receipt.ServiceVerification != nil {
		t.Fatal(receipt)
	}
	undo := callUndo(t, f, undoRequest(receipt))
	if undo.ServiceRestarts[0].RestartID != receipt.ServiceRestarts[0].RestartID || undo.ServiceRestarts[0].State != "coalesced" {
		t.Fatal(undo)
	}
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		out := r.out.(api.SandboxWorkspaceApplyResult)
		if out.Success() || out.ServiceVerification.Items[0].State != "canceled" || c.editWaits.Load() != 0 {
			t.Fatal(out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("manual stop did not wake verification")
	}
}
