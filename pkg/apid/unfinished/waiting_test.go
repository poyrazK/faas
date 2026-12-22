package unfinished_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/unfinished"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261219224215 amendment 1 — a release waiting for approval is the
// caller's to approve only when the policy lets them; otherwise it waits and
// names who can.
func TestReleaseApprovalNextStep(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	waiting := api.ReleaseApprovalStatus{DeploymentID: "dep-123456789", App: "web", State: api.ReleaseApprovalStateWaiting,
		RequiredApprovals: 2, Approvals: 1, WaitingSince: "2026-12-22T09:00:00Z", ExpiresAt: "2026-12-23T09:00:00Z"}
	page := "https://gregale.dev/dashboard/releases/dep-123456789/approval"
	for _, tc := range []struct {
		name     string
		status   api.ReleaseApprovalStatus
		approver unfinished.ReleaseApprover
		ok       bool
		action   string
		label    string
	}{
		{"can_decide", waiting, unfinished.ReleaseApprover{CanDecide: true, Who: "an admin", URL: page}, true, api.UnfinishedActionApprove, "Approve or reject the release"},
		{"waits_for_admin", waiting, unfinished.ReleaseApprover{Who: "an admin", URL: page}, true, api.UnfinishedActionWait, "Waiting for an admin to approve"},
		{"waits_without_who", waiting, unfinished.ReleaseApprover{URL: page}, true, api.UnfinishedActionWait, "Waiting for another approver to approve"},
		{"expired_is_done", func() api.ReleaseApprovalStatus { s := waiting; s.State = api.ReleaseApprovalStateExpired; return s }(), unfinished.ReleaseApprover{CanDecide: true}, false, "", ""},
		{"approved_is_done", func() api.ReleaseApprovalStatus { s := waiting; s.State = api.ReleaseApprovalStateApproved; return s }(), unfinished.ReleaseApprover{CanDecide: true}, false, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := unfinished.ReleaseApproval(tc.status, tc.approver, now)
			if ok != tc.ok {
				t.Fatalf("ok = %v", ok)
			}
			if !ok {
				return
			}
			if item.Kind != api.UnfinishedKindReleaseApproval || item.Next.Action != tc.action || item.Next.Label != tc.label || item.Next.URL != page {
				t.Fatalf("item = %+v", item)
			}
			if !strings.Contains(item.Summary, "1 more approval") || item.Next.ExpiresAt == nil || !item.UpdatedAt.Equal(now.Add(-time.Hour)) {
				t.Fatalf("item = %+v", item)
			}
		})
	}
}

func TestEnvironmentPromotionNextStep(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	promotion := func(status, rollback, verification string, age time.Duration) state.ProjectEnvironmentPromotion {
		at := now.Add(-age)
		return state.ProjectEnvironmentPromotion{ID: "promo", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production",
			Status: status, RollbackStatus: rollback, VerificationStatus: verification, CreatedAt: at, UpdatedAt: at}
	}
	for _, tc := range []struct {
		name   string
		p      state.ProjectEnvironmentPromotion
		ok     bool
		status string
		action string
	}{
		{"running", promotion("running", "", "", time.Minute), true, "running", api.UnfinishedActionWait},
		{"stuck", promotion("running", "", "", 2*time.Hour), true, "running", api.UnfinishedActionInspect},
		{"rolling_back", promotion("running", "rolling_back", "", 2*time.Hour), true, "rolling_back", api.UnfinishedActionWait},
		// A rollback starts on a finished promotion and leaves its status.
		{"succeeded_rolling_back", promotion("succeeded", "rolling_back", "verified", time.Hour), true, "rolling_back", api.UnfinishedActionWait},
		{"failed_rolling_back", promotion("failed", "rolling_back", "", time.Hour), true, "rolling_back", api.UnfinishedActionWait},
		{"failed_recent", promotion("failed", "rolled_back", "", time.Hour), true, "failed", api.UnfinishedActionInspect},
		{"failed_old", promotion("failed", "", "", 8*24*time.Hour), false, "", ""},
		{"rollback_failed_old", promotion("failed", "rollback_failed", "", 30*24*time.Hour), true, "rollback_failed", api.UnfinishedActionInspect},
		{"verifying", promotion("succeeded", "", "verifying", time.Minute), true, "verifying", api.UnfinishedActionWait},
		{"verification_failed", promotion("succeeded", "", "failed", time.Hour), true, "verification_failed", api.UnfinishedActionInspect},
		{"succeeded", promotion("succeeded", "", "verified", time.Minute), false, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := unfinished.EnvironmentPromotion(tc.p, now)
			if ok != tc.ok {
				t.Fatalf("ok = %v, item %+v", ok, item)
			}
			if ok && (item.Status != tc.status || item.Next.Action != tc.action || item.Project != "shop" || item.Environment != "production" ||
				item.ID != "promo" || !strings.Contains(item.Summary, "staging → production")) {
				t.Fatalf("item = %+v", item)
			}
		})
	}
}

