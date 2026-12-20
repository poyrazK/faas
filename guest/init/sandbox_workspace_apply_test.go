package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func workspaceEditRequest(name, before, old, replacement string) api.SandboxFileEditRequest {
	return api.SandboxFileEditRequest{Path: name, OldText: old, NewText: &replacement, ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(before)))}
}

func batchRequest(edits ...api.SandboxFileEditRequest) sandboxproto.Request {
	return sandboxproto.Request{Op: sandboxproto.OpWorkspaceApply, WorkspaceSession: "sbx-1", Apply: &api.SandboxWorkspaceApplyRequest{Edits: edits}}
}

func callBatch(t *testing.T, f *sandboxFixture, req sandboxproto.Request) api.SandboxWorkspaceApplyResult {
	t.Helper()
	r := f.call(t, req, nil, nil)
	out, err := api.DecodeSandboxWorkspaceApply(r.raw, *req.Apply)
	if r.err != nil || err != nil || (!req.Apply.DryRun && strings.Contains(string(r.raw), "private")) {
		t.Fatalf("unexpected receipt %.1200s %v %v", r.raw, r.err, err)
	}
	return out
}

func TestSandboxWorkspaceApplyPreviewWriteReplay(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "src/a", "private old\r\n")
	writeSearchFile(t, f, "src/b", "xx")
	a := filepath.Join(f.workspace, "src/a")
	b := filepath.Join(f.workspace, "src/b")
	if err := os.Chmod(a, 0751); err != nil {
		t.Fatal(err)
	}
	base := captureWorkspace(t, f, api.SandboxWorkspaceBaselineRequest{RetainText: true})
	req := batchRequest(workspaceEditRequest("src/a", "private old\r\n", "old", "new"), workspaceEditRequest("src/b", "xx", "x", ""))
	req.Apply.Edits[1].ExpectedMatches = 2
	for i := range req.Apply.Edits {
		req.Apply.Edits[i].ExpectedSHA256 = ""
	}
	req.Apply.DryRun = true
	out := callBatch(t, f, req)
	if out.State != "preview" || !strings.Contains(out.Items[0].Patch, "+private new") || !strings.Contains(out.Items[1].Patch, "-xx") {
		t.Fatal(out)
	}
	assertEditedFile(t, a, "private old\r\n")
	assertEditedFile(t, b, "xx")
	for i, item := range out.Items {
		req.Apply.Edits[i].ExpectedSHA256 = item.BeforeSHA256
	}
	req.Apply.DryRun = false
	req.Apply.IdempotencyKey = "private-key"
	written := callBatch(t, f, req)
	if written.State != "applied" || written.Items[0].AfterSHA256 != out.Items[0].AfterSHA256 || written.Replayed {
		t.Fatal(written)
	}
	assertEditedFile(t, a, "private new\r\n")
	assertEditedFile(t, b, "")
	if info, err := os.Stat(a); err != nil || info.Mode().Perm() != 0751 {
		t.Fatal(info, err)
	}
	if diff := compareWorkspace(t, f, trackingDiff(base.BaselineID, true)); diff.TotalChanges != 2 {
		t.Fatal(diff)
	}
	writeSearchFile(t, f, "src/a", "another writer")
	again := callBatch(t, f, req)
	if !again.Replayed || again.State != "applied" {
		t.Fatal(again)
	}
	assertEditedFile(t, a, "another writer")
	req.Apply.Edits[0].OldText = "different"
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeFileConflict {
		t.Fatal(r.err)
	}
	req.Apply.Edits[0].OldText = "old"
	req.WorkspaceSession = "sbx-2"
	if got := callBatch(t, f, req); got.State != "rejected" || got.Replayed {
		t.Fatal(got)
	}
	f.srv.forked("sbx-1")
	if len(f.srv.applyReceipts) != 0 {
		t.Fatal("inherited apply keys")
	}
}

