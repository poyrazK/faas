package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func trackingBase(req api.SandboxWorkspaceBaselineRequest) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpWorkspaceBaseline, WorkspaceSession: "sbx-1", Baseline: &req}
}

func trackingDiff(id string, patches bool) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpWorkspaceDiff, WorkspaceSession: "sbx-1", Diff: &api.SandboxWorkspaceDiffRequest{BaselineID: id, IncludePatches: patches}}
}

func captureWorkspace(t *testing.T, f *sandboxFixture, req api.SandboxWorkspaceBaselineRequest) api.SandboxWorkspaceBaseline {
	t.Helper()
	var out api.SandboxWorkspaceBaseline
	f.call(t, trackingBase(req), nil, nil).decode(t, &out)
	if out.BaselineID == "" {
		t.Fatal("missing baseline id")
	}
	return out
}

func compareWorkspace(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxWorkspaceDiff {
	t.Helper()
	r := f.call(t, req, nil, nil)
	var out api.SandboxWorkspaceDiff
	r.decode(t, &out)
	if len(r.raw) > api.SandboxWorkspaceMaxResponseBytes || out.BaselineID != req.Diff.BaselineID || out.Added == nil || out.Modified == nil || out.Deleted == nil {
		t.Fatalf("invalid diff page (%d bytes)", len(r.raw))
	}
	return out
}

func TestSandboxWorkspaceTracking(t *testing.T) {
	f := newSandboxFixture(t)
	for path, content := range map[string]string{"src/app": "old\n", "src/gone": "deleted\n", "src/exec": "run", "src/unchanged": "same", "src/bin": "x\x00", "out": "outside", "src/.git/config": "secret", "src/nested/node_modules/file": "big", "src/nested/vendor/file": "ignored"} {
		writeSearchFile(t, f, path, content)
	}
	if err := os.Symlink("app", filepath.Join(f.workspace, "src/alias")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.workspace, "src/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{Path: "src", ExcludeDirs: []string{"vendor"}, RetainText: true})
	if base.Path != "src" || base.Files != 5 || base.RetainedFiles != 4 || base.Bytes != 21 || base.RetainedBytes != 19 {
		t.Fatalf("baseline %+v", base)
	}
	req := trackingDiff(base.BaselineID, true)
	if page := compareWorkspace(t, f, req); page.TotalChanges != 0 || len(page.Details) > 0 {
		t.Fatalf("fresh baseline %+v", page)
	}
	// Exercise the real atomic edit alongside independent filesystem writes.
	if r := f.call(t, fileEditRequest("src/app", "old", "new"), nil, nil); r.err != nil {
		t.Fatal(r.err)
	}
	writeSearchFile(t, f, "src/bin", "z\x00")
	writeSearchFile(t, f, "src/.created", "created\n")
	if err := os.Remove(filepath.Join(f.workspace, "src/gone")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(f.workspace, "src/exec"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"out", "src/.git/config", "src/nested/node_modules/file", "src/nested/vendor/file"} {
		writeSearchFile(t, f, name, "ignored change")
	}
	for range 2 {
		page := compareWorkspace(t, f, req)
		if page.TotalChanges != 5 || page.NextAfter != "" || !slices.Equal(page.Added, []string{"src/.created"}) || !slices.Equal(page.Modified, []string{"src/app", "src/bin", "src/exec"}) || !slices.Equal(page.Deleted, []string{"src/gone"}) || len(page.Details) != 5 {
			t.Fatalf("comparison %+v", page)
		}
		add, edit, binary, mode, del := page.Details[0], page.Details[1], page.Details[2], page.Details[3], page.Details[4]
		if add.Before != nil || !strings.Contains(add.Patch, "--- /dev/null\n+++ b/src/.created\n") || !strings.Contains(add.Patch, "+created\n") ||
			del.After != nil || !strings.Contains(del.Patch, "+++ /dev/null") || !strings.Contains(del.Patch, "-deleted\n") {
			t.Fatalf("add %+v delete %+v", add, del)
		}
		if edit.Before.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("old\n"))) || edit.After.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("new\n"))) || !strings.Contains(edit.Patch, "-old\n+new\n") {
			t.Fatalf("edited %+v", edit)
		}
		if binary.PatchOmitted != "binary" || binary.Patch != "" || mode.PatchOmitted != "permissions_only" || mode.After.Mode != 0o755 || mode.Before.Mode == mode.After.Mode {
			t.Fatalf("binary %+v permissions %+v", binary, mode)
		}
	}
	req.Diff.IncludePatches = false
	req.Diff.Limit = 2
	for _, want := range []string{"src/app", "src/exec", ""} {
		page := compareWorkspace(t, f, req)
		if page.TotalChanges != 5 || page.NextAfter != want || len(page.Details) > 0 {
			t.Fatalf("page %+v", page)
		}
		req.Diff.After = page.NextAfter
	}
}

