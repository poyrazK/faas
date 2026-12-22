package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func mixedWorkspaceBatch() sandboxproto.Request {
	content, next := "private created\n", "new"
	hash := workspaceEditRequest("src/a", "old", "old", "new").ExpectedSHA256
	return sandboxproto.Request{Op: sandboxproto.OpWorkspaceApply, WorkspaceSession: "sbx-1", Apply: &api.SandboxWorkspaceApplyRequest{
		RequireUndo: true,
		Changes: []api.SandboxWorkspaceFileChange{
			{Operation: "create", Path: "src/c", Content: &content},
			{Operation: "rename", Path: "src-old/c", To: "src/moved", ExpectedSHA256: hash},
			{Operation: "delete", Path: "src/b", ExpectedSHA256: hash},
			{Operation: "edit", Path: "src/a", OldText: "old", NewText: &next, ExpectedSHA256: hash},
		},
	}}
}

func expectWorkspaceAbsent(t *testing.T, f *sandboxFixture, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(f.workspace, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s should be absent, got %v", name, err)
		}
	}
}

func checkOriginalTree(t *testing.T, f *sandboxFixture) {
	t.Helper()
	for _, name := range []string{"src/a", "src/b", "src-old/c"} {
		assertEditedFile(t, filepath.Join(f.workspace, name), "old")
	}
	expectWorkspaceAbsent(t, f, "src/c", "src/moved")
}

func TestSandboxWorkspaceChangesPlanApplyUndo(t *testing.T) {
	f := editServiceFixture(t)
	if err := os.Chmod(filepath.Join(f.workspace, "src/b"), 0751); err != nil {
		t.Fatal(err)
	}
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	source, err := os.Stat(filepath.Join(f.workspace, "src-old/c"))
	if err != nil {
		t.Fatal(err)
	}
	req := mixedWorkspaceBatch()
	for i := range req.Apply.Changes {
		req.Apply.Changes[i].ExpectedSHA256 = ""
	}
	p := sandboxproto.Request{Op: sandboxproto.OpWorkspacePlan, WorkspaceSession: req.WorkspaceSession, Plan: &api.SandboxWorkspacePlanRequest{Changes: req.Apply.Changes, RequireUndo: true}}
	preview := callWorkspacePlan(t, f, p)
	if preview.Plan == nil || !strings.Contains(preview.Items[0].Patch, "/dev/null") || preview.Items[1].PatchOmitted != "rename" || !strings.Contains(preview.Items[2].Patch, "/dev/null") {
		t.Fatal(preview)
	}
	checkOriginalTree(t, f)
	req.Apply.Plan = preview.Plan
	req.Apply.Changes[1].To = "src/different"
	if req.Apply.Validate() == nil {
		t.Fatal("plan allowed changed destination")
	}
	req.Apply.Changes[1].To = "src/moved"
	out := callBatch(t, f, req)
	if !out.Success() || out.UndoID == "" || out.Items[0].BeforeSHA256 != "" || out.Items[2].AfterSHA256 != "" {
		t.Fatal(out)
	}
	moved, err := os.Stat(filepath.Join(f.workspace, "src/moved"))
	if err != nil || !os.SameFile(source, moved) {
		t.Fatal("rename did not preserve inode", err)
	}
	expectWorkspaceAbsent(t, f, "src-old/c", "src/b")
	assertEditedFile(t, filepath.Join(f.workspace, "src/c"), "private created\n")
	assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "new")
	if diff := compareWorkspace(t, f, trackingDiff(base.BaselineID, true)); diff.TotalChanges != 5 {
		t.Fatal(diff)
	}
	if replay := callBatch(t, f, req); !replay.Replayed || replay.UndoID != out.UndoID {
		t.Fatal(replay)
	}
	undo := undoRequest(out)
	undo.Undo.DryRun = true
	if p := callUndo(t, f, undo); !p.Success() || p.Items[0].Operation != "delete" || p.Items[1].Path != "src/moved" || p.Items[1].To != "src-old/c" || p.Items[2].Operation != "create" {
		t.Fatal(p)
	}
	expectWorkspaceAbsent(t, f, "src/b")
	undo.Undo.DryRun = false
	undo.Undo.IdempotencyKey = "reverse"
	if u := callUndo(t, f, undo); !u.Success() {
		t.Fatal(u)
	}
	checkOriginalTree(t, f)
	if diff := compareWorkspace(t, f, trackingDiff(base.BaselineID, true)); diff.TotalChanges != 0 {
		t.Fatal(diff)
	}
	if replay := callUndo(t, f, undo); !replay.Replayed {
		t.Fatal(replay)
	}
	undo.Undo.IdempotencyKey = ""
	if used := callUndo(t, f, undo); used.Items[0].Reason != "receipt_mismatch" {
		t.Fatal(used)
	}
}

