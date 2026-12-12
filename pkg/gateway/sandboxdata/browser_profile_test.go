// adr: 20261128180713 §2 — browser-profile:save has the session's node
// save its browser profile and answers the saved archive, keeping the
// refusal the node or agentd raised.
package sandboxdata_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
)

func (f *fakeVmmd) SaveSandboxBrowserProfile(_ context.Context, req *vmmdpb.SaveSandboxBrowserProfileRequest) (*vmmdpb.SaveSandboxBrowserProfileResponse, error) {
	f.mu.Lock()
	f.profileSaves = append(f.profileSaves, req)
	err := f.profileErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &vmmdpb.SaveSandboxBrowserProfileResponse{Bytes: 2048, Sha256: "cd"}, nil
}

func TestBrowserProfileSaveAnswersTheSavedArchive(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/browser-profile:save", f.token(t, placed()), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rec.Code, rec.Body)
	}
	var got api.SaveSandboxBrowserProfileResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Bytes != 2048 || got.SHA256 != "cd" {
		t.Fatalf("save answer %+v, %v", got, err)
	}
	if p := f.vmmd.profileSaves[0]; p.GetInstance() != "vm-1" || p.GetSandboxId() != "sbx-1" {
		t.Fatalf("vmmd request %+v", p)
	}
}

func TestBrowserProfileSaveKeepsTheRefusal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"read_only", grpcerr.ToStatus(api.ErrValidation("the session holds no browser profile read_write")), http.StatusBadRequest, api.CodeValidation},
		{"quota", grpcerr.ToStatus(api.ErrAgentLimit(api.PlanPro, "SandboxSnapshotBytesPerAccount", 10, 12)), http.StatusForbidden, api.CodeAgentLimit},
		{"not sealed", grpcerr.ToStatus(api.NewProblem(409, api.CodeBrowserProfileUnavailable, "x", "y")), http.StatusServiceUnavailable, api.CodeBrowserProfileUnavailable},
		{"session gone", status.Error(codes.NotFound, "gone"), http.StatusNotFound, api.CodeSandboxNotFound},
	} {
		f := newFixture(t)
		f.vmmd.profileErr = tc.err
		rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/browser-profile:save", f.token(t, placed()), nil)
		if rec.Code != tc.status || problemCode(t, rec) != tc.code {
			t.Errorf("%s: save = %d %s, want %d %s", tc.name, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
}
