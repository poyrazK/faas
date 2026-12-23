package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func restorePreview(id, name string) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpWorkspaceRestore, WorkspaceSession: "sbx-1", Restore: &api.SandboxWorkspaceRestoreRequest{BaselineID: id, Path: name, DryRun: true}}
}

func runRestore(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxWorkspaceRestoreResult {
	t.Helper()
	r := f.call(t, req, nil, nil)
	var result api.SandboxWorkspaceRestoreResult
	r.decode(t, &result)
	if result.BaselineID != req.Restore.BaselineID || result.Path != req.Restore.Path || result.After == nil || len(r.raw) > api.SandboxWorkspaceMaxResponseBytes || r.data.Len() != 0 {
		t.Fatalf("invalid restore receipt (%d bytes)", len(r.raw))
	}
	return result
}

func TestSandboxWorkspaceRestoreOneFile(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "src/app", "original\r\n")
	writeSearchFile(t, f, "src/other", "unchanged")
	name := filepath.Join(f.workspace, "src/app")
	if err := os.Chmod(name, 0o751); err != nil {
		t.Fatal(err)
	}
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{Path: "src", RetainText: true})
	if r := f.call(t, fileEditRequest("src/app", "original", "modified"), nil, nil); r.err != nil {
		t.Fatal(r.err)
	}
	writeSearchFile(t, f, "src/other", "independent")
	writeSearchFile(t, f, "src/new", "new")
	original, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	req := restorePreview(base.BaselineID, "src/app")
	preview := runRestore(t, f, req)
	if preview.Applied || preview.Action != api.SandboxRestoreReplace || preview.Before == nil || !strings.Contains(preview.Patch, "-modified\r\n+original\r\n") || preview.After.Mode != 0o751 {
		t.Fatalf("preview %+v", preview)
	}
	assertEditedFile(t, name, "modified\r\n")
	if now, err := os.Stat(name); err != nil || !os.SameFile(original, now) {
		t.Fatal("preview replaced the file")
	}
	page := compareWorkspace(t, f, trackingDiff(base.BaselineID, true))
	for _, d := range page.Details {
		if d.Path == "src/app" && (*preview.After != *d.Before || *preview.Before != *d.After) {
			t.Fatal("preview did not reverse the workspace diff")
		}
	}
	req.Restore.DryRun = false
	req.Restore.ExpectedSHA256 = strings.ToUpper(preview.Before.SHA256)
	got := runRestore(t, f, req)
	if !got.Applied || got.Action != api.SandboxRestoreReplace || got.Patch != "" || *got.After != *preview.After {
		t.Fatalf("restore %+v", got)
	}
	assertEditedFile(t, name, "original\r\n")
	now, err := os.Stat(name)
	if err != nil || os.SameFile(original, now) || now.Mode().Perm() != 0o751 {
		t.Fatalf("metadata %+v: %v", now, err)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "src/new"), "new")
	assertEditedFile(t, filepath.Join(f.workspace, "src/other"), "independent")
	page = compareWorkspace(t, f, trackingDiff(base.BaselineID, false))
	if page.TotalChanges != 2 || !slices.Equal(page.Modified, []string{"src/other"}) || !slices.Equal(page.Added, []string{"src/new"}) {
		t.Fatalf("baseline moved %+v", page)
	}
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatalf("stale retry %v", r.err)
	}
	req.Restore.ExpectedSHA256 = got.After.SHA256
	same := runRestore(t, f, req)
	if same.Applied || same.Action != api.SandboxRestoreUnchanged || same.Patch != "" {
		t.Fatalf("no-op %+v", same)
	}
	if after, err := os.Stat(name); err != nil || !os.SameFile(now, after) {
		t.Fatal("unchanged file replaced")
	}
}

func TestSandboxWorkspaceRestoreDeleted(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "src/gone", "saved\n")
	writeSearchFile(t, f, "empty", "")
	name := filepath.Join(f.workspace, "src/gone")
	if err := os.Chmod(name, 0o750); err != nil {
		t.Fatal(err)
	}
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	req := restorePreview(base.BaselineID, "src/gone")
	preview := runRestore(t, f, req)
	if preview.Action != api.SandboxRestoreRecreate || preview.Applied || preview.Before != nil || !strings.Contains(preview.Patch, "--- /dev/null\n+++ b/src/gone") || !strings.Contains(preview.Patch, "+saved\n") {
		t.Fatalf("preview %+v", preview)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("preview created file: %v", err)
	}
	req.Restore.DryRun = false
	req.Restore.ExpectedSHA256 = preview.After.SHA256
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatalf("expected missing conflict: %v", r.err)
	}
	req.Restore.ExpectedSHA256 = ""
	req.Restore.ExpectedMissing = true
	got := runRestore(t, f, req)
	if !got.Applied || got.Before != nil || got.Action != api.SandboxRestoreRecreate || got.Patch != "" {
		t.Fatalf("restore %+v", got)
	}
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o750 {
		t.Fatalf("restored permissions %v %v", info, err)
	}
	assertEditedFile(t, name, "saved\n")
	writeSearchFile(t, f, "src/gone", "new work")
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatalf("recreated file %v", r.err)
	}
	assertEditedFile(t, name, "new work")
	if err := os.Remove(filepath.Join(f.workspace, "empty")); err != nil {
		t.Fatal(err)
	}
	req.Restore.Path = "empty"
	if got := runRestore(t, f, req); !got.Applied || got.After.Bytes != 0 {
		t.Fatalf("empty file %+v", got)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "empty"), "")
}

