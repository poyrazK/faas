package previewregression

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

func TestAnalyzeRequiresComparableConsecutiveRevisions(t *testing.T) {
	preview := api.AppResponse{ID: "preview-app", Slug: "pr-42-shop", PreviewOfSlug: "shop", PreviewPRNumber: 42}
	makeDeployment := func(revision, status int, path string) api.DeploymentResponse {
		t.Helper()
		d := api.DeploymentResponse{
			ID: fmt.Sprintf("%032x", revision), AppID: preview.ID, PRNumber: 42,
			Kind: "preview", Revision: revision, CommitSHA: strings.Repeat("a", 40),
			Status: "superseded", Scope: "default",
		}
		contractSHA := strings.Repeat("a", 64)
		if path != "/ready" {
			contractSHA = strings.Repeat("b", 64)
		}
		outcome, smoke := verifycontract.StatusPassed, apihostingreceipt.SmokeVerified
		if status == 503 {
			d.Status = "failed"
			outcome, smoke = verifycontract.StatusFailed, apihostingreceipt.SmokeFailed
		}
		d.StageState, _ = json.Marshal(map[string]string{"preview_response_contract_sha256": contractSHA})
		raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
			SchemaVersion: apihostingreceipt.SchemaVersion, AppID: d.AppID, DeploymentID: d.ID,
			Source: apihostingreceipt.Source{Kind: d.Kind, CommitSHA: d.CommitSHA}, Profile: frameworkprofile.Profile{Version: "1"},
			Smoke: apihostingreceipt.SmokeResult{
				Status: smoke, DeploymentID: d.ID, Authentication: apihostingreceipt.AuthenticationPlatformChallenge,
				PreviewResponseCheck: &apihostingreceipt.PreviewResponseCheck{Name: "ready", Path: path, CheckedAt: time.Now()},
				VerificationContract: &verifycontract.Report{Environment: verifycontract.EnvironmentNonProduction, Status: outcome,
					ContractSHA256: contractSHA, Checks: []verifycontract.CheckResult{{Name: "ready", Kind: verifycontract.KindHTTP,
						Required: true, Status: outcome, HTTPStatus: status}}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		d.APIHostingReceipt = raw
		return d
	}
	lastGood := makeDeployment(1, 200, "/ready")
	firstBad := makeDeployment(2, 503, "/ready")
	anchor := makeDeployment(3, 503, "/ready")
	newer := makeDeployment(4, 200, "/ready")
	result := Analyze(preview, anchor, []api.DeploymentResponse{newer, lastGood, firstBad}, "")
	if result.Outcome != Confirmed || !result.SameCommit || result.LastPassing == nil || result.FirstFailing == nil ||
		result.LastPassing.DeploymentID != lastGood.ID || result.FirstFailing.DeploymentID != firstBad.ID {
		t.Fatalf("same-commit rebuild boundary = %+v", result)
	}
	for _, tt := range []struct {
		name  string
		older []api.DeploymentResponse
		gap   string
	}{
		{"missing revision", []api.DeploymentResponse{lastGood, newer}, "deployment_unavailable"},
		{"changed check", []api.DeploymentResponse{lastGood, makeDeployment(2, 200, "/alternate-ready")}, "check_changed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := Analyze(preview, anchor, tt.older, "")
			if result.Outcome != Inconclusive || result.FirstFailing != nil || result.Gap == nil || result.Gap.Reason != tt.gap ||
				result.LastPassing == nil || result.LastPassing.DeploymentID != lastGood.ID || result.EarliestObservedFailure.DeploymentID != anchor.ID {
				t.Fatalf("inconclusive boundary = %+v", result)
			}
		})
	}
}