func TestSandboxWorkspaceTrackingLifetime(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "note", "sensitive")
	writeSearchFile(t, f, ".runtime/key", "excluded")
	f.srv.workspaceArchiveExclude = ".runtime"
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{})
	if base.Path != "." || base.Files != 1 || base.RetainedBytes != 0 || base.RetainedFiles != 0 || f.srv.baseline.files["note"].text != nil {
		t.Fatalf("default retention %+v", base)
	}
	if r := f.call(t, trackingDiff(base.BaselineID, true), nil, nil); r.code() != sandboxproto.CodeInvalidRequest {
		t.Fatalf("unexpected patch result %v", r.err)
	}
	req := trackingDiff(base.BaselineID, false)
	req.WorkspaceSession = "sbx-other"
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatalf("cross-session read %v", r.err)
	}
	req.WorkspaceSession = "sbx-1"
	writeSearchFile(t, f, "note", "different")
	if err := os.Symlink("..", filepath.Join(f.workspace, "link")); err != nil {
		t.Fatal(err)
	}
	for path, code := range map[string]string{"../outside": sandboxproto.CodeOutsideWorkspace, "link": sandboxproto.CodeOutsideWorkspace, ".runtime": sandboxproto.CodeOutsideWorkspace, "missing": sandboxproto.CodeNotFound, ".git": sandboxproto.CodeInvalidRequest} {
		r := f.call(t, trackingBase(api.SandboxWorkspaceBaselineRequest{Path: path}), nil, nil)
		if r.code() != code {
			t.Errorf("baseline %q: %v, want %s", path, r.err, code)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.handle(ctx, trackingBase(api.SandboxWorkspaceBaselineRequest{}), &sandboxproto.Call{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	f.srv.workspaceWrites.RLock()
	r := f.call(t, req, nil, nil)
	f.srv.workspaceWrites.RUnlock()
	if r.code() != sandboxproto.CodeFileConflict {
		t.Fatalf("concurrent mutation: %v", r.err)
	}
	if page := compareWorkspace(t, f, req); page.TotalChanges != 1 {
		t.Fatalf("failed scan replaced baseline: %+v", page)
	}
	next := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeNotFound {
		t.Fatalf("replaced id: %v", r.err)
	}
	f.srv.forked("sbx-1")
	if r := f.call(t, trackingDiff(next.BaselineID, true), nil, nil); r.code() != sandboxproto.CodeNotFound || f.srv.baseline != nil {
		t.Fatalf("fork kept baseline: %v", r.err)
	}
}

func TestSandboxWorkspaceTrackingLimits(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "small", "original")
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	writeSearchFile(t, f, "large", "")
	large := filepath.Join(f.workspace, "large")
	if err := os.Truncate(large, api.SandboxWorkspaceMaxScanBytes); err != nil {
		t.Fatal(err)
	}
	for _, req := range []sandboxproto.Request{trackingBase(api.SandboxWorkspaceBaselineRequest{}), trackingDiff(base.BaselineID, false)} {
		if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeTooLarge {
			t.Fatalf("partial tree accepted: %v", r.err)
		}
	}
	if err := os.Remove(large); err != nil {
		t.Fatal(err)
	}
	if page := compareWorkspace(t, f, trackingDiff(base.BaselineID, false)); page.TotalChanges != 0 {
		t.Fatal("failed scan lost original baseline")
	}
	deep := strings.Repeat("level/", api.SandboxWorkspaceMaxDepth)
	writeSearchFile(t, f, deep+"name", "x")
	if r := f.call(t, trackingDiff(base.BaselineID, false), nil, nil); r.code() != sandboxproto.CodeTooLarge {
		t.Fatalf("too deep: %v", r.err)
	}
}

func TestSandboxWorkspaceTrackingPatchBudgets(t *testing.T) {
	f := newSandboxFixture(t)
	text := strings.Repeat("a", api.SandboxWorkspaceMaxTextBytes)
	count := api.SandboxWorkspaceMaxRetainedBytes / len(text)
	for i := 0; i <= count; i++ {
		writeSearchFile(t, f, fmt.Sprintf("%03d", i), text)
	}
	writeSearchFile(t, f, "large", text+"x")
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	if base.RetainedFiles != count || base.RetainedBytes != api.SandboxWorkspaceMaxRetainedBytes {
		t.Fatalf("retention %+v", base)
	}
	for i := 0; i < 3; i++ {
		writeSearchFile(t, f, fmt.Sprintf("%03d", i), strings.Repeat("b", len(text)))
	}
	writeSearchFile(t, f, "003", strings.Repeat("<", len(text)))
	writeSearchFile(t, f, fmt.Sprintf("%03d", count), text[:len(text)-1])
	writeSearchFile(t, f, "large", text+"y")
	req := trackingDiff(base.BaselineID, true)
	var names []string
	omitted := map[string]string{}
	for {
		page := compareWorkspace(t, f, req)
		if page.TotalChanges != 6 || len(page.Details) == 0 {
			t.Fatalf("page returned %d of %d", len(page.Details), page.TotalChanges)
		}
		for _, d := range page.Details {
			names = append(names, d.Path)
			if d.PatchOmitted != "" {
				omitted[d.Path] = d.PatchOmitted
			} else if !strings.Contains(d.Patch, "-"+text+"\n\\ No newline at end of file") {
				t.Fatal("patch was split")
			}
		}
		if page.NextAfter == "" {
			break
		}
		if page.NextAfter <= req.Diff.After || len(names) > 6 {
			t.Fatal("cursor did not advance")
		}
		req.Diff.After = page.NextAfter
	}
	excess := fmt.Sprintf("%03d", count)
	if !slices.Equal(names, []string{"000", "001", "002", "003", excess, "large"}) || len(omitted) != 3 || omitted["003"] != "patch_too_large" || omitted[excess] != "text_budget" || omitted["large"] != "file_too_large" {
		t.Fatalf("paths %v omissions %v", names, omitted)
	}
}
