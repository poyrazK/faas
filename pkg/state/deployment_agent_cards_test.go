package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const testAgentCard = `{"name": "Reviewer", "skills": [{"id": "review", "description": "Review a contract."}], "description": "Reviews contracts."}`

func saveTestAgentCard(t *testing.T, pool *pgxpool.Pool, deployment string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO agent_cards (deployment_id, app_id, account_id, card, search)
		SELECT d.id, a.id, a.account_id, $2::jsonb, 'reviewer review' FROM deployments d JOIN apps a ON a.id = d.app_id WHERE d.id = $1`,
		deployment, testAgentCard); err != nil {
		t.Fatal(err)
	}
}

func wantTestAgentCard(t *testing.T, pool *pgxpool.Pool, deployment string) {
	t.Helper()
	var same bool
	if err := pool.QueryRow(t.Context(), `SELECT card = $2::jsonb AND search = 'reviewer review' FROM agent_cards WHERE deployment_id = $1`,
		deployment, testAgentCard).Scan(&same); err != nil || !same {
		t.Fatalf("agent card of %s: same=%t, %v", deployment, same, err)
	}
}

// adr: 20261218143724 §2.1 — an environment branch runs its parent's
// artifact and has its agent card.
func TestPgEnvironmentBranchCopiesAgentCard(t *testing.T) {
	s, pool, _ := pgStoreWithPool(t)
	ctx := context.Background()
	acct, err := s.CreateAccount(ctx, "branch-card@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "agents"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "reviewer", WorkloadName: "reviewer",
		Status: state.AppActive, Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeploymentRootfs(ctx, parent.ID, "/reviewer.ext4", "layers/reviewer.ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeploymentLive(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	saveTestAgentCard(t, pool, parent.ID)
	limits := api.MustLimitsFor(acct.Plan)
	if _, _, _, err := s.CreateProjectEnvironmentBranch(ctx, state.ProjectEnvironmentBranchCreate{AccountID: acct.ID, ProjectID: project.ID,
		ParentSlug: "production", Slug: "pr-1", ExpiresAt: time.Now().Add(time.Hour), EgressMode: state.EnvironmentBranchEgressLive,
		MaxDepth: api.EnvironmentBranchMaxDepth, MaxBranches: limits.EnvironmentBranches}, limits); err != nil {
		t.Fatal(err)
	}
	branch, err := s.CreateDeploymentForEnvironmentBranch(ctx, acct.ID, project.ID, "pr-1", app.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantTestAgentCard(t, pool, branch.ID)
}

// adr: 20261218143724 §2.1 — a runtime upgrade rebuilds the serving release
// without its manifest and keeps its agent card.
func TestPgRuntimeUpgradeCopiesAgentCard(t *testing.T) {
	s, pool, _ := pgStoreWithPool(t)
	_, serving, _, r := runtimeUpgradeOperationFixture(t, s, s)
	saveTestAgentCard(t, pool, serving.ID)
	r.DeploymentID = uuid.NewString()
	if _, err := s.ReserveRuntimeUpgradeOperation(t.Context(), r, "/tmp/"+r.ID+".tar.gz"); err != nil {
		t.Fatal(err)
	}
	wantTestAgentCard(t, pool, r.DeploymentID)
}

// adr: 20261214193800 amendment 1 — a function's hosted agent threads claim
// from a pull/worker binding; its instances still consume only by push.
func TestFunctionQueueBindingForHostedAgents(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		class state.WorkloadClass
		app   state.AppType
		ok    bool
	}{
		{"pull", state.WorkloadClassWorker, state.AppTypeFunction, true},
		{"push", state.WorkloadClassWorker, state.AppTypeFunction, false},
		{"pull", state.WorkloadClassJob, state.AppTypeFunction, false},
		{"pull", state.WorkloadClassHTTP, state.AppTypeFunction, false},
		{"pull", state.WorkloadClassWorker, state.AppTypeApp, false},
	} {
		s := state.NewMemStore()
		acct, err := s.CreateAccount(t.Context(), "agent-queue@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		app, err := s.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: "lead", Type: tc.app, WorkloadClass: state.WorkloadClassHTTP})
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.CreateQueueBindingWithConsumer(t.Context(), state.QueueBinding{AccountID: acct.ID, AppID: app.ID, Name: "jobs", QueueName: "jobs",
			Mode: tc.mode, WorkloadClass: tc.class, Enabled: true, MaxConcurrency: 1})
		if (err == nil) != tc.ok {
			t.Errorf("%s %s/%s: %v, want ok=%t", tc.app, tc.mode, tc.class, err, tc.ok)
		}
	}
}
