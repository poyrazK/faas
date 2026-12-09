package apihostingreceipt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCompareRecordedPreviewBuildUsesExactBuildEvidence(t *testing.T) {
	failedSHA, fixedSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	before := api.DeploymentResponse{ID: strings.Repeat("1", 32), BuildID: "first-build", Kind: "preview", Status: "failed",
		CommitSHA: failedSHA, SourceURL: "https://codeload.github.com/octo/shop/tar.gz/" + failedSHA, SourceRoot: "services/api",
		ErrorCode: api.CodeBuildFailed, Error: `build exited 1: process "/bin/sh -lc npm run build" did not complete successfully: exit code: 2`}
	after := api.DeploymentResponse{ID: strings.Repeat("2", 32), BuildID: "second-build", Kind: "preview", Status: "building",
		CommitSHA: fixedSHA, SourceURL: "https://codeload.github.com/octo/shop/tar.gz/" + fixedSHA, SourceRoot: before.SourceRoot}
	result := CompareRecordedPreviewFix("pr-42-shop", before, after)
	if !result.AwaitingFix || result.Recheck.FixDeploymentID != after.ID || result.Before.Build == nil || result.Before.Build.ExitCode != 2 {
		t.Fatalf("pending build lost its selectors: %+v", result)
	}
	after.Status = "superseded"
	after.StageState = json.RawMessage(`{"history":[{"name":"image_build","status":"completed"}]}`)
	result = CompareRecordedPreviewFix("pr-42-shop", before, after)
	if result.Outcome != PreviewBuildFixVerified || result.After.Build == nil || result.After.Build.BuildID != after.BuildID ||
		result.After.Check != nil || result.Publication != nil {
		t.Fatalf("unexpected completed-build evidence: %+v", result)
	}
	after.SourceRoot = "services/other"
	if result := CompareRecordedPreviewFix("pr-42-shop", before, after); result.Outcome != "build_source_changed" {
		t.Fatalf("different workload accepted: %+v", result)
	}
	before.Error = `process "/bin/sh -c npm run arbitrary" did not complete successfully: exit code: 2`
	if ReadPreviewBuildFailure(before) != nil {
		t.Fatal("an unsupported process was projected as a replayable npm step")
	}
}
