package main

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

func TestLoadPRPreviewSetCheck_ReviewLinkMatchesDeployment(t *testing.T) {
	t.Setenv("FAAS_PLATFORM_DOMAIN", "console.example.test")
	const deployment = "11111111-1111-4111-8111-111111111111"
	const replacement = "22222222-2222-4222-8222-222222222222"
	head := strings.Repeat("a", 40)
	initial := previewSetCheck{Phase: githubdgrpc.CheckPhaseLive, RootSlug: "pr-42-api"}
	proof := api.PreviewVerificationResponse{RootSlug: initial.RootSlug, CommitSHA: head,
		DeploymentID: deployment, Verified: true, HTTPStatus: 200, CheckedAt: time.Now()}
	root := []previewMemberStatus{{AppID: "root", DeploymentID: deployment}}
	got := withPreviewVerification(initial, "root", head, root, proof)
	if !got.Verified || !strings.Contains(got.Summary, "[Open verified deployment](https://api.console.example.test/") ||
		!strings.Contains(got.Summary, "/deployments/"+deployment+"#preview-response)") {
		t.Fatalf("verified root link = %q", got.Summary)
	}
	pinned := proof
	pinned.ReviewURL = api.PreviewVerificationReviewURL("console.example.test", proof.RootSlug, deployment, head)
	got = withPreviewVerification(initial, "root", head, root, pinned)
	wantPinned := api.PreviewVerificationReviewURL("api.console.example.test", proof.RootSlug, deployment, head)
	if !strings.Contains(got.Summary, "[Open verified deployment]("+wantPinned+")") {
		t.Fatalf("reused root check lost the selected PR head: %q", got.Summary)
	}
	failed := initial
	failed.Phase = githubdgrpc.CheckPhaseFailed
	failureProof := proof
	failureProof.Verified, failureProof.HTTPStatus = false, 500
	requestID := "0123456789ab70008000000000000001"
	failureProof.Diagnostics = &api.PreviewVerificationDiagnostics{
		Lookup: api.PreviewRequestLookup{App: "api", WorkloadApp: "api", DeploymentID: deployment, RequestID: requestID},
	}
	got = withPreviewVerification(failed, "root", head, root, failureProof)
	if got.Phase != githubdgrpc.CheckPhaseFailed || got.Verified || !strings.Contains(got.Summary, "HTTP 500") ||
		!strings.Contains(got.Summary, "[Diagnose failed request](https://api.console.example.test/") ||
		!strings.Contains(got.Summary, "[Deployment and logs](https://api.console.example.test/dashboard/apps/pr-42-api/deployments/"+deployment+")") ||
		!strings.Contains(got.Summary, "/deployments/"+deployment+"?diagnose_preview=1#preview-diagnostics)") ||
		strings.Contains(got.Summary, requestID) || strings.Contains(got.Summary, "Open verified deployment") {
		t.Fatalf("failed response check = %+v", got)
	}
	root[0].DeploymentID = replacement
	got = withPreviewVerification(initial, "root", head, root, proof)
	if got.Verified || strings.Contains(got.Summary, "Open verified deployment") {
		t.Fatalf("replaced deployment link = %q", got.Summary)
	}
}

func TestAggregatePRPreviewMembers(t *testing.T) {
	root := previewMemberStatus{AppID: "root", Slug: "pr-42-api", PreviewOfSlug: "api", WorkloadName: "api", AppStatus: "active", PreviewState: "open", DeploymentStatus: "live"}
	worker := previewMemberStatus{AppID: "worker", Slug: "pr-42-worker", WorkloadName: "worker", AppStatus: "active", PreviewState: "open", DeploymentStatus: "building"}
	tests := []struct {
		name       string
		members    []previewMemberStatus
		wantPhase  githubdgrpc.CheckPhase
		wantDetail string
	}{
		{name: "root cannot green while sibling builds", members: []previewMemberStatus{root, worker}, wantPhase: githubdgrpc.CheckPhaseBuilding, wantDetail: "1/2 workloads live"},
		{name: "root cannot green before sibling deployment exists", members: []previewMemberStatus{root, {AppID: "worker", WorkloadName: "worker", AppStatus: "active", PreviewState: "open", DeploymentStatus: "missing"}}, wantPhase: githubdgrpc.CheckPhaseBuilding, wantDetail: "waiting for worker"},
		{name: "sibling failure wins over live root", members: []previewMemberStatus{root, {AppID: "worker", WorkloadName: "worker", AppStatus: "active", PreviewState: "open", DeploymentStatus: "failed"}}, wantPhase: githubdgrpc.CheckPhaseFailed, wantDetail: "worker deployment failed"},
		{name: "all siblings live", members: []previewMemberStatus{root, {AppID: "worker", WorkloadName: "worker", AppStatus: "active", PreviewState: "open", DeploymentStatus: "live"}}, wantPhase: githubdgrpc.CheckPhaseLive, wantDetail: "all 2 workloads"},
		{name: "missing app fails closed", members: []previewMemberStatus{root, {AppID: "worker", WorkloadName: "worker", AppStatus: "missing", DeploymentStatus: "missing"}}, wantPhase: githubdgrpc.CheckPhaseFailed, wantDetail: "worker is unavailable"},
		{name: "unexpected status fails closed", members: []previewMemberStatus{root, {AppID: "worker", WorkloadName: "worker", AppStatus: "active", PreviewState: "open", DeploymentStatus: "unknown"}}, wantPhase: githubdgrpc.CheckPhaseFailed, wantDetail: "unknown deployment status"},
		{name: "empty set fails closed", wantPhase: githubdgrpc.CheckPhaseFailed, wantDetail: "no recorded workloads"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := aggregatePRPreviewMembers(42, "root", tc.members, "")
			if got.Phase != tc.wantPhase || !strings.Contains(got.Summary, tc.wantDetail) {
				t.Fatalf("aggregate = (%v, %q), want phase %v and %q", got.Phase, got.Summary, tc.wantPhase, tc.wantDetail)
			}
			if len(tc.members) > 0 && got.RootSlug != "pr-42-api" {
				t.Fatalf("root slug = %q, want pr-42-api", got.RootSlug)
			}
			if len(tc.members) > 0 && got.RootParentSlug != "api" {
				t.Fatalf("root parent = %q, want api", got.RootParentSlug)
			}
		})
	}
}

