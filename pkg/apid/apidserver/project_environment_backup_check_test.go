//go:build !no_pg

package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectEnvironmentBackupCheckHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	acct, store := *e.Acct(), *e.Store()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"staging", "empty"} {
		if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
			AccountID: acct.ID, ProjectID: project.ID, Slug: env, Protected: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	clock := time.Now().UTC().Truncate(time.Microsecond)
	provider := &restoreDrillAPIProvider{retentionSeconds: 3600, oldestRecoverable: clock.Add(-time.Hour)}
	service, catalog, registry := newRestoreDrillAPIService(t, *e.Pool(), provider, func() time.Time { return clock })
	bindingService, err := managedpostgres.NewBindingService(registry, catalog, catalog, customRolesAPISink{}, managedpostgres.BindingServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	(*e.S()).WithManagedPostgres(service, nil, bindingService, nil, nil, nil)
	db, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "orders", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatal(err)
	}
	otherDB, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "production-only", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatal(err)
	}
	bind := func(appID, databaseID, scope string) {
		t.Helper()
		_, created, err := catalog.ReserveBinding(ctx, managedpostgres.Binding{
			ID: uuid.NewString(), AccountID: acct.ID, DatabaseID: databaseID, AppID: appID, Scope: scope,
			EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite, State: managedpostgres.BindingStateProvisioning,
			CredentialGeneration: 1, CreatedAt: clock, UpdatedAt: clock,
		})
		if err != nil || !created {
			t.Fatalf("reserve binding: created=%t err=%v", created, err)
		}
	}
	// Neither workload has a deployment or desired configuration. The
	// destination bindings alone already identify its prepared databases.
	for _, slug := range []string{"shop-api", "shop-reports"} {
		app, err := store.CreateApp(ctx, state.App{
			AccountID: acct.ID, ProjectID: project.ID, Slug: slug, WorkloadName: slug, Type: state.AppTypeApp, Status: state.AppActive,
		})
		if err != nil {
			t.Fatal(err)
		}
		bind(app.ID, db.ID, "staging")
		bind(app.ID, otherDB.ID, state.DefaultEnvScope)
	}
	const environment = "/v1/projects/shop/environments/staging"
	const endpoint = environment + "/backup-check"
	for _, query := range []string{"", "?max_age=", "?max_age=0s"} {
		if rec := e.Do(t, http.MethodGet, endpoint+query, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid or missing threshold %q: %d %s", query, rec.Code, rec.Body)
		}
	}
	read := func(path, want, source string) api.ProjectEnvironmentBackupCheckResponse {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path, nil, nil)
		var report api.ProjectEnvironmentBackupCheckResponse
		err := json.Unmarshal(rec.Body.Bytes(), &report)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || err != nil ||
			report.Status != want || report.MaxAgeSource != source || report.ProjectID != project.ID || report.EnvironmentID == "" ||
			report.Code == "" || !report.InventoryComplete || strings.Contains(rec.Body.String(), otherDB.ID) {
			t.Fatalf("check %q: status=%d body=%s err=%v", want, rec.Code, rec.Body, err)
		}
		if want != "ready" && (report.FreshUntil != nil || report.SecondsRemaining != nil || report.FirstExpiringDatabaseID != "") {
			t.Fatalf("non-passing check reported a deadline: %s", rec.Body)
		}
		if (want == "blocked") != (len(report.NextSteps) > 0) {
			t.Fatalf("recovery steps did not match check status: %s", rec.Body)
		}
		return report
	}
	check := func(path, verdict, state, source string) api.ManagedPostgresBackupCheck {
		t.Helper()
		report := read(path, verdict, source)
		if report.Environment != "staging" || len(report.Workloads) != 2 || len(report.Databases) != 1 {
			t.Fatalf("incorrect destination inventory: %+v", report)
		}
		row := report.Databases[0]
		if row.BackupCheck.DatabaseID != db.ID || row.BackupCheck.Status != state || len(row.Bindings) != 2 {
			t.Fatalf("shared database verdict: %+v (%+v)", row, report.Workloads)
		}
		slugs := []string{row.Bindings[0].WorkloadSlug, row.Bindings[1].WorkloadSlug}
		slices.Sort(slugs)
		if !slices.Equal(slugs, []string{"shop-api", "shop-reports"}) {
			t.Fatalf("shared database verdict: %+v (%+v)", row, report.Workloads)
		}
		return row.BackupCheck
	}
	check(endpoint+"?max_age=1d", "blocked", "missing", "explicit")
	maxAge := int64(86400)
	if rec := e.Do(t, http.MethodPatch, environment, api.UpdateProjectEnvironmentRequest{PromotionBackupMaxAgeSeconds: &maxAge}, nil); rec.Code != http.StatusOK {
		t.Fatalf("set policy: %d %s", rec.Code, rec.Body)
	}
	missing := read(endpoint, "blocked", "policy")
	if timing := missing.Databases[0].ScheduleTiming; timing == nil || timing.Code != api.BackupScheduleMissing ||
		timing.FreshUntil != nil || timing.NextRunAt != nil || timing.SecondsBeforeExpiry != nil {
		t.Fatalf("missing schedule should explain missing delivery: %+v", timing)
	}
	deliver, receipt := backupCheckEvidenceFixture(t, *e.Pool(), db, func() time.Time { return clock })
	a, b := uuid.NewString(), uuid.NewString()
	aDelivered := clock.Add(-time.Hour)
	deliver(a, aDelivered)
	runA := receipt(a, "passed", aDelivered.Add(-time.Minute), aDelivered, aDelivered.Add(time.Minute))
	if fresh := check(endpoint, "ready", "passed", "policy"); fresh.LatestArchiveID != a || fresh.LastPassed == nil || fresh.LastPassed.RunID != runA {
		t.Fatalf("archive A: %+v", fresh)
	}
	bCapture, bDelivery := clock.Add(-2*time.Minute), clock.Add(-time.Minute)
	deliver(b, bDelivery)
	blocked := check(endpoint, "blocked", "unverified", "policy")
	if blocked.LatestArchiveID != b || blocked.LastPassed == nil || blocked.LastPassed.RunID != runA || blocked.Action == nil ||
		!slices.Equal(blocked.Action.CommandArgs, []string{"gregale", "postgres", "backup", "status", db.ID, "--json"}) {
		t.Fatalf("new delivery inherited or lost previous evidence: %+v", blocked)
	}
	runB := receipt(b, "cleaning_up", bCapture, bDelivery, clock)
	if cleanup := check(endpoint, "blocked", "cleanup_pending", "policy"); cleanup.Action == nil || cleanup.Action.RunID != runB {
		t.Fatalf("cleanup follow-up: %+v", cleanup)
	}
	if _, err := (*e.Pool()).Exec(ctx, `UPDATE native_postgres_backup_verifications SET state='passed', finished_at=$3 WHERE database_id=$1 AND id=$2`, db.ID, runB, clock); err != nil {
		t.Fatal(err)
	}
	if verified := check(endpoint, "ready", "passed", "policy"); verified.CapturedAt == nil || !verified.CapturedAt.Equal(bCapture) || verified.LastPassed == nil || verified.LastPassed.RunID != runB {
		t.Fatalf("verified archive B: %+v", verified)
	}
	check(endpoint+"?max_age=1m", "blocked", "stale", "explicit")
	empty := read("/v1/projects/shop/environments/empty/backup-check?max_age=24h", "not_applicable", "explicit")
	if !empty.Ready() || empty.Workloads == nil || empty.Databases == nil || len(empty.Databases) != 0 {
		t.Fatalf("empty destination: %+v", empty)
	}
	archiveDB, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "customers", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-customers", WorkloadName: "shop-customers", Type: state.AppTypeApp, Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	bind(app.ID, archiveDB.ID, "staging")
	exports, schedules, verifications, refreshProvider := startEnvironmentBackupRefreshWorkers(t, *e.Pool(), db, archiveDB)
	e.EnableBackupRefreshForTest(t, exports, schedules, verifications)
	bucketProvider := &environmentBatchBucketProvider{}
	(*e.S()).WithObjectStorage(apidserver.ObjectRegistry(t, bucketProvider, bucketProvider, "external"))
	bucket := apidserver.BucketResponse(t, e.Do(t, http.MethodPost, "/v1/apps/shop-customers/buckets", map[string]any{"name": "backups"}, nil), http.StatusCreated)
	deliverArchive, verifyArchive := backupCheckEvidenceFixtureForBucket(ctx, t, *e.Pool(), archiveDB, func() time.Time { return clock }, app.ID, bucket.ID)
	capture := clock.Add(-23*time.Hour - 15*time.Minute)
	delivery := capture.Add(time.Minute)
	archiveID := uuid.NewString()
	deliverArchive(archiveID, delivery)
	verifyArchive(archiveID, "passed", capture, delivery, delivery.Add(time.Minute))
	assertDeadline := func(report api.ProjectEnvironmentBackupCheckResponse, databaseID string, deadline time.Time, seconds float64) {
		t.Helper()
		if len(report.Databases) != 2 || !report.EvaluatedAt.Equal(clock) ||
			report.FreshUntil == nil || !report.FreshUntil.Equal(deadline) ||
			report.SecondsRemaining == nil || *report.SecondsRemaining != seconds || report.FirstExpiringDatabaseID != databaseID {
			t.Fatalf("incorrect environment freshness deadline: %+v", report)
		}
	}
	deadline := clock.Add(45 * time.Minute)
	originalPolicy := read(endpoint, "ready", "policy").Policy
	warningWindow := maxAge
	warningRequest := api.UpdateProjectEnvironmentRequest{PromotionBackupWarnBeforeSeconds: &warningWindow}
	if rec := e.Do(t, http.MethodPatch, environment, warningRequest, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("warning window must be shorter than policy maximum age: %d %s", rec.Code, rec.Body)
	}
	warningWindow = 7200
	policyChange := e.Do(t, http.MethodPatch, environment, warningRequest, nil)
	var destination api.ProjectEnvironmentResponse
	if err := json.Unmarshal(policyChange.Body.Bytes(), &destination); policyChange.Code != http.StatusOK || err != nil ||
		destination.PromotionBackupPolicy == nil || *destination.PromotionBackupPolicy != *originalPolicy ||
		destination.PromotionBackupWarnBeforeSeconds != warningWindow {
		t.Fatalf("warning configuration changed promotion policy: %d %s (%v)", policyChange.Code, policyChange.Body, err)
	}
	nextRun := deadline.Add(time.Hour)
	setScheduleStart := func(at time.Time) {
		t.Helper()
		if _, err := (*e.Pool()).Exec(ctx, `update native_postgres_backup_schedules set next_run_at=$2, retry_at=$2 where database_id=$1`, archiveDB.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	setScheduleStart(nextRun)
	insideWindow := read(endpoint, "ready", "policy")
	assertDeadline(insideWindow, archiveDB.ID, deadline, 45*60)
	scheduleTiming := func(report api.ProjectEnvironmentBackupCheckResponse) *api.ProjectEnvironmentBackupScheduleTiming {
		t.Helper()
		for _, row := range report.Databases {
			if row.BackupCheck.DatabaseID == archiveDB.ID {
				return row.ScheduleTiming
			}
			if row.ScheduleTiming != nil {
				t.Fatalf("fresh database outside the warning window has schedule timing: %+v", row)
			}
		}
		t.Fatal("missing archive database")
		return nil
	}
	if timing := scheduleTiming(insideWindow); !insideWindow.Ready() || timing == nil || timing.Code != api.BackupScheduleStartsAfterExpiry ||
		timing.FreshUntil == nil || !timing.FreshUntil.Equal(deadline) || timing.NextRunAt == nil || !timing.NextRunAt.Equal(nextRun) ||
		timing.SecondsBeforeExpiry == nil || *timing.SecondsBeforeExpiry != -3600 || timing.VerifyAfterDelivery == nil || *timing.VerifyAfterDelivery {
		t.Fatalf("late schedule should preserve the passing verdict: %+v", insideWindow)
	}
	earlyRefresh := scheduleTiming(insideWindow).FollowUp
	if earlyRefresh == nil || earlyRefresh.Code != "plan_backup_refresh" || earlyRefresh.MCPTool != "gregale_plan_postgres_backup_refresh" ||
		earlyRefresh.MCPArgs["database"] != archiveDB.ID || earlyRefresh.MCPArgs["app"] != app.Slug ||
		earlyRefresh.MCPArgs["project"] != project.Slug || earlyRefresh.MCPArgs["environment"] != "staging" ||
		!slices.Equal(earlyRefresh.CommandArgs, []string{"gregale", "postgres", "backup", "refresh", archiveDB.ID, "--plan", "--json"}) {
		t.Fatalf("late schedule did not offer a scoped preview: %+v", earlyRefresh)
	}
	rec := e.Do(t, http.MethodGet, "/v1/postgres/databases/"+earlyRefresh.MCPArgs["database"]+"/backup-refreshes/plan", nil, nil)
	var refreshPlan api.ManagedPostgresBackupRefreshPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &refreshPlan); rec.Code != http.StatusOK || err != nil ||
		refreshPlan.DatabaseID != archiveDB.ID || refreshPlan.BucketID != bucket.ID || refreshPlan.BucketAppID != app.ID ||
		!strings.Contains(refreshPlan.PromotionReadinessNotice, "verification and cleanup") || refreshProvider.captures.Load() != 0 {
		t.Fatalf("early refresh preview: %d %s (%v)", rec.Code, rec.Body, err)
	}
	readerToken, readerHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, acct.ID, readerHash, "schedule-timing-reader", []string{api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}); err != nil {
		t.Fatal(err)
	}
	reader := e.Do(t, http.MethodGet, endpoint, nil, map[string]string{"Authorization": "Bearer " + readerToken})
	var readOnly api.ProjectEnvironmentBackupCheckResponse
	if err := json.Unmarshal(reader.Body.Bytes(), &readOnly); reader.Code != http.StatusOK || err != nil || !readOnly.Ready() {
		t.Fatalf("read-only schedule timing: %d %s (%v)", reader.Code, reader.Body, err)
	}
	if timing := scheduleTiming(readOnly); timing == nil || timing.Code != api.BackupScheduleStartsAfterExpiry || timing.FollowUp != nil {
		t.Fatalf("read-only caller lost schedule timing or received a privileged preview: %+v", timing)
	}
	setScheduleStart(deadline)
	if timing := scheduleTiming(read(endpoint, "ready", "policy")); timing == nil || timing.Code != api.BackupScheduleStartsAtExpiry ||
		timing.FollowUp == nil || timing.FollowUp.Code != "plan_backup_refresh" {
		t.Fatalf("schedule starting at expiry did not offer an early preview: %+v", timing)
	}
	setScheduleStart(deadline.Add(-15 * time.Minute))
	if timing := scheduleTiming(read(endpoint, "ready", "policy")); timing == nil || timing.Code != api.BackupScheduleManualVerification ||
		timing.SecondsBeforeExpiry == nil || *timing.SecondsBeforeExpiry != 900 || timing.FollowUp != nil ||
		timing.CompletionForecast == nil || timing.CompletionForecast.Reason != api.BackupCompletionManual {
		t.Fatalf("positive headroom with manual verification: %+v", timing)
	}
	pool := *e.Pool()
	var scheduleConfiguration string
	if err := pool.QueryRow(ctx, `UPDATE native_postgres_backup_schedules SET verification_policy_subject=owner_id WHERE database_id=$1
		RETURNING configuration_id::text`, archiveDB.ID).Scan(&scheduleConfiguration); err != nil {
		t.Fatal(err)
	}
	estimate := func(report api.ProjectEnvironmentBackupCheckResponse, status, reason string, count int) *api.ProjectEnvironmentBackupScheduleTiming {
		t.Helper()
		timing := scheduleTiming(report)
		if timing == nil || timing.CompletionForecast == nil || timing.CompletionForecast.Status != status ||
			timing.CompletionForecast.Reason != reason || timing.CompletionForecast.SampleCount != count {
			t.Fatalf("expected %s/%s with %d samples: %+v", status, reason, count, timing)
		}
		return timing
	}
	estimate(read(endpoint, "ready", "policy"), "unknown", api.BackupCompletionInsufficient, 0)
	const schedulePreviewEndpoint = environment + "/backup-schedule-preview"
	readSchedulePreview := func(database string, at time.Time) api.ProjectEnvironmentBackupSchedulePreview {
		t.Helper()
		rec := e.Do(t, http.MethodGet, schedulePreviewEndpoint+"?database="+database+"&daily_at_utc="+at.Format("15:04"), nil,
			map[string]string{"Authorization": "Bearer " + readerToken})
		var preview api.ProjectEnvironmentBackupSchedulePreview
		if err := json.Unmarshal(rec.Body.Bytes(), &preview); rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || err != nil {
			t.Fatalf("schedule preview: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return preview
	}
	earlierStart := deadline.Add(-42 * time.Minute).Truncate(time.Minute)
	if preview := readSchedulePreview(archiveDB.Name, earlierStart); preview.CompletionForecast == nil ||
		preview.CompletionForecast.Reason != api.BackupCompletionInsufficient || preview.CompletionSecondsBeforeExpiry != nil {
		t.Fatalf("preview with insufficient history: %+v", preview)
	}
	alertID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO project_environment_backup_alerts
		(id,environment_id,org_id,policy_revision,warn_before_seconds,database_id,archive_id,stage,opened_at,available_at)
		SELECT $1,e.id,p.org_id,e.promotion_backup_policy_revision,e.promotion_backup_warn_before_seconds,
			$2,$3,'warning',now(),now()
		FROM project_environments e JOIN projects p ON p.id=e.project_id WHERE e.id=$4`,
		alertID, archiveDB.ID, insideWindow.ActiveAlert.Databases[0].ArchiveID, insideWindow.EnvironmentID); err != nil {
		t.Fatal(err)
	}
	readForecastAlert := func(headers map[string]string) api.ProjectEnvironmentBackupAlertForecast {
		t.Helper()
		rec := e.Do(t, http.MethodGet, "/v1/projects/environments/backup-alerts", nil, headers)
		var page api.ProjectEnvironmentBackupAlertPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != http.StatusOK || err != nil || !page.CoverageComplete || len(page.Items) != 1 {
			t.Fatalf("forecast alert page: %d %s (%v)", rec.Code, rec.Body, err)
		}
		item := page.Items[0]
		if item.Status != "warning" || item.FollowUp.Code != "check_environment_backups" || len(item.CompletionForecasts) != 1 {
			t.Fatalf("missing warning, forecast, or check fallback: %+v", item)
		}
		row := item.CompletionForecasts[0]
		if row.DatabaseID != archiveDB.ID || row.DatabaseName != archiveDB.Name || !row.FreshUntil.Equal(deadline) {
			t.Fatalf("forecast does not identify the expiring database: %+v", row)
		}
		return row
	}
	if row := readForecastAlert(nil); row.Forecast.Status != "unknown" || row.Forecast.Reason != api.BackupCompletionInsufficient || row.Forecast.FollowUp != nil {
		t.Fatalf("unknown alert forecast lost its reason or offered a preview: %+v", row.Forecast)
	}
	// Seed three comparable automatic passes and evidence from unrelated or
	// unsuccessful runs. The active archive receipt remains the newest.
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
		(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,archive_key,
		 manifest_sha256,delivered_at,created_at,state,checked_at,finished_at,scheduled_at,schedule_configuration_id)
		SELECT s.database_id, gen_random_uuid(), s.owner_id, s.org_id, s.verification_policy_subject, s.bucket_account_id, s.bucket_app_id, s.bucket_id,
		       format('postgres-backups/%s/2026-12-01/%s.dump', s.database_id, gen_random_uuid()), repeat('a',64),
		       $2::timestamptz+interval '5 minutes', $2::timestamptz+interval '6 minutes', sample.state,
		       $2::timestamptz+interval '7 minutes', $2::timestamptz+make_interval(mins=>sample.minutes), $2,
		       CASE sample.kind WHEN 'manual' THEN NULL WHEN 'different_config' THEN gen_random_uuid() ELSE s.configuration_id END
		FROM native_postgres_backup_schedules s
		CROSS JOIN (VALUES (25,'passed','compatible'), (32,'passed','compatible'), (40,'passed','compatible'),
			(90,'passed','different_config'), (90,'passed','manual'), (90,'failed','compatible')) sample(minutes,state,kind)
		WHERE s.database_id=$1`, archiveDB.ID, clock.Add(-72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	readScheduleRow := func() string {
		t.Helper()
		var snapshot string
		if err := pool.QueryRow(ctx, "SELECT to_jsonb(s)::text FROM native_postgres_backup_schedules s WHERE database_id=$1", archiveDB.ID).Scan(&snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	scheduleBeforePreview := readScheduleRow()
	if _, err := pool.Exec(ctx, "UPDATE project_environments SET promotion_backup_warn_before_seconds=0 WHERE id=$1", insideWindow.EnvironmentID); err != nil {
		t.Fatal(err)
	}
	earlier := readSchedulePreview(archiveDB.Name, earlierStart)
	if earlier.DatabaseID != archiveDB.ID || earlier.DatabaseName != archiveDB.Name || earlier.ProjectID != project.ID ||
		earlier.EnvironmentID != insideWindow.EnvironmentID || earlier.PolicyRevision != originalPolicy.Revision ||
		earlier.ForecastBasis != api.BackupForecastCurrentScheduleHistory || earlier.BackupStatus != "passed" ||
		!earlier.CurrentNextRunAt.Equal(deadline.Add(-15*time.Minute)) || !earlier.ProposedNextRunAt.Equal(earlierStart) ||
		earlier.FreshUntil == nil || !earlier.FreshUntil.Equal(deadline) ||
		earlier.StartSecondsBeforeExpiry == nil || *earlier.StartSecondsBeforeExpiry != deadline.Sub(earlierStart).Seconds() {
		t.Fatalf("preview lost schedule, identity, or policy evidence: %+v", earlier)
	}
	f := earlier.CompletionForecast
	if f == nil || f.Status != "estimated" || f.Reason != api.BackupCompletionBeforeExpiry || f.SampleCount != 3 ||
		f.EarliestCompletionAt == nil || !f.EarliestCompletionAt.Equal(earlierStart.Add(25*time.Minute)) ||
		f.LatestCompletionAt == nil || !f.LatestCompletionAt.Equal(earlierStart.Add(40*time.Minute)) || f.FollowUp != nil ||
		earlier.CompletionSecondsBeforeExpiry == nil || *earlier.CompletionSecondsBeforeExpiry != deadline.Sub(earlierStart.Add(40*time.Minute)).Seconds() {
		t.Fatalf("preview did not compare the proposed start using current schedule history: %+v, forecast=%+v", earlier, f)
	}
	later := readSchedulePreview(archiveDB.ID, deadline.Add(time.Minute).Truncate(time.Minute))
	if later.StartSecondsBeforeExpiry == nil || *later.StartSecondsBeforeExpiry >= 0 ||
		later.CompletionForecast == nil || later.CompletionForecast.Reason != api.BackupCompletionAfterExpiry {
		t.Fatalf("preview lost the risk of a schedule starting after expiry: %+v", later)
	}
	for _, ref := range []string{otherDB.ID, otherDB.Name} {
		if rec := e.Do(t, http.MethodGet, schedulePreviewEndpoint+"?database="+ref+"&daily_at_utc=02:00", nil, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("preview accepted a database outside the environment: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := e.Do(t, http.MethodGet, schedulePreviewEndpoint+"?database="+archiveDB.Name+"&daily_at_utc=2:00", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("preview accepted a malformed UTC time: %d %s", rec.Code, rec.Body)
	}
	if after := readScheduleRow(); after != scheduleBeforePreview {
		t.Fatal("read-only previews changed the persisted backup schedule")
	}
	if _, err := pool.Exec(ctx, "UPDATE project_environments SET promotion_backup_warn_before_seconds=$2 WHERE id=$1", insideWindow.EnvironmentID, warningWindow); err != nil {
		t.Fatal(err)
	}
	impactEnvironments := map[string]state.ProjectEnvironment{}
	for _, name := range []string{"tight", "trial", "scratch"} {
		env, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
			AccountID: acct.ID, ProjectID: project.ID, Slug: name, Protected: name != "scratch",
		})
		if err != nil {
			t.Fatal(err)
		}
		impactEnvironments[name] = env
		bind(app.ID, archiveDB.ID, name)
	}
	tightMaxAge := int64((23*time.Hour + 55*time.Minute).Seconds())
	if rec := e.Do(t, http.MethodPatch, "/v1/projects/shop/environments/tight", api.UpdateProjectEnvironmentRequest{PromotionBackupMaxAgeSeconds: &tightMaxAge}, nil); rec.Code != http.StatusOK {
		t.Fatalf("tight environment policy: %d %s", rec.Code, rec.Body)
	}
	readImpact := func(selector string) api.ProjectBackupScheduleImpact {
		t.Helper()
		path := "/v1/projects/shop/backup-schedule-impact?database=" + archiveDB.ID + "&daily_at_utc=" + earlierStart.Format("15:04")
		if selector != "" {
			path += "&environment_id=" + selector
		}
		rec := e.Do(t, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer " + readerToken})
		var impact api.ProjectBackupScheduleImpact
		if err := json.Unmarshal(rec.Body.Bytes(), &impact); rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || err != nil {
			t.Fatalf("project schedule impact: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return impact
	}
	impact := readImpact("")
	if impact.ProjectID != project.ID || impact.DatabaseID != archiveDB.ID || impact.Scope != api.BackupScheduleImpactProjectScope ||
		!impact.CoverageComplete || impact.Status != "at_risk" || !impact.ProposedNextRunAt.Equal(earlierStart) ||
		len(impact.Environments) != 3 || impact.EvaluatedEnvironmentCount <= len(impact.Environments) ||
		impact.LimitingEnvironmentID != impactEnvironments["tight"].ID || impact.MinimumCompletionSecondsBeforeExpiry == nil ||
		*impact.MinimumCompletionSecondsBeforeExpiry != deadline.Add(-5*time.Minute).Sub(earlierStart.Add(40*time.Minute)).Seconds() {
		t.Fatalf("impact did not locate the strictest affected policy: %+v", impact)
	}
	wantRisks := map[string]string{"staging": api.BackupCompletionBeforeExpiry, "tight": api.BackupCompletionMayMiss, "trial": "backup_policy_disabled"}
	for _, row := range impact.Environments {
		if row.Reason != wantRisks[row.Environment] || len(row.Workloads) == 0 {
			t.Fatalf("wrong environment risk or missing scope: %+v", row)
		}
		if row.Environment != "trial" && (row.PolicyRevision <= 0 || row.CompletionForecast == nil || row.CompletionForecast.SampleCount != 3) {
			t.Fatalf("impact row lost policy or forecast evidence: %+v", row)
		}
	}
	selected := readImpact(insideWindow.EnvironmentID)
	if selected.Scope != api.BackupScheduleImpactSelectedScope || !selected.CoverageComplete || selected.Status != "before_expiry" ||
		selected.EvaluatedEnvironmentCount != 1 || len(selected.Environments) != 1 ||
		selected.LimitingEnvironmentID != insideWindow.EnvironmentID {
		t.Fatalf("environment selector escaped its scope: %+v", selected)
	}
	unknown := readImpact(impactEnvironments["trial"].ID)
	if unknown.Status != "unknown" || !unknown.CoverageComplete || unknown.LimitingEnvironmentID != "" ||
		len(unknown.Environments) != 1 || unknown.Environments[0].Reason != "backup_policy_disabled" {
		t.Fatalf("disabled policy received a false timing verdict: %+v", unknown)
	}
	window := earlierStart.Format("15:04") + "-" + earlierStart.Add(30*time.Minute).Format("15:04")
	recommendations := func(ids ...string) api.ProjectBackupScheduleRecommendations {
		t.Helper()
		query := url.Values{"database": {archiveDB.ID}, "window_utc": {window}, "minimum_headroom_seconds": {"60"}, "environment_id": ids}
		path := "/v1/projects/shop/backup-schedule-recommendations?" + query.Encode()
		rec := e.Do(t, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer " + readerToken})
		var result api.ProjectBackupScheduleRecommendations
		if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || err != nil {
			t.Fatalf("project schedule recommendations: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return result
	}
	choice := recommendations(insideWindow.EnvironmentID)
	if choice.Status != "recommended" || choice.RecommendedDailyAtUTC != earlierStart.Format("15:04") ||
		choice.Impact.Scope != api.BackupScheduleImpactSelectedScope || choice.Impact.LimitingEnvironmentID != insideWindow.EnvironmentID ||
		len(choice.Candidates) != 2 || choice.Candidates[0].Status != "fits" || choice.Candidates[1].Status != "at_risk" ||
		!choice.Candidates[1].ProposedNextRunAt.Equal(earlierStart.Add(30*time.Minute)) {
		t.Fatalf("recommendations lost the fitting start or the later risk: %+v", choice)
	}
	uncertain := recommendations(insideWindow.EnvironmentID, impactEnvironments["trial"].ID)
	if uncertain.Status != "evidence_incomplete" || uncertain.RecommendedDailyAtUTC != "" ||
		!uncertain.Impact.CoverageComplete || len(uncertain.Candidates) != 2 || uncertain.Candidates[0].Status != "unknown" {
		t.Fatalf("unknown backup policy evidence produced a recommendation: %+v", uncertain)
	}
	noFit := recommendations()
	if noFit.Status != "no_matching_time" || noFit.RecommendedDailyAtUTC != "" ||
		noFit.Impact.Scope != api.BackupScheduleImpactProjectScope || noFit.Impact.LimitingEnvironmentID != impactEnvironments["tight"].ID {
		t.Fatalf("project recommendations missed a tighter protected environment: %+v", noFit)
	}
	if after := readScheduleRow(); after != scheduleBeforePreview {
		t.Fatal("schedule impact or recommendations changed the persisted schedule")
	}
	lateReport := read(endpoint, "ready", "policy")
	lateTiming := estimate(lateReport, "estimated", api.BackupCompletionAfterExpiry, 3)
	forecast := lateTiming.CompletionForecast
	if forecast.EarliestCompletionAt == nil || !forecast.EarliestCompletionAt.Equal(deadline.Add(10*time.Minute)) ||
		forecast.LatestCompletionAt == nil || !forecast.LatestCompletionAt.Equal(deadline.Add(25*time.Minute)) ||
		forecast.FollowUp == nil || !slices.Equal(forecast.FollowUp.CommandArgs, earlyRefresh.CommandArgs) || lateTiming.FollowUp != nil ||
		lateReport.ProactiveBatchFollowUp != nil {
		t.Fatalf("late completion needs a single database preview: %+v, forecast=%+v", lateTiming, forecast)
	}
	if row := readForecastAlert(nil); row.Forecast.Status != "estimated" || row.Forecast.Reason != api.BackupCompletionAfterExpiry ||
		row.Forecast.SampleCount != 3 || row.Forecast.FollowUp == nil || !slices.Equal(row.Forecast.FollowUp.CommandArgs, earlyRefresh.CommandArgs) {
		t.Fatalf("alert lost the estimate or the exact refresh preview: %+v", row.Forecast)
	}
	if row := readForecastAlert(map[string]string{"Authorization": "Bearer " + readerToken}); row.Forecast.Reason != api.BackupCompletionAfterExpiry || row.Forecast.FollowUp != nil {
		t.Fatalf("read-only alert lost the estimate or exposed a privileged preview: %+v", row.Forecast)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM project_environment_backup_alerts WHERE id=$1", alertID); err != nil {
		t.Fatal(err)
	}
	reader = e.Do(t, http.MethodGet, endpoint, nil, map[string]string{"Authorization": "Bearer " + readerToken})
	if err := json.Unmarshal(reader.Body.Bytes(), &readOnly); reader.Code != http.StatusOK || err != nil ||
		estimate(readOnly, "estimated", api.BackupCompletionAfterExpiry, 3).CompletionForecast.FollowUp != nil {
		t.Fatalf("read-only forecast offered a privileged preview: %d %s (%v)", reader.Code, reader.Body, err)
	}
	setScheduleStart(deadline.Add(-30 * time.Minute))
	if timing := estimate(read(endpoint, "ready", "policy"), "estimated", api.BackupCompletionMayMiss, 3); timing.CompletionForecast.FollowUp == nil {
		t.Fatalf("overlapping range did not offer a preview: %+v", timing)
	}
	setScheduleStart(deadline.Add(-42 * time.Minute))
	if timing := estimate(read(endpoint, "ready", "policy"), "estimated", api.BackupCompletionBeforeExpiry, 3); timing.CompletionForecast.FollowUp != nil {
		t.Fatalf("estimated completion before expiry offered a preview: %+v", timing)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET retry_at=next_run_at+interval '1 minute' WHERE database_id=$1`, archiveDB.ID); err != nil {
		t.Fatal(err)
	}
	estimate(read(endpoint, "ready", "policy"), "unknown", api.BackupCompletionStartUnknown, 0)
	setScheduleStart(deadline.Add(-42 * time.Minute))
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET configuration_id=gen_random_uuid() WHERE database_id=$1`, archiveDB.ID); err != nil {
		t.Fatal(err)
	}
	estimate(read(endpoint, "ready", "policy"), "unknown", api.BackupCompletionInsufficient, 0)
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET verification_policy_subject='' WHERE database_id=$1`, archiveDB.ID); err != nil {
		t.Fatal(err)
	}
	setScheduleStart(nextRun)
	activeRefresh, previousRefresh := uuid.NewString(), uuid.NewString()
	if _, err := (*e.Pool()).Exec(ctx, `insert into native_postgres_backup_refreshes
		(database_id,id,owner_id,org_id,policy_subject,configuration_id,plan_digest,bucket_account_id,bucket_app_id,bucket_id,state,error_code,finished_at)
		select s.database_id, r.id, s.owner_id, s.org_id, s.org_id, s.configuration_id, '', s.bucket_account_id, s.bucket_app_id, s.bucket_id,
			r.state, r.error_code, r.finished_at
		from native_postgres_backup_schedules s
		cross join (values ($2::uuid,'delivering','',null::timestamptz), ($3::uuid,'failed','delivery_failed',clock_timestamp()))
			as r(id,state,error_code,finished_at)
		where s.database_id=$1`, archiveDB.ID, activeRefresh, previousRefresh); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"", "?database_id=" + archiveDB.ID + "&refresh_id=" + previousRefresh} {
		report := read(endpoint+query, "ready", "policy")
		timing := scheduleTiming(report)
		expectedRefresh := activeRefresh
		if query != "" {
			expectedRefresh = previousRefresh
		}
		if refresh := report.RefreshStatus(archiveDB.ID); timing == nil || timing.Code != api.BackupScheduleRefreshInProgress ||
			timing.ActiveRefreshID != activeRefresh || refresh == nil || refresh.OperationID != expectedRefresh ||
			timing.FollowUp == nil || timing.FollowUp.Code != "follow_backup_refresh" ||
			timing.FollowUp.MCPTool != api.CheckEnvironmentPostgresBackupsTool || timing.FollowUp.MCPArgs["refresh_id"] != activeRefresh {
			t.Fatalf("active refresh timing and selected operation differ from expected: %+v", report)
		}
	}
	if _, err := (*e.Pool()).Exec(ctx, `delete from native_postgres_backup_refreshes where database_id=$1 and id in ($2,$3)`,
		archiveDB.ID, activeRefresh, previousRefresh); err != nil {
		t.Fatal(err)
	}
	if alert := insideWindow.ActiveAlert; alert == nil || alert.Status != "warning" || alert.Code != "environment_backup_expiring" ||
		len(alert.Databases) != 1 || alert.Databases[0].DatabaseID != archiveDB.ID || alert.Databases[0].ArchiveID != archiveID ||
		alert.Databases[0].Action == nil || alert.Databases[0].Action.RunID != alert.Databases[0].RunID {
		t.Fatalf("warning has the wrong evidence: %+v", alert)
	}
	override := read(endpoint+"?max_age=25h", "ready", "explicit")
	assertDeadline(override, archiveDB.ID, deadline.Add(time.Hour), 105*60)
	if override.ActiveAlert != nil || scheduleTiming(override) != nil {
		t.Fatalf("explicit override included saved-policy alert or schedule timing: %+v", override)
	}
	if _, err := (*e.Pool()).Exec(ctx, `update accounts set email_verified_at=now() where id=$1`, acct.ID); err != nil {
		t.Fatal(err)
	}
	mailer := &environmentBackupExpiryTestMailer{failOnce: true}
	*(*e.S()).Mailer() = mailer
	environmentVersion := func() string {
		t.Helper()
		var version string
		if err := (*e.Pool()).QueryRow(ctx, `select xmin::text from project_environments where id=$1`, insideWindow.EnvironmentID).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}
	beforeSweep := environmentVersion()
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules
		SET verification_policy_subject=owner_id, configuration_id=$2 WHERE database_id=$1`, archiveDB.ID, scheduleConfiguration); err != nil {
		t.Fatal(err)
	}
	setScheduleStart(deadline.Add(-15 * time.Minute))
	sweepAt := time.Now().UTC().Add(time.Minute)
	sweep := func() {
		t.Helper()
		(*e.S()).SweepEnvironmentBackupAlerts(ctx, sweepAt)
		sweepAt = sweepAt.Add(time.Minute)
	}
	sweep()
	if len(mailer.messages) != 1 {
		t.Fatalf("expected one warning email attempt: %+v", mailer.messages)
	}
	const emailTime = "2006-01-02 15:04:05 UTC"
	firstForecast := mailer.messages[0].TextBody
	if !strings.Contains(firstForecast, archiveDB.Name+" expires at "+deadline.Format(emailTime)) ||
		!strings.Contains(firstForecast, "estimated to finish at or after expiry") ||
		!strings.Contains(firstForecast, deadline.Add(10*time.Minute).Format(emailTime)+" to "+deadline.Add(25*time.Minute).Format(emailTime)) ||
		!strings.Contains(firstForecast, "3 comparable runs") {
		t.Fatalf("warning email lost the single-database forecast: %s", firstForecast)
	}
	setScheduleStart(deadline.Add(-42 * time.Minute))
	sweep()
	sweep()
	if len(mailer.messages) != 2 || mailer.messages[0].MessageID != mailer.messages[1].MessageID ||
		!slices.Equal(mailer.messages[1].To, []string{acct.Email}) || !strings.Contains(mailer.messages[1].Subject, "expiring") ||
		!strings.Contains(mailer.messages[1].TextBody, "gregale environment backup-check shop staging --json") ||
		strings.Contains(mailer.messages[1].TextBody, "--include-at-risk") ||
		!strings.Contains(mailer.messages[1].TextBody, "shop-customers / DATABASE_URL") ||
		!strings.Contains(mailer.messages[1].TextBody, "--run-id "+insideWindow.ActiveAlert.Databases[0].RunID) {
		t.Fatalf("warning delivery was missing, duplicated, or mis-scoped: %+v", mailer.messages)
	}
	retriedForecast := mailer.messages[1].TextBody
	if !strings.Contains(retriedForecast, "estimated to finish before expiry") ||
		!strings.Contains(retriedForecast, deadline.Add(-17*time.Minute).Format(emailTime)+" to "+deadline.Add(-2*time.Minute).Format(emailTime)) ||
		strings.Contains(retriedForecast, "estimated to finish at or after expiry") {
		t.Fatalf("warning retry ignored the changed schedule: %s", retriedForecast)
	}

	clock = deadline
	atDeadline := read(endpoint, "ready", "policy")
	assertDeadline(atDeadline, archiveDB.ID, deadline, 0)
	if atDeadline.ActiveAlert == nil || atDeadline.ActiveAlert.Status != "warning" {
		t.Fatalf("evidence should remain fresh at the age limit: %+v", atDeadline.ActiveAlert)
	}
	clock = clock.Add(time.Second)
	expired := read(endpoint, "blocked", "policy")
	if expired.ActiveAlert == nil || expired.ActiveAlert.Status != "expired" || expired.ActiveAlert.Code != "environment_backup_expired" || scheduleTiming(expired) != nil {
		t.Fatalf("expired evidence did not escalate: %+v", expired.ActiveAlert)
	}
	sweep()
	sweep()
	if len(mailer.messages) != 3 || mailer.messages[2].MessageID == mailer.messages[1].MessageID ||
		!strings.Contains(mailer.messages[2].Subject, "expired") ||
		!strings.Contains(mailer.messages[2].TextBody, "gregale environment backup-check shop staging --json") ||
		strings.Contains(mailer.messages[2].TextBody, "Estimated verification and cleanup completion") ||
		strings.Contains(mailer.messages[2].TextBody, "--include-at-risk") {
		t.Fatalf("expected one separate expiry email: %+v", mailer.messages)
	}
	readAlertPage := func() api.ProjectEnvironmentBackupAlertPage {
		t.Helper()
		rec := e.Do(t, http.MethodGet, "/v1/projects/environments/backup-alerts", nil, nil)
		var page api.ProjectEnvironmentBackupAlertPage
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil {
			t.Fatalf("backup alerts: %d %s", rec.Code, rec.Body)
		}
		return page
	}
	if page := readAlertPage(); !page.CoverageComplete || len(page.Items) != 1 || page.Items[0].Status != "expired" ||
		len(page.Items[0].CompletionForecasts) != 0 {
		t.Fatalf("expected a current expired backup alert: %+v", page)
	}

	archiveID = uuid.NewString()
	delivery = clock.Add(-time.Second)
	deliverArchive(archiveID, delivery)
	read(endpoint, "blocked", "policy")
	if page := readAlertPage(); page.CoverageComplete || len(page.Items) != 0 {
		t.Fatalf("unverified replacement was reported as clear: %+v", page)
	}
	verifyArchive(archiveID, "passed", delivery.Add(-time.Second), delivery, clock)
	renewed := read(endpoint, "ready", "policy")
	assertDeadline(renewed, db.ID, bCapture.Add(24*time.Hour), bCapture.Add(24*time.Hour).Sub(clock).Seconds())
	if renewed.ActiveAlert != nil {
		t.Fatalf("renewed verification still shows an alert: %+v", renewed.ActiveAlert)
	}
	if page := readAlertPage(); !page.CoverageComplete || len(page.Items) != 0 {
		t.Fatalf("fresh evidence did not clear the old alert before the next sweep: %+v", page)
	}
	sweep()
	var open int
	if err := (*e.Pool()).QueryRow(ctx, `select count(*) from project_environment_backup_alerts where environment_id=$1 and resolved_at is null`, renewed.EnvironmentID).Scan(&open); err != nil ||
		open != 0 || len(mailer.messages) != 3 {
		t.Fatalf("new passing archive did not resolve the expiry: open=%d mail=%d err=%v", open, len(mailer.messages), err)
	}
	if version := environmentVersion(); version != beforeSweep {
		t.Fatalf("alert sweeps mutated the protected environment row: %s to %s", beforeSweep, version)
	}
	warningWindow = 0
	if rec := e.Do(t, http.MethodPatch, environment, warningRequest, nil); rec.Code != http.StatusOK {
		t.Fatalf("turn off warning window: %d %s", rec.Code, rec.Body)
	}

	// Check the two blockers together. Orders still has two workloads
	// sharing its now-stale archive, and customers is waiting for cleanup.
	clock = clock.Add(time.Second)
	cleanupArchive := uuid.NewString()
	cleanupDelivery := clock.Add(-time.Second)
	deliverArchive(cleanupArchive, cleanupDelivery)
	cleanupRun := verifyArchive(cleanupArchive, "cleaning_up", cleanupDelivery.Add(-time.Second), cleanupDelivery, clock)
	if _, err := (*e.Pool()).Exec(ctx, `update native_postgres_backup_schedules set last_error_code='destination_unavailable' where database_id=$1`, db.ID); err != nil {
		t.Fatal(err)
	}
	plan := read(endpoint+"?max_age=20m", "blocked", "explicit")
	if len(plan.NextSteps) != 2 {
		t.Fatalf("expected two database recovery steps: %+v", plan.NextSteps)
	}
	for _, step := range plan.NextSteps {
		var databaseID, plannedArchive, runID, failure, reason string
		var bindings int
		switch step.Kind {
		case "wait_for_cleanup":
			databaseID, plannedArchive, runID, bindings, reason = archiveDB.ID, cleanupArchive, cleanupRun, 1, "backup_verification_cleanup_pending"
		case "refresh_delivery":
			databaseID, plannedArchive, runID, bindings, reason = db.ID, b, runB, 2, "backup_archive_stale"
			failure = "destination_unavailable"
		default:
			t.Fatalf("unexpected recovery step: %+v", step)
		}
		if step.DatabaseID != databaseID || step.ArchiveID != plannedArchive || step.RunID != runID ||
			len(step.Bindings) != bindings || step.ReasonCode != reason || step.FailureCode != failure || step.RetryWhen != "saved_policy_ready" ||
			step.Action == nil || !slices.Equal(step.Action.CommandArgs, []string{"gregale", "postgres", "backup", "status", databaseID, "--run-id", runID, "--json"}) {
			t.Fatalf("incorrect recovery step: %+v (%+v)", step, step.Action)
		}
	}
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.CreateAPIKey(ctx, acct.ID, hash, "project-reader", []string{api.ScopeProjectEnvironmentRead}); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodGet, endpoint, nil, map[string]string{"Authorization": "Bearer " + token}); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), db.ID) {
		t.Fatalf("project-only credential saw backup evidence: %d %s", rec.Code, rec.Body)
	}

	// A shared database yields one preview and one published archive even
	// when approval is replayed. Keep the other destination database fresh.
	clock = time.Now().UTC().Add(5 * time.Minute).Truncate(time.Microsecond)
	if _, err := (*e.Pool()).Exec(ctx, `DELETE FROM native_postgres_backup_verifications WHERE database_id IN ($1, $2)`, db.ID, archiveDB.ID); err != nil {
		t.Fatal(err)
	}
	oldArchive := uuid.NewString()
	oldDelivery := clock.Add(-26 * time.Hour)
	deliver(oldArchive, oldDelivery)
	receipt(oldArchive, "passed", oldDelivery.Add(-time.Minute), oldDelivery, oldDelivery.Add(time.Minute))
	freshOther := uuid.NewString()
	freshAt := clock.Add(-time.Minute)
	deliverArchive(freshOther, freshAt)
	verifyArchive(freshOther, "passed", freshAt.Add(-time.Minute), freshAt, clock)
	if _, err := (*e.Pool()).Exec(ctx, `UPDATE native_postgres_backup_schedules
		SET last_error_code=NULL, next_run_at=clock_timestamp()+interval '1 day', retry_at=clock_timestamp()+interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	proposed := read(endpoint, "blocked", "policy")
	if len(proposed.NextSteps) != 1 {
		t.Fatalf("expected one plan for the shared database: %+v", proposed.NextSteps)
	}
	step := proposed.NextSteps[0]
	action := step.FollowUp
	if step.DatabaseID != db.ID || len(step.Bindings) != 2 || action == nil || action.Code != "plan_backup_refresh" ||
		!slices.Equal(action.CommandArgs, []string{"gregale", "postgres", "backup", "refresh", db.ID, "--plan", "--json"}) ||
		action.MCPArgs["project"] != "shop" || action.MCPArgs["environment"] != "staging" || action.MCPArgs["database"] != db.ID ||
		action.MCPArgs["app"] != "shop-api" || action.MCPTool != "gregale_plan_postgres_backup_refresh" {
		t.Fatalf("preview did not pin the shared database: %+v (%+v)", step, action)
	}
	planRefresh, _, err := schedules.PlanRefresh(ctx, db.AccountID, db.OrgID, db.ID)
	if err != nil {
		t.Fatal(err)
	}
	operation := uuid.NewString()
	for range 2 {
		if _, err := schedules.StartRefresh(ctx, db.AccountID, db.OrgID, db.ID, operation, planRefresh.PlanDigest); err != nil {
			t.Fatal(err)
		}
	}
	follow := endpoint + "?database_id=" + db.ID + "&refresh_id=" + operation
	following := read(endpoint, "blocked", "policy")
	if len(following.NextSteps) != 1 || following.NextSteps[0].FollowUp == nil ||
		following.NextSteps[0].FollowUp.Code != "follow_backup_refresh" ||
		following.NextSteps[0].FollowUp.MCPArgs["refresh_id"] != operation ||
		following.NextSteps[0].FollowUp.MCPArgs["database_id"] != db.ID {
		t.Fatalf("existing operation did not replace the preview: %+v", following.NextSteps)
	}
	for _, path := range []string{
		endpoint + "?database_id=" + otherDB.ID + "&refresh_id=" + operation,
		endpoint + "?database_id=" + db.ID + "&refresh_id=" + uuid.NewString(),
	} {
		if rec := e.Do(t, http.MethodGet, path, nil, nil); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), otherDB.ID) {
			t.Fatalf("unexpected response for out-of-scope refresh %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	waitRefresh := func(want string) api.ManagedPostgresBackupRefresh {
		t.Helper()
		deadline := time.Now().Add(75 * time.Second)
		for time.Now().Before(deadline) {
			run, err := schedules.GetRefresh(ctx, db.AccountID, db.OrgID, db.ID, operation, "")
			if err != nil {
				t.Fatal(err)
			}
			if run.State == want {
				return run
			}
			if run.Done() {
				t.Fatalf("refresh ended before %s: %+v", want, run)
			}
			advanceEnvironmentBackupRefresh(ctx, t, *e.Pool(), db.ID)
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("refresh did not reach %s", want)
		return api.ManagedPostgresBackupRefresh{}
	}
	waitRefresh("cleaning_up")
	cleaning := read(follow, "blocked", "policy")
	if run := cleaning.RefreshStatus(db.ID); run == nil || run.OperationID != operation || run.State != "cleaning_up" {
		t.Fatalf("still-cleaning operation was missing: %+v", cleaning)
	}
	refreshProvider.cleanupAllowed.Store(true)
	settled := waitRefresh("passed")
	if settled.Verification == nil || settled.Verification.FinishedAt == nil {
		t.Fatalf("passed refresh has no completed verification: %+v", settled)
	}
	// The verifier records cleanup completion on the live database clock.
	if finishedAt := *settled.Verification.FinishedAt; finishedAt.After(clock) {
		clock = finishedAt
	}
	finished := read(follow, "ready", "policy")
	refresh := finished.RefreshStatus(db.ID)
	if refresh == nil || refresh.OperationID != operation || refresh.State != "passed" || refresh.ArchiveID == "" ||
		refreshProvider.archiveCount() != 1 || refreshProvider.captures.Load() != 1 {
		t.Fatalf("replayed refresh did not yield one verified archive: %+v, captures=%d", refresh, refreshProvider.captures.Load())
	}
	newer := uuid.NewString()
	deliver(newer, clock.Add(-time.Second))
	replacement := read(follow, "blocked", "policy")
	newlyBlocked := slices.ContainsFunc(replacement.Databases, func(row api.ProjectEnvironmentBackupDatabase) bool {
		return row.BackupCheck.DatabaseID == db.ID && row.BackupCheck.LatestArchiveID == newer && !row.BackupCheck.Passed
	})
	if replay := replacement.RefreshStatus(db.ID); replay == nil || *replay != *refresh || !newlyBlocked {
		t.Fatalf("recheck reused the refresh result as the latest delivery's proof: %+v", replacement)
	}
}

type environmentBackupExpiryTestMailer struct {
	failOnce bool
	messages []apidserver.Message
}

func (m *environmentBackupExpiryTestMailer) Send(_ context.Context, message apidserver.Message) error {
	m.messages = append(m.messages, message)
	if m.failOnce {
		m.failOnce = false
		return errors.New("temporary email provider error")
	}
	return nil
}
