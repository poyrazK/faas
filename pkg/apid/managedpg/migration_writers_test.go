package managedpg

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresMigrationHostedWriterAdvisory(t *testing.T) {
	catalog, database := openMigrationPullRequestTest(t)
	ctx := t.Context()
	app := state.App{ID: uuid.NewString(), AccountID: uuid.NewString(), Slug: "orders", RootDir: "apps/orders"}
	binding := state.GitHubBinding{AppID: app.ID, AccountID: app.AccountID, BindingID: uuid.NewString(),
		InstallID: 17, RepoID: 39, RepoFullName: "acme/orders", ProductionBranch: "main"}
	if _, err := catalog.Exec(ctx, "INSERT INTO apps(id) VALUES($1)", app.ID); err != nil {
		t.Fatal(err)
	}
	live := ci.PullRequestState{Number: 42, State: "open", BaseBranch: "main",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
		BaseRepositoryID: binding.RepoID, HeadRepositoryID: binding.RepoID,
		BaseRepository: binding.RepoFullName, HeadRepository: binding.RepoFullName}
	rollout, err := ParseRollout("pilot", app.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMigrationRehearsalStore(catalog)
	sourceID := uuid.NewString()
	var requests []api.PostgresMigrationRehearsal
	var published []api.PostgresMigrationPullRequest
	p := MigrationPullRequests{
		Runs: store, Apps: rehearsalAppFixture{app, binding}, Rollout: rollout,
		Resolve: func(context.Context, state.GitHubBinding, int64) (ci.PullRequestState, error) { return live, nil },
		Source: func(_ context.Context, _ state.GitHubBinding, _, _ string, base bool) (postgresrehearsal.PRSource, error) {
			source := postgresrehearsal.PRSource{
				Migrations: map[string]string{"001.sql": "CREATE TABLE orders(id integer PRIMARY KEY, quantity integer)"},
				Smoke:      "SELECT quantity = 1 FROM orders WHERE id = 1",
			}
			if base {
				source.Config = &postgresrehearsal.PRConfig{SourceDatabaseID: sourceID}
				source.Fixture = "INSERT INTO orders VALUES (1, 1)"
			} else {
				source.Migrations["002.sql"] = "ALTER TABLE orders ALTER COLUMN quantity TYPE bigint"
				source.WriterFixtures = map[string]string{"rehearsal/writers/002.json": `{"cases":[
					{"name":"both-columns","write_sql":"UPDATE orders SET quantity = NULL, quantity_bigint = NULL WHERE id = 1","read_sql":"SELECT quantity IS NULL FROM orders WHERE id = 1"},
					{"name":"old-writer","write_sql":"UPDATE orders SET quantity = NULL WHERE id = 1","read_sql":"SELECT quantity IS NULL FROM orders WHERE id = 1"}
				]}`}
			}
			return source, nil
		},
		SourceMajor: func(context.Context, string, string, string) (int, error) { return 16, nil },
		Start: func(ctx context.Context, app state.App, plan api.PostgresMigrationRehearsalRequest, options HostedMigrationOptions) (api.PostgresMigrationRehearsal, error) {
			run, err := store.StartHosted(ctx, app.AccountID, app.ID, plan, options, func() error { return nil })
			if err == nil {
				requests = append(requests, run)
				t.Cleanup(func() {
					_, _ = database.DeleteMigrationRehearsalDatabase(context.WithoutCancel(ctx), app.AccountID, run.DatabaseID)
				})
			}
			return run, err
		},
		Publish: func(_ context.Context, _ state.GitHubBinding, _ state.App, _ ci.PullRequestState, result api.PostgresMigrationPullRequest) error {
			published = append(published, result)
			return nil
		},
	}
	worker := MigrationRehearsalWorker{Store: store, Databases: database,
		Ownership: func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil }}
	poll := func() {
		t.Helper()
		for range 2 {
			if err := p.Track(ctx, binding, live.Number); err != nil {
				t.Fatal(err)
			}
		}
		if worked, err := p.next(ctx); !worked || err != nil {
			t.Fatalf("reconcile: %t %v", worked, err)
		}
	}
	read := func() api.PostgresMigrationPullRequest {
		t.Helper()
		result, err := p.Get(ctx, app, binding, live.Number)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	poll()
	poll()
	if len(requests) != 1 {
		t.Fatalf("expected only the primary queued run: %+v", requests)
	}
	if err := worker.executeNext(ctx); err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	primary := read()
	if len(requests) != 1 || primary.Status != "passed" || primary.WriterCompatibility == nil ||
		primary.WriterCompatibility.Status != "pending" || primary.WriterCompatibility.RunID != "" {
		t.Fatalf("published primary without admitting a second database before cleanup: %+v, %v", primary, requests)
	}
	if err := worker.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	if len(requests) != 2 || requests[0].DatabaseID == requests[1].DatabaseID ||
		requests[1].RunID != postgresrehearsal.WriterRehearsalID(requests[0].RunID) {
		t.Fatalf("expected exactly one separate writer attempt: %+v", requests)
	}
	pending := read()
	const migration = "apps/orders/migrations/002.sql"
	pendingGate := postgresrehearsal.AssessPullRequest(pending, live.BaseSHA, live.HeadSHA).RequireWriterCompatibility(migration)
	if pending.WriterCompatibility == nil || pending.WriterCompatibility.Code != "writer_rehearsal_queued" ||
		pendingGate.Readiness.Status != "pending" || pendingGate.Readiness.Code != "writer_rehearsal_queued" {
		t.Fatalf("expected an advisory and a pending writer gate: %+v", pendingGate)
	}
	if err := worker.executeNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	poll()
	result := read()
	writers := result.WriterCompatibility
	if result.Run.RunID != requests[0].RunID || result.Status != "passed" ||
		!postgresrehearsal.AssessPullRequest(result, live.BaseSHA, live.HeadSHA).Readiness.Passed ||
		writers == nil || writers.Status != "failed" || writers.RunID != requests[1].RunID ||
		len(writers.Cases) != 2 || writers.Cases[0].Status != "passed" || writers.Cases[1].Code != "writer_parity_mismatch" {
		t.Fatalf("writer failure changed or lost the primary verdict: %+v, writers %+v", result, writers)
	}
	gated := postgresrehearsal.AssessPullRequest(result, live.BaseSHA, live.HeadSHA).RequireWriterCompatibility(migration)
	if gated.Readiness.Passed || gated.Readiness.Status != "failed" || gated.Readiness.Code != "writer_cases_failed" {
		t.Fatalf("failed writer evidence did not fail the required gate: %+v", gated)
	}
	if args := writers.Cases[1].VerifyArgs; !slices.Contains(args, live.HeadSHA) ||
		!slices.Contains(args, "old-writer") || !slices.Contains(args, "apps/orders/migrations/002.sql") {
		t.Fatalf("expected a commit-pinned writer rerun: %q", args)
	}
	live.State = "closed"
	retained, err := p.GetRetainedWriterEvidence(ctx, app, binding, live.Number, live.BaseSHA, live.HeadSHA)
	retainedGate := postgresrehearsal.AssessPullRequest(retained, live.BaseSHA, live.HeadSHA).RequireWriterCompatibility(migration)
	if err != nil || retained.WriterCompatibility == nil || retained.WriterCompatibility.RunID != requests[1].RunID || len(retained.WriterCompatibility.Cases) != 2 ||
		retainedGate.Readiness.Code != "writer_cases_failed" || !slices.Equal(retained.WriterCompatibility.Cases[1].VerifyArgs, writers.Cases[1].VerifyArgs) {
		t.Fatalf("expected the closed PR's exact writer evidence: %+v, %v", retained, err)
	}
	changedHead, err := p.GetRetainedWriterEvidence(ctx, app, binding, live.Number, live.BaseSHA, strings.Repeat("c", 40))
	if err != nil || changedHead.Code != "commit_pair_changed" || changedHead.Run != nil || changedHead.WriterCompatibility != nil {
		t.Fatalf("mismatched commit pair resolved retained evidence: %+v, %v", changedHead, err)
	}
	movedRoot := app
	movedRoot.RootDir = "apps/moved"
	changedRoot, err := p.GetRetainedWriterEvidence(ctx, movedRoot, binding, live.Number, live.BaseSHA, live.HeadSHA)
	if err != nil || changedRoot.Code != "rehearsal_source_unverified" || changedRoot.Run != nil || changedRoot.WriterCompatibility != nil {
		t.Fatalf("changed app root resolved retained evidence: %+v, %v", changedRoot, err)
	}
	live.State = "open"

	last := published[len(published)-1]
	if last.Status != "passed" || last.WriterCompatibility == nil || last.WriterCompatibility.Status != "failed" {
		t.Fatalf("advisory was not published with the primary verdict: %+v", last)
	}
	poll()
	if len(requests) != 2 {
		t.Fatalf("completed writer advisory was admitted again: %+v", requests)
	}
	live.HeadSHA = strings.Repeat("c", 40)
	if moved := read(); moved.WriterCompatibility != nil || moved.Run != nil {
		t.Fatalf("writer evidence leaked to a moved pull request: %+v", moved)
	}
}
