package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func workspacePlanRequest(names ...string) sandboxproto.Request {
	p := &api.SandboxWorkspacePlanRequest{}
	for _, name := range names {
		replacement := "private next"
		p.Edits = append(p.Edits, api.SandboxFileEditRequest{Path: name, OldText: "old", NewText: &replacement})
	}
	return sandboxproto.Request{Op: sandboxproto.OpWorkspacePlan, WorkspaceSession: "sbx-1", Plan: p}
}

func callWorkspacePlan(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxWorkspacePlanResult {
	t.Helper()
	r := f.call(t, req, nil, nil)
	out, err := api.DecodeSandboxWorkspacePlan(r.raw, req.WorkspaceSession, *req.Plan)
	if r.err != nil || err != nil || len(r.raw) > api.SandboxWorkspaceMaxResponseBytes {
		t.Fatalf("plan bytes=%d err=%v decode=%v", len(r.raw), r.err, err)
	}
	return out
}

func plannedBatch(req sandboxproto.Request, p *api.SandboxWorkspacePlan) sandboxproto.Request {
	r := batchRequest(req.Plan.Edits...)
	r.Apply.Plan = p
	return r
}

func TestSandboxWorkspacePlanApplyReplayUndo(t *testing.T) {
	f := newSandboxFixture(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.srv.now = func() time.Time { return now }
	req := workspacePlanRequest("src/a", "b")
	req.Plan.RequireUndo = true
	writeSearchFile(t, f, "src/a", "old\n")
	writeSearchFile(t, f, "b", "old!")
	if out := callWorkspacePlan(t, f, req); out.Success() || out.Plan != nil || len(f.srv.workspacePlans) != 0 {
		t.Fatal(out)
	}
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	out := callWorkspacePlan(t, f, req)
	if !out.Success() || out.Plan == nil || out.Plan.BaselineID != base.BaselineID || out.Plan.ExpiresAt != now.Add(workspacePlanTTL).Format(time.RFC3339) || !strings.Contains(out.Items[0].Patch, "+private next") {
		t.Fatal(out)
	}
	if raw, _ := json.Marshal(out.Plan); strings.Contains(string(raw), "private") || strings.Contains(string(raw), "src/a") {
		t.Fatal("text or paths in saved plan")
	}
	a, b := filepath.Join(f.workspace, "src/a"), filepath.Join(f.workspace, "b")
	assertEditedFile(t, a, "old\n")
	assertEditedFile(t, b, "old!")
	writeSearchFile(t, f, "unrelated", "change")
	apply := plannedBatch(req, out.Plan)
	written := callBatch(t, f, apply)
	if written.State != "applied" || written.UndoID == "" || written.Replayed || len(f.srv.workspacePlans) != 0 {
		t.Fatal(written)
	}
	assertEditedFile(t, a, "private next\n")
	assertEditedFile(t, b, "private next!")
	if undo := callUndo(t, f, undoRequest(written)); !undo.Success() {
		t.Fatal(undo)
	}
	now = now.Add(time.Hour)
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{})
	replayed := callBatch(t, f, apply)
	if !replayed.Replayed || replayed.UndoID != written.UndoID {
		t.Fatal(replayed)
	}
	apply.Apply.IdempotencyKey = "different"
	if r := f.call(t, apply, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatal(r.err)
	}
	assertEditedFile(t, a, "old\n")
	assertEditedFile(t, b, "old!")
	assertEditedFile(t, filepath.Join(f.workspace, "unrelated"), "change")
}

func TestSandboxWorkspacePlanIntegrity(t *testing.T) {
	f := newSandboxFixture(t)
	req := workspacePlanRequest("a", "b")
	writeSearchFile(t, f, "a", "old")
	writeSearchFile(t, f, "b", "old")
	out := callWorkspacePlan(t, f, req)
	if out.Plan == nil {
		t.Fatal(out)
	}
	for _, change := range []func(*api.SandboxWorkspaceApplyRequest){
		func(r *api.SandboxWorkspaceApplyRequest) { r.Plan.PlanID = uuid.NewString() },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Plan.ExpiresAt = "2099-01-01T00:00:00Z" },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Plan.Files[0].BeforeSHA256 = strings.Repeat("a", 64) },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Plan.Files[1].AfterSHA256 = strings.Repeat("a", 64) },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits[0], r.Edits[1] = r.Edits[1], r.Edits[0] },
		func(r *api.SandboxWorkspaceApplyRequest) { s := "different"; r.Edits[1].NewText = &s },
	} {
		apply := plannedBatch(req, out.Plan)
		var copyReq sandboxproto.Request
		data, _ := json.Marshal(apply)
		if err := json.Unmarshal(data, &copyReq); err != nil {
			t.Fatal(err)
		}
		change(copyReq.Apply)
		// Recomputing a public checksum must not authenticate changed edits.
		copyReq.Apply.Plan.EditsSHA256 = api.SandboxWorkspaceEditsSHA256(copyReq.Apply.Edits)
		if r := f.call(t, copyReq, nil, nil); r.code() != sandboxproto.CodeFileConflict {
			t.Fatal(r.err)
		}
	}
	writeSearchFile(t, f, "b", "old!")
	apply := plannedBatch(req, out.Plan)
	apply.Apply.IdempotencyKey = "batch-1"
	result := callBatch(t, f, apply)
	if result.State != "rejected" || result.Items[0].State != "skipped" || result.Items[1].Reason != "sha256_mismatch" {
		t.Fatal(result)
	}
	writeSearchFile(t, f, "b", "old")
	if retry := callBatch(t, f, apply); !retry.Replayed || retry.Success() {
		t.Fatal(retry)
	}
	apply.Apply.Plan = callWorkspacePlan(t, f, req).Plan
	if r := f.call(t, apply, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatal(r.err)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "a"), "old")
}

