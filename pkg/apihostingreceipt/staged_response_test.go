package apihostingreceipt

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/previewaccess"
)

func TestStagedResponseRequiresExactCandidate(t *testing.T) {
	const deploymentID = "11111111-1111-4111-8111-111111111111"
	const predecessorID = "22222222-2222-4222-8222-222222222222"
	d := api.DeploymentResponse{ID: deploymentID, AppID: "app", Status: "live",
		StageState: []byte(`{"staged_response_path":"/healthz","staged_predecessor_deployment_id":"` + predecessorID + `"}`)}
	receipt := Receipt{SchemaVersion: SchemaVersion, AppID: d.AppID, DeploymentID: deploymentID,
		Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: SmokeResult{DeploymentID: deploymentID, Path: "/healthz", Status: SmokeVerified,
			Verification: VerificationHTTPHealth, Authentication: AuthenticationPlatformChallenge, StatusCode: http.StatusOK}}
	for _, tc := range []struct {
		name, status, smokeID string
		httpStatus            int
		want                  string
	}{
		{"exact success", SmokeVerified, deploymentID, http.StatusOK, "verified"},
		{"exact failure", SmokeFailed, deploymentID, http.StatusServiceUnavailable, "failed"},
		{"another deployment", SmokeVerified, predecessorID, http.StatusOK, "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt.Smoke.Status, receipt.Smoke.DeploymentID, receipt.Smoke.StatusCode = tc.status, tc.smokeID, tc.httpStatus
			var err error
			d.APIHostingReceipt, err = Encode(receipt)
			if err != nil {
				t.Fatal(err)
			}
			result := StagedDeploymentResponse(d)
			if result == nil || result.Status != tc.want || result.PredecessorDeploymentID != predecessorID {
				t.Fatalf("stage evidence = %+v, want %s for predecessor %s", result, tc.want, predecessorID)
			}
			if tc.smokeID != deploymentID && result.HTTPStatus != 0 {
				t.Fatalf("response from a different deployment was retained: %+v", result)
			}
		})
	}
}

func TestStagedBrowserCheckStatusTracksGrantExpiry(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name  string
		check *api.PreviewBrowserCheck
		want  string
	}{
		{"before first run", nil, "pending"},
		{"within access window", &api.PreviewBrowserCheck{Outcome: api.PreviewBrowserCheckRunning, UpdatedAt: now.Add(-time.Minute)}, api.PreviewBrowserCheckRunning},
		{"access window elapsed", &api.PreviewBrowserCheck{Outcome: api.PreviewBrowserCheckRunning, UpdatedAt: now.Add(-previewaccess.BrowserCheckGrantTTL - time.Minute)}, StagedBrowserCheckExpired},
		{"saved passing receipt", &api.PreviewBrowserCheck{Outcome: api.PreviewBrowserCheckPassed, UpdatedAt: now.Add(-time.Hour)}, api.PreviewBrowserCheckPassed},
		{"unknown legacy timestamp", &api.PreviewBrowserCheck{Outcome: api.PreviewBrowserCheckRunning}, api.PreviewBrowserCheckRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const runURL = "https://github.com/octo/fastapi/actions/runs/10"
			staged := StagedResponse{BrowserCheckRequired: true, BrowserCheck: tc.check, BrowserRunURL: runURL}
			if status := staged.BrowserCheckStatus(); status != tc.want {
				t.Fatalf("browser status = %q, want %q", status, tc.want)
			}
			if tc.want == StagedBrowserCheckExpired {
				if detail := staged.BrowserCheckDetail(); !strings.Contains(detail, "Rerun the GitHub Actions job") || !strings.Contains(detail, runURL) {
					t.Fatalf("expired browser detail omitted recovery guidance: %q", detail)
				}
				if tc.check.Outcome != api.PreviewBrowserCheckRunning {
					t.Fatal("expiry observation altered the saved browser receipt")
				}
			}
		})
	}
}