func TestSandboxWorkspaceRestoreRacingCreate(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "gone", "saved")
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	name := filepath.Join(f.workspace, "gone")
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	saved := f.srv.baseline.files["gone"]
	target, err := f.srv.openEditTarget("gone", saved.owner)
	if err != nil {
		t.Fatal(err)
	}
	defer target.close()
	// A program creates the file after inspection but before the rename.
	writeSearchFile(t, f, "gone", "independent")
	err = target.publish(t.Context(), &sandboxproto.Call{}, saved.text, 0o600, "")
	var ge *sandboxproto.GuestError
	if !errors.As(err, &ge) || ge.Code != sandboxproto.CodeFileConflict {
		t.Fatalf("publish conflict %v", err)
	}
	assertEditedFile(t, name, "independent")
	if page := compareWorkspace(t, f, trackingDiff(base.BaselineID, false)); page.TotalChanges != 1 {
		t.Fatalf("after conflict %+v", page)
	}
}

func TestSandboxWorkspaceRestoreGuards(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "app", "old")
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	name := filepath.Join(f.workspace, "app")
	if err := os.Chmod(name, 0o755); err != nil {
		t.Fatal(err)
	}
	req := restorePreview(base.BaselineID, "app")
	preview := runRestore(t, f, req)
	if preview.PatchOmitted != "permissions_only" || preview.Before.Mode != 0o755 {
		t.Fatalf("preview %+v", preview)
	}
	req.Restore.DryRun = false
	req.Restore.ExpectedSHA256 = preview.Before.SHA256
	conflict := func() {
		t.Helper()
		if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeFileConflict {
			t.Fatalf("expected conflict: %v", r.err)
		}
	}
	conflict()
	wrong := uint32(0o700)
	req.Restore.ExpectedMode = &wrong
	conflict()
	req.Restore.ExpectedMode = &preview.Before.Mode
	writeSearchFile(t, f, "app", "new")
	conflict()
	assertEditedFile(t, name, "new")
	writeSearchFile(t, f, "app", "old")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.handle(ctx, req, &sandboxproto.Call{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	f.srv.workspaceWrites.RLock()
	busy := f.call(t, req, nil, nil)
	f.srv.workspaceWrites.RUnlock()
	if busy.code() != sandboxproto.CodeFileConflict {
		t.Fatalf("concurrent upload: %v", busy.err)
	}
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatal("failed restore changed permissions")
	}
	if got := runRestore(t, f, req); !got.Applied || got.After.Mode != 0o600 {
		t.Fatalf("mode restore %+v", got)
	}
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("permissions not restored")
	}
}

func TestSandboxWorkspaceRestoreRefusals(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "src/file", "saved")
	writeSearchFile(t, f, "binary", "a\x00b")
	writeSearchFile(t, f, "large", strings.Repeat("a", api.SandboxWorkspaceMaxTextBytes+1))
	writeSearchFile(t, f, "hard", "saved")
	if err := os.Link(filepath.Join(f.workspace, "hard"), filepath.Join(f.workspace, "other")); err != nil {
		t.Fatal(err)
	}
	hashes := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{})
	check := func(req sandboxproto.Request, want string) {
		t.Helper()
		if r := f.call(t, req, nil, nil); r.code() != want {
			t.Fatalf("restore %s: %v, want %s", req.Restore.Path, r.err, want)
		}
	}
	check(restorePreview(hashes.BaselineID, "src/file"), sandboxproto.CodeUnsupported)
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	writeSearchFile(t, f, "new", "leave alone")
	check(restorePreview(hashes.BaselineID, "src/file"), sandboxproto.CodeNotFound)
	req := restorePreview(base.BaselineID, "src/file")
	req.WorkspaceSession = "sbx-other"
	check(req, sandboxproto.CodeNotFound)
	check(restorePreview(base.BaselineID, "new"), sandboxproto.CodeNotFound)
	assertEditedFile(t, filepath.Join(f.workspace, "new"), "leave alone")
	for _, name := range []string{"binary", "large", "hard"} {
		check(restorePreview(base.BaselineID, name), sandboxproto.CodeUnsupported)
	}
	req = restorePreview(base.BaselineID, "src/file")
	name := filepath.Join(f.workspace, "src/file")
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../new", name); err != nil {
		t.Fatal(err)
	}
	check(req, sandboxproto.CodeOutsideWorkspace)
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(f.workspace, "new"), name); err != nil {
		t.Fatal(err)
	}
	check(req, sandboxproto.CodeUnsupported)
	if err := os.Rename(filepath.Join(f.workspace, "src"), filepath.Join(f.workspace, "moved")); err != nil {
		t.Fatal(err)
	}
	req.Restore.DryRun = false
	req.Restore.ExpectedMissing = true
	check(req, sandboxproto.CodeNotFound)
	if err := os.Symlink("moved", filepath.Join(f.workspace, "src")); err != nil {
		t.Fatal(err)
	}
	check(req, sandboxproto.CodeOutsideWorkspace)
	assertEditedFile(t, filepath.Join(f.workspace, "new"), "leave alone")
}

func TestSandboxWorkspaceRestorePreviewBounds(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "file", strings.Repeat("<", api.SandboxWorkspaceMaxTextBytes))
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	req := restorePreview(base.BaselineID, "file")
	for reason, text := range map[string]string{"binary": "\x00", "patch_too_large": "changed", "file_too_large": strings.Repeat("x", api.SandboxWorkspaceMaxTextBytes+1)} {
		writeSearchFile(t, f, "file", text)
		preview := runRestore(t, f, req)
		if preview.Patch != "" || preview.PatchOmitted != reason || preview.Before == nil {
			t.Fatalf("omission %s, want %s", preview.PatchOmitted, reason)
		}
		assertEditedFile(t, filepath.Join(f.workspace, "file"), text)
	}
}
