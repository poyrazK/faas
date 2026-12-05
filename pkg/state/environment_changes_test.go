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
}
