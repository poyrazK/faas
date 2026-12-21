package api_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFirstGitPreviewResponseEvidence(t *testing.T) {
	saved := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	later := saved.Add(2 * time.Hour)
	same := saved.Add(time.Second)
	proof := func(status int) *api.PreviewVerificationResponse {
		return &api.PreviewVerificationResponse{DeploymentID: "dep", CheckedPath: "/ready", HTTPStatus: status, Verified: status < 300, CheckedAt: saved}
	}
	check := func(status int) *api.DeploymentResponseCheckResult {
		return &api.DeploymentResponseCheckResult{DeploymentID: "dep", HTTPStatus: status}
	}
	for _, tc := range []struct {
		name string
		row  api.FirstGitPreview
		want []string
	}{
		{"nothing", api.FirstGitPreview{}, nil},
		{"saved_only", api.FirstGitPreview{Proof: proof(200)},
			[]string{"Verified at 2026-12-20T10:00:00Z: GET /ready returned HTTP 200 from deployment dep"}},
		{"failed_proof", api.FirstGitPreview{Proof: proof(500)},
			[]string{"Checked at 2026-12-20T10:00:00Z: GET /ready returned HTTP 500 from deployment dep"}},
		{"fresh_only", api.FirstGitPreview{CheckPath: "/ready", Verification: check(500), VerificationCheckedAt: &later},
			[]string{"Last checked at 2026-12-20T12:00:00Z: GET /ready returned HTTP 500 from deployment dep"}},
		{"fresh_without_time", api.FirstGitPreview{CheckPath: "/ready", Verification: check(204)},
			[]string{"Last checked: GET /ready returned HTTP 204 from deployment dep"}},
		{"saved_then_failing", api.FirstGitPreview{CheckPath: "/ready", Proof: proof(200), Verification: check(500), VerificationCheckedAt: &later},
			[]string{"Verified at 2026-12-20T10:00:00Z: GET /ready returned HTTP 200 from deployment dep",
				"Last checked at 2026-12-20T12:00:00Z: GET /ready returned HTTP 500 from deployment dep"}},
		{"saved_then_passing_later", api.FirstGitPreview{CheckPath: "/ready", Proof: proof(200), Verification: check(200), VerificationCheckedAt: &later},
			[]string{"Verified at 2026-12-20T10:00:00Z: GET /ready returned HTTP 200 from deployment dep",
				"Last checked at 2026-12-20T12:00:00Z: GET /ready returned HTTP 200 from deployment dep"}},
		{"proof_from_this_probe", api.FirstGitPreview{CheckPath: "/ready", Proof: proof(200), Verification: check(200), VerificationCheckedAt: &same},
			[]string{"Verified at 2026-12-20T10:00:00Z: GET /ready returned HTTP 200 from deployment dep"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.row.ResponseEvidence(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ResponseEvidence() = %q, want %q", got, tc.want)
			}
		})
	}
}
