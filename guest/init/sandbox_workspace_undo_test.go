package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func undoRequest(out api.SandboxWorkspaceApplyResult) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpWorkspaceUndo, WorkspaceSession: "sbx-1", Undo: &api.SandboxWorkspaceUndoRequest{Receipt: out}}
}

func callUndo(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxWorkspaceApplyResult {
	t.Helper()
	r := f.call(t, req, nil, nil)
	out, err := api.DecodeSandboxWorkspaceUndo(r.raw, *req.Undo)
	if r.err != nil || err != nil || (!req.Undo.DryRun && strings.Contains(string(r.raw), "private")) {
		t.Fatal(string(r.raw), r.err, err)
	}
	return out
}

func undoFixture(t *testing.T) (*sandboxFixture, sandboxproto.Request, sandboxproto.Request) {
	t.Helper()
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "a", "private old\r\n")
	writeSearchFile(t, f, "src/b", "xx")
	writeSearchFile(t, f, "other", "original")
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	apply := batchRequest(workspaceEditRequest("a", "private old\r\n", "old", "new"), workspaceEditRequest("src/b", "xx", "xx", ""))
	apply.Apply.RequireUndo = true
	apply.Apply.IdempotencyKey = "key"
	out := callBatch(t, f, apply)
	if out.State != "applied" || out.UndoID == "" || out.BaselineID != base.BaselineID {
		t.Fatal(out)
	}
	return f, apply, undoRequest(out)
}

func TestSandboxWorkspaceUndoPreviewAndReplay(t *testing.T) {
	f, apply, req := undoFixture(t)
	a, b := filepath.Join(f.workspace, "a"), filepath.Join(f.workspace, "src/b")
	if err := os.Chmod(a, 0751); err != nil {
		t.Fatal(err)
	}
	writeSearchFile(t, f, "other", "unrelated change")
	req.Undo.DryRun = true
	out := callUndo(t, f, req)
	if out.State != "preview" || !strings.Contains(out.Items[0].Patch, "-private new") || !strings.Contains(out.Items[0].Patch, "+private old") || !strings.Contains(out.Items[1].Patch, "+xx") {
		t.Fatal(out)
	}
	assertEditedFile(t, a, "private new\r\n")
	assertEditedFile(t, b, "")
	req.Undo.Receipt = callBatch(t, f, apply)
	if !req.Undo.Receipt.Replayed {
		t.Fatal("expected original receipt")
	}
	req.Undo.DryRun = false
	req.Undo.IdempotencyKey = "key"
	out = callUndo(t, f, req)
	if out.State != "applied" || out.Replayed || out.UndoID != "" || !out.Items[1].Applied || out.Items[0].Patch != "" {
		t.Fatal(out)
	}
	assertEditedFile(t, a, "private old\r\n")
	assertEditedFile(t, b, "xx")
	if info, err := os.Stat(a); err != nil || info.Mode().Perm() != 0751 {
		t.Fatal(info, err)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "other"), "unrelated change")
	if diff := compareWorkspace(t, f, trackingDiff(req.Undo.Receipt.BaselineID, true)); diff.TotalChanges != 2 {
		t.Fatal(diff)
	}
	writeSearchFile(t, f, "a", "later")
	req.Undo.Receipt.Replayed = false
	if out = callUndo(t, f, req); !out.Replayed || !out.Success() {
		t.Fatal(out)
	}
	assertEditedFile(t, a, "later")
	req.Undo.Receipt.UndoID = uuid.NewString()
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatal(r.err)
	}
}

func TestSandboxWorkspaceUndoConflicts(t *testing.T) {
	f, _, req := undoFixture(t)
	a, b := filepath.Join(f.workspace, "a"), filepath.Join(f.workspace, "src/b")
	writeSearchFile(t, f, "a", "private bad\r\n") // same size
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	req.Undo.IdempotencyKey = "attempt"
	out := callUndo(t, f, req)
	if out.State != "rejected" || out.Items[0].Reason != "sha256_mismatch" || out.Items[1].Reason != "not_found" {
		t.Fatal(out)
	}
	assertEditedFile(t, a, "private bad\r\n")
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	writeSearchFile(t, f, "a", "private new\r\n")
	if out = callUndo(t, f, req); !out.Replayed || out.State != "rejected" {
		t.Fatal(out)
	}
	req.Undo.IdempotencyKey = ""
	if err := os.Symlink("../a", b); err != nil {
		t.Fatal(err)
	}
	if out = callUndo(t, f, req); out.Items[0].State != "skipped" || out.Items[1].Reason != "unsupported" {
		t.Fatal(out)
	}
	assertEditedFile(t, a, "private new\r\n")
}

