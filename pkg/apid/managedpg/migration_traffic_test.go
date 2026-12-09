package managedpg

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func TestManagedMigrationTrafficRehearsal(t *testing.T) {
	catalog, backend := openMigrationRehearsalTest(t)
	store := NewMigrationRehearsalStore(catalog)
	worker := MigrationRehearsalWorker{Store: store, Databases: backend, Logger: slog.Default(),
		Ownership: func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil }}
	account, app := uuid.NewString(), uuid.NewString()
	sourceDB := uuid.NewString()
	baseSHA, headSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const tableDefinition = "CREATE TABLE orders (id integer PRIMARY KEY, quantity integer NOT NULL);"
	const migration = "BEGIN; CREATE INDEX orders_by_quantity ON orders(quantity); SELECT pg_sleep(1.2); COMMIT;"
	base := postgresrehearsal.PRSource{
		Config: &postgresrehearsal.PRConfig{SourceDatabaseID: sourceDB},
		Traffic: &postgresrehearsal.TrafficWorkload{
			ReadSQL: "SELECT quantity FROM orders WHERE id=1", WriteSQL: "UPDATE orders SET quantity=quantity+1 WHERE id=1",
		},
		Migrations: map[string]string{"001.sql": tableDefinition},
		Fixture:    "INSERT INTO orders VALUES (1, 3);",
		Smoke:      "SELECT quantity=3 FROM orders WHERE id=1",
	}
	head := postgresrehearsal.PRSource{
		Migrations: map[string]string{"001.sql": tableDefinition, "002.sql": migration},
		Smoke:      "SELECT quantity=3 AND to_regclass('public.orders_by_quantity') IS NOT NULL FROM orders WHERE id=1",
	}
	run := func() api.PostgresMigrationPullRequest {
		t.Helper()
		request, err := postgresrehearsal.BuildPRPlan(base, head, uuid.NewString(), baseSHA, headSHA)
		if err != nil {
			t.Fatal(err)
		}
		risks, truncated := hostedMigrationLockRisks(base, head, "apps/shop")
		traffic := hostedTrafficPlan(base, head, "apps/shop", risks, truncated)
		receipt, err := store.StartHosted(t.Context(), account, app, request, HostedMigrationOptions{Traffic: traffic}, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = backend.DeleteMigrationRehearsalDatabase(context.Background(), account, receipt.DatabaseID)
		})
		if err := worker.executeNext(t.Context()); err != nil {
			t.Fatal(err)
		}
		result, err := store.Get(t.Context(), account, app, receipt.RunID)
		if err != nil || result.Status != "passed" {
			t.Fatalf("regular rehearsal and smoke checks should pass after rolled-back workload writes: %+v, %v", result, err)
		}
		view := api.PostgresMigrationPullRequest{BaseSHA: baseSHA, HeadSHA: headSHA, Status: result.Status, Run: &result}
		if key, err := (&MigrationPullRequests{Runs: store}).populateTraffic(t.Context(), &view); err != nil || key == "" {
			t.Fatalf("traffic evidence unavailable: %q, %v", key, err)
		}
		if err := worker.cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}
		return view
	}

	locked := run()
	traffic := locked.Traffic
	if traffic == nil || traffic.Outcome != api.PostgresMigrationTrafficMeasured || traffic.Path != "apps/shop/migrations/002.sql" ||
		traffic.LockBudgetMS != api.PostgresMigrationTrafficLockBudgetMS || traffic.Baseline == nil || traffic.During == nil {
		t.Fatalf("unexpected traffic result: %+v", traffic)
	}
	for _, sample := range []*api.PostgresMigrationTrafficSample{traffic.Baseline.Read, traffic.Baseline.Write, traffic.During.Read} {
		if sample == nil || sample.Status != "completed" || sample.LockWaitObserved || sample.BlockedByMigration {
			t.Fatalf("read and baseline operations should complete without a lock wait: %+v", sample)
		}
	}
	if write := traffic.During.Write; write == nil || write.Status != "lock_timeout" || write.SQLState != "55P03" ||
		!write.LockWaitObserved || !write.BlockedByMigration {
		t.Fatalf("write should hit the lock budget behind the migration backend: %+v", write)
	}
	if budget := locked.TrafficBudget; budget == nil || budget.Code != api.PostgresMigrationTrafficLockTimeout ||
		budget.Operation != "write" || budget.Path != traffic.Path {
		t.Fatalf("retained evidence should identify the lock timeout violation: %+v", budget)
	}
	if verdict := postgresrehearsal.AssessPullRequest(locked, baseSHA, headSHA).RequireTrafficBudget().Readiness; verdict.Passed ||
		verdict.Code != api.PostgresMigrationTrafficLockTimeout {
		t.Fatalf("lock timeout cleared required traffic gate: %+v", verdict)
	}

	// This migration overlaps both statements without locking the orders table.
	head.Migrations["002.sql"] = "CREATE TABLE unrelated(id int); SELECT pg_sleep(0.5); CREATE INDEX orders_by_quantity ON unrelated(id);"
	var maxExtraMS int64 = 1200
	base.Traffic.Budget = &postgresrehearsal.TrafficBudgetLimits{MaxReadExtraMS: &maxExtraMS, MaxWriteExtraMS: &maxExtraMS}
	passing := run()
	if verdict := postgresrehearsal.AssessPullRequest(passing, baseSHA, headSHA).RequireTrafficBudget().Readiness; !verdict.Passed ||
		verdict.Code != api.PostgresMigrationTrafficBudgetPassed {
		t.Fatalf("both overlapping queries should clear the retained policy: %+v, traffic %+v", verdict, passing.Traffic)
	}
	base.Traffic.WriteSQL = "UPDATE orders SET nonexistent_column=1"
	unavailable := run().Traffic
	if unavailable == nil || unavailable.Outcome != api.PostgresMigrationTrafficNotMeasured || unavailable.Code != "baseline_failed" ||
		unavailable.During != nil || unavailable.Baseline == nil || unavailable.Baseline.Write == nil ||
		unavailable.Baseline.Write.SQLState != "42703" {
		t.Fatalf("bad workload should preserve baseline diagnostics independently of the migration verdict: %+v", unavailable)
	}

	// Both files have an index advisory. The first probe overlaps successfully
	// on an unrelated table and only the second blocks the workload.
	base.Migrations["001.sql"] = tableDefinition + " CREATE TABLE inventory(id int);"
	head.Migrations["001.sql"] = base.Migrations["001.sql"]
	head.Migrations["002.sql"] = "CREATE INDEX inventory_idx ON inventory(id); SELECT pg_sleep(0.6);"
	head.Migrations["003.sql"] = migration
	base.Traffic.Coverage = api.PostgresMigrationTrafficAllFlagged
	base.Traffic.WriteSQL = "UPDATE orders SET quantity=quantity+1 WHERE id=1"
	allFlagged := run()
	verdict := postgresrehearsal.AssessPullRequest(allFlagged, baseSHA, headSHA).RequireTrafficBudget().Readiness
	coverage := allFlagged.TrafficCoverage
	if verdict.Passed || verdict.Code != api.PostgresMigrationTrafficLockTimeout ||
		allFlagged.TrafficBudget == nil || allFlagged.TrafficBudget.Path != "apps/shop/migrations/003.sql" || allFlagged.TrafficBudget.Operation != "write" ||
		coverage == nil || len(coverage.Files) != 2 || coverage.Files[0].Status != "passed" ||
		coverage.Files[1].Status != "failed" || coverage.Files[1].Traffic == nil ||
		coverage.Files[1].Traffic.During == nil || coverage.Files[1].Traffic.During.Write == nil || coverage.Files[1].Traffic.During.Write.SQLState != "55P03" {
		t.Fatalf("later file's lock timeout did not fail the hosted gate: %+v, budget %+v, coverage %+v", verdict, allFlagged.TrafficBudget, coverage)
	}
}

