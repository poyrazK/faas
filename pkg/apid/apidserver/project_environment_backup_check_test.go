//go:build !no_pg

package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	deliverArchive, verifyArchive := backupCheckEvidenceFixtureForBucket(t, *e.Pool(), archiveDB, func() time.Time { return clock }, app.ID, bucket.ID)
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
		timing.SecondsBeforeExpiry == nil || *timing.SecondsBeforeExpiry != 900 || timing.FollowUp != nil {
		t.Fatalf("positive headroom with manual verification: %+v", timing)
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
	sweepAt := time.Now().UTC().Add(time.Minute)
	sweep := func() {
		t.Helper()
		(*e.S()).SweepEnvironmentBackupAlerts(ctx, sweepAt)
		sweepAt = sweepAt.Add(time.Minute)
	}
	sweep()
	sweep()
	sweep()
	if len(mailer.messages) != 2 || mailer.messages[0].MessageID != mailer.messages[1].MessageID ||
		!slices.Equal(mailer.messages[1].To, []string{acct.Email}) || !strings.Contains(mailer.messages[1].Subject, "expiring") ||
		!strings.Contains(mailer.messages[1].TextBody, "shop-customers / DATABASE_URL") ||
		!strings.Contains(mailer.messages[1].TextBody, "--run-id "+insideWindow.ActiveAlert.Databases[0].RunID) {
		t.Fatalf("warning delivery was missing, duplicated, or mis-scoped: %+v", mailer.messages)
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
		!strings.Contains(mailer.messages[2].Subject, "expired") {
		t.Fatalf("expected one separate expiry email: %+v", mailer.messages)
	}

	archiveID = uuid.NewString()
	delivery = clock.Add(-time.Second)
	deliverArchive(archiveID, delivery)
	read(endpoint, "blocked", "policy")
	verifyArchive(archiveID, "passed", delivery.Add(-time.Second), delivery, clock)
	renewed := read(endpoint, "ready", "policy")
	assertDeadline(renewed, db.ID, bCapture.Add(24*time.Hour), bCapture.Add(24*time.Hour).Sub(clock).Seconds())
	if renewed.ActiveAlert != nil {
		t.Fatalf("renewed verification still shows an alert: %+v", renewed.ActiveAlert)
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
			advanceEnvironmentBackupRefresh(t, *e.Pool(), db.ID)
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