func TestSandboxWorkspaceUndoReceiptBinding(t *testing.T) {
	f, apply, req := undoFixture(t)
	receipt := req.Undo.Receipt
	for _, mutate := range []func(*api.SandboxWorkspaceApplyResult){
		func(r *api.SandboxWorkspaceApplyResult) { r.Items = r.Items[:1] },
		func(r *api.SandboxWorkspaceApplyResult) { r.Items[0], r.Items[1] = r.Items[1], r.Items[0] },
		func(r *api.SandboxWorkspaceApplyResult) { r.Items[0].AfterSHA256 = strings.Repeat("a", 64) },
		func(r *api.SandboxWorkspaceApplyResult) { r.UndoID = uuid.NewString() },
	} {
		copyReceipt := receipt
		copyReceipt.Items = append([]api.SandboxWorkspaceApplyItem(nil), receipt.Items...)
		mutate(&copyReceipt)
		if out := callUndo(t, f, undoRequest(copyReceipt)); out.State != "rejected" || out.Items[0].Reason != "receipt_mismatch" {
			t.Fatal(out)
		}
	}
	bad := undoRequest(receipt)
	bad.WorkspaceSession = "sbx-other"
	if r := f.call(t, bad, nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatal(r.err)
	}
	f.srv.workspaceWrites.RLock()
	r := f.call(t, req, nil, nil)
	f.srv.workspaceWrites.RUnlock()
	if r.code() != sandboxproto.CodeFileConflict {
		t.Fatal(r.err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.runWorkspaceBatch(ctx, req, &sandboxproto.Call{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if out := callUndo(t, f, req); !out.Success() {
		t.Fatal(out)
	}
	apply.Apply.IdempotencyKey = ""
	apply.Apply.RequireUndo = false
	later := callBatch(t, f, apply)
	if later.UndoID == "" || later.UndoID == receipt.UndoID {
		t.Fatal(later)
	}
	if out := callUndo(t, f, req); out.State != "rejected" {
		t.Fatal(out)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "a"), "private new\r\n")
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	if r := f.call(t, undoRequest(later), nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatal(r.err)
	}
}

func TestSandboxWorkspaceUndoRequired(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "a", "old")
	writeSearchFile(t, f, "b", "original")
	large := strings.Repeat("x", api.SandboxWorkspaceMaxTextBytes) + "old"
	writeSearchFile(t, f, "big", large)
	req := batchRequest(workspaceEditRequest("a", "old", "old", "new"))
	req.Apply.RequireUndo = true
	for _, capture := range []bool{false, true} {
		if capture {
			captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{})
		}
		if out := callBatch(t, f, req); out.State != "rejected" || out.Items[0].Reason != "text_not_retained" {
			t.Fatal(out)
		}
	}
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	writeSearchFile(t, f, "b", "old")
	req.Apply.Edits = append(req.Apply.Edits, workspaceEditRequest("b", "old", "old", "new"), workspaceEditRequest("big", large, "old", "new"))
	for _, dry := range []bool{true, false} {
		req.Apply.DryRun = dry
		out := callBatch(t, f, req)
		if out.State != "rejected" || out.Items[1].Reason != "baseline_mismatch" || out.Items[2].Reason != "text_not_retained" {
			t.Fatal(out)
		}
	}
	assertEditedFile(t, filepath.Join(f.workspace, "a"), "old")
	req.Apply.RequireUndo = false
	if out := callBatch(t, f, req); out.State != "applied" || out.UndoID != "" || out.BaselineID != "" {
		t.Fatal(out)
	}
}

func TestSandboxWorkspaceUndoIndependentBatches(t *testing.T) {
	f, _, first := undoFixture(t)
	// The second result is larger than the preview text limit. Only the
	// original has to fit in retained text.
	next := strings.Repeat("x", api.SandboxWorkspaceMaxTextBytes+1)
	second := batchRequest(workspaceEditRequest("other", "original", "original", next))
	second.Apply.RequireUndo = true
	receipt := callBatch(t, f, second)
	if receipt.UndoID == "" || receipt.UndoID == first.Undo.Receipt.UndoID {
		t.Fatal(receipt)
	}
	if out := callUndo(t, f, first); !out.Success() {
		t.Fatal(out)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "other"), next)
	req := undoRequest(receipt)
	req.Undo.DryRun = true
	if out := callUndo(t, f, req); out.State != "preview" || out.Items[0].PatchOmitted != "file_too_large" {
		t.Fatal(out)
	}
	req.Undo.DryRun = false
	if out := callUndo(t, f, req); !out.Success() {
		t.Fatal(out)
	}
	if diff := compareWorkspace(t, f, trackingDiff(receipt.BaselineID, true)); diff.TotalChanges != 0 {
		t.Fatal(diff)
	}
}

func TestSandboxWorkspaceUndoRollback(t *testing.T) {
	f, _, req := undoFixture(t)
	b := newWorkspaceBatch(2)
	defer b.close()
	b.base = f.srv.baseline
	if err := b.prepareUndo(t.Context(), &sandboxproto.Call{}, f.srv, *req.Undo); err != nil || b.out.State != "prepared" {
		t.Fatal(b.out, err)
	}
	writeSearchFile(t, f, "src/b", "another writer")
	b.publish()
	b.close() // Normally deferred by runWorkspaceBatch before returning the receipt.
	raw, _ := json.Marshal(b.out)
	out, err := api.DecodeSandboxWorkspaceUndo(raw, *req.Undo)
	if err != nil || out.State != "rolled_back" || out.Items[0].State != "rolled_back" || out.Items[1].Reason != "changed" {
		t.Fatal(b.out, err)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "a"), "private new\r\n")
	assertEditedFile(t, filepath.Join(f.workspace, "src/b"), "another writer")
}