func TestManagedMigrationNamedTrafficRehearsal(t *testing.T) {
	catalog, backend := openMigrationRehearsalTest(t)
	store := NewMigrationRehearsalStore(catalog)
	account, app, runID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	baseSHA, headSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const definitions = "CREATE TABLE orders(id int PRIMARY KEY); CREATE TABLE inventory(id int PRIMARY KEY);"
	const migration = "BEGIN; CREATE INDEX inventory_by_id ON inventory(id); SELECT pg_sleep(1.2); COMMIT;"
	base := postgresrehearsal.PRSource{
		Config: &postgresrehearsal.PRConfig{SourceDatabaseID: uuid.NewString()},
		Traffic: &postgresrehearsal.TrafficWorkload{Coverage: api.PostgresMigrationTrafficAllFlagged, Workloads: []postgresrehearsal.NamedTrafficWorkload{
			{Name: "checkout", ReadSQL: "SELECT id FROM orders", WriteSQL: "UPDATE orders SET id=id WHERE id=1"},
			{Name: "inventory-sync", ReadSQL: "SELECT id FROM inventory", WriteSQL: "UPDATE inventory SET id=id WHERE id=1"},
		}},
		Migrations: map[string]string{"001.sql": definitions},
		Fixture:    "INSERT INTO orders VALUES (1); INSERT INTO inventory VALUES (1);",
		Smoke:      "SELECT count(*)=1 FROM inventory;",
	}
	head := postgresrehearsal.PRSource{
		Migrations: map[string]string{"001.sql": definitions, "002.sql": migration},
		Smoke:      "SELECT to_regclass('public.inventory_by_id') IS NOT NULL;",
	}
	request, err := postgresrehearsal.BuildPRPlan(base, head, runID, baseSHA, headSHA)
	if err != nil {
		t.Fatal(err)
	}
	risks, truncated := hostedMigrationLockRisks(base, head, "apps/orders")
	plans := postgresrehearsal.PlanNamedTraffic(base.Traffic, postgresrehearsal.CandidateMigrationNames(base, head), "apps/orders", risks, truncated)
	initial, err := store.StartHosted(t.Context(), account, app, request, HostedMigrationOptions{TrafficWorkloads: plans}, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	worker := MigrationRehearsalWorker{Store: store, Databases: backend, Logger: slog.Default(),
		Ownership: func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil }}
	t.Cleanup(func() {
		current, _ := store.Get(context.Background(), account, app, runID)
		_, _ = backend.DeleteMigrationRehearsalDatabase(context.Background(), account, initial.DatabaseID)
		if current.DatabaseID != "" && current.DatabaseID != initial.DatabaseID {
			_, _ = backend.DeleteMigrationRehearsalDatabase(context.Background(), account, current.DatabaseID)
		}
	})
	if err := worker.executeNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	run, err := store.Get(t.Context(), account, app, runID)
	if err != nil || run.Status != "passed" || run.DatabaseID == initial.DatabaseID || run.TestedPostgresMajor != 16 {
		t.Fatalf("expected a smoke pass on a separate reservation for each case: %+v (%v)", run, err)
	}
	var firstExists bool
	if err := catalog.QueryRow(t.Context(), "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", testMigrationDatabaseName(initial.DatabaseID)).Scan(&firstExists); err != nil || firstExists {
		t.Fatalf("first workload database survived rotation: %t (%v)", firstExists, err)
	}
	view := api.PostgresMigrationPullRequest{App: "orders", PR: 42, AppRoot: "apps/orders", BaseSHA: baseSHA, HeadSHA: headSHA,
		Status: run.Status, Run: &run, TrafficSetup: postgresrehearsal.DescribeTrafficSetup("apps/orders", base, nil, nil)}
	if _, err := (&MigrationPullRequests{Runs: store}).populateTraffic(t.Context(), &view); err != nil {
		t.Fatal(err)
	}
	completeTrafficBudget(&view)
	postgresrehearsal.AttachTrafficWorkloadReplayArgs(&view)
	cases, budget := view.TrafficWorkloads, view.TrafficBudget
	verdict := postgresrehearsal.AssessPullRequest(view, baseSHA, headSHA).RequireTrafficBudget().Readiness
	if len(cases) != 2 || cases[0].Name != "checkout" || cases[0].Status != "passed" ||
		cases[1].Name != "inventory-sync" || cases[1].Status != "failed" || len(cases[1].ReplayArgs) == 0 ||
		budget == nil || budget.Workload != "inventory-sync" || budget.Operation != "write" || budget.Path != "apps/orders/migrations/002.sql" ||
		verdict.Passed || verdict.Code != api.PostgresMigrationTrafficLockTimeout {
		t.Fatalf("wrong workload failure and exact replay: %+v, budget %+v, verdict %+v", cases, budget, verdict)
	}
	if err := worker.cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	cleaned, err := store.Get(t.Context(), account, app, runID)
	if err != nil || cleaned.CleanedAt == nil || cleaned.DatabaseID != run.DatabaseID {
		t.Fatalf("last workload did not follow normal cleanup: %+v (%v)", cleaned, err)
	}
}
