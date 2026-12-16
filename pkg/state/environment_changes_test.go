package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEnvironmentChangesMem(t *testing.T) {
	testEnvironmentChanges(t, state.NewMemStore())
}

// testEnvironmentChanges pins held changes (ADR-20261205155648): a held
// deploy commits with its staged release, a newer one supersedes the older
// pending one, and only a pending change that has not expired is decided,
// once.
func testEnvironmentChanges(t *testing.T, store state.Store) {
	t.Helper()
	ctx := context.Background()
	changes, ok := store.(state.EnvironmentChangeStore)
	if !ok {
		t.Fatal("store keeps no held changes")
	}
	acct, err := store.CreateAccount(ctx, "held-changes@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "held-changes", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging", Protected: true})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "held-changes-api", WorkloadName: "api",
		Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	hold := func(expires time.Time) (state.Deployment, state.DeploymentHoldResult, error) {
		hctx, result := state.ContextWithDeploymentHold(ctx, state.EnvironmentChange{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentID: env.ID, AppID: app.ID,
			Summary: []byte(`{"release":"held-changes-api"}`), RequestedByAccountID: acct.ID, RequestedByPrincipal: "dev@example.test",
			ExpiresAt: expires,
		})
		d, err := store.CreateDeployment(hctx, state.Deployment{AppID: app.ID, Scope: "staging", Kind: state.DeploymentKindImage,
			Status: state.DeployPending, TrafficPercent: 0, TrafficPercentExplicit: true})
		return d, *result, err
	}

	// A hold needs a release staged without traffic.
	hctx, _ := state.ContextWithDeploymentHold(ctx, state.EnvironmentChange{AccountID: acct.ID, ProjectID: project.ID,
		EnvironmentID: env.ID, AppID: app.ID, RequestedByPrincipal: "dev", ExpiresAt: time.Now().Add(time.Hour)})
	if _, err := store.CreateDeployment(hctx, state.Deployment{AppID: app.ID, Scope: "staging", Kind: state.DeploymentKindImage,
		Status: state.DeployPending, TrafficPercent: 100, TrafficPercentExplicit: true}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("holding a release with traffic = %v, want ErrInvalidArgument", err)
	}

	first, firstHold, err := hold(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if c := firstHold.Created; c.ID == "" || c.DeploymentID != first.ID || c.State != state.EnvironmentChangePending ||
		c.Kind != state.EnvironmentChangeDeploy || c.RequestedByAccountID != acct.ID || len(firstHold.Superseded) != 0 {
		t.Fatalf("first hold = %+v", firstHold)
	}
	second, secondHold, err := hold(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(secondHold.Superseded) != 1 || secondHold.Superseded[0] != firstHold.Created.ID {
		t.Fatalf("second hold superseded %v, want [%s]", secondHold.Superseded, firstHold.Created.ID)
	}
	if c, err := changes.EnvironmentChangeForDeployment(ctx, first.ID); err != nil || c.State != state.EnvironmentChangeSuperseded {
		t.Fatalf("superseded release's change = %+v %v, want superseded", c, err)
	}
	if _, err := changes.EnvironmentChangeForDeployment(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unheld release's change = %v, want ErrNotFound", err)
	}
	live, err := changes.EnvironmentChangeForDeployment(ctx, second.ID)
	if err != nil || live.ID != secondHold.Created.ID {
		t.Fatalf("live change = %+v %v", live, err)
	}
	listed, err := changes.ListEnvironmentChanges(ctx, env.ID, 0)
	if err != nil || len(listed) != 2 || listed[0].ID != secondHold.Created.ID || listed[1].State != state.EnvironmentChangeSuperseded {
		t.Fatalf("listed = %+v %v", listed, err)
	}
	if _, err := changes.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{ID: firstHold.Created.ID, Approve: true,
		DecidedByAccountID: acct.ID, DecidedByPrincipal: "admin", Now: time.Now()}); !errors.Is(err, state.ErrEnvironmentChangeNotPending) {
		t.Fatalf("approving a superseded change = %v, want ErrEnvironmentChangeNotPending", err)
	}
	approved, err := changes.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{ID: secondHold.Created.ID, Approve: true,
		DecidedByAccountID: acct.ID, DecidedByPrincipal: "admin", Comment: "ship it", Now: time.Now()})
	if err != nil || approved.State != state.EnvironmentChangeApproved || approved.DecidedAt == nil || approved.DecisionComment != "ship it" {
		t.Fatalf("approve = %+v %v", approved, err)
	}
	if _, err := changes.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{ID: secondHold.Created.ID,
		DecidedByAccountID: acct.ID, DecidedByPrincipal: "admin", Comment: "no", Now: time.Now()}); !errors.Is(err, state.ErrEnvironmentChangeNotPending) {
		t.Fatalf("deciding twice = %v, want ErrEnvironmentChangeNotPending", err)
	}
	if live, err := changes.EnvironmentChangeForDeployment(ctx, second.ID); err != nil || live.State != state.EnvironmentChangeApproved {
		t.Fatalf("approved release's live change = %+v %v", live, err)
	}

	// A pending change past its expiry reads as expired and is not decided.
	_, expiring, err := hold(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Hour)
	if got := expiring.Created.Status(later); got != state.EnvironmentChangeExpired {
		t.Fatalf("status after expiry = %s", got)
	}
	if _, err := changes.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{ID: expiring.Created.ID, Approve: true,
		DecidedByAccountID: acct.ID, DecidedByPrincipal: "admin", Now: later}); !errors.Is(err, state.ErrEnvironmentChangeNotPending) {
		t.Fatalf("approving an expired change = %v, want ErrEnvironmentChangeNotPending", err)
	}
	if _, err := changes.EnvironmentChange(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unknown change = %v, want ErrNotFound", err)
	}

	// An expired pending change is claimed for its announcement once.
	claimed, err := changes.ClaimExpiredEnvironmentChanges(ctx, later, 0)
	if err != nil || len(claimed) != 1 || claimed[0].ID != expiring.Created.ID {
		t.Fatalf("claimed = %+v %v, want the expired change", claimed, err)
	}
	if again, err := changes.ClaimExpiredEnvironmentChanges(ctx, later, 0); err != nil || len(again) != 0 {
		t.Fatalf("claimed twice = %+v %v", again, err)
	}
	// A change that expired more than a day before the sweep stays quiet.
	if _, _, err := hold(time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if stale, err := changes.ClaimExpiredEnvironmentChanges(ctx, time.Now().Add(time.Hour+api.ProtectedChangeExpiryNoticeWindow+time.Minute), 0); err != nil || len(stale) != 0 {
		t.Fatalf("claimed a long-expired change = %+v %v", stale, err)
	}

	testEnvironmentChangePolicy(t, changes, acct.ID, project.ID, env)
	testEnvironmentChangeRollbacks(t, changes, state.EnvironmentChange{AccountID: acct.ID, ProjectID: project.ID,
		EnvironmentID: env.ID, AppID: app.ID, RequestedByAccountID: acct.ID, RequestedByPrincipal: "dev@example.test"}, second.ID)
	testEnvironmentChangeRequests(t, changes, state.EnvironmentChange{AccountID: acct.ID, ProjectID: project.ID,
		EnvironmentID: env.ID, RequestedByAccountID: acct.ID, RequestedByPrincipal: "dev@example.test"})
}

