package apihostingreceipt

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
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