func TestAgentApprovalNextStep(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	pending := api.AgentApprovalResponse{ID: "req", Category: "deploy", Method: "POST", Path: "/v1/apps/web/deployments", Status: "pending",
		ReviewURL: "https://gregale.dev/approve/req", Agent: "Claude", CreatedAt: "2026-12-22T09:50:00Z", ExpiresAt: "2026-12-22T10:30:00Z"}
	person, ok := unfinished.AgentApproval(pending, false, now)
	if !ok || person.Next.Action != api.UnfinishedActionApprove || person.Next.URL != pending.ReviewURL || !person.Next.RequiresApproval ||
		person.ID != "req" || !strings.HasPrefix(person.Summary, "Claude asks to POST") {
		t.Fatalf("person = %+v", person)
	}
	agent, ok := unfinished.AgentApproval(pending, true, now)
	if !ok || agent.Next.Action != api.UnfinishedActionWait || agent.Next.RequiresApproval {
		t.Fatalf("agent = %+v", agent)
	}
	decided := pending
	decided.Status = "approved"
	if _, ok := unfinished.AgentApproval(decided, true, now); ok {
		t.Fatal("a decided request is done")
	}
	expired := pending
	expired.ExpiresAt = "2026-12-22T09:59:00Z"
	if _, ok := unfinished.AgentApproval(expired, false, now); ok {
		t.Fatal("an expired request is done")
	}
}

func TestScheduledReleaseNextStep(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	row := api.ScheduledRelease{ID: "sched", App: "web", DeploymentID: "dep-123456789", ReleaseAt: "2026-12-23T02:00:00Z",
		State: api.ScheduledReleaseStatePending, UpdatedAt: "2026-12-22T08:00:00Z"}
	item, ok := unfinished.ScheduledRelease(row, now)
	if !ok || item.Next.Action != api.UnfinishedActionWait || !strings.Contains(item.Summary, "scheduled for 2026-12-23T02:00:00Z") || item.ID != "sched" {
		t.Fatalf("scheduled = %+v", item)
	}
	row.State, row.OutcomeDetail = api.ScheduledReleaseStateBlocked, "a deploy freeze is active"
	item, ok = unfinished.ScheduledRelease(row, now)
	if !ok || item.Next.Action != api.UnfinishedActionInspect || !strings.HasSuffix(item.Summary, "a deploy freeze is active") {
		t.Fatalf("blocked = %+v", item)
	}
	for _, done := range []string{api.ScheduledReleaseStateStarted, api.ScheduledReleaseStateCancelled, api.ScheduledReleaseStateExpired, api.ScheduledReleaseStateSuperseded} {
		row.State = done
		if _, ok := unfinished.ScheduledRelease(row, now); ok {
			t.Fatalf("%s is done", done)
		}
	}
}

// An approval or schedule item replaces the bare release item for the same
// deployment.
func TestAssembleDropsReleaseCoveredByWaitingItem(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	items := []api.UnfinishedItem{
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-a", App: "web", Status: "rolling_out", UpdatedAt: now},
		{Kind: api.UnfinishedKindReleaseApproval, DeploymentID: "dep-a", App: "web", Status: "waiting", UpdatedAt: now},
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-b", App: "api", Status: "staged", UpdatedAt: now},
		{Kind: api.UnfinishedKindScheduledRelease, ID: "s", DeploymentID: "dep-b", App: "api", Status: "scheduled", UpdatedAt: now},
		{Kind: api.UnfinishedKindAgentApproval, ID: "req", Status: "pending", UpdatedAt: now},
	}
	out := unfinished.Assemble(items, api.UnfinishedLimit)
	var kinds []string
	for _, item := range out.Items {
		kinds = append(kinds, item.Kind)
	}
	if got := strings.Join(kinds, ","); got != "agent_approval,release_approval,scheduled_release" {
		t.Fatalf("kinds = %s", got)
	}
}

// A stage that a schedule covers is still the app's newest stage: the older
// stage behind it is history, and promoting it would roll production back.
func TestAssembleKeepsOlderStageHiddenBehindCoveredStage(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	out := unfinished.Assemble([]api.UnfinishedItem{
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-new", App: "web", Status: "staged", UpdatedAt: now},
		{Kind: api.UnfinishedKindScheduledRelease, ID: "s", DeploymentID: "dep-new", App: "web", Status: "scheduled", UpdatedAt: now},
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-old", App: "web", Status: "staged", UpdatedAt: now.Add(-time.Hour)},
	}, api.UnfinishedLimit)
	if len(out.Items) != 1 || out.Items[0].Kind != api.UnfinishedKindScheduledRelease {
		t.Fatalf("items = %+v", out.Items)
	}
}
