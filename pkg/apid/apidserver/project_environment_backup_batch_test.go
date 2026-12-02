//go:build !no_pg

package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type environmentBatchBucketProvider struct{ apidserver.FakeObjectProvider }

func (p *environmentBatchBucketProvider) PresignConditionalPut(context.Context, string, objectstorage.SignRequest, objectstorage.ObjectWriteConditions) (objectstorage.SignedRequest, error) {
	return objectstorage.SignedRequest{}, objectstorage.ErrUnavailable
}

func TestProjectEnvironmentBackupBatchHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	pool, store, account := *e.Pool(), *e.Store(), *e.Acct()
	now := time.Now().UTC()
	service, catalog, registry := newRestoreDrillAPIService(t, pool, &restoreDrillAPIProvider{}, time.Now)
	bindings, err := managedpostgres.NewBindingService(registry, catalog, catalog, customRolesAPISink{}, managedpostgres.BindingServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	(*e.S()).WithManagedPostgres(service, nil, bindings, nil, nil, nil)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging", Protected: true}); err != nil {
		t.Fatal(err)
	}
	const env = "/v1/projects/shop/environments/staging"
	maxAge := int64((24 * time.Hour).Seconds())
	if _, err := pool.Exec(ctx, "UPDATE accounts SET email_verified_at=now() WHERE id=$1", account.ID); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPatch, env, api.UpdateProjectEnvironmentRequest{PromotionBackupMaxAgeSeconds: &maxAge}, nil); rec.Code != 200 {
		t.Fatalf("save policy: %d %s", rec.Code, rec.Body)
	}
	var databases []managedpostgres.Database
	for _, name := range []string{"orders", "reports"} {
		db, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: account.ID, Name: name, Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
		if err != nil {
			t.Fatal(err)
		}
		databases = append(databases, db)
	}
	for i, slug := range []string{"shop-api", "shop-admin", "shop-reports"} {
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: slug, WorkloadName: slug, Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		db := databases[i/2]
		_, created, err := catalog.ReserveBinding(ctx, managedpostgres.Binding{
			ID: uuid.NewString(), AccountID: account.ID, DatabaseID: db.ID, AppID: app.ID, Scope: "staging",
			EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite, State: managedpostgres.BindingStateProvisioning,
			CredentialGeneration: 1, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil || !created {
			t.Fatalf("reserve binding: created=%t, err=%v", created, err)
		}
	}
	exports, schedules, verifications, worker := startEnvironmentBackupRefreshWorkers(t, pool, databases...)
	e.EnableBackupRefreshForTest(t, exports, schedules, verifications)
	provider := &environmentBatchBucketProvider{}
	(*e.S()).WithObjectStorage(apidserver.ObjectRegistry(t, provider, provider, "external"))
	bucket := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, "/v1/apps/shop-api/buckets", map[string]any{"name": "backups"}, nil), http.StatusCreated)
	bucketApp, err := store.AppBySlug(ctx, "shop-api")
	if err != nil {
		t.Fatal(err)
	}
	for _, db := range databases {
		deliver, verify := backupCheckEvidenceFixture(t, pool, db, func() time.Time { return now })
		id, old := uuid.NewString(), now.Add(-48*time.Hour)
		deliver(id, old)
		verify(id, "passed", old.Add(-time.Minute), old, old.Add(time.Minute))
		if _, err := pool.Exec(ctx, `WITH configured AS (
			UPDATE native_postgres_backup_schedules SET bucket_id=$2, bucket_app_id=$3 WHERE database_id=$1 RETURNING database_id
		)
		UPDATE native_postgres_backup_verifications SET bucket_id=$2, bucket_app_id=$3
		WHERE database_id IN (SELECT database_id FROM configured)`, db.ID, bucket.ID, bucketApp.ID); err != nil {
			t.Fatal(err)
		}
	}

	readCheck := func(query string, headers map[string]string) api.ProjectEnvironmentBackupCheckResponse {
		t.Helper()
		rec := e.Do(t, http.MethodGet, env+"/backup-check"+query, nil, headers)
		var report api.ProjectEnvironmentBackupCheckResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &report); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("backup check: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return report
	}
	check := readCheck("", nil)
	action := check.BatchFollowUp
	if !check.InventoryComplete || check.Status != "blocked" || len(check.Databases) != 2 || len(check.Workloads) != 3 ||
		len(check.NextSteps) != 2 || len(check.Databases[0].Bindings)+len(check.Databases[1].Bindings) != 3 ||
		action == nil || action.Code != "plan_backup_refresh_batch" || action.EligibleDatabaseCount != 2 ||
		action.MCPTool != api.PlanEnvironmentPostgresBackupRefreshTool || action.MCPArgs.Project != "shop" || action.MCPArgs.Environment != "staging" ||
		!slices.Equal(action.CommandArgs, []string{"gregale", "environment", "backup-refresh", "plan", "shop", "staging", "--json"}) {
		t.Fatalf("backup check did not offer a single plan for two distinct databases: %+v, action=%+v", check, action)
	}
	for _, step := range check.NextSteps {
		if step.FollowUp == nil || step.FollowUp.Code != "plan_backup_refresh" || len(step.Bindings) == 0 {
			t.Fatalf("missing individual backup evidence: %+v", step)
		}
	}
	if explicit := readCheck("?max_age=24h", nil); explicit.BatchFollowUp != nil {
		t.Fatalf("explicit age suggested a saved-policy plan: %+v", explicit.BatchFollowUp)
	}
	readerToken, readerHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, account.ID, readerHash, "backup-read", []string{api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}); err != nil {
		t.Fatal(err)
	}
	readerCheck := readCheck("", map[string]string{"Authorization": "Bearer " + readerToken})
	if readerCheck.BatchFollowUp != nil || !readerCheck.InventoryComplete || len(readerCheck.NextSteps) != 2 {
		t.Fatalf("read-only backup check lost evidence or advertised a restricted plan: %+v", readerCheck)
	}

	const base = env + "/backup-refreshes/"
	rec := e.Do(t, http.MethodGet, base+"plan", nil, nil)
	var plan api.ProjectEnvironmentBackupBatchPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &plan); rec.Code != http.StatusOK || err != nil || plan.RefreshCount() != 2 || len(plan.Databases) != 2 {
		t.Fatalf("plan: %d %s (%v)", rec.Code, rec.Body, err)
	}
	for _, row := range plan.Databases {
		want := 1
		if row.DatabaseID == databases[0].ID {
			want = 2
		}
		if len(row.Bindings) != want || row.Plan == nil || row.Plan.BucketID != bucket.ID {
			t.Fatalf("reviewed database: %+v", row)
		}
	}
	request := api.StartManagedPostgresBackupRefreshRequest{PlanDigest: plan.PlanDigest}
	path := base + plan.BatchID
	wrong := api.StartManagedPostgresBackupRefreshRequest{PlanDigest: strings.Repeat("f", 64)}
	if rec := e.Do(t, http.MethodPost, path, wrong, nil); rec.Code != http.StatusConflict {
		t.Fatalf("accepted a different digest: %d %s", rec.Code, rec.Body)
	}
	if before := e.Do(t, http.MethodGet, path, nil, nil); before.Code != http.StatusNotFound {
		t.Fatalf("preview created a batch: %d %s", before.Code, before.Body)
	}
	read := func(method string, body any, want int) api.ProjectEnvironmentBackupBatch {
		t.Helper()
		rec := e.Do(t, method, path, body, nil)
		var batch api.ProjectEnvironmentBackupBatch
		if err := json.Unmarshal(rec.Body.Bytes(), &batch); rec.Code != want || err != nil || len(batch.Items) != 2 || batch.Plan.BatchID != plan.BatchID ||
			batch.Plan.PlanDigest != plan.PlanDigest || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("batch: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return batch
	}
	started := read(http.MethodPost, request, http.StatusAccepted)
	if started.State != "waiting" || started.Code != "queued" || started.Items[0].Refresh != nil {
		t.Fatalf("apply did not enqueue the batch: %+v", started)
	}

	// Queue another exact batch with a credential that is revoked before
	// dispatch. The original key can still consult its receipt.
	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	revokedKey, err := store.CreateAPIKey(ctx, account.ID, hash, "background-revocation", api.ScopesAdminOnly)
	if err != nil {
		t.Fatal(err)
	}
	revokedPath := base + uuid.NewString()
	if rec := e.Do(t, http.MethodPost, revokedPath, request, map[string]string{"Authorization": "Bearer " + plain}); rec.Code != http.StatusAccepted {
		t.Fatalf("queue second batch: %d %s", rec.Code, rec.Body)
	}
	if _, err := store.MarkAPIKeyRevoked(ctx, account.ID, revokedKey.ID); err != nil {
		t.Fatal(err)
	}

	startWorker := func() func() {
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.RunBackupBatchWorker(runCtx)
		}()
		stop := func() { cancel(); <-done }
		t.Cleanup(stop)
		return stop
	}
	stop := startWorker()
	wait := func(database string, done func(api.ProjectEnvironmentBackupBatch) bool) api.ProjectEnvironmentBackupBatch {
		t.Helper()
		until := time.Now().Add(90 * time.Second)
		var batch api.ProjectEnvironmentBackupBatch
		for time.Now().Before(until) {
			batch = read(http.MethodGet, nil, http.StatusOK)
			if done(batch) {
				return batch
			}
			if batch.Done() {
				t.Fatalf("batch ended before the expected state: %+v", batch)
			}
			advanceEnvironmentBackupRefresh(t, pool, database)
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("batch refresh did not reach the expected state: %+v", batch)
		return api.ProjectEnvironmentBackupBatch{}
	}
	firstID, secondID := started.Items[0].DatabaseID, started.Items[1].DatabaseID
	wait(firstID, func(batch api.ProjectEnvironmentBackupBatch) bool {
		return batch.Items[0].Refresh != nil && batch.Items[0].Refresh.State == "cleaning_up"
	})
	stop()
	worker.cleanupAllowed.Store(true)
	firstDone := wait(firstID, func(batch api.ProjectEnvironmentBackupBatch) bool {
		return batch.Items[0].Refresh != nil && batch.Items[0].Refresh.Done()
	})
	if firstDone.State != "waiting" || firstDone.Items[0].Refresh.State != "passed" || firstDone.Items[1].Refresh != nil || worker.archiveCount() != 1 {
		t.Fatalf("first child or persisted queue: %+v", firstDone)
	}

	single := readCheck("", nil)
	if single.BatchFollowUp != nil || len(single.NextSteps) != 1 || single.NextSteps[0].DatabaseID != secondID ||
		single.NextSteps[0].FollowUp == nil || single.NextSteps[0].FollowUp.Code != "plan_backup_refresh" {
		t.Fatalf("single remaining stale database lost its individual preview: %+v", single)
	}

	startWorker()
	finished := wait(secondID, api.ProjectEnvironmentBackupBatch.Done)
	if finished.State != "finished" || finished.Check == nil || !finished.Check.Ready() ||
		worker.archiveCount() != 2 || worker.captures.Load() != 2 {
		t.Fatalf("batch result after worker restart: %+v, captures=%d", finished, worker.captures.Load())
	}
	replayed := read(http.MethodPost, request, http.StatusAccepted)
	for i, item := range replayed.Items {
		if item.OperationID != started.Items[i].OperationID || item.Refresh == nil || item.Refresh.State != "passed" {
			t.Fatalf("replay changed an existing child: %+v", item)
		}
	}
	rec = e.Do(t, http.MethodGet, revokedPath, nil, nil)
	var revoked api.ProjectEnvironmentBackupBatch
	if err := json.Unmarshal(rec.Body.Bytes(), &revoked); rec.Code != http.StatusOK || err != nil || revoked.State != "blocked" ||
		revoked.Code != "authorization_changed" || len(revoked.Items) != 2 || revoked.Items[0].Refresh != nil || revoked.Items[1].Refresh != nil {
		t.Fatalf("revoked credential launched a child: %d %s (%v)", rec.Code, rec.Body, err)
	}
}
