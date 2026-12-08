//go:build !no_pg

package apidserver_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresschema"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectEnvironmentPromotionPostgresRecoveryAndBackupPolicyHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	acct, store := *e.Acct(), *e.Store()
	if err := store.MarkAccountEmailVerified(ctx, acct.ID); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{
		AccountID: acct.ID, Slug: "shop", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: acct.ID, ProjectID: project.ID, Slug: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	createApp := func(slug string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{
			AccountID: acct.ID, ProjectID: project.ID, Slug: slug, WorkloadName: slug, Type: state.AppTypeApp, Status: state.AppActive,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, scope := range []string{"staging", state.DefaultEnvScope} {
			digest := sha256.Sum256([]byte(slug + "/" + scope))
			d, err := store.CreateDeployment(ctx, state.Deployment{
				AppID: app.ID, Scope: scope, SourceSHA256: hex.EncodeToString(digest[:]), Kind: state.DeploymentKindGitHub, Status: state.DeployPending,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetDeploymentRootfs(ctx, d.ID, "/rootfs/"+slug+"/"+scope, "apps/"+slug+"/"+scope+".ext4", 42); err != nil {
				t.Fatal(err)
			}
			stampPromotionSourceArtifact(ctx, t, store, d.ID)
			if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
		}
		return app
	}
	app, reports := createApp("shop-api"), createApp("shop-reports")

	clock := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	provider := &restoreDrillAPIProvider{retentionSeconds: 3600, oldestRecoverable: clock.Add(-time.Minute)}
	service, catalog, registry := newRestoreDrillAPIService(t, *e.Pool(), provider, func() time.Time { return clock })
	bindings, err := managedpostgres.NewBindingService(registry, catalog, catalog, customRolesAPISink{}, managedpostgres.BindingServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	(*e.S()).WithManagedPostgres(service, nil, bindings, nil, nil, nil)
	reconciler, err := managedpostgres.NewReconciler(service, managedpostgres.ReconcilerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) managedpostgres.Database {
		t.Helper()
		db, err := service.Create(ctx, managedpostgres.CreateRequest{
			AccountID: acct.ID, Name: name, Spec: graceTestSpec(managedpostgres.ClassDevelopment),
		})
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	stageDB, prodDB := create("stage-database"), create("prod-database")
	stage, prod := stageDB.ID, prodDB.ID
	bind := func(app state.App, id, scope, key string) string {
		t.Helper()
		binding, created, err := catalog.ReserveBinding(ctx, managedpostgres.Binding{
			ID: uuid.NewString(), AccountID: acct.ID, DatabaseID: id, AppID: app.ID, Scope: scope,
			EnvironmentKey: key, Access: managedpostgres.CredentialReadWrite, State: managedpostgres.BindingStateProvisioning,
			CredentialGeneration: 1, CreatedAt: clock, UpdatedAt: clock,
		})
		if err != nil || !created {
			t.Fatalf("reserve %s %s binding: created=%t err=%v", scope, key, created, err)
		}
		return binding.ID
	}
	bind(app, stage, "staging", "DATABASE_URL")
	// Legacy production serves from the default scope. A binding in the
	// other production scope is not part of that deployment's runtime.
	bind(app, stage, "production", "UNUSED_DATABASE_URL")
	primary := bind(app, prod, state.DefaultEnvScope, "DATABASE_URL")
	secondary := bind(reports, prod, state.DefaultEnvScope, "REPORTS_DATABASE_URL")
	clock = clock.Add(20 * time.Second)
	drill := func(dbID, table string) string {
		t.Helper()
		req := api.StartManagedPostgresRestoreDrillRequest{RunID: uuid.NewString(), PointInTime: clock.Add(-time.Second), ExpectTable: table}
		if _, created, err := service.StartRestoreDrill(ctx, acct.ID, dbID, req, nil); err != nil || !created {
			t.Fatalf("start drill: created=%t err=%v", created, err)
		}
		if err := reconciler.SweepRestoreDrills(ctx); err != nil {
			t.Fatal(err)
		}
		return req.RunID
	}
	stagePassed := drill(stage, "")
	stageCheck, err := service.CheckRestoreDrill(ctx, acct.ID, stage, api.ManagedPostgresRecoveryDefaultMaxAge)
	if err != nil || !stageCheck.Passed || stageCheck.LatestAttempt == nil || stageCheck.LatestAttempt.RunID != stagePassed {
		t.Fatalf("staging did not have passing evidence: %+v %v", stageCheck, err)
	}
	productionFailed := drill(prod, "public.missing")

	const path = "/v1/projects/shop/environments/production/"
	read := func(extraQuery string, headers map[string]string) (api.ProjectEnvironmentPromotionPreviewResponse, string) {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path+"promotion-preview?from=staging"+extraQuery, nil, headers)
		if rec.Code != http.StatusOK {
			t.Fatalf("preview status=%d body=%s", rec.Code, rec.Body)
		}
		var result api.ProjectEnvironmentPromotionPreviewResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result, rec.Body.String()
	}
	before, raw := read("", nil)
	recovery := before.PostgresRecovery
	if !before.CanPromote || !before.ApprovalRequired || recovery == nil ||
		recovery.Environment != "production" || recovery.Status != "attention" || recovery.Code != "postgres_recovery_needs_attention" ||
		recovery.MaxAgeSeconds != api.ManagedPostgresRecoveryDefaultMaxAge.Seconds() || len(recovery.Databases) != 1 ||
		strings.Contains(raw, stage) || strings.Contains(raw, stagePassed) {
		t.Fatalf("unexpected promotion preview: %s", raw)
	}
	database := recovery.Databases[0]
	if recovery.BackupMaxAgeSeconds != 0 || database.BackupCheck != nil || database.DatabaseID != prod || database.LatestRunID != productionFailed || !database.NeedsAttention ||
		database.Action == nil || !slices.Equal(database.Action.CommandArgs, []string{
		"gregale", "postgres", "restore-drill-status", prod, productionFailed, "--json",
	}) {
		t.Fatalf("unexpected recovery drill action: %+v", database)
	}
	if len(database.Bindings) != 2 {
		t.Fatalf("expected both production bindings: %+v", database.Bindings)
	}
	expected := map[string]api.ProjectPromotionRecoveryBinding{
		"DATABASE_URL":         {BindingID: primary, AppID: app.ID, WorkloadSlug: app.Slug},
		"REPORTS_DATABASE_URL": {BindingID: secondary, AppID: reports.ID, WorkloadSlug: reports.Slug},
	}
	for _, binding := range database.Bindings {
		want := expected[binding.EnvironmentKey]
		if binding.BindingID != want.BindingID || binding.AppID != want.AppID || binding.WorkloadSlug != want.WorkloadSlug {
			t.Fatalf("unexpected binding: %+v", binding)
		}
		delete(expected, binding.EnvironmentKey)
	}
	for _, invalid := range []string{"", "0s", "tomorrow"} {
		rec := e.Do(t, http.MethodGet, path+"promotion-preview?from=staging&backup_max_age="+invalid, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid age %q returned %d: %s", invalid, rec.Code, rec.Body)
		}
	}
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "project-reader", []string{api.ScopeProjectEnvironmentRead}); err != nil {
		t.Fatal(err)
	}
	projectReaderHeaders := map[string]string{"Authorization": "Bearer " + token}
	restricted, raw := read("&backup_max_age=24h", projectReaderHeaders)
	if restricted.PostgresRecovery != nil || restricted.PromotionHash != before.PromotionHash || strings.Contains(raw, prod) || strings.Contains(raw, productionFailed) {
		t.Fatalf("project reader received PostgreSQL data or a different preview identity: %s", raw)
	}

	approvalToken, approval, problem := (*e.S()).IssueProjectEnvironmentPromotionApproval(ctx, acct, project.Slug, "production", before.PromotionToken)
	if problem != nil {
		t.Fatalf("issue promotion approval: %+v", problem)
	}
	deliver, receipt := backupCheckEvidenceFixture(t, *e.Pool(), prodDB, func() time.Time { return clock })
	a, b := uuid.NewString(), uuid.NewString()
	aDelivered := clock.Add(-time.Hour)
	deliver(a, aDelivered)
	runA := receipt(a, "passed", aDelivered.Add(-time.Minute), aDelivered, aDelivered.Add(time.Minute))
	checkPreview := func(status, archive, lastPassed string) api.ManagedPostgresBackupCheck {
		t.Helper()
		preview, body := read("&backup_max_age=24h", nil)
		report := preview.PostgresRecovery
		if !preview.CanPromote || preview.ApprovalRequired != before.ApprovalRequired || preview.PromotionHash != before.PromotionHash ||
			report == nil || report.BackupMaxAgeSeconds != 86400 || len(report.Databases) != 1 ||
			report.Databases[0].DatabaseID != prod || len(report.Databases[0].Bindings) != 2 ||
			strings.Contains(body, stage) {
			t.Fatalf("backup advisory changed promotion eligibility or destination scope: %s", body)
		}
		check := report.Databases[0].BackupCheck
		if check == nil || check.DatabaseID != prod || check.Status != status || check.Passed != (status == "passed") ||
			check.LatestArchiveID != archive || check.LastPassed == nil || check.LastPassed.RunID != lastPassed {
			t.Fatalf("wanted %s for archive %s: %s", status, archive, body)
		}
		return *check
	}
	checkPreview("passed", a, runA)
	bCaptured, bDelivered := clock.Add(-2*time.Minute), clock.Add(-time.Minute)
	deliver(b, bDelivered)
	unverified := checkPreview("unverified", b, runA)
	if unverified.CapturedAt != nil || unverified.Action == nil ||
		!slices.Equal(unverified.Action.CommandArgs, []string{"gregale", "postgres", "backup", "status", prod, "--json"}) {
		t.Fatalf("unverified delivery has the wrong evidence or follow-up command: %+v", unverified)
	}
	runB := receipt(b, "cleaning_up", bCaptured, bDelivered, clock)
	pending := checkPreview("cleanup_pending", b, runA)
	if pending.Action == nil || pending.Action.RunID != runB {
		t.Fatalf("cleanup advisory does not name its run: %+v", pending)
	}
	if _, err := (*e.Pool()).Exec(ctx, `UPDATE native_postgres_backup_verifications SET state='passed', finished_at=$3 WHERE database_id=$1 AND id=$2`, prod, runB, clock); err != nil {
		t.Fatal(err)
	}
	passed := checkPreview("passed", b, runB)
	if passed.CapturedAt == nil || !passed.CapturedAt.Equal(bCaptured) || passed.Action != nil {
		t.Fatalf("passing verification has the wrong capture or follow-up: %+v", passed)
	}

	clock = clock.Add(2 * time.Minute)
	productionPassed := drill(prod, "")
	after, raw := read("&backup_max_age=24h", nil)
	recovery = after.PostgresRecovery
	if !after.CanPromote || after.PromotionHash != before.PromotionHash || recovery == nil || recovery.Status != "ready" ||
		len(recovery.Databases) != 1 || recovery.Databases[0].LatestRunID != productionPassed ||
		recovery.Databases[0].LastPassingAt == nil || recovery.Databases[0].NeedsAttention || recovery.Databases[0].Action != nil {
		t.Fatalf("passing drill changed promotion identity or left recovery attention: %s", raw)
	}
	rec := e.Do(t, http.MethodPost, path+"promote", api.PromoteProjectEnvironmentRequest{
		FromEnvironment: "staging", PromotionToken: before.PromotionToken, ApprovalToken: approvalToken,
	}, map[string]string{"Idempotency-Key": "recovery-advisory-test", "Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		t.Fatalf("promote with original approval status=%d body=%s", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodGet, path+"approvals/"+approval.ID, nil, nil)
	var status api.ProjectEnvironmentApprovalStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); rec.Code != http.StatusOK || err != nil || status.Status != "consumed" {
		t.Fatalf("verify original approval was consumed: status=%d body=%s decode=%v", rec.Code, rec.Body, err)
	}

	readStatus := func(id string, headers map[string]string) api.ProjectEnvironmentPromotionStatusResponse {
		t.Helper()
		response := e.Do(t, http.MethodGet, path+"promotions/"+id, nil, headers)
		var result api.ProjectEnvironmentPromotionStatusResponse
		err := json.Unmarshal(response.Body.Bytes(), &result)
		if response.Code != http.StatusOK || err != nil || result.PromotionID != id || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("promotion history: %d %s (%v)", response.Code, response.Body, err)
		}
		return result
	}
	legacy, _, err := store.ProjectEnvironmentPromotionByIdempotencyKey(ctx, acct.ID, project.Slug, "recovery-advisory-test")
	if err != nil {
		t.Fatal(err)
	}
	if history := readStatus(legacy.ID, nil); history.BackupReceipt != nil {
		t.Fatalf("promotion without a required policy fabricated evidence: %+v", history.BackupReceipt)
	}

	// Configure a required policy after the advisory-only promotion.
	maxAge := int64(24 * time.Hour / time.Second)
	policyRequest := api.UpdateProjectEnvironmentRequest{PromotionBackupMaxAgeSeconds: &maxAge}
	policyResponse := e.Do(t, http.MethodPatch, strings.TrimSuffix(path, "/"), policyRequest, nil)
	var environment api.ProjectEnvironmentResponse
	if err := json.Unmarshal(policyResponse.Body.Bytes(), &environment); policyResponse.Code != http.StatusOK || err != nil ||
		environment.PromotionBackupPolicy == nil || environment.PromotionBackupPolicy.MaxAgeSeconds != maxAge || environment.PromotionBackupPolicy.Revision != 1 {
		t.Fatalf("configure required backup policy: status=%d body=%s decode=%v", policyResponse.Code, policyResponse.Body, err)
	}
	if response := e.Do(t, http.MethodPatch, "/v1/projects/shop/environments/staging", policyRequest, nil); response.Code != http.StatusConflict {
		t.Fatalf("unprotected environment accepted a policy: %d %s", response.Code, response.Body)
	}
	reviewed, raw := read("", nil)
	if reviewed.PromotionBackupPolicy == nil || *reviewed.PromotionBackupPolicy != *environment.PromotionBackupPolicy ||
		reviewed.PostgresRecovery == nil || len(reviewed.PostgresRecovery.Databases) != 1 ||
		reviewed.PostgresRecovery.Databases[0].BackupCheck == nil || !reviewed.PostgresRecovery.Databases[0].BackupCheck.Passed {
		t.Fatalf("required backup evidence missing from review: %s", raw)
	}
	approvalToken, approval, problem = (*e.S()).IssueProjectEnvironmentPromotionApproval(ctx, acct, project.Slug, "production", reviewed.PromotionToken)
	if problem != nil {
		t.Fatalf("approve policy-bound promotion: %+v", problem)
	}
	input := api.PromoteProjectEnvironmentRequest{
		FromEnvironment: "staging", PromotionToken: reviewed.PromotionToken, ApprovalToken: approvalToken,
	}
	headers := map[string]string{"Idempotency-Key": "required-backup-test", "Content-Type": "application/json"}
	c := uuid.NewString()
	cCaptured, cDelivered := clock.Add(-2*time.Second), clock.Add(-time.Second)
	deliver(c, cDelivered)

	readBlocked := func(headers map[string]string, allowed bool) {
		t.Helper()
		response := e.Do(t, http.MethodPost, path+"promote", input, headers)
		var blocked api.Problem
		err := json.Unmarshal(response.Body.Bytes(), &blocked)
		gate := blocked.PromotionBackupGate
		if response.Code != http.StatusConflict || err != nil || blocked.Code != api.CodePromotionBackupRequired ||
			gate == nil || gate.Status != "blocked" || gate.Policy != *reviewed.PromotionBackupPolicy {
			t.Fatalf("expected backup refusal: status=%d body=%s decode=%v", response.Code, response.Body, err)
		}
		if !allowed {
			if len(gate.Blockers) != 0 || strings.Contains(response.Body.String(), prod) {
				t.Fatalf("deploy key received scoped database evidence: %s", response.Body)
			}
			return
		}
		if len(gate.Blockers) != 1 {
			t.Fatalf("shared database should have one blocker: %s", response.Body)
		}
		blocker := gate.Blockers[0]
		if blocker.DatabaseID != prod || blocker.Status != "unverified" || blocker.Code != "backup_verification_missing" ||
			len(blocker.Bindings) != 2 || blocker.Action == nil ||
			!slices.Equal(blocker.Action.CommandArgs, []string{"gregale", "postgres", "backup", "status", prod, "--json"}) {
			t.Fatalf("incorrect backup refusal: %s", response.Body)
		}
	}
	readBlocked(headers, true)
	token, hash, err = api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "promotion-deployer", []string{api.ScopeDeployWrite, api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	deployHeaders := map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": headers["Idempotency-Key"], "Content-Type": "application/json"}
	readBlocked(deployHeaders, false)
	if response := e.Do(t, http.MethodPatch, strings.TrimSuffix(path, "/"), policyRequest, deployHeaders); response.Code != http.StatusForbidden {
		t.Fatalf("deploy key could edit policy: %d %s", response.Code, response.Body)
	}
	if _, _, err := store.ProjectEnvironmentPromotionByIdempotencyKey(ctx, acct.ID, project.Slug, headers["Idempotency-Key"]); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("refused promotion left a durable operation: %v", err)
	}
	rec = e.Do(t, http.MethodGet, path+"approvals/"+approval.ID, nil, nil)
	status = api.ProjectEnvironmentApprovalStatusResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); rec.Code != http.StatusOK || err != nil || status.Status != "pending" {
		t.Fatalf("backup refusal consumed approval: %d %s (%v)", rec.Code, rec.Body, err)
	}

	runC := receipt(c, "cleaning_up", cCaptured, cDelivered, clock)
	rec = e.Do(t, http.MethodPost, path+"promote", input, headers)
	var cleanup api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &cleanup); rec.Code != http.StatusConflict || err != nil ||
		cleanup.PromotionBackupGate == nil || len(cleanup.PromotionBackupGate.Blockers) != 1 ||
		cleanup.PromotionBackupGate.Blockers[0].Status != "cleanup_pending" ||
		cleanup.PromotionBackupGate.Blockers[0].Action == nil || cleanup.PromotionBackupGate.Blockers[0].Action.RunID != runC {
		t.Fatalf("unfinished cleanup admitted promotion: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if _, err := (*e.Pool()).Exec(ctx, `UPDATE native_postgres_backup_verifications SET state='passed', finished_at=$3 WHERE database_id=$1 AND id=$2`, prod, runC, clock); err != nil {
		t.Fatal(err)
	}
	currentCheck := e.Do(t, http.MethodGet, path+"backup-check", nil, nil)
	var ready api.ProjectEnvironmentBackupCheckResponse
	if err := json.Unmarshal(currentCheck.Body.Bytes(), &ready); currentCheck.Code != http.StatusOK || err != nil || !ready.Ready() || ready.FreshUntil == nil {
		t.Fatalf("promotion retry needs current passing backup evidence: %d %s (%v)", currentCheck.Code, currentCheck.Body, err)
	}

	// The result above is a read. A newer delivery can replace its evidence
	// before the exact same approved promotion arrives for admission.
	clock = clock.Add(time.Minute)
	c, cCaptured, cDelivered = uuid.NewString(), clock.Add(-2*time.Second), clock.Add(-time.Second)
	deliver(c, cDelivered)
	readBlocked(headers, true)
	if _, _, err := store.ProjectEnvironmentPromotionByIdempotencyKey(ctx, acct.ID, project.Slug, headers["Idempotency-Key"]); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stale readiness created a durable promotion: %v", err)
	}
	runC = receipt(c, "passed", cCaptured, cDelivered, clock)
	rec = e.Do(t, http.MethodPost, path+"promote", input, headers)
	var admitted api.ProjectEnvironmentPromotionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); rec.Code != http.StatusOK || err != nil || admitted.PromotionID == "" {
		t.Fatalf("retry with the original approval: %d %s (%v)", rec.Code, rec.Body, err)
	}
	rec = e.Do(t, http.MethodGet, path+"approvals/"+approval.ID, nil, nil)
	status = api.ProjectEnvironmentApprovalStatusResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); rec.Code != http.StatusOK || err != nil || status.Status != "consumed" {
		t.Fatalf("admission did not consume the original approval: %d %s (%v)", rec.Code, rec.Body, err)
	}
	history := readStatus(admitted.PromotionID, nil)
	recorded := history.BackupReceipt
	if recorded == nil || !recorded.Valid() || recorded.Status != "ready" ||
		recorded.EnvironmentID != environment.ID || recorded.Policy != *reviewed.PromotionBackupPolicy ||
		!recorded.EvaluatedAt.Equal(clock) || len(recorded.Databases) != 1 {
		t.Fatalf("admission backup receipt: %+v", recorded)
	}
	entry := recorded.Databases[0]
	run := entry.Verification
	if run.ArchiveID != c || run.RunID != runC || run.DatabaseID != prod ||
		run.CapturedAt == nil || !run.CapturedAt.Equal(cCaptured) || !run.DeliveredAt.Equal(cDelivered) ||
		run.CheckedAt == nil || !run.CheckedAt.Equal(clock) || run.FinishedAt == nil || !run.FinishedAt.Equal(clock) ||
		len(entry.Bindings) != 2 || entry.Action == nil ||
		!slices.Equal(entry.Action.CommandArgs, []string{"gregale", "postgres", "backup", "status", prod, "--run-id", runC, "--json"}) {
		t.Fatalf("incomplete exact backup evidence: %+v", entry)
	}
	if scoped := readStatus(admitted.PromotionID, deployHeaders); scoped.BackupReceipt != nil {
		t.Fatalf("promotion reader without PostgreSQL scope received backup history: %+v", scoped.BackupReceipt)
	}

	clock = clock.Add(time.Hour)
	nextArchive := uuid.NewString()
	nextDelivered := clock.Add(-time.Minute)
	deliver(nextArchive, nextDelivered)
	nextRun := receipt(nextArchive, "passed", nextDelivered.Add(-time.Minute), nextDelivered, clock)
	current, err := service.CheckBackup(ctx, acct.ID, prod, 24*time.Hour)
	if err != nil || !current.Passed || current.LatestArchiveID != nextArchive || current.LastPassed == nil || current.LastPassed.RunID != nextRun {
		t.Fatalf("new archive did not replace current evidence: %+v (%v)", current, err)
	}
	if afterDelivery := readStatus(admitted.PromotionID, nil); !reflect.DeepEqual(afterDelivery.BackupReceipt, recorded) {
		t.Fatalf("new verified archive changed admission evidence: before=%+v after=%+v", recorded, afterDelivery.BackupReceipt)
	}

	t.Run("reviewed schema admission", func(t *testing.T) {
		if _, err := (*e.Pool()).Exec(ctx, `
			UPDATE managed_postgres_bindings
			SET state='ready', provider_identity_id='fixture', credential_ref='fixture'
			WHERE id IN ($1,$2)
		`, primary, secondary); err != nil {
			t.Fatal(err)
		}
		manifest := api.ProjectPromotionPostgresSchemaManifest{
			SchemaVersion: 1, ProjectID: project.ID, EnvironmentID: environment.ID,
			Databases: []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: prod,
				SHA256: postgresschema.Digest([]postgresschema.Object{
					{ObjectKey: postgresschema.ObjectKey{Kind: "relation", Relation: "orders"}, Definition: "r"},
					{ObjectKey: postgresschema.ObjectKey{Kind: "column", Relation: "orders", Name: "id"}, Definition: "bigint"},
				}),
			}},
		}
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		provider.schemaColumnType = "bigint"
		schemaQuery := "&postgres_schema_baselines=" + url.QueryEscape(string(raw))
		preview, body := read(schemaQuery, nil)
		preflight, preflightBody := read(schemaQuery, projectReaderHeaders)
		if !preflight.PostgresSchema.Matches(manifest) || preflight.PromotionHash != preview.PromotionHash {
			t.Fatalf("narrow preflight credential lost its schema verdict: %s", preflightBody)
		}
		if !preview.CanPromote || !preview.PostgresSchema.Matches(manifest) ||
			preview.PostgresSchema.ManifestSHA256 != manifest.Fingerprint() || preview.PromotionToken == "" {
			t.Fatalf("schema-bound preview is missing verified evidence: %s", body)
		}
		approvalToken, approval, problem := (*e.S()).IssueProjectEnvironmentPromotionApproval(ctx, acct, project.Slug, "production", preview.PromotionToken)
		if problem != nil {
			t.Fatal(problem)
		}
		input := api.PromoteProjectEnvironmentRequest{FromEnvironment: "staging", PromotionToken: preview.PromotionToken, ApprovalToken: approvalToken}
		headers := map[string]string{"Authorization": deployHeaders["Authorization"], "Idempotency-Key": "reviewed-schema-test"}
		for _, tc := range []struct {
			column string
			status int
			code   string
			retry  bool
		}{
			{"text", http.StatusConflict, "postgres_schema_drift", false},
			{"", http.StatusServiceUnavailable, "postgres_schema_evidence_unavailable", true},
		} {
			provider.schemaColumnType = tc.column
			blocked := e.Do(t, http.MethodPost, path+"promote", input, headers)
			var failure api.Problem
			if err := json.Unmarshal(blocked.Body.Bytes(), &failure); err != nil || blocked.Code != tc.status ||
				failure.PromotionSchemaCheck == nil || failure.PromotionSchemaCheck.Verdict.Code != tc.code ||
				len(failure.PromotionSchemaCheck.Verdict.Databases) != 0 ||
				failure.Retryable == nil || *failure.Retryable != tc.retry {
				t.Fatalf("wrong schema refusal: %d %s (%v)", blocked.Code, blocked.Body, err)
			}
			if _, _, err := store.ProjectEnvironmentPromotionByIdempotencyKey(ctx, acct.ID, project.Slug, headers["Idempotency-Key"]); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("blocked schema created a promotion: %v", err)
			}
		}
		provider.schemaColumnType = "bigint"
		response := e.Do(t, http.MethodPost, path+"promote", input, headers)
		var accepted api.ProjectEnvironmentPromotionResponse
		if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil || response.Code != http.StatusOK || accepted.PromotionID == "" {
			t.Fatalf("schema retry with original approval: %d %s (%v)", response.Code, response.Body, err)
		}
		saved := readStatus(accepted.PromotionID, nil)
		if saved.SchemaReceipt == nil || saved.SchemaReceipt.Dispatch != nil || !saved.SchemaReceipt.Admission.Verdict.Matches(manifest) ||
			saved.SchemaReceipt.Admission.Verdict.ManifestSHA256 != manifest.Fingerprint() || saved.BackupReceipt == nil {
			t.Fatalf("admission receipts missing: %+v", saved)
		}
		scoped := readStatus(accepted.PromotionID, deployHeaders)
		if scoped.SchemaReceipt == nil || scoped.SchemaReceipt.Admission.Verdict.ManifestSHA256 != manifest.Fingerprint() ||
			len(scoped.SchemaReceipt.Admission.Verdict.Databases) != 0 {
			t.Fatalf("reader without managed PostgreSQL scope did not get a summary receipt: %+v", scoped.SchemaReceipt)
		}
		response = e.Do(t, http.MethodGet, path+"approvals/"+approval.ID, nil, nil)
		var approvalStatus api.ProjectEnvironmentApprovalStatusResponse
		if err := json.Unmarshal(response.Body.Bytes(), &approvalStatus); err != nil || response.Code != http.StatusOK || approvalStatus.Status != "consumed" {
			t.Fatalf("schema admission did not consume approval: %d %s (%v)", response.Code, response.Body, err)
		}
	})

	maxAge = 0
	if response := e.Do(t, http.MethodPatch, strings.TrimSuffix(path, "/"), policyRequest, nil); response.Code != http.StatusOK {
		t.Fatalf("disable required backup policy: %d %s", response.Code, response.Body)
	}
	rec = e.Do(t, http.MethodPost, path+"promote", input, headers)
	var replayed api.ProjectEnvironmentPromotionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replayed); rec.Code != http.StatusOK || err != nil || replayed.PromotionID != admitted.PromotionID {
		t.Fatalf("policy change invalidated admitted replay: %d %s (%v)", rec.Code, rec.Body, err)
	}
	replayedHistory := readStatus(replayed.PromotionID, nil)
	if !reflect.DeepEqual(replayedHistory.BackupReceipt, recorded) {
		t.Fatalf("replay or policy update changed admission evidence: before=%+v after=%+v", recorded, replayedHistory.BackupReceipt)
	}

	rec = e.Do(t, http.MethodPost, path+"promote", input, map[string]string{"Idempotency-Key": "fresh-attempt-old-policy"})
	var changed api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &changed); rec.Code != http.StatusConflict || err != nil || changed.Code != api.CodePromotionBackupPolicyChanged {
		t.Fatalf("fresh admission accepted a stale policy: %d %s (%v)", rec.Code, rec.Body, err)
	}
}