func TestSandboxWorkspaceChangesGuards(t *testing.T) {
	for _, name := range []string{"src/moved", "src/c"} {
		t.Run("occupied "+name, func(t *testing.T) {
			f := editServiceFixture(t)
			writeSearchFile(t, f, name, "unrelated")
			if out := callBatch(t, f, mixedWorkspaceBatch()); out.State != "rejected" {
				t.Fatal(out)
			}
			assertEditedFile(t, filepath.Join(f.workspace, name), "unrelated")
			assertEditedFile(t, filepath.Join(f.workspace, "src/b"), "old")
		})
	}
	for _, name := range []string{"src/b", "src-old/c", "src/c", "src/moved"} {
		t.Run("later writer "+name, func(t *testing.T) {
			f := editServiceFixture(t)
			out := callBatch(t, f, mixedWorkspaceBatch())
			writeSearchFile(t, f, name, "unrelated")
			if u := callUndo(t, f, undoRequest(out)); u.State != "rejected" {
				t.Fatal(u)
			}
			assertEditedFile(t, filepath.Join(f.workspace, name), "unrelated")
			assertEditedFile(t, filepath.Join(f.workspace, "src/a"), "new")
		})
	}
	t.Run("same bytes new file", func(t *testing.T) {
		f := editServiceFixture(t)
		out := callBatch(t, f, mixedWorkspaceBatch())
		writeSearchFile(t, f, "other", "private created\n")
		if err := os.Rename(filepath.Join(f.workspace, "other"), filepath.Join(f.workspace, "src/c")); err != nil {
			t.Fatal(err)
		}
		if u := callUndo(t, f, undoRequest(out)); u.Items[0].Reason != "changed" {
			t.Fatal(u)
		}
		assertEditedFile(t, filepath.Join(f.workspace, "src/c"), "private created\n")
	})
	t.Run("empty file", func(t *testing.T) {
		f := editServiceFixture(t)
		req := mixedWorkspaceBatch()
		req.Apply.Changes = req.Apply.Changes[:1]
		*req.Apply.Changes[0].Content = ""
		req.Apply.DryRun = true
		if out := callBatch(t, f, req); out.Items[0].PatchOmitted != "empty_file" || out.Items[0].AfterSHA256 == "" {
			t.Fatal(out)
		}
		req.Apply.DryRun = false
		out := callBatch(t, f, req)
		if u := callUndo(t, f, undoRequest(out)); !u.Success() {
			t.Fatal(u)
		}
		checkOriginalTree(t, f)
	})
}

func TestSandboxWorkspaceChangesPublicationRace(t *testing.T) {
	for _, conflict := range []string{"src/a", "src/moved", "src/c"} {
		t.Run(conflict, func(t *testing.T) {
			f := editServiceFixture(t)
			req := mixedWorkspaceBatch()
			b := newWorkspaceBatch(len(req.Apply.Changes))
			defer b.close()
			b.base = f.srv.baseline
			if err := b.prepare(t.Context(), &sandboxproto.Call{}, f.srv, *req.Apply); err != nil || b.out.State != "prepared" {
				t.Fatal(err, b.out)
			}
			writeSearchFile(t, f, conflict, "racing writer")
			b.publish()
			b.close() // Match commitWorkspaceBatch before checking for leftover staging files.
			raw, _ := json.Marshal(b.out)
			out, err := api.DecodeSandboxWorkspaceApply(raw, *req.Apply)
			want := "rolled_back"
			if conflict == "src/c" {
				want = "rejected"
			}
			if err != nil || out.State != want {
				t.Fatal(out, err)
			}
			assertEditedFile(t, filepath.Join(f.workspace, conflict), "racing writer")
			assertEditedFile(t, filepath.Join(f.workspace, "src-old/c"), "old")
			assertEditedFile(t, filepath.Join(f.workspace, "src/b"), "old")
			if conflict != "src/c" {
				expectWorkspaceAbsent(t, f, "src/c")
			}
			if conflict != "src/moved" {
				expectWorkspaceAbsent(t, f, "src/moved")
			}
		})
	}
}

