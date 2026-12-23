package unfinished_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/unfinished"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFirstGitPreviewNextStep(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	row := func(status string, verified bool, ids ...string) api.FirstGitPreview {
		out := api.FirstGitPreview{OperationID: "op", Status: status, Verified: verified, App: "git-preview-abc",
			RepositoryURL: "https://github.com/acme/web", SourceRoot: "apps/api", DeploymentID: "dep-1"}
		for _, id := range ids {
			out.NextActions = append(out.NextActions, api.FirstGitNextAction{ID: id, Label: "Do " + id, Arguments: map[string]bool{"apply": true}})
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		row    api.FirstGitPreview
		action string // "" = finished, not listed
	}{
		{"review_waits_for_apply", row("review_required", false, "deploy_preview"), api.UnfinishedActionApply},
		{"secret_entry_is_a_review", row("configuration_required", false, "configure_secret"), api.UnfinishedActionReview},
		{"building_preview_is_verified_next", row("pending", false, "verify", "retry_submission"), api.UnfinishedActionVerify},
		{"failed_preview_is_inspected", row("deployment_failed", false, "inspect_release"), api.UnfinishedActionInspect},
		{"staged_production_needs_activation", row("verified", true, "review_activation"), api.UnfinishedActionActivateProduction},
		{"interrupted_stage_resumes", row("verified", true, "resume_stage"), api.UnfinishedActionStageProduction},
		{"pending_activation_resumes", row("verified", true, "resume_activation"), api.UnfinishedActionActivateProduction},
		{"verified_preview_is_done", row("verified", true, "review_production", "enable_repository_previews"), ""},
		{"moved_head_is_a_new_deploy", row("verified", true, "review_source"), ""},
		{"no_actions_is_done", row("verified", true), ""},
		{"superseded_activation_is_done", func() api.FirstGitPreview {
			r := row("superseded", true, "inspect_release")
			r.Activation = &api.FirstGitProductionActivation{}
			return r
		}(), ""},
		{"stale_unverified_review_is_listed", row("review_stale", false, "review_source"), api.UnfinishedActionReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := unfinished.FirstGitPreview(tc.row, now)
			if tc.action == "" {
				if ok {
					t.Fatalf("listed a finished flow: %+v", item)
				}
				return
			}
			if !ok || item.Next.Action != tc.action {
				t.Fatalf("item = %+v, %v; want action %s", item, ok, tc.action)
			}
			if item.Kind != api.UnfinishedKindFirstGitPreview || item.OperationID != "op" || item.App != "git-preview-abc" ||
				!item.UpdatedAt.Equal(now) || !item.Next.Arguments["apply"] || item.Summary != "First Git deploy of https://github.com/acme/web (apps/api): do "+tc.row.NextActions[0].ID {
				t.Fatalf("item = %+v", item)
			}
		})
	}
}

func TestReleaseInFlight(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	gone := now
	for _, tc := range []struct {
		name   string
		dep    state.Deployment
		action string
	}{
		{"building", state.Deployment{ID: "dep-building", Status: state.DeployBuilding, CreatedAt: now.Add(-time.Minute)}, api.UnfinishedActionWait},
		{"stuck", state.Deployment{ID: "dep-stuck", Status: state.DeployImaging, CreatedAt: now.Add(-2 * time.Hour)}, api.UnfinishedActionInspect},
		{"parked", state.Deployment{ID: "dep-parked", Status: state.DeployPending, ParkedReason: "dependency", CreatedAt: now}, api.UnfinishedActionInspect},
		{"live", state.Deployment{ID: "dep-live", Status: state.DeployLive, CreatedAt: now}, ""},
		{"default_rollout_state_is_not_a_rollout", state.Deployment{ID: "dep-stamped", Status: state.DeployLive, RolloutState: "pending", CreatedAt: now}, ""},
		{"rolling_out", state.Deployment{ID: "dep-rolling", Status: state.DeployLive, RolloutState: "rolling_out", CreatedAt: now}, api.UnfinishedActionWait},
		{"staged_at_zero", state.Deployment{ID: "dep-staged", Status: state.DeployLive, TrafficPercentExplicit: true, CreatedAt: now}, api.UnfinishedActionPromote},
		{"split", state.Deployment{ID: "dep-split", Status: state.DeployLive, TrafficPercent: 10, TrafficPercentExplicit: true, CreatedAt: now}, api.UnfinishedActionPromote},
		{"promoted_is_done", state.Deployment{ID: "dep-promoted", Status: state.DeployLive, TrafficPercentExplicit: true, PromotedAt: &gone, CreatedAt: now}, ""},
		{"named_environment", state.Deployment{ID: "dep-env", Status: state.DeployBuilding, Scope: "staging", CreatedAt: now}, ""},
		{"stopped_serving_is_done", state.Deployment{ID: "dep-ended", Status: state.DeployLive, TrafficPercentExplicit: true, ServingEndedAt: &gone, CreatedAt: now}, ""},
		{"failed", state.Deployment{ID: "dep-failed", Status: state.DeployFailed, CreatedAt: now}, ""},
		{"deleted", state.Deployment{ID: "dep-deleted", Status: state.DeployBuilding, DeletedAt: &gone, CreatedAt: now}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := unfinished.Release(tc.dep, "web", now)
			if tc.action == "" {
				if ok {
					t.Fatalf("listed %+v", item)
				}
				return
			}
			if !ok || item.Next.Action != tc.action || item.App != "web" || item.DeploymentID != tc.dep.ID || item.Kind != api.UnfinishedKindRelease {
				t.Fatalf("item = %+v, %v", item, ok)
			}
		})
	}
}

