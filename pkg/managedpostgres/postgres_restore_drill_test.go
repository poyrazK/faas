package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type restoreDrillTestProvider struct {
	fakeProvider
	query      ReadOnlyQueryRequest
	queryErr   error
	policyOnly bool
}

func (p *restoreDrillTestProvider) QueryReadOnly(_ context.Context, query ReadOnlyQueryRequest) (ReadOnlyQueryResult, error) {
	p.query = query
	return ReadOnlyQueryResult{}, p.queryErr
}

func (p *restoreDrillTestProvider) ObserveHistoryRetention(context.Context, string) (HistoryRetentionObservation, error) {
	observation := HistoryRetentionObservation{Scope: "fixture", Seconds: testSpec().RestoreWindowSeconds}
	if !p.policyOnly {
		observation.OldestRecoverableAt = time.Unix(1, 0)
	}
	return observation, nil
}

func (*restoreDrillTestProvider) SetHistoryRetention(context.Context, string, int64) error {
	panic("restore drill planning must only observe retention")
}

func TestPostgresRestoreDrillPlanRejectsBackendWithoutSQL(t *testing.T) {
	store, _, ctx, account := postgresStoreFixture(t)
	provider := &fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady}
	now := time.Now().UTC()
	clock := now.Add(-time.Minute)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "pitr-only", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	clock = now
	point := now.Add(-30 * time.Second)
	plan, err := service.PlanRestoreDrill(ctx, account, source.ID, api.ManagedPostgresRestoreDrillPlanRequest{PointInTime: point}, nil)
	if err != nil || plan.Status != "blocked" || plan.Code != "restore_drill_backend_unsupported" || plan.NextAction != "review_restore_readiness" ||
		plan.RestoreReadiness == nil || plan.RestoreReadiness.Code != "restore_window_unknown" || plan.PointInTime != nil {
		t.Fatalf("unsupported drill plan: %+v, %v", plan, err)
	}
	req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: point}
	if _, created, err := service.StartRestoreDrill(ctx, account, source.ID, req, nil); created || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported drill start: created=%t, err=%v", created, err)
	}
}