func TestSandboxWorkspaceApplyAllGuardsBeforeWrites(t *testing.T) {
	f := newSandboxFixture(t)
	for name, text := range map[string]string{"ok": "old", "changed": "new", "repeated": "old old", "binary": "old\x00"} {
		writeSearchFile(t, f, name, text)
	}
	if err := os.Symlink("ok", filepath.Join(f.workspace, "link")); err != nil {
		t.Fatal(err)
	}
	req := batchRequest()
	for _, name := range []string{"ok", "changed", "repeated", "binary", "link", "missing"} {
		before := "old"
		if name == "repeated" {
			before = "old old"
		}
		req.Apply.Edits = append(req.Apply.Edits, workspaceEditRequest(name, before, "old", "replacement"))
	}
	name := filepath.Join(f.workspace, "ok")
	original, _ := os.Stat(name)
	out := callBatch(t, f, req)
	if out.State != "rejected" || out.Items[0].State != "skipped" {
		t.Fatal(out)
	}
	for i, want := range []string{"", "sha256_mismatch", "match_conflict", "unsupported", "unsupported", "not_found"} {
		if out.Items[i].Reason != want {
			t.Fatal(i, out)
		}
	}
	if info, err := os.Stat(name); err != nil || !os.SameFile(info, original) {
		t.Fatal("preflight touched a file")
	}
	assertEditedFile(t, name, "old")
	req.Apply.DryRun = true
	if got := callBatch(t, f, req); got.State != "rejected" || got.Items[0].Patch == "" {
		t.Fatal(got)
	}
	f.srv.workspaceWrites.RLock()
	result := f.call(t, req, nil, nil)
	f.srv.workspaceWrites.RUnlock()
	if result.code() != sandboxproto.CodeFileConflict {
		t.Fatal(result.err)
	}
}

func TestSandboxWorkspaceApplyRollback(t *testing.T) {
	for _, scenario := range []string{"changed", "staging", "external"} {
		t.Run(scenario, func(t *testing.T) {
			f := newSandboxFixture(t)
			req := batchRequest()
			for _, name := range []string{"a", "b", "c", "d"} {
				writeSearchFile(t, f, name, "old")
				req.Apply.Edits = append(req.Apply.Edits, workspaceEditRequest(name, "old", "old", "new"))
			}
			b := newWorkspaceBatch(len(req.Apply.Edits))
			defer b.close()
			if err := b.prepare(t.Context(), &sandboxproto.Call{}, f.srv, *req.Apply); err != nil || b.out.State != "prepared" {
				t.Fatal(err, b.out)
			}
			switch scenario {
			case "changed":
				writeSearchFile(t, f, "c", "changed")
				b.publish()
			case "staging":
				writeSearchFile(t, f, b.files[2].next.name, "bad")
				b.publish()
			case "external":
				// Model a second writer after the first two renames but
				// before a failure publishing the third file.
				for i := 0; i < 2; i++ {
					if reason := b.files[i].replace(false); reason != "" {
						t.Fatal(reason)
					}
					b.out.Items[i].SandboxFileEditResult = b.files[i].result
				}
				writeSearchFile(t, f, "b", "third party")
				b.fail(2, "changed")
				b.rollback(2)
			}
			raw, _ := json.Marshal(b.out)
			if _, err := api.DecodeSandboxWorkspaceApply(raw, *req.Apply); err != nil {
				t.Fatal(b.out, err)
			}
			if b.out.Items[0].State != "rolled_back" || b.out.Items[2].State != "failed" || b.out.Items[3].State != "skipped" {
				t.Fatal(b.out)
			}
			wantB, wantC := "old", "old"
			if scenario == "external" {
				wantB = "third party"
				if b.out.State != "partial" || b.out.Items[1].Reason != "rollback_conflict" {
					t.Fatal(b.out)
				}
			} else if b.out.State != "rolled_back" {
				t.Fatal(b.out)
			}
			if scenario == "changed" {
				wantC = "changed"
			}
			b.close()
			for name, want := range map[string]string{"a": "old", "b": wantB, "c": wantC, "d": "old"} {
				assertEditedFile(t, filepath.Join(f.workspace, name), want)
			}
		})
	}
}

