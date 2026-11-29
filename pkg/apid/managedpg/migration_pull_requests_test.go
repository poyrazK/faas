package managedpg

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

type rehearsalAppFixture struct {
	app     state.App
	binding state.GitHubBinding
}

func (f rehearsalAppFixture) AppByID(context.Context, string) (state.App, error) { return f.app, nil }
func (f rehearsalAppFixture) AccountByID(context.Context, string) (state.Account, error) {
	now := time.Now()
	return state.Account{ID: f.app.AccountID, Status: state.AccountActive, EmailVerifiedAt: &now}, nil
}
func (f rehearsalAppFixture) GetGithubInstallBindingForApp(context.Context, string, string) (state.GitHubBinding, error) {
	return f.binding, nil
}

func TestPostgresMigrationPullRequestBaseAdvance(t *testing.T) {
	catalog, backend := openMigrationRehearsalTest(t)
	ctx := t.Context()
	if _, err := catalog.Exec(ctx, "CREATE TABLE apps (id uuid PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	applyRehearsalTestMigration(t, catalog, "20261129125255200_managed_postgres_rehearsal_pull_requests.sql")
	app := state.App{ID: uuid.NewString(), AccountID: uuid.NewString(), Slug: "orders"}
	binding := state.GitHubBinding{AppID: app.ID, AccountID: app.AccountID, BindingID: uuid.NewString(), InstallID: 17,
		RepoID: 39, RepoFullName: "acme/orders", ProductionBranch: "main"}
	if _, err := catalog.Exec(ctx, "INSERT INTO apps(id) VALUES($1)", app.ID); err != nil {
		t.Fatal(err)
	}
	firstBase, secondBase, head := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	live := ci.PullRequestState{Number: 42, State: "open", BaseBranch: "main", BaseSHA: firstBase, HeadSHA: head,
		BaseRepositoryID: binding.RepoID, HeadRepositoryID: binding.RepoID, BaseRepository: binding.RepoFullName, HeadRepository: binding.RepoFullName}
	rollout, err := ParseRollout("pilot", app.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMigrationRehearsalStore(catalog)
	sourceDB := uuid.NewString()
	baseSQL := "CREATE TABLE orders(id int primary key, fulfillment_note text);"
	started := 0
	var published []api.PostgresMigrationPullRequest
	p := MigrationPullRequests{
		Runs: store, Apps: rehearsalAppFixture{app, binding}, Rollout: rollout,
		Resolve: func(context.Context, state.GitHubBinding, int64) (ci.PullRequestState, error) { return live, nil },
		Source: func(_ context.Context, _ state.GitHubBinding, sha, _ string, base bool) (postgresrehearsal.PRSource, error) {
			source := postgresrehearsal.PRSource{Migrations: map[string]string{"001.sql": baseSQL}}
			if base {
				source.Config = &postgresrehearsal.PRConfig{SourceDatabaseID: sourceDB}
				source.Fixture = "INSERT INTO orders VALUES (1, 'synthetic');"
				source.Smoke = "SELECT fulfillment_note = 'synthetic' FROM orders WHERE id = 1"
				if sha == secondBase {
					source.Smoke = "SELECT archived_note = 'synthetic' FROM orders WHERE id = 1"
				}
			} else {
				source.Migrations["002.sql"] = "ALTER TABLE orders ADD COLUMN shipping_note text; UPDATE orders SET shipping_note = fulfillment_note;"
				source.Smoke = "SELECT shipping_note = 'synthetic' FROM orders WHERE id = 1"
			}
			return source, nil
		},
		Start: func(ctx context.Context, app state.App, plan api.PostgresMigrationRehearsalRequest) (api.PostgresMigrationRehearsal, error) {
			started++
			return store.Start(ctx, app.AccountID, app.ID, plan, func() error { return nil })
		},
		Publish: func(_ context.Context, _ state.GitHubBinding, _ state.App, _ ci.PullRequestState, view api.PostgresMigrationPullRequest) error {
			published = append(published, view)
			return nil
		},
	}
	worker := MigrationRehearsalWorker{Store: store, Databases: backend, Logger: slog.Default(),
		Ownership: func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil }}
	poll := func() {
		t.Helper()
		// Wake the row as a repeated webhook would, without wall-clock sleeps.
		for range 2 {
			if err := p.Track(ctx, binding, live.Number); err != nil {
				t.Fatal(err)
			}
		}
		if worked, err := p.next(ctx); err != nil || !worked {
			t.Fatalf("PR reconciliation: worked=%t err=%v", worked, err)
		}
	}
	read := func() api.PostgresMigrationPullRequest {
		t.Helper()
		pr, err := p.Get(ctx, app, binding, live.Number)
		if err != nil {
			t.Fatal(err)
		}
		return pr
	}
	execute := func() {
		t.Helper()
		if err := worker.executeNext(ctx); err != nil {
			t.Fatal(err)
		}
		if err := worker.cleanup(ctx); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	poll()
	execute()
	poll()
	first := read()
	if first.Status != "passed" || first.Run == nil || first.Run.CleanedAt == nil || started != 1 {
		t.Fatalf("initial result: %+v, starts=%d", first, started)
	}
	if verdict := postgresrehearsal.AssessPullRequest(first, firstBase, head).Readiness; !verdict.Passed || verdict.Status != "passed" {
		t.Fatalf("real SQL evidence did not clear the gate: %+v", verdict)
	}
	if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_migration_rehearsals SET expires_at=now()-interval '1 minute' WHERE run_id=$1", first.Run.RunID); err != nil {
		t.Fatal(err)
	}
	if verdict := postgresrehearsal.AssessPullRequest(read(), firstBase, head).Readiness; !verdict.Passed {
		t.Fatalf("the database lifetime invalidated retained evidence: %+v", verdict)
	}

	live.BaseSHA = secondBase
	stale := read()
	if stale.Status != "stale" || stale.Run != nil || stale.HeadSHA != head || stale.BaseSHA != secondBase {
		t.Fatalf("previous result remained current: %+v", stale)
	}
	if verdict := postgresrehearsal.AssessPullRequest(stale, firstBase, head).Readiness; verdict.Passed ||
		verdict.Status != "stale" || verdict.Code != "commit_pair_changed" {
		t.Fatalf("gate accepted old evidence after a base-only advance: %+v", verdict)
	}
	poll()
	if last := published[len(published)-1]; last.Status != "stale" || last.BaseSHA != secondBase || last.HeadSHA != head || last.Run != nil || started != 1 {
		t.Fatalf("previous green check was not invalidated first: %+v, starts=%d", last, started)
	}
	poll()
	execute()
	poll()
	second := read()
	if second.Status != "failed" || second.Run == nil || second.Run.Step != "base_smoke" ||
		second.Run.BaseSmoke == nil || second.Run.BaseSmoke.SQLState != "42703" ||
		second.Run.CleanedAt == nil || second.Run.RunID == first.Run.RunID ||
		second.Run.DatabaseID == first.Run.DatabaseID || started != 2 {
		t.Fatalf("replacement result: %+v, starts=%d", second, started)
	}
	if verdict := postgresrehearsal.AssessPullRequest(second, secondBase, head).Readiness; verdict.Passed ||
		verdict.Status != "failed" || verdict.Code != "runtime_incompatible" {
		t.Fatalf("gate lost the new pair's SQL failure: %+v", verdict)
	}

	live.BaseSHA = firstBase
	poll()
	poll()
	returned := read()
	if returned.Status != "passed" || returned.Run == nil || returned.Run.RunID != first.Run.RunID || started != 2 {
		t.Fatalf("returning to an earlier pair duplicated its run: %+v, starts=%d", returned, started)
	}
	if run, err := store.Get(ctx, app.AccountID, app.ID, second.Run.RunID); err != nil || run.Status != "failed" {
		t.Fatalf("historical run: %+v %v", run, err)
	}

	if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_migration_rehearsals SET cleaned_at=now()-interval '15 days' WHERE run_id=$1", first.Run.RunID); err != nil {
		t.Fatal(err)
	}
	if err := store.prune(ctx); err != nil {
		t.Fatal(err)
	}
	if verdict := postgresrehearsal.AssessPullRequest(read(), firstBase, head).Readiness; verdict.Passed ||
		verdict.Status != "expired" || verdict.Code != "rehearsal_evidence_expired" {
		t.Fatalf("gate accepted pruned evidence: %+v", verdict)
	}
}

func TestPostgresMigrationPullRequestDistinguishesCapacity(t *testing.T) {
	run := api.PostgresMigrationRehearsal{Status: "failed", Code: "database_quota_exceeded"}
	status, code := managedRunConclusion(run)
	if status != "blocked" || code != run.Code || !exposesMigrationRun(status, code) {
		t.Fatalf("got %s %s", status, code)
	}
}