func TestSandboxWorkspacePlanScopeAndLifetime(t *testing.T) {
	f := newSandboxFixture(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.srv.now = func() time.Time { return now }
	req := workspacePlanRequest("a")
	writeSearchFile(t, f, "a", "old")
	checkConflict := func(p *api.SandboxWorkspacePlan) {
		t.Helper()
		if r := f.call(t, plannedBatch(req, p), nil, nil); r.code() != sandboxproto.CodeFileConflict {
			t.Fatal(r.err)
		}
		assertEditedFile(t, filepath.Join(f.workspace, "a"), "old")
	}
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	req.Plan.RequireUndo = true
	p := callWorkspacePlan(t, f, req).Plan
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	checkConflict(p)
	req.Plan.RequireUndo = false
	p = callWorkspacePlan(t, f, req).Plan
	now = now.Add(workspacePlanTTL)
	checkConflict(p)
	p = callWorkspacePlan(t, f, req).Plan
	if len(f.srv.workspacePlans) != 1 {
		t.Fatal("expired plans retained")
	}
	for range maxWorkspacePlans {
		callWorkspacePlan(t, f, req)
	}
	if len(f.srv.workspacePlans) != maxWorkspacePlans {
		t.Fatal("unbounded cache")
	}
	checkConflict(p)
	p = callWorkspacePlan(t, f, req).Plan
	other := plannedBatch(req, p)
	other.WorkspaceSession = "sbx-2"
	other.Apply.Plan.SandboxID = "sbx-2"
	if r := f.call(t, other, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatal(r.err)
	}
	p.SandboxID = "sbx-1"
	f.srv.forked("sbx-1")
	if len(f.srv.workspacePlans) != 0 {
		t.Fatal("inherited plans")
	}
	checkConflict(p)
}

func TestSandboxWorkspacePlanLimitsAndCancellation(t *testing.T) {
	f := newSandboxFixture(t)
	req := workspacePlanRequest()
	for i := range api.SandboxWorkspaceApplyMaxFiles {
		name := fmt.Sprintf("f-%d", i)
		writeSearchFile(t, f, name, strings.Repeat("<", 320)+"old")
		req.Plan.Edits = append(req.Plan.Edits, workspacePlanRequest(name).Plan.Edits[0])
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.planWorkspace(ctx, req.WorkspaceSession, *req.Plan, &sandboxproto.Call{}); !errors.Is(err, context.Canceled) || len(f.srv.workspacePlans) != 0 {
		t.Fatal(err)
	}
	out := callWorkspacePlan(t, f, req)
	if out.Plan == nil || len(out.Plan.Files) != api.SandboxWorkspaceApplyMaxFiles || out.Items[len(out.Items)-1].PatchOmitted != "patch_too_large" {
		t.Fatal("unbounded preview")
	}
	if raw, _ := json.MarshalIndent(out.Plan, "", "  "); len(raw) > api.SandboxWorkspacePlanMaxBytes {
		t.Fatal(len(raw))
	}
	apply := plannedBatch(req, out.Plan)
	if _, err := f.srv.runWorkspaceBatch(ctx, apply, &sandboxproto.Call{}); !errors.Is(err, context.Canceled) || len(f.srv.workspacePlans) != 1 {
		t.Fatal(err)
	}
	if applied := callBatch(t, f, apply); !applied.Success() {
		t.Fatal(applied)
	}
}