func TestSandboxWorkspaceApplyLimitsAndCancel(t *testing.T) {
	f := newSandboxFixture(t)
	req := batchRequest()
	req.Apply.DryRun = true
	line := strings.Repeat("<", 15000)
	for i := 0; i < api.SandboxWorkspaceApplyMaxFiles; i++ {
		name := fmt.Sprintf("f%d", i)
		value := line
		if i == 0 {
			value = strings.Repeat("z", api.SandboxWorkspaceMaxTextBytes+1)
		}
		writeSearchFile(t, f, name, value+"old")
		req.Apply.Edits = append(req.Apply.Edits, workspaceEditRequest(name, value+"old", "old", "new"))
	}
	if out := callBatch(t, f, req); out.State != "preview" || out.Items[0].PatchOmitted != "file_too_large" || out.Items[1].PatchOmitted != "patch_too_large" {
		t.Fatal("preview not bounded", out.State)
	}
	req.Apply.DryRun = false
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.srv.runWorkspaceBatch(ctx, req, &sandboxproto.Call{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "f1"), line+"old")
	req = batchRequest()
	large := strings.Repeat("x", api.SandboxFileEditMaxBytes-3) + "old"
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("large%d", i)
		writeSearchFile(t, f, name, large)
		req.Apply.Edits = append(req.Apply.Edits, workspaceEditRequest(name, large, "old", "new"))
	}
	if out := callBatch(t, f, req); out.State != "rejected" || out.Items[4].Reason != "too_large" {
		t.Fatal(out)
	}
}

func TestSandboxWorkspaceApplyMovedParent(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "src/file", "old")
	req := batchRequest(workspaceEditRequest("src/file", "old", "old", "new"))
	b := newWorkspaceBatch(len(req.Apply.Edits))
	defer b.close()
	if err := b.prepare(t.Context(), &sandboxproto.Call{}, f.srv, *req.Apply); err != nil || b.out.State != "prepared" {
		t.Fatal(err, b.out)
	}
	src, old := filepath.Join(f.workspace, "src"), filepath.Join(f.workspace, "moved")
	if err := os.Rename(src, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(old, "file"), filepath.Join(src, "file")); err != nil {
		t.Fatal(err)
	}
	b.publish()
	if b.out.State != "rejected" || b.out.Items[0].Reason != "changed" {
		t.Fatal(b.out)
	}
	b.close()
	assertEditedFile(t, filepath.Join(src, "file"), "old")
	if entries, err := os.ReadDir(old); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestSandboxWorkspaceApplyConcurrentReplay(t *testing.T) {
	f := newSandboxFixture(t)
	writeSearchFile(t, f, "file", "old")
	req := batchRequest(workspaceEditRequest("file", "old", "old", "new"))
	req.Apply.IdempotencyKey = "once"
	type result struct {
		out any
		err error
	}
	results := make(chan result, 8)
	start := make(chan struct{})
	for range 8 {
		go func() {
			<-start
			out, err := f.srv.handle(t.Context(), req, &sandboxproto.Call{})
			results <- result{out, err}
		}()
	}
	close(start)
	writes := 0
	for range 8 {
		got := <-results
		if got.err != nil {
			var gerr *sandboxproto.GuestError
			if !errors.As(got.err, &gerr) || gerr.Code != sandboxproto.CodeFileConflict {
				t.Fatal(got.err)
			}
			continue
		}
		out := got.out.(api.SandboxWorkspaceApplyResult)
		if out.State != "applied" {
			t.Fatal(out)
		}
		if !out.Replayed {
			writes++
		}
	}
	if writes != 1 || !callBatch(t, f, req).Replayed {
		t.Fatal(writes)
	}
	assertEditedFile(t, filepath.Join(f.workspace, "file"), "new")
}
