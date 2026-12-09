//go:build !no_pg

// adr: 590
package state_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Admission names exactly the tables the source holds rows in. The probe for
// every registered table runs, so a stale table, column or hop fails here.
func TestPgCloneAdmissionInventoryNamesOnlyTablesTheSourceUses(t *testing.T) {
	s, ctx, pool := pgWithPool(t)
	account, err := s.CreateAccount(ctx, "clone-inventory@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	liveApp := func(projectSlug string) state.App {
		t.Helper()
		project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: projectSlug})
		if err != nil {
			t.Fatal(err)
		}
		app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: projectSlug + "-api", WorkloadName: projectSlug + "-api",
			Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
		if err != nil {
			t.Fatal(err)
		}
		deployment, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:inventory"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetDeploymentRootfs(ctx, deployment.ID, "/inventory.ext4", "layers/"+deployment.ID, 4096); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkDeploymentLive(ctx, deployment.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertAppEnvInScope(ctx, account.ID, app.ID, "production", "GREETING", "hello"); err != nil {
			t.Fatal(err)
		}
		return app
	}
	app := liveApp("inventory")
	// Outbound app webhooks have no clone strategy yet; crons are copied
	// paused (ADR-20261104120000 amendment 2026-11-12).
	createWebhook := func(appID string) (any, error) {
		return pool.Exec(ctx, `INSERT INTO app_webhooks(app_id, account_id, target_url, secret_sealed) VALUES($1, $2, 'https://hooks.example.test/deploys', '\x00')`, appID, account.ID)
	}
	// Another project's strategy-less rows are not this source's.
	if _, err := createWebhook(liveApp("neighbour").ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCron(ctx, app.ID, "0 4 * * *", "/nightly", true); err != nil {
		t.Fatal(err)
	}
	var qualified []string
	var checkCapacity func(context.Context, []string) error
	admit := func(target string) (state.ProjectEnvironmentCloneOperation, error) {
		return s.CreateCapturedProjectEnvironmentCloneOperation(ctx, state.ProjectEnvironmentCloneCaptureRequest{AccountID: account.ID, ProjectID: app.ProjectID,
			SourceEnvironment: "production", TargetEnvironment: target, IdempotencyKey: target, RequireCompleteInventory: true,
			QualifiedObjectBackends: qualified, CheckObjectCapacity: checkCapacity})
	}
	if op, err := admit("stage"); err != nil || op.Status != state.CloneOperationPending {
		t.Fatalf("a source using only cloneable tables is admitted: %+v, %v", op, err)
	}
	// Stored workflows and their revisions are copied disabled; failure and
	// publish policies and the project's GitHub deploy settings stay with
	// production (ADR-20261104120000 amendment 2026-12-09).
	saved, err := s.MutateStoredWorkflow(ctx, app.ID, "nightly", state.StoredWorkflowMutation{Action: "save",
		Draft: state.StoredWorkflowDraft("nightly", "/nightly", "")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO stored_workflow_revisions(app_id, name, version, definition, published_by_account_id)
		VALUES($1, 'nightly', $2, '{"name":"nightly"}', $3)`, app.ID, saved.Version, account.ID); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO stored_workflow_failure_policies(app_id, name, version, enabled, failure_threshold, min_completed_runs, window_seconds) VALUES($1, 'nightly', 1, true, 3, 3, 3600)`,
		`INSERT INTO stored_workflow_publish_policies(app_id, mode, version) VALUES($1, 'optional', 1)`,
		`INSERT INTO github_deploy_policies(project_id, account_id) SELECT project_id, account_id FROM apps WHERE id = $1`,
		`INSERT INTO github_deploy_branches(project_id, branch, scope) SELECT project_id, 'main', 'production' FROM apps WHERE id = $1`,
	} {
		if _, err := pool.Exec(ctx, stmt, app.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admit("workflow-stage"); err != nil {
		t.Fatalf("a source with stored workflows and GitHub deploy settings is admitted: %v", err)
	}
	operations := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM project_environment_clone_operations WHERE project_id = $1`, app.ProjectID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	blockers := func(target string) []state.ProjectEnvironmentCloneCoverageBlocker {
		t.Helper()
		_, err := admit(target)
		var inventory *state.ProjectEnvironmentCloneInventoryError
		if !errors.As(err, &inventory) || !errors.Is(err, state.ErrConflict) {
			t.Fatalf("admission must name the inventory blockers: %v", err)
		}
		return inventory.Blockers
	}

	secret := clonePostgresSecretFixture(t, pool, account, app, "staging", "inventory-db", 1)
	bindingID := secret.ManagedPostgresBindingID
	if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_binding_timeouts
		(binding_id, statement_timeout_ms, lock_timeout_ms, idle_in_transaction_session_timeout_ms, revision)
		VALUES ($1, 500, 0, 0, 1)`, bindingID); err != nil {
		t.Fatal(err)
	}
	if _, err := admit("staging-timeouts"); err != nil {
		t.Fatalf("timeouts from staging blocked a production clone: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_bindings SET scope = 'production' WHERE id = $1`, bindingID); err != nil {
		t.Fatal(err)
	}
	secret.Scope = "production"
	if err := s.PutManagedPostgresSecret(ctx, secret); err != nil {
		t.Fatal(err)
	}
	timeoutBlocker := []state.ProjectEnvironmentCloneCoverageBlocker{{Table: "native_postgres_binding_timeouts", Code: state.CloneBlockerStrategyUnavailable}}
	if got := blockers("live-timeouts"); !reflect.DeepEqual(got, timeoutBlocker) {
		t.Fatalf("live timeout blockers = %+v, want %+v", got, timeoutBlocker)
	}
	if err := s.DeleteManagedPostgresSecret(ctx, secret.ManagedCredentialRef); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_bindings SET state = 'deleted', deleted_at = now() WHERE id = $1`, bindingID); err != nil {
		t.Fatal(err)
	}
	if _, err := admit("deleted-timeouts"); err != nil {
		t.Fatalf("timeouts from a deleted binding blocked a production clone: %v", err)
	}
	if _, err := createWebhook(app.ID); err != nil {
		t.Fatal(err)
	}
	want := []state.ProjectEnvironmentCloneCoverageBlocker{{Table: "app_webhooks", Code: state.CloneBlockerStrategyUnavailable}}
	if got := blockers("cron-stage"); !reflect.DeepEqual(got, want) {
		t.Fatalf("blockers = %+v, want %+v", got, want)
	}
	bucket, err := s.ReserveObjectBucket(ctx, state.ObjectBucket{ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Name: "assets", Scope: "production",
		Region: "us-east-1", BackendID: "fixture", BackendFingerprint: strings.Repeat("a", 64), PhysicalName: "gregale-" + strings.ReplaceAll(uuid.NewString(), "-", "")}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimObjectBucket(ctx, account.ID, app.ID, bucket.ID, "source", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishObjectBucket(ctx, bucket.ID, "source", "ready"); err != nil {
		t.Fatal(err)
	}
	// A bucket is named when its backend is not qualified for clones or it
	// has no versioning (ADR-20261103160000).
	want = []state.ProjectEnvironmentCloneCoverageBlocker{{Table: "app_webhooks", Code: state.CloneBlockerStrategyUnavailable},
		{Table: "object_buckets", Resource: "assets", Code: state.CloneBlockerObjectStorageProviderUnqualified},
		{Table: "object_buckets", Resource: "assets", Code: state.CloneBlockerObjectVersioningRequired}}
	if got := blockers("data-stage"); !reflect.DeepEqual(got, want) {
		t.Fatalf("blockers = %+v, want %+v", got, want)
	}
	qualified = []string{"fixture"}
	want = []state.ProjectEnvironmentCloneCoverageBlocker{{Table: "app_webhooks", Code: state.CloneBlockerStrategyUnavailable},
		{Table: "object_buckets", Resource: "assets", Code: state.CloneBlockerObjectVersioningRequired}}
	if got := blockers("qualified-stage"); !reflect.DeepEqual(got, want) {
		t.Fatalf("qualified backend blockers = %+v, want %+v", got, want)
	}
	// Versioning is ready only after a verified all-versions inventory that
	// started once the configuration had propagated.
	inventory := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO object_storage_capacity_reconciliations (id, bucket_id, state, deadline_at, created_at, finished_at, inventory_scope, inventory_verified)
		VALUES ($1, $2, 'completed', now() + interval '1 hour', now() - interval '30 seconds', now(), 'all_versions', true)`, inventory, bucket.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO object_bucket_versioning (bucket_id, desired_status, observed_status, state, versions_required, propagation_until, capacity_job_id)
		VALUES ($1, 'Enabled', 'Enabled', 'ready', true, now() - interval '1 minute', $2)`, bucket.ID, inventory); err != nil {
		t.Fatal(err)
	}
	want = []state.ProjectEnvironmentCloneCoverageBlocker{{Table: "app_webhooks", Code: state.CloneBlockerStrategyUnavailable}}
	if got := blockers("versioned-stage"); !reflect.DeepEqual(got, want) {
		t.Fatalf("a versioned bucket on a qualified backend blocks: %+v, want %+v", got, want)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM app_webhooks WHERE app_id = $1`, app.ID); err != nil {
		t.Fatal(err)
	}
	var sized []string
	capacityErr := &state.ObjectStorageLimitError{Kind: "account_bytes", Limit: 1, Observed: 2, Cause: state.ErrObjectCapacity}
	checkCapacity = func(_ context.Context, ids []string) error {
		sized = ids
		return capacityErr
	}
	if _, err := admit("capacity-stage"); !errors.Is(err, state.ErrObjectCapacity) || !reflect.DeepEqual(sized, []string{bucket.ID}) {
		t.Fatalf("storage limits must refuse the copy: %v, sized %v", err, sized)
	}
	checkCapacity = nil
	if _, err := createWebhook(app.ID); err != nil {
		t.Fatal(err)
	}
	qualified = nil
	if n := operations(); n != 4 {
		t.Fatalf("a refused admission must not create an operation; have %d", n)
	}
	// A bucket scoped to another environment is not the source's, and a
	// deleted one holds nothing to copy, so neither blocks admission.
	other, err := s.ReserveObjectBucket(ctx, state.ObjectBucket{ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Name: "stage-assets", Scope: "stage",
		Region: "us-east-1", BackendID: "fixture", BackendFingerprint: strings.Repeat("a", 64), PhysicalName: "gregale-" + strings.ReplaceAll(uuid.NewString(), "-", "")}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimObjectBucket(ctx, account.ID, app.ID, other.ID, "source", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishObjectBucket(ctx, other.ID, "source", "ready"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimObjectBucket(ctx, account.ID, app.ID, bucket.ID, "drop", "deleting"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishObjectBucket(ctx, bucket.ID, "drop", "deleted"); err != nil {
		t.Fatal(err)
	}
	want = []state.ProjectEnvironmentCloneCoverageBlocker{{Table: "app_webhooks", Code: state.CloneBlockerStrategyUnavailable}}
	if got := blockers("deleted-stage"); !reflect.DeepEqual(got, want) {
		t.Fatalf("deleted and other-environment buckets must not block: blockers = %+v, want %+v", got, want)
	}
	// Internal checkpoint work still captures sources admission refuses.
	if _, err := s.CreateCapturedProjectEnvironmentCloneOperation(ctx, state.ProjectEnvironmentCloneCaptureRequest{AccountID: account.ID, ProjectID: app.ProjectID,
		SourceEnvironment: "production", TargetEnvironment: "internal", IdempotencyKey: "internal"}); err != nil {
		t.Fatal(err)
	}
}
