package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261211105719 amendment 2 — an activity row written for a run token's
// request reads back with the token's run; ?run keeps one GitHub Actions run's
// rows across its attempts and tokens.
func exerciseAgentRunActivity(t *testing.T, store contractTestStore) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "run-activity-"+time.Now().Format("150405.000000")+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, keyHash, _ := api.GenerateAPIKey()
	key, err := store.CreateAPIKey(ctx, acct.ID, keyHash, "ci-acme-api", []string{api.ScopeAgent, api.ScopeDeployWrite})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	insertRun := func(runID, attempt int64) string {
		t.Helper()
		_, hash, _ := api.GenerateAgentRunToken()
		id, err := store.InsertOIDCExchangedToken(ctx, &state.OIDCExchangedToken{AccountID: acct.ID, AgentKeyID: key.ID, TokenHash: hash,
			ExpiresAt: time.Now().Add(time.Hour), IssuerURL: "https://token.actions.githubusercontent.com", Subject: "repo:acme/api:ref:refs/heads/main",
			Audience: []string{"gregale"}, Scopes: []string{api.ScopePreviewsRead},
			AgentRun: &state.AgentRunIdentity{Repository: "acme/api", WorkflowRef: "acme/api/.github/workflows/gregale-agent.yml@refs/heads/main",
				Ref: "refs/heads/main", SHA: "0123456789abcdef0123456789abcdef01234567", RunID: runID, RunAttempt: attempt}})
		if err != nil {
			t.Fatalf("InsertOIDCExchangedToken: %v", err)
		}
		return id
	}
	first, retry, other := insertRun(111, 1), insertRun(111, 2), insertRun(222, 1)
	for _, tokenID := range []string{first, "", retry, other} {
		if err := store.RecordAgentActivity(ctx, state.AgentActivity{KeyID: key.ID, AccountID: acct.ID, Method: "POST",
			Path: "/v1/apps/a/deploy", Status: 202, RunTokenID: tokenID}); err != nil {
			t.Fatalf("RecordAgentActivity: %v", err)
		}
		time.Sleep(5 * time.Millisecond) // distinct created_at for a stable order
	}
	since := time.Now().Add(-time.Hour)
	all, err := store.ListAgentActivity(ctx, key.ID, since, state.AgentActivityCursor{}, 10, 0)
	if err != nil || len(all) != 4 {
		t.Fatalf("ListAgentActivity = %d rows, %v; want 4", len(all), err)
	}
	// Newest first: other (222/1), retry (111/2), the key itself, first (111/1).
	if all[0].Run == nil || all[0].Run.RunID != 222 || all[1].Run == nil || all[1].Run.RunAttempt != 2 ||
		all[2].Run != nil || all[3].Run == nil || all[3].Run.RunAttempt != 1 {
		t.Fatalf("runs = %+v %+v %+v %+v", all[0].Run, all[1].Run, all[2].Run, all[3].Run)
	}
	if r := all[0].Run; r.Repository != "acme/api" || r.Ref != "refs/heads/main" || r.SHA[:7] != "0123456" ||
		r.WorkflowRef != "acme/api/.github/workflows/gregale-agent.yml@refs/heads/main" {
		t.Fatalf("run identity = %+v", r)
	}
	one, err := store.ListAgentActivity(ctx, key.ID, since, state.AgentActivityCursor{}, 10, 111)
	if err != nil || len(one) != 2 || one[0].Run.RunAttempt != 2 || one[1].Run.RunAttempt != 1 {
		t.Fatalf("run 111 = %+v, %v; want its two attempts", one, err)
	}
	if none, err := store.ListAgentActivity(ctx, key.ID, since, state.AgentActivityCursor{}, 10, 333); err != nil || len(none) != 0 {
		t.Fatalf("unknown run = %+v, %v; want none", none, err)
	}
}

func TestMemStoreAgentRunActivity(t *testing.T) {
	exerciseAgentRunActivity(t, state.NewMemStore())
}

func TestPgStoreAgentRunActivity(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	exerciseAgentRunActivity(t, state.NewPgStore(pool))
}