func TestSandboxWorkspaceChangesRetryAfterUndoRollback(t *testing.T) {
	f := editServiceFixture(t)
	out := callBatch(t, f, mixedWorkspaceBatch())
	req := undoRequest(out)
	b := newWorkspaceBatch(len(out.Items))
	defer b.close()
	b.base = f.srv.baseline
	if err := b.prepareUndo(t.Context(), &sandboxproto.Call{}, f.srv, *req.Undo); err != nil || b.out.State != "prepared" {
		t.Fatal(err, b.out)
	}
	// The final publication fails after undo has removed the new file,
	// moved the renamed file back, and recreated the deleted one.
	writeSearchFile(t, f, "src/a", "busy")
	b.publish()
	b.close()
	if b.out.State != "rolled_back" {
		t.Fatal(b.out)
	}
	writeSearchFile(t, f, "src/a", "new")
	if retry := callUndo(t, f, req); !retry.Success() {
		t.Fatal(retry)
	}
	checkOriginalTree(t, f)
}

func TestSandboxWorkspaceChangesRejectUnsafeTargets(t *testing.T) {
	f := editServiceFixture(t)
	if err := os.Symlink("src", filepath.Join(f.workspace, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(f.workspace, "src-old/c"), filepath.Join(f.workspace, "other")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"linked/created", "missing/created", "src", "src-old/c"} {
		req := mixedWorkspaceBatch()
		req.Apply.Changes = req.Apply.Changes[:1]
		req.Apply.Changes[0].Path = name
		if got := callBatch(t, f, req); got.State != "rejected" {
			t.Fatal(got)
		}
	}
	if got := callBatch(t, f, mixedWorkspaceBatch()); got.Items[1].Reason != "unsupported" {
		t.Fatal(got)
	}
	checkOriginalTree(t, f)
	expectWorkspaceAbsent(t, f, "src/created")
	captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{Path: "src", RetainText: true})
	req := mixedWorkspaceBatch()
	req.Apply.Changes = req.Apply.Changes[:1]
	req.Apply.Changes[0].Path = "src-old/d"
	if got := callBatch(t, f, req); got.Items[0].Reason != "baseline_mismatch" {
		t.Fatal(got)
	}
	expectWorkspaceAbsent(t, f, "src-old/d")
}

func TestSandboxWorkspaceChangesAutomaticRollback(t *testing.T) {
	f := editServiceFixture(t)
	rollbackWorker(t, f, "probe", nil)
	req := mixedWorkspaceBatch()
	req.Apply.RollbackOnFailure = true
	req.Apply.WaitServicesMillis = 9000
	req.Apply.IdempotencyKey = "mixed"
	out := callBatch(t, f, req)
	if out.Success() || out.ServiceRollback == nil || out.ServiceRollback.State != "restored" || out.ServiceRollback.ServiceVerification.Outcome != "ready" {
		t.Fatal(out)
	}
	checkOriginalTree(t, f)
	if replay := callBatch(t, f, req); !replay.Replayed || replay.ServiceRollback.State != "restored" {
		t.Fatal(replay)
	}
}

func TestSandboxWorkspaceChangesRestartRenameDestination(t *testing.T) {
	f := editServiceFixture(t)
	svc := supervisedRequest("on_edit", "cat")
	svc.RestartOnEdit = []string{"src/moved"}
	serviceCall(t, f, svc)
	defer serviceCall(t, f, serviceRequest(sandboxproto.OpServiceDelete, "worker"))
	req := mixedWorkspaceBatch()
	req.Apply.Changes = req.Apply.Changes[1:2]
	req.Apply.WaitServicesMillis = 8000
	out := callBatch(t, f, req)
	if len(out.ServiceRestarts) != 1 || !out.Success() {
		t.Fatal(out)
	}
	undo := undoRequest(out)
	undo.Undo.WaitServicesMillis = 8000
	if u := callUndo(t, f, undo); len(u.ServiceRestarts) != 1 || !u.Success() {
		t.Fatal(u)
	}
}