func TestAssembleOrdersDedupesAndCaps(t *testing.T) {
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	items := []api.UnfinishedItem{
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-old", UpdatedAt: base},
		{Kind: api.UnfinishedKindFirstGitPreview, OperationID: "op", DeploymentID: "dep-preview", UpdatedAt: base.Add(time.Minute)},
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-preview", UpdatedAt: base.Add(time.Minute)},
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-new", UpdatedAt: base.Add(time.Hour)},
	}
	out := unfinished.Assemble(items, 0)
	var got []string
	for _, item := range out.Items {
		got = append(got, item.Kind+":"+item.DeploymentID)
	}
	want := []string{"release:dep-new", "first_git_preview:dep-preview", "release:dep-old"}
	if len(got) != len(want) || out.Truncated {
		t.Fatalf("got %v truncated=%v, want %v", got, out.Truncated, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	capped := unfinished.Assemble(items, 2)
	if len(capped.Items) != 2 || !capped.Truncated {
		t.Fatalf("capped = %+v", capped)
	}
	if empty := unfinished.Assemble(nil, 50); empty.Items == nil {
		t.Fatal("empty list must encode as []")
	}
}

func TestAssembleCoversStagesAndOlderSplits(t *testing.T) {
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	items := []api.UnfinishedItem{
		{Kind: api.UnfinishedKindFirstGitPreview, OperationID: "op", App: "git-preview-abc", DeploymentID: "dep-preview", UpdatedAt: base,
			Next: api.UnfinishedNext{Action: api.UnfinishedActionActivateProduction}},
		{Kind: api.UnfinishedKindRelease, App: "git-preview-abc", Status: "staged", DeploymentID: "dep-stage", UpdatedAt: base.Add(time.Minute)},
		{Kind: api.UnfinishedKindRelease, App: "web", Status: "split", DeploymentID: "dep-new", UpdatedAt: base.Add(time.Hour)},
		{Kind: api.UnfinishedKindRelease, App: "web", Status: "split", DeploymentID: "dep-old", UpdatedAt: base},
		{Kind: api.UnfinishedKindRelease, App: "git-preview-abc", Status: "building", DeploymentID: "dep-next", UpdatedAt: base},
		{Kind: api.UnfinishedKindRelease, App: "api", Status: "staged", DeploymentID: "dep-stage-new", UpdatedAt: base.Add(time.Minute)},
		{Kind: api.UnfinishedKindRelease, App: "api", Status: "staged", DeploymentID: "dep-stage-old", UpdatedAt: base},
	}
	var got []string
	for _, item := range unfinished.Assemble(items, 0).Items {
		got = append(got, item.DeploymentID)
	}
	if strings.Join(got, ",") != "dep-new,dep-stage-new,dep-preview,dep-next" {
		t.Fatalf("got %v", got)
	}
}

func TestSupersededStage(t *testing.T) {
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	staged := api.UnfinishedItem{Status: "staged"}
	old := state.Deployment{CreatedAt: base}
	if !unfinished.SupersededStage(staged, old, base.Add(time.Minute)) {
		t.Fatal("a stage older than the serving release must not be promoted")
	}
	if unfinished.SupersededStage(staged, old, base.Add(-time.Minute)) || unfinished.SupersededStage(staged, old, time.Time{}) {
		t.Fatal("a stage newer than the serving release is unfinished")
	}
	if unfinished.SupersededStage(api.UnfinishedItem{Status: "building"}, old, base.Add(time.Minute)) {
		t.Fatal("a build is never superseded by this rule")
	}
}
