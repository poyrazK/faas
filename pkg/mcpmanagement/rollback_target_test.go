package mcpmanagement

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The app was rolled back from release-old to release-first before
// release-base shipped, so the newest superseded release is not the one that
// served last. An agent that chose from the deployment list restored
// release-old on production (2026-12-29).
func TestPlanRollbackUsesTheReleaseThatServedBefore(t *testing.T) {
	summary := func(target string, revision int) *api.DeploymentSummaryResponse {
		return &api.DeploymentSummaryResponse{Deployment: api.DeploymentResponse{ID: "release-base", AppID: "app-one"},
			RollbackTargetID: target, RollbackTargetRevision: revision}
	}
	foreign := summary("release-first", 1)
	foreign.Deployment.AppID = "other-app"
	const servedBefore = "Restore revision 1 (deployment release-first), the release that served before the current one"
	const warning = "Warning: this target did not serve just before the current release; revision 1 (deployment release-first) did."
	for _, tc := range []struct {
		name, target, wantTarget, wantCode string
		summary                            *api.DeploymentSummaryResponse
		wantEffect, notEffect              string
	}{
		{name: "no target", summary: summary("release-first", 1), wantTarget: "release-first", wantEffect: servedBefore, notEffect: "Warning"},
		{name: "no target without a revision", summary: summary("release-first", 0), wantTarget: "release-first", wantEffect: "Restore deployment release-first, the release", notEffect: "revision"},
		{name: "newest superseded target", target: "release-old", summary: summary("release-first", 1), wantTarget: "release-old", wantEffect: warning},
		{name: "matching target", target: "release-first", summary: summary("release-first", 1), wantTarget: "release-first", wantEffect: rollbackEffect, notEffect: "Warning"},
		{name: "named target without history", target: "release-old", wantTarget: "release-old", wantEffect: rollbackEffect, notEffect: "Warning"},
		{name: "no target without history", wantCode: "http_error"},
		{name: "first release", summary: summary("", 0), wantCode: "no_rollback_target"},
		{name: "another app's summary", summary: foreign, wantCode: "invalid_response"},
		{name: "unsafe target", summary: summary("../secrets", 1), wantCode: "invalid_argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, cs, ctx := newReleaseFixture(t, true)
			f.mu.Lock()
			f.deployments["release-first"] = api.DeploymentResponse{ID: "release-first", AppID: "app-one", Status: "superseded", Scope: "default", ImageDigest: testImage, Revision: 1}
			f.summary = tc.summary
			f.mu.Unlock()
			args := map[string]any{"app": "alpha", "reason": "Restore the previous release"}
			if tc.target != "" {
				args["target_deployment_id"] = tc.target
			}
			out := callTool(t, ctx, cs, "gregale_plan_rollback", args, tc.wantCode != "")
			if tc.wantCode != "" {
				if got := toolCode(t, out); got != tc.wantCode {
					t.Fatalf("code = %q, want %q: %s", got, tc.wantCode, out)
				}
				return
			}
			var target, effect string
			if err := json.Unmarshal(out["target_deployment_id"], &target); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(out["traffic_effect"], &effect); err != nil {
				t.Fatal(err)
			}
			if target != tc.wantTarget || !strings.Contains(effect, tc.wantEffect) || tc.notEffect != "" && strings.Contains(effect, tc.notEffect) {
				t.Fatalf("target=%q effect=%q", target, effect)
			}
			applied := callTool(t, ctx, cs, "gregale_apply_rollback", map[string]any{"plan_id": planID(t, out)}, false)
			var restored api.DeploymentResponse
			if err := json.Unmarshal(applied["deployment"], &restored); err != nil || restored.ID != tc.wantTarget {
				t.Fatalf("restored %q, want %q: %v", restored.ID, tc.wantTarget, err)
			}
		})
	}
}

// A review pinned by an incident or release comparison names its own target.
func TestPinnedRollbackStillNeedsATarget(t *testing.T) {
	f, cs, ctx := newReleaseFixture(t, true)
	f.mu.Lock()
	f.summary = &api.DeploymentSummaryResponse{Deployment: api.DeploymentResponse{ID: "release-base", AppID: "app-one"}, RollbackTargetID: "release-old"}
	f.mu.Unlock()
	out := callTool(t, ctx, cs, "gregale_plan_rollback", map[string]any{"app": "alpha", "reason": "Restore", "expected_app_id": "app-one",
		"expected_current_deployment_id": "release-base"}, true)
	if got := toolCode(t, out); got != "invalid_argument" {
		t.Fatalf("code = %q: %s", got, out)
	}
}
