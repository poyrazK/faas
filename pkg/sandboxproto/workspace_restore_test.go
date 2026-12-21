package sandboxproto_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxWorkspaceRestoreProtocol(t *testing.T) {
	op := sandboxproto.OpWorkspaceRestore
	id := "068727d5-76ba-4e96-a14a-748b9dc4e97a"
	hash := strings.Repeat("aB", 32)
	request := func(body api.SandboxWorkspaceRestoreRequest) sandboxproto.Request {
		return sandboxproto.Request{Op: op, WorkspaceSession: "sbx-1", Restore: &body}
	}
	mode, bad := uint32(0), uint32(0o4755)
	for _, body := range []api.SandboxWorkspaceRestoreRequest{
		{BaselineID: id, Path: "src/app.go", DryRun: true},
		{BaselineID: id, Path: "gone", ExpectedMissing: true},
		{BaselineID: id, Path: "app", ExpectedSHA256: hash, ExpectedMode: &mode},
	} {
		if err := request(body).Validate(); err != nil {
			t.Fatal(err)
		}
	}
	preview := api.SandboxWorkspaceRestoreRequest{BaselineID: id, Path: "file", DryRun: true}
	reject := func(req sandboxproto.Request) {
		t.Helper()
		if !errors.Is(req.Validate(), sandboxproto.ErrInvalidRequest) {
			t.Fatalf("accepted %+v", req)
		}
	}
	for _, req := range []sandboxproto.Request{
		{Op: op, WorkspaceSession: "sbx-1"}, {Op: op, Restore: &preview}, {Op: op, WorkspaceSession: "sbx-1", Restore: &preview, Path: "file"},
		{Op: op, WorkspaceSession: "sbx-1", Restore: &preview, Baseline: &api.SandboxWorkspaceBaselineRequest{}},
		{Op: sandboxproto.OpFileRead, Restore: &preview, Path: "file"},
	} {
		reject(req)
	}
	for _, body := range []api.SandboxWorkspaceRestoreRequest{
		{Path: "file", DryRun: true}, {BaselineID: id, Path: "file"},
		{BaselineID: id, Path: "file", ExpectedSHA256: "bad", DryRun: true},
		{BaselineID: id, Path: "file", ExpectedSHA256: hash, ExpectedMissing: true},
		{BaselineID: id, Path: "file", ExpectedMode: &mode, ExpectedMissing: true},
		{BaselineID: id, Path: "file", ExpectedMode: &bad, ExpectedSHA256: hash},
	} {
		reject(request(body))
	}
	for _, p := range []string{"", ".", "../x", "x/../y", "/workspace/x", "a\x00b", "a//b", strings.Repeat("a", 4097)} {
		preview.Path = p
		reject(request(preview))
	}
}