// testEnvironmentChangeRequests pins held requests (amendment 6): found by
// requester and fingerprint, used once after approval, never before.
func testEnvironmentChangeRequests(t *testing.T, changes state.EnvironmentChangeStore, base state.EnvironmentChange) {
	t.Helper()
	ctx := context.Background()
	c := base
	c.Kind, c.RequestFingerprint, c.Summary, c.ExpiresAt = state.EnvironmentChangeConfig, "fp-1", []byte(`{"keys":["API_KEY"]}`), time.Now().Add(time.Hour)
	if _, err := changes.HoldRequest(ctx, state.EnvironmentChange{Kind: state.EnvironmentChangeConfig}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("holding an empty request = %v, want ErrInvalidArgument", err)
	}
	noFingerprint := c
	noFingerprint.RequestFingerprint = ""
	if _, err := changes.HoldRequest(ctx, noFingerprint); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("holding a request with no fingerprint = %v, want ErrInvalidArgument", err)
	}
	held, err := changes.HoldRequest(ctx, c)
	if err != nil || held.Kind != state.EnvironmentChangeConfig || held.AppID != "" || held.State != state.EnvironmentChangePending {
		t.Fatalf("held request = %+v %v", held, err)
	}
	if got, err := changes.LatestRequestChange(ctx, base.EnvironmentID, base.RequestedByAccountID, "fp-1"); err != nil || got.ID != held.ID {
		t.Fatalf("latest request = %+v %v", got, err)
	}
	if _, err := changes.LatestRequestChange(ctx, base.EnvironmentID, base.RequestedByAccountID, "fp-2"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another fingerprint = %v, want ErrNotFound", err)
	}
	if _, err := changes.ConsumeRequestChange(ctx, held.ID, time.Now()); !errors.Is(err, state.ErrEnvironmentChangeNotPending) {
		t.Fatalf("using a pending request = %v, want ErrEnvironmentChangeNotPending", err)
	}
	if _, err := changes.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{ID: held.ID, Approve: true, DecidedByPrincipal: "admin", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	used, err := changes.ConsumeRequestChange(ctx, held.ID, time.Now())
	if err != nil || used.AppliedAt == nil {
		t.Fatalf("using an approved request = %+v %v", used, err)
	}
	if _, err := changes.ConsumeRequestChange(ctx, held.ID, time.Now()); !errors.Is(err, state.ErrEnvironmentChangeNotPending) {
		t.Fatalf("using a request twice = %v, want ErrEnvironmentChangeNotPending", err)
	}
}