func TestCombinePreviewSetChecks_SharedSHA(t *testing.T) {
	live42 := previewPRResult{PRNumber: 42, Check: previewSetCheck{
		Phase: githubdgrpc.CheckPhaseLive, Summary: "PR #42 live", RootSlug: "pr-42-api", RootParentSlug: "api",
		FeedbackDeploymentID: "first-deployment"}}
	building43 := previewPRResult{PRNumber: 43, Check: previewSetCheck{
		Phase: githubdgrpc.CheckPhaseBuilding, Summary: "PR #43 building", RootSlug: "pr-43-api",
		FeedbackDeploymentID: "second-deployment"}}
	got := combinePreviewSetChecks(42, []previewPRResult{live42, building43})
	if !got.CurrentHead || got.Phase != githubdgrpc.CheckPhaseBuilding ||
		!strings.Contains(got.Summary, "1/2 PR environments") || got.CommentSummary != "PR #42 live" ||
		got.RootSlug != "pr-42-api" || got.FeedbackDeploymentID != "first-deployment" {
		t.Fatalf("shared SHA partial result = %+v", got)
	}
	building43.Check.Phase, building43.Check.Summary = githubdgrpc.CheckPhaseFailed, "PR #43 failed"
	live42.Check.WorkloadSummary = "\n\n`web` · Application response verification verified (HTTP 200)."
	building43.Check.WorkloadSummary = "\n\n`api` · Application response verification failed (HTTP 503)."
	got = combinePreviewSetChecks(42, []previewPRResult{live42, building43})
	if got.Phase != githubdgrpc.CheckPhaseFailed || !strings.Contains(got.Summary, "PR #43 failed") ||
		!strings.Contains(got.Summary, "PR #42"+live42.Check.WorkloadSummary) ||
		!strings.Contains(got.Summary, "PR #43"+building43.Check.WorkloadSummary) ||
		got.CommentSummary != live42.Check.Summary+live42.Check.WorkloadSummary {
		t.Fatalf("shared SHA failure result = %+v", got)
	}
	building43.Check.Phase = githubdgrpc.CheckPhaseLive
	got = combinePreviewSetChecks(42, []previewPRResult{live42, building43})
	if got.Phase != githubdgrpc.CheckPhaseLive {
		t.Fatalf("shared SHA complete result = %+v", got)
	}
	if stale := combinePreviewSetChecks(42, []previewPRResult{building43}); stale.CurrentHead {
		t.Fatalf("closed or superseded PR remained current: %+v", stale)
	}
}

// A pull request on branch previews that got an app preview says why in its
// check (prod 2026-11-29: the check said only "Preview failed").
func TestWithBranchFallback(t *testing.T) {
	check := previewSetCheck{Summary: "Preview PR #1 failed: web deployment failed. 0/1 workloads live."}
	if got := withBranchFallback(check, ""); got.Summary != check.Summary {
		t.Fatalf("no reason changed the summary: %q", got.Summary)
	}
	got := withBranchFallback(check, "The pull request's environment branch could not be made\n(reserved), so it gets an app preview.")
	if !strings.HasPrefix(got.Summary, check.Summary) ||
		!strings.HasSuffix(got.Summary, "Not previewed as an environment branch: The pull request's environment branch could not be made (reserved), so it gets an app preview.") {
		t.Fatalf("summary = %q", got.Summary)
	}
}
