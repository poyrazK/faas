package sandboxproto_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestWorkspaceTrackingProtocol(t *testing.T) {
	base := sandboxproto.Request{Op: sandboxproto.OpWorkspaceBaseline, WorkspaceSession: "sbx-1", Baseline: &api.SandboxWorkspaceBaselineRequest{Path: "src", ExcludeDirs: []string{"vendor"}, RetainText: true}}
	diff := sandboxproto.Request{Op: sandboxproto.OpWorkspaceDiff, WorkspaceSession: "sbx-1", Diff: &api.SandboxWorkspaceDiffRequest{BaselineID: "9d675956-652c-42a0-b46a-5e2ced256fab", After: "src/main.go", Limit: 1, IncludePatches: true}}
	for _, req := range []sandboxproto.Request{base, diff} {
		if err := req.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(req sandboxproto.Request) {
		t.Helper()
		if !errors.Is(req.Validate(), sandboxproto.ErrInvalidRequest) {
			t.Fatalf("accepted %+v", req)
		}
	}
	for _, req := range []sandboxproto.Request{
		{Op: base.Op, WorkspaceSession: "sbx-1"}, {Op: diff.Op, WorkspaceSession: "sbx-1"},
		{Op: base.Op, Baseline: base.Baseline}, {Op: diff.Op, Diff: diff.Diff, WorkspaceSession: "../x"},
		{Op: base.Op, WorkspaceSession: "sbx-1", Baseline: base.Baseline, Diff: diff.Diff},
		{Op: diff.Op, WorkspaceSession: "sbx-1", Diff: diff.Diff, Path: "x"},
		{Op: sandboxproto.OpFileList, WorkspaceSession: "sbx-1"},
		{Op: sandboxproto.OpFileList, Baseline: base.Baseline},
		{Op: sandboxproto.OpFileList, Diff: diff.Diff},
	} {
		reject(req)
	}
	for _, name := range []string{"", ".", "..", "a/b", "bad\x00", "*", "a?", "\\", strings.Repeat("a", 256)} {
		base.Baseline.ExcludeDirs = []string{name}
		reject(base)
	}
	base.Baseline.ExcludeDirs = make([]string, 33)
	reject(base)
	base.Baseline.ExcludeDirs = nil
	base.Baseline.Path = "a\x00"
	reject(base)
	for _, after := range []string{"/a", ".", "../x", "x/../file", "a\x00b"} {
		diff.Diff.After = after
		reject(diff)
	}
	diff.Diff.After = ""
	for _, n := range []int{-1, 101} {
		diff.Diff.Limit = n
		reject(diff)
	}
	diff.Diff.Limit = 0
	diff.Diff.BaselineID = "not-an-id"
	reject(diff)
}