// testEnvironmentChangeRollbacks pins held rollbacks (slice 2): a newer one
// supersedes the older pending one, only an approved one is found, and a
// rollback to a release never shows up as that release's held deploy.
func testEnvironmentChangeRollbacks(t *testing.T, changes state.EnvironmentChangeStore, base state.EnvironmentChange, target string) {
	t.Helper()
	ctx := context.Background()
	hold := func() state.DeploymentHoldResult {
		t.Helper()
		c := base
		c.RollbackDeploymentID, c.Summary, c.ExpiresAt = target, []byte(`{"from":"v2","to":"v1"}`), time.Now().Add(time.Hour)
		held, err := changes.HoldRollback(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return held
	}
	if _, err := changes.HoldRollback(ctx, base); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("holding a rollback with no target = %v, want ErrInvalidArgument", err)
	}
	first := hold()
	if c := first.Created; c.Kind != state.EnvironmentChangeRollback || c.RollbackDeploymentID != target || c.DeploymentID != "" ||
		c.State != state.EnvironmentChangePending || len(first.Superseded) != 0 {
		t.Fatalf("first held rollback = %+v", first)
	}
	if _, err := changes.ApprovedRollback(ctx, base.AppID, base.EnvironmentID, target); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("pending rollback found as approved: %v", err)
	}
	second := hold()
	if len(second.Superseded) != 1 || second.Superseded[0] != first.Created.ID {
		t.Fatalf("second held rollback superseded %v, want [%s]", second.Superseded, first.Created.ID)
	}
	if _, err := changes.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{ID: second.Created.ID, Approve: true,
		DecidedByPrincipal: "admin", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, err := changes.ApprovedRollback(ctx, base.AppID, base.EnvironmentID, target)
	if err != nil || got.ID != second.Created.ID || got.State != state.EnvironmentChangeApproved {
		t.Fatalf("approved rollback = %+v %v", got, err)
	}
	if _, err := changes.ApprovedRollback(ctx, base.AppID, base.EnvironmentID, base.AppID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("approved rollback to another release = %v, want ErrNotFound", err)
	}
	if deploy, err := changes.EnvironmentChangeForDeployment(ctx, target); err != nil || deploy.Kind != state.EnvironmentChangeDeploy {
		t.Fatalf("target's held deploy = %+v %v, want its deploy change", deploy, err)
	}
}

// testEnvironmentChangePolicy pins an environment's own expiry and channels.
func testEnvironmentChangePolicy(t *testing.T, changes state.EnvironmentChangeStore, accountID, projectID string, env state.ProjectEnvironment) {
	t.Helper()
	ctx := context.Background()
	if p, err := changes.EnvironmentChangePolicy(ctx, env.ID); err != nil || p.TTL != 0 || len(p.NotifyChannelIDs) != 0 ||
		p.TTLOrDefault() != api.ProtectedChangeTTLDefault {
		t.Fatalf("default policy = %+v %v", p, err)
	}
	channel := "11111111-1111-4111-8111-111111111111"
	want := state.EnvironmentChangePolicy{TTL: 6 * time.Hour, NotifyChannelIDs: []string{channel}}
	if got, err := changes.SetEnvironmentChangePolicy(ctx, accountID, projectID, env.Slug, want); err != nil || got.TTL != want.TTL ||
		len(got.NotifyChannelIDs) != 1 || got.NotifyChannelIDs[0] != channel {
		t.Fatalf("set policy = %+v %v", got, err)
	}
	if got, err := changes.EnvironmentChangePolicy(ctx, env.ID); err != nil || got.TTL != want.TTL || len(got.NotifyChannelIDs) != 1 {
		t.Fatalf("read policy = %+v %v", got, err)
	}
	for _, bad := range []state.EnvironmentChangePolicy{
		{TTL: 30 * time.Minute}, {TTL: 15 * 24 * time.Hour},
		{NotifyChannelIDs: []string{"not-a-uuid"}},
		{NotifyChannelIDs: []string{channel, channel, channel, channel, channel, channel}},
	} {
		if _, err := changes.SetEnvironmentChangePolicy(ctx, accountID, projectID, env.Slug, bad); !errors.Is(err, state.ErrInvalidArgument) {
			t.Fatalf("set policy %+v = %v, want ErrInvalidArgument", bad, err)
		}
	}
	if _, err := changes.SetEnvironmentChangePolicy(ctx, accountID, projectID, "nope", want); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("set policy on a missing environment = %v, want ErrNotFound", err)
	}
	if got, err := changes.SetEnvironmentChangePolicy(ctx, accountID, projectID, env.Slug, state.EnvironmentChangePolicy{}); err != nil ||
		got.TTL != 0 || len(got.NotifyChannelIDs) != 0 {
		t.Fatalf("clearing the policy = %+v %v", got, err)
	}
}
