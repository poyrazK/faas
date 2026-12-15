package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

func TestPreviewFixWaitKeepsPinnedDeploymentThroughTransientRead(t *testing.T) {
	const (
		slug     = "pr-42-shop-api"
		prefix   = "/v1/preview/" + slug
		appID    = "11111111-1111-4111-8111-111111111111"
		failedID = "22222222-2222-4222-8222-222222222222"
		fixID    = "33333333-3333-4333-8333-333333333333"
		newID    = "44444444-4444-4444-8444-444444444444"
	)
	failedCommit, fixCommit := strings.Repeat("a", 40), strings.Repeat("b", 40)
	preview := api.AppResponse{ID: appID, Slug: slug, PreviewOfSlug: "shop-api", PreviewPRNumber: 42}
	failed := api.DeploymentResponse{ID: failedID, AppID: appID, Kind: "preview", PRNumber: 42, CommitSHA: failedCommit,
		BuildID: "55555555-5555-4555-8555-555555555555", SourceURL: "github://octo/shop@" + failedCommit,
		Status: "failed", ErrorCode: api.CodeBuildFailed,
		Error: `process "/bin/sh -c npm run build" did not complete successfully: exit code: 1`}
	fix := api.DeploymentResponse{ID: fixID, AppID: appID, Kind: "preview", PRNumber: 42, CommitSHA: fixCommit,
		BuildID: "66666666-6666-4666-8666-666666666666", SourceURL: "github://octo/shop@" + fixCommit, Status: "building"}
	var environmentReads atomic.Int32
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case prefix:
			_ = json.NewEncoder(w).Encode(api.PreviewResourceResponse{App: preview})
		case prefix + "/environment":
			deploymentID := fixID
			switch environmentReads.Add(1) {
			case 1:
			case 2:
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "temporarily_unavailable", "Temporary outage", "Retry this read."))
				return
			default:
				deploymentID = newID
			}
			_ = json.NewEncoder(w).Encode(api.PreviewEnvironmentStatusResponse{
				RootSlug: slug, RepoFullName: "octo/shop", PRNumber: 42, CommitSHA: fixCommit, Phase: "deploying", TotalWorkloads: 1,
				Members: []api.PreviewEnvironmentMemberResponse{{AppID: appID, Slug: slug, DeploymentID: deploymentID}},
			})
		case "/v1/deployments/" + failedID:
			_ = json.NewEncoder(w).Encode(failed)
		case "/v1/deployments/" + fixID:
			current := fix
			if environmentReads.Load() >= 3 {
				current.Status = "live"
				current.StageState = json.RawMessage(`{"history":[{"name":"image_build","status":"completed"}]}`)
			}
			_ = json.NewEncoder(w).Encode(current)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	args := []string{slug, "--failed-deployment", failedID, "--fix-commit", fixCommit, "--timeout", "10s", "--wait-for-fix"}
	code := cmdPreviewVerifyFix(args)
	output := osStdout.(*bytes.Buffer)
	var result previewFixCLIResult
	if err := json.Unmarshal(output.Bytes(), &result); err != nil || code != 0 || environmentReads.Load() != 3 ||
		result.Outcome != apihostingreceipt.PreviewBuildFixVerified || result.Recheck.FixDeploymentID != fixID || result.After.DeploymentID != fixID {
		t.Fatalf("native preview fix wait = %s, exit %d, %d reads, JSON error %v", output.Bytes(), code, environmentReads.Load(), err)
	}
}