func TestPostgresRestoreDrillIsResumableAndCleansUp(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
	provider := &restoreDrillTestProvider{fakeProvider: fakeProvider{
		capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true,
	}}
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := now.Add(-time.Hour)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "drill-source", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	clock = now
	planRequest := api.ManagedPostgresRestoreDrillPlanRequest{ExpectTable: "public.orders"}
	plan, err := service.PlanRestoreDrill(ctx, account, source.ID, planRequest, nil)
	if err != nil || plan.Status != "ready" || plan.PointInTime == nil || !plan.PointInTime.Equal(clock.Add(-LatestRestoreLag)) ||
		plan.BranchCapacity == nil || plan.BranchCapacity.Available != 1 || provider.restoreCalls != 0 || provider.query.SQL != "" {
		t.Fatalf("read-only drill plan: %+v, %v", plan, err)
	}
	req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: now.Add(-time.Minute), ExpectTable: "public.orders"}
	admissions := 0
	admit := func(Database) error { admissions++; return nil }
	initial, created, err := service.StartRestoreDrill(ctx, account, source.ID, req, admit)
	if err != nil || !created || initial.Status != "running" || initial.Step != "restore" || initial.RunID != req.RunID {
		t.Fatalf("start: %+v %v %v", initial, created, err)
	}
	replay, created, err := service.StartRestoreDrill(ctx, account, source.ID, req, admit)
	if err != nil || created || replay.RunID != initial.RunID || admissions != 1 {
		t.Fatalf("replay: %+v created=%v admissions=%d err=%v", replay, created, admissions, err)
	}
	mismatch := req
	mismatch.ExpectTable = "public.items"
	if _, _, err := service.StartRestoreDrill(ctx, account, source.ID, mismatch, admit); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed retry returned %v", err)
	}
	if _, err := service.GetRestoreDrill(WithOwnership(ctx, uuid.NewString(), account), account, source.ID, req.RunID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read escaped org scope: %v", err)
	}
	claim, err := store.claimRestoreDrill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.claimRestoreDrill(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leased work was claimed twice: %v", err)
	}
	stale := claim
	stale.leaseToken = uuid.NewString()
	if err := store.saveRestoreDrill(ctx, stale, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale worker saved: %v", err)
	}
	workerCtx := WithOwnership(ctx, claim.org, claim.policySubject)
	if deferred, err := service.advanceRestoreDrill(workerCtx, &claim); err != nil || deferred || claim.Step != "check" {
		t.Fatalf("restore: %+v deferred=%v err=%v", claim.ManagedPostgresRestoreDrillRun, deferred, err)
	}
	if err := store.saveRestoreDrill(ctx, claim, false); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Get(ctx, account, claim.targetID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("temporary drill copy visible: %v", err)
	}
	if items, err := store.ListCustomerDatabases(ctx, account); err != nil || len(items) != 1 || items[0].ID != source.ID {
		t.Fatalf("list showed the temporary copy: %+v %v", items, err)
	}
	plan, err = service.PlanRestoreDrill(ctx, account, source.ID, planRequest, nil)
	if err != nil || plan.Status != "blocked" || plan.Code != "restore_drill_branch_limit" ||
		plan.BranchCapacity == nil || plan.BranchCapacity.Used != 1 || plan.BranchCapacity.Available != 0 {
		t.Fatalf("plan ignored the active private copy: %+v, %v", plan, err)
	}
	if err := service.sweepRestoreDrills(ctx, 4); err != nil {
		t.Fatal(err)
	}
	finished, err := service.GetRestoreDrill(ctx, account, source.ID, req.RunID)
	if err != nil || finished.Status != "passed" || finished.Step != "complete" || finished.CheckedAt == nil ||
		finished.CleanedAt == nil || finished.TimeToCheckMS == nil || finished.Code != "restore_drill_sql_check_passed" {
		t.Fatalf("completed: %+v %v", finished, err)
	}
	if provider.restoreCalls != 1 || provider.deleteCalls != 1 || provider.lastDelete.ResourceID != claim.targetID ||
		provider.query.ProviderResourceID != "restored-"+claim.targetID || provider.query.SQL != `SELECT 1 FROM "public"."orders" LIMIT 1` {
		t.Fatalf("unexpected copy operations: restores=%d deletes=%d query=%+v", provider.restoreCalls, provider.deleteCalls, provider.query)
	}
	if current, err := service.Get(ctx, account, source.ID); err != nil || current.State != StateReady || current.ProviderResourceID != source.ProviderResourceID {
		t.Fatalf("source changed: %+v %v", current, err)
	}
	previousRun := req.RunID
	if attempt, last := service.ReadRestoreDrillSummary(ctx, source); attempt == nil || attempt.RunID != previousRun ||
		last == nil || last.RunID != previousRun || last.CleanedAt == nil {
		t.Fatalf("missing first attempt or success: %+v %+v", attempt, last)
	}

	reconciler, err := NewReconciler(service, ReconcilerOptions{
		Now: func() time.Time { return clock }, IncludeProvisioning: func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	provider.queryErr = &QueryError{SQLState: "42P01", Message: "private table detail"}
	provider.deleteDone = false
	provider.provisionStatus = ProviderStatusPending
	req.RunID = uuid.NewString()
	if _, created, err := service.StartRestoreDrill(ctx, account, source.ID, req, nil); err != nil || !created {
		t.Fatalf("start failing drill: %v %v", created, err)
	}
	if err := reconciler.SweepRestoreDrills(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err := service.GetRestoreDrill(ctx, account, source.ID, req.RunID)
	if err != nil || pending.Step != "restore" || provider.restoreCalls != 2 {
		t.Fatalf("pending provider restore: %+v %v", pending, err)
	}
	provider.inspectStatus = ProviderStatusReady
	clock = clock.Add(time.Minute)
	if _, err := pool.Exec(ctx, "UPDATE managed_postgres_restore_drills SET retry_at=statement_timestamp() WHERE source_database_id=$1 AND run_id=$2", source.ID, req.RunID); err != nil {
		t.Fatal(err)
	}
	inspections := provider.inspectCalls
	if _, err := reconciler.Sweep(ctx); err != nil || provider.inspectCalls != inspections {
		t.Fatalf("the general lifecycle sweep tried to advance the pending drill: %v", err)
	}
	if err := reconciler.SweepRestoreDrills(ctx); err != nil || provider.inspectCalls != inspections+1 {
		t.Fatalf("the drill sweeper did not inspect the pending restore: %v", err)
	}
	failed, err := service.GetRestoreDrill(ctx, account, source.ID, req.RunID)
	if err != nil || failed.Status != "failed" || failed.Code != "restore_drill_sql_check_failed" ||
		failed.Step != "cleanup" || failed.CheckedAt != nil || failed.CleanedAt != nil {
		t.Fatalf("failed drill: %+v %v", failed, err)
	}
	if attempt, last := service.ReadRestoreDrillSummary(ctx, source); attempt == nil || attempt.RunID != req.RunID ||
		attempt.Status != "failed" || attempt.Step != "cleanup" || last == nil || last.RunID != previousRun {
		t.Fatalf("newer failure hidden by past success: %+v %+v", attempt, last)
	}
	gate, err := service.CheckRestoreDrill(ctx, account, source.ID, time.Hour)
	if err != nil || gate.Passed || gate.Status != "failed" || gate.LatestAttempt == nil || gate.LatestAttempt.RunID != req.RunID ||
		gate.LastSuccess == nil || gate.LastSuccess.RunID != previousRun {
		t.Fatalf("gate hidden behind a prior success: %+v %v", gate, err)
	}
	if _, err := service.CheckRestoreDrill(WithOwnership(ctx, uuid.NewString(), account), account, source.ID, time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("check escaped org scope: %v", err)
	}
	page, err := service.ListRestoreDrills(ctx, account, source.ID, 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].RunID != req.RunID || page.NextCursor != req.RunID ||
		page.Items[0].MatchesCurrentSource == nil || !*page.Items[0].MatchesCurrentSource {
		t.Fatalf("first page: %+v %v", page, err)
	}
	page, err = service.ListRestoreDrills(ctx, account, source.ID, 1, page.NextCursor)
	if err != nil || len(page.Items) != 1 || page.Items[0].RunID != previousRun || page.NextCursor != "" {
		t.Fatalf("second page: %+v %v", page, err)
	}
	if _, err := service.ListRestoreDrills(WithOwnership(ctx, uuid.NewString(), account), account, source.ID, 1, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("history escaped org scope: %v", err)
	}
	provider.deleteDone = true
	clock = clock.Add(time.Minute)
	if _, err := pool.Exec(ctx, "UPDATE managed_postgres_restore_drills SET retry_at=statement_timestamp() WHERE source_database_id=$1 AND run_id=$2", source.ID, req.RunID); err != nil {
		t.Fatal(err)
	}
	deletes := provider.deleteCalls
	if _, err := reconciler.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if provider.deleteCalls != deletes {
		t.Fatal("the general lifecycle sweep tried to delete the drill copy")
	}
	if err := reconciler.SweepRestoreDrills(ctx); err != nil {
		t.Fatal(err)
	}
	failed, err = service.GetRestoreDrill(ctx, account, source.ID, req.RunID)
	if err != nil || failed.Status != "failed" || failed.Step != "complete" || failed.CleanedAt == nil {
		t.Fatalf("cleanup after SQL failure: %+v %v", failed, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE managed_postgres_databases SET data_resource_id='new-data-resource' WHERE id=$1", source.ID); err != nil {
		t.Fatal(err)
	}
	if attempt, last := service.ReadRestoreDrillSummary(ctx, source); attempt != nil || last != nil {
		t.Fatalf("summary used an outdated data identity: %+v %+v", attempt, last)
	}
	history, err := service.ListRestoreDrills(ctx, account, source.ID, 0, "")
	if err != nil || len(history.Items) != 2 || history.Items[0].MatchesCurrentSource == nil || *history.Items[0].MatchesCurrentSource ||
		history.Items[1].MatchesCurrentSource == nil || *history.Items[1].MatchesCurrentSource {
		t.Fatalf("previous identity history: %+v %v", history, err)
	}
}

func TestPostgresRestoreDrillQueueLimit(t *testing.T) {
	store, _, ctx, account := postgresStoreFixture(t)
	provider := &restoreDrillTestProvider{fakeProvider: fakeProvider{
		capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true,
	}}
	clock := time.Now().UTC().Add(-time.Minute)
	service, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		Now: func() time.Time { return clock }, ProvisioningEnabled: func() bool { return true },
		MaxDatabasesPerAccount: func(context.Context, string) (int, error) { return 2, nil },
		MaxBranchesPerAccount:  func(context.Context, string) (int, error) { return 1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	sources := make([]Database, 2)
	for i, name := range []string{"orders", "payments"} {
		source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: name, Spec: testSpec()})
		if err != nil {
			t.Fatal(err)
		}
		sources[i] = source
	}
	clock = clock.Add(time.Minute)
	type attempt struct {
		source  string
		req     api.StartManagedPostgresRestoreDrillRequest
		created bool
		err     error
	}
	const contenders = 6
	results := make(chan attempt, contenders)
	for i := range contenders {
		go func() {
			id := sources[i%len(sources)].ID
			req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Second)}
			_, created, err := service.StartRestoreDrill(ctx, account, id, req, nil)
			results <- attempt{id, req, created, err}
		}()
	}
	var accepted attempt
	var admitted int
	for range contenders {
		result := <-results
		switch {
		case result.created && result.err == nil:
			admitted++
			accepted = result
		case !result.created && errors.Is(result.err, ErrRestoreDrillQueueFull):
		default:
			t.Errorf("unexpected admission result: %+v", result)
		}
	}
	if admitted != 1 {
		t.Fatalf("accepted %d concurrent runs, want 1", admitted)
	}
	if _, created, err := service.StartRestoreDrill(ctx, account, accepted.source, accepted.req, nil); err != nil || created {
		t.Fatalf("the full queue blocked an idempotent replay: created=%v err=%v", created, err)
	}
	plan, err := service.PlanRestoreDrill(ctx, account, sources[1].ID, api.ManagedPostgresRestoreDrillPlanRequest{}, nil)
	if err != nil || plan.Status != "blocked" || plan.Code != "restore_drill_queue_full" {
		t.Fatalf("plan ignored the full queue: %+v %v", plan, err)
	}
	if err := service.sweepRestoreDrills(ctx, 4); err != nil {
		t.Fatal(err)
	}
	next := accepted.req
	next.RunID = uuid.NewString()
	if _, created, err := service.StartRestoreDrill(ctx, account, sources[1].ID, next, nil); err != nil || !created {
		t.Fatalf("drill cleanup did not free the queue slot: created=%v err=%v", created, err)
	}
}
