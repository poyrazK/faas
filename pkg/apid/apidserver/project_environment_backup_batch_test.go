//go:build !no_pg

package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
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
	deleting := plan.Databases[0]
	bindingID := deleting.Bindings[0].BindingID
	if _, err := pool.Exec(ctx, "UPDATE managed_postgres_bindings SET state='deleting' WHERE id=$1", bindingID); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, http.MethodGet, base+"plan", nil, nil)
	var duringDelete api.ProjectEnvironmentBackupBatchPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &duringDelete); rec.Code != http.StatusOK || err != nil || duringDelete.RefreshCount() != 1 ||
		duringDelete.Databases[0].DatabaseID != deleting.DatabaseID || duringDelete.Databases[0].Action != "needs_attention" ||
		duringDelete.Databases[0].Code != "postgres_backup_binding_deleting" || duringDelete.Databases[0].FollowUp != nil {
		t.Fatalf("plan offered a refresh for a binding being removed: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if followUp := readCheck("", nil).BatchFollowUp; followUp != nil {
		t.Fatalf("backup check still counted a database with a deleting binding: %+v", followUp)
	}
	if rec := e.Do(t, http.MethodPost, path, request, nil); rec.Code != http.StatusConflict {
		t.Fatalf("started a batch after a reviewed binding began deletion: %d %s", rec.Code, rec.Body)
	}
	if _, err := pool.Exec(ctx, "UPDATE managed_postgres_bindings SET state='provisioning' WHERE id=$1", bindingID); err != nil {
		t.Fatal(err)
	}

	wrong := api.StartManagedPostgresBackupRefreshRequest{PlanDigest: strings.Repeat("f", 64)}
	if rec := e.Do(t, http.MethodPost, path, wrong, nil); rec.Code != http.StatusConflict {
		t.Fatalf("accepted a different digest: %d %s", rec.Code, rec.Body)
	}
	if before := e.Do(t, http.MethodGet, path, nil, nil); before.Code != http.StatusNotFound {
		t.Fatalf("preview created a batch: %d %s", before.Code, before.Body)
	}
	batchToken, batchHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	batchKey, err := store.CreateAPIKey(ctx, account.ID, batchHash, "background-rotation", api.ScopesAdminOnly)
	if err != nil {
		t.Fatal(err)
	}
	read := func(method string, body any, want int) api.ProjectEnvironmentBackupBatch {
		t.Helper()
		rec := e.Do(t, method, path, body, map[string]string{"Authorization": "Bearer " + batchToken})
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
			advanceEnvironmentBackupRefresh(ctx, t, pool, database)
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
	// The admitted batch should continue under the predecessor's grace window
	// when the key rotates between children.
	_, successorHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RotateAPIKey(ctx, account.ID, batchKey.ID, successorHash, "background-rotated", time.Hour); err != nil {
		t.Fatal(err)
	}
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

	stop = startWorker()
	finished := wait(secondID, api.ProjectEnvironmentBackupBatch.Done)
	if finished.State != "finished" || finished.Check == nil || !finished.Check.Ready() ||
		finished.Progress == nil || finished.Progress.EstimateStatus != "complete" || finished.Progress.VerifiedDatabases != 2 ||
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

	// A passing environment can deliberately review both late schedules.
	stop()
	warning := int64(4 * time.Hour / time.Second)
	if rec := e.Do(t, http.MethodPatch, env, api.UpdateProjectEnvironmentRequest{PromotionBackupWarnBeforeSeconds: &warning}, nil); rec.Code != http.StatusOK {
		t.Fatalf("save warning window: %d %s", rec.Code, rec.Body)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM native_postgres_backup_verifications WHERE database_id IN ($1, $2)", databases[0].ID, databases[1].ID); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	captured := at.Add(-22 * time.Hour)
	deadline := captured.Add(24 * time.Hour)
	for i, db := range databases {
		deliver, verify := backupCheckEvidenceFixtureForBucket(ctx, t, pool, db, time.Now, bucketApp.ID, bucket.ID)
		archiveID, delivered := uuid.NewString(), captured.Add(time.Minute)
		deliver(archiveID, delivered)
		runID := verify(archiveID, "passed", captured, delivered, at.Add(-time.Minute))
		if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET next_run_at=$2, retry_at=$2,
			last_manifest_sha256=(SELECT manifest_sha256 FROM native_postgres_backup_verifications WHERE database_id=$1 AND id=$3)
			WHERE database_id=$1`, db.ID, deadline.Add(time.Duration(i)*time.Hour), runID); err != nil {
			t.Fatal(err)
		}
	}
	fresh := readCheck("", nil)
	proactive := fresh.ProactiveBatchFollowUp
	if !fresh.Ready() || fresh.BatchFollowUp != nil || proactive == nil ||
		proactive.Code != "plan_at_risk_backup_refresh_batch" || proactive.EligibleDatabaseCount != 2 ||
		proactive.MCPTool != api.PlanEnvironmentPostgresBackupRefreshTool ||
		proactive.MCPArgs != (api.ProjectEnvironmentBackupBatchPlanArgs{Project: "shop", Environment: "staging", IncludeAtRisk: true}) ||
		!slices.Equal(proactive.CommandArgs, []string{"gregale", "environment", "backup-refresh", "plan", "shop", "staging", "--include-at-risk", "--json"}) {
		t.Fatalf("passing backup check did not offer the early batch: %+v", fresh)
	}
	if explicit := readCheck("?max_age=24h", nil); !explicit.Ready() || explicit.ProactiveBatchFollowUp != nil {
		t.Fatalf("explicit age offered a saved-policy batch: %+v", explicit)
	}
	if readOnly := readCheck("", map[string]string{"Authorization": "Bearer " + readerToken}); !readOnly.Ready() || readOnly.ProactiveBatchFollowUp != nil {
		t.Fatalf("read-only backup check offered a restricted batch: %+v", readOnly)
	}
	readPlan := func(query string) api.ProjectEnvironmentBackupBatchPlan {
		t.Helper()
		rec := e.Do(t, http.MethodGet, base+"plan"+query, nil, nil)
		var result api.ProjectEnvironmentBackupBatchPlan
		if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("preview batch with %q: %d %s (%v)", query, rec.Code, rec.Body, err)
		}
		return result
	}
	defaultPlan := readPlan("")
	if defaultPlan.IncludeAtRisk || defaultPlan.RefreshCount() != 0 {
		t.Fatalf("default plan included passing backups: %+v", defaultPlan)
	}
	optIn := "?include_at_risk=" + strconv.FormatBool(proactive.MCPArgs.IncludeAtRisk)
	early := readPlan(optIn)
	if !early.IncludeAtRisk || early.RefreshCount() != 2 || len(early.Databases) != 2 || early.PlanDigest == defaultPlan.PlanDigest {
		t.Fatalf("opt-in plan did not select both late schedules: %+v", early)
	}
	for _, row := range early.Databases {
		code, scheduledStart := api.BackupScheduleStartsAfterExpiry, deadline.Add(time.Hour)
		if row.DatabaseID == databases[0].ID {
			code, scheduledStart = api.BackupScheduleStartsAtExpiry, deadline
		}
		if row.Code != code || row.FreshUntil == nil || !row.FreshUntil.Equal(deadline) || row.Plan == nil ||
			!row.Plan.NextRunAt.Equal(scheduledStart) || row.Plan.BucketID != bucket.ID || row.Plan.BucketAppID != bucketApp.ID {
			t.Fatalf("opt-in plan lost the reviewed timing or destination: %+v", row)
		}
	}
	earlyPath := base + early.BatchID
	if rec := e.Do(t, http.MethodGet, earlyPath, nil, nil); rec.Code != http.StatusNotFound || worker.captures.Load() != 2 {
		t.Fatalf("at-risk preview created work: %d %s, captures=%d", rec.Code, rec.Body, worker.captures.Load())
	}
	if rec := e.Do(t, http.MethodPost, earlyPath, api.StartProjectEnvironmentBackupBatchRequest{PlanDigest: early.PlanDigest}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("submission accepted a different selection mode: %d %s", rec.Code, rec.Body)
	}
	earlyRequest := api.StartProjectEnvironmentBackupBatchRequest{
		PlanDigest: early.PlanDigest, ProjectEnvironmentBackupBatchPlanOptions: api.ProjectEnvironmentBackupBatchPlanOptions{IncludeAtRisk: true},
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules
		SET next_run_at=next_run_at+interval '5 minutes', retry_at=retry_at+interval '5 minutes' WHERE database_id=$1`, databases[1].ID); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPost, earlyPath, earlyRequest, nil); rec.Code != http.StatusConflict {
		t.Fatalf("submission accepted different reviewed timing: %d %s", rec.Code, rec.Body)
	}
	early = readPlan(optIn)
	earlyRequest.PlanDigest = early.PlanDigest
	rec = e.Do(t, http.MethodPost, base+early.BatchID, earlyRequest, nil)
	var queued api.ProjectEnvironmentBackupBatch
	if err := json.Unmarshal(rec.Body.Bytes(), &queued); rec.Code != http.StatusAccepted || err != nil ||
		!queued.Plan.IncludeAtRisk || queued.Plan.PlanDigest != early.PlanDigest || len(queued.Items) != 2 || queued.Code != "queued" {
		t.Fatalf("submit the exact at-risk plan: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if p := queued.Progress; p == nil || p.EstimateStatus != "unknown" || p.EstimateReason != "insufficient_history" ||
		p.TotalDatabases != 2 || p.VerifiedDatabases != 0 || p.EarliestReviewedExpiry == nil || !p.EarliestReviewedExpiry.Equal(deadline) {
		t.Fatalf("queued batch did not explain missing timing history: %+v", p)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_refreshes
		SET created_at=created_at-interval '31 days', delivered_at=delivered_at-interval '31 days',
		    finished_at=finished_at-interval '31 days'
		WHERE batch_id=$1 AND state='passed'`, started.Plan.BatchID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_refreshes
		(database_id, id, owner_id, org_id, policy_subject, configuration_id, plan_digest,
		 bucket_account_id, bucket_app_id, bucket_id, state, created_at, delivered_at, finished_at)
		SELECT database_id, gen_random_uuid(), owner_id, org_id, policy_subject, configuration_id, plan_digest,
		       bucket_account_id, bucket_app_id, bucket_id, 'passed', $2::timestamptz-interval '2 hours',
		       $2::timestamptz-interval '2 hours'+interval '20 seconds',
		       $2::timestamptz-interval '2 hours'+sample.factor*interval '1 minute'
		FROM native_postgres_backup_refreshes CROSS JOIN generate_series(1,3) AS sample(factor)
		WHERE batch_id=$1 AND state='passed'`, started.Plan.BatchID, at); err != nil {
		t.Fatal(err)
	}
	readProgress := func() *api.ProjectEnvironmentBackupBatchProgress {
		t.Helper()
		rec := e.Do(t, http.MethodGet, base+early.BatchID, nil, nil)
		var batch api.ProjectEnvironmentBackupBatch
		if err := json.Unmarshal(rec.Body.Bytes(), &batch); rec.Code != http.StatusOK || err != nil || batch.Progress == nil {
			t.Fatalf("read batch progress: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return batch.Progress
	}
	if p := readProgress(); p.EstimateStatus != "estimated" || p.RemainingMinSeconds == nil || *p.RemainingMinSeconds != 120 ||
		p.RemainingMaxSeconds == nil || *p.RemainingMaxSeconds != 360 {
		t.Fatalf("history did not produce the serial completion range: %+v", p)
	}
	if _, err := pool.Exec(ctx, "UPDATE native_postgres_backup_refresh_batches SET error_code='export_capacity_in_use' WHERE id=$1", early.BatchID); err != nil {
		t.Fatal(err)
	}
	if p := readProgress(); p.EstimateStatus != "unknown" || p.EstimateReason != "export_capacity_in_use" ||
		p.RemainingMinSeconds != nil || p.RemainingMaxSeconds != nil {
		t.Fatalf("capacity wait returned an estimate: %+v", p)
	}

	mailer := &environmentBackupExpiryTestMailer{failOnce: true}
	*(*e.S()).Mailer() = mailer
	sweepAt := time.Now().UTC().Add(time.Minute)
	(*e.S()).SweepEnvironmentBackupAlerts(ctx, sweepAt)
	const evidence = "Database "
	const earlyCommand = "gregale environment backup-refresh plan shop staging --include-at-risk --json"
	const checkCommand = "gregale environment backup-check shop staging --json"
	if len(mailer.messages) != 1 {
		t.Fatalf("expected the first warning email attempt: %+v", mailer.messages)
	}
	firstBody := mailer.messages[0].TextBody
	if preview, detail := strings.Index(firstBody, earlyCommand), strings.Index(firstBody, evidence); preview < 0 || detail < preview || !strings.Contains(firstBody, checkCommand) {
		t.Fatalf("warning lost a preview or backup check before the archive details: %s", firstBody)
	}
	if !strings.Contains(firstBody, "orders expires at ") || !strings.Contains(firstBody, "reports expires at ") ||
		strings.Count(firstBody, "Completion forecast unknown.") != 2 {
		t.Fatalf("warning did not explain both unknown forecasts: %s", firstBody)
	}
	const alerts = "/v1/projects/environments/backup-alerts"
	readAlerts := func(params string, headers map[string]string) api.ProjectEnvironmentBackupAlertPage {
		t.Helper()
		rec := e.Do(t, http.MethodGet, alerts+params, nil, headers)
		var page api.ProjectEnvironmentBackupAlertPage
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &page) != nil || !page.CoverageComplete {
			t.Fatalf("backup alerts: %d %s", rec.Code, rec.Body)
		}
		return page
	}
	assertAction := func(page api.ProjectEnvironmentBackupAlertPage, command string) {
		t.Helper()
		if len(page.Items) != 1 {
			t.Fatalf("expected one alert: %+v", page)
		}
		item := page.Items[0]
		if item.Status != "warning" || item.EnvironmentID != check.EnvironmentID || !item.FreshUntil.Equal(deadline) ||
			strings.Join(item.FollowUp.CommandArgs, " ") != command {
			t.Fatalf("unexpected warning or follow-up: %+v", item)
		}
	}
	batchAlert := readAlerts("?limit=1", nil)
	assertAction(batchAlert, earlyCommand)
	item := batchAlert.Items[0]
	if len(item.CompletionForecasts) != 2 || item.BackupCheckFollowUp == nil ||
		strings.Join(item.BackupCheckFollowUp.CommandArgs, " ") != checkCommand {
		t.Fatalf("batch preview hid per-database forecasts or backup check: %+v", item)
	}
	assertAction(readAlerts("", map[string]string{"Authorization": "Bearer " + readerToken}), checkCommand)
	if _, err := pool.Exec(ctx, "UPDATE native_postgres_backup_schedules SET next_run_at=$2 WHERE database_id=$1", databases[1].ID, deadline.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	(*e.S()).SweepEnvironmentBackupAlerts(ctx, sweepAt.Add(2*time.Minute))
	if len(mailer.messages) != 2 || mailer.messages[0].MessageID != mailer.messages[1].MessageID {
		t.Fatalf("warning retry changed its delivery identity: %+v", mailer.messages)
	}
	retryBody := mailer.messages[1].TextBody
	if !strings.Contains(retryBody, checkCommand) || strings.Contains(retryBody, earlyCommand) || !strings.Contains(retryBody, "--run-id ") {
		t.Fatalf("warning retry did not use the current schedule and preserve evidence: %s", retryBody)
	}
	assertAction(readAlerts("", nil), checkCommand)

	shortWindow := int64(time.Hour / time.Second)
	if rec := e.Do(t, http.MethodPatch, env, api.UpdateProjectEnvironmentRequest{PromotionBackupWarnBeforeSeconds: &shortWindow}, nil); rec.Code != http.StatusOK {
		t.Fatalf("narrow warning window: %d %s", rec.Code, rec.Body)
	}
	(*e.S()).SweepEnvironmentBackupAlerts(ctx, sweepAt.Add(3*time.Minute))
	if page := readAlerts("", nil); len(page.Items) != 0 {
		t.Fatalf("narrow warning window did not resolve the alert: %+v", page)
	}
	if rec := e.Do(t, http.MethodPatch, env, api.UpdateProjectEnvironmentRequest{PromotionBackupWarnBeforeSeconds: &warning}, nil); rec.Code != http.StatusOK {
		t.Fatalf("restore warning window: %d %s", rec.Code, rec.Body)
	}
	(*e.S()).SweepEnvironmentBackupAlerts(ctx, sweepAt.Add(4*time.Minute))
	assertAction(readAlerts("", nil), checkCommand)
	if len(mailer.messages) != 2 {
		t.Fatalf("reopening the warning repeated its email: %+v", mailer.messages)
	}

	other, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "other-shop"})
	if err != nil {
		t.Fatal(err)
	}
	otherEnv, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: account.ID, ProjectID: other.ID, Slug: "staging", Protected: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE project_environments SET promotion_backup_max_age_seconds=86400,
		promotion_backup_warn_before_seconds=14400, promotion_backup_policy_revision=1 WHERE id=$1`, otherEnv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO project_environment_backup_alerts
		(environment_id, org_id, policy_revision, warn_before_seconds, database_id, archive_id, stage, opened_at, available_at)
		SELECT e.id, p.org_id, e.promotion_backup_policy_revision, e.promotion_backup_warn_before_seconds,
		gen_random_uuid(), gen_random_uuid(), 'warning', now(), now()
		FROM project_environments e JOIN projects p ON p.id=e.project_id WHERE e.id=$1`, otherEnv.ID); err != nil {
		t.Fatal(err)
	}
	first := readAlerts("?limit=1", nil)
	if first.NextCursor == "" {
		t.Fatalf("missing cursor over two candidates: %+v", first)
	}
	second := readAlerts("?limit=1&cursor="+first.NextCursor, nil)
	if second.NextCursor != "" || len(first.Items)+len(second.Items) != 1 {
		t.Fatalf("pagination lost or duplicated current alerts: %+v, %+v", first, second)
	}
	if filtered := readAlerts("?environment_id="+otherEnv.ID, nil); len(filtered.Items) != 0 || filtered.NextCursor != "" {
		t.Fatalf("selector included a different environment: %+v", filtered)
	}

	limitedToken, limitedHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	limitedKey, err := store.CreateAPIKey(ctx, account.ID, limitedHash, "limited-backup-read", []string{
		api.ScopeAgent, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.(state.KeyProjectLimitStore).SetAPIKeyProjectLimit(ctx, limitedKey.ID, []string{project.ID}); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + limitedToken}
	limited := readAlerts("?limit=1", headers)
	assertAction(limited, checkCommand)
	if limited.NextCursor != "" {
		t.Fatalf("cursor revealed a candidate outside the project limit: %+v", limited)
	}
	if rec := e.Do(t, http.MethodGet, alerts+"?cursor="+first.NextCursor, nil, headers); rec.Code != http.StatusBadRequest {
		t.Fatalf("cursor crossed project scopes: %d %s", rec.Code, rec.Body)
	}
	org, err := store.CreateOrg(ctx, state.Org{Slug: "backup-alert-team", Name: "Backup Alert Team", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, account.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	orgAlerts := "/v1/orgs/" + org.Slug + "/projects/environments/backup-alerts"
	if rec := e.Do(t, http.MethodGet, orgAlerts, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("personal key reached an organization alert list: %d %s", rec.Code, rec.Body)
	}
	orgToken, orgHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateOrgAPIKey(ctx, org.ID, account.ID, orgHash, "org-backup-read", []string{
		api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead,
	}, nil); err != nil {
		t.Fatal(err)
	}
	orgHeaders := map[string]string{"Authorization": "Bearer " + orgToken}
	orgPage := e.Do(t, http.MethodGet, orgAlerts, nil, orgHeaders)
	var page api.ProjectEnvironmentBackupAlertPage
	if orgPage.Code != http.StatusOK || json.Unmarshal(orgPage.Body.Bytes(), &page) != nil ||
		!page.CoverageComplete || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("organization alert request included personal candidates: %d %s", orgPage.Code, orgPage.Body)
	}
	if rec := e.Do(t, http.MethodGet, orgAlerts+"?cursor="+first.NextCursor, nil, orgHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("cursor crossed organizations: %d %s", rec.Code, rec.Body)
	}
}
