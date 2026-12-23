// adr: 466 — durable admission fences do not constitute writer-drain evidence.
package managedpostgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func admissionCutoverFixture(t *testing.T) (*PostgresStore, *state.PgStore, Cutover, state.ComputeNode) {
	t.Helper()
	s, pool, ctx, account := postgresStoreFixture(t)
	ps := state.NewPgStore(pool)
	app, err := ps.CreateApp(ctx, state.App{AccountID: account, Slug: "fence-" + uuid.NewString(), Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	source := postgresReadyDatabase(t, s, account, "source", now.Add(-time.Hour))
	// Modern source fences require independently recorded dataset identity.
	source.DataResourceID = "dataset-" + source.ID
	if _, err := s.pool.Exec(ctx, `UPDATE managed_postgres_databases SET data_resource_id=$2 WHERE id=$1`, source.ID, source.DataResourceID); err != nil {
		t.Fatal(err)
	}
	input := postgresTestDatabase(account, "restore", now.Add(-time.Hour))
	input.RestoreSourceDatabaseID, input.RestoreSourceResourceID, input.RestorePointInTime = source.ID, source.DataResourceID, now.Add(-time.Minute)
	target, _, err := s.Reserve(ctx, input, 10)
	if err != nil {
		t.Fatal(err)
	}
	target, err = s.Claim(ctx, account, target.ID, "restore", StateProvisioning, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RecordProviderResource(ctx, target.ID, "restore", "restored-resource", now); err != nil {
		t.Fatal(err)
	}
	target, err = s.FinishProvision(ctx, target.ID, "restore", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DATABASE_URL", "MIGRATION_DATABASE_URL"} {
		b := testBinding(account, source.ID, app.ID, uuid.NewString(), now)
		b.EnvironmentKey, b.Scope = key, "default"
		if key == "MIGRATION_DATABASE_URL" {
			b.Access = CredentialMigration
		}
		if _, _, err = s.ReserveBinding(ctx, b); err != nil {
			t.Fatal(err)
		}
		claimed, err := s.ClaimBinding(ctx, account, b.ID, "binding", BindingStateProvisioning, now, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		ref, err := (&postgresBindingCredentialSink{store: ps}).Put(ctx, claimed, bindingTestMaterial())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.FinishBindingProvision(ctx, b.ID, "binding", "provider-role", ref, now); err != nil {
			t.Fatal(err)
		}
	}
	c, _, err := s.ReserveCutover(ctx, PrepareCutoverRequest{ID: uuid.NewString(), AccountID: account, AppID: app.ID, Scope: "default", SourceDatabaseID: source.ID, TargetDatabaseID: target.ID}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.Credentials {
		claim, err := s.ClaimCutover(ctx, account, c.ID, uuid.NewString(), now, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if err = s.SaveCutoverCredential(ctx, claim, m, SealedCredential{ProviderIdentityID: "role-" + m.ID, Ref: "ref-" + m.ID, Ciphertext: []byte("age-envelope"), Kid: "recipient", ValueHash: "hash"}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.RequestCutoverVerification(ctx, account, c.ID, now); err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimCutover(ctx, account, c.ID, "verify", now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range claim.Credentials {
		if err = s.SaveCutoverVerification(ctx, claim, m, now); err != nil {
			t.Fatal(err)
		}
	}
	c, err = s.GetCutover(ctx, account, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	role := "compute-node"
	node, err := ps.CreateComputeNode(ctx, state.ComputeNode{Name: "fence-" + uuid.NewString(), TargetURL: "tcp://127.0.0.1:50051", VPCPUs: 4, MemMB: 4096, MaxConcurrency: 20, AdmissionCeilingMB: 4096, VCPUBudget: 4, Active: true, Role: &role})
	if err != nil {
		t.Fatal(err)
	}
	return s, ps, c, node
}

func TestPostgresCutoverAdmissionFenceCancellation(t *testing.T) {
	s, ps, c, node := admissionCutoverFixture(t)
	ctx := context.Background()
	warm, err := ps.CreateInstance(ctx, c.AppID, "", string(state.StateWarm), 256, node.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	// Worker residency now reserves a concrete deployment before admission.
	deployment, err := ps.CreateDeployment(ctx, state.Deployment{AppID: c.AppID,
		Scope: "default", Kind: state.DeploymentKindImage, Status: state.DeployLive,
		ImageDigest: "sha256:" + strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	fence, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID)
	if err != nil || fence.FencedAt.IsZero() {
		t.Fatalf("fence: %+v %v", fence, err)
	}
	repeat, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID)
	if err != nil || repeat != fence {
		t.Fatalf("idempotency: %+v %v", repeat, err)
	}
	if _, err = s.FenceCutoverAdmission(ctx, uuid.NewString(), c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant isolation: %v", err)
	}
	for _, mode := range []string{"normal", "mirror", "worker", "job"} {
		if _, err = ps.CreateInstanceWithMode(ctx, c.AppID, deployment.ID, "cold_booting", 256, node.ID, "", mode); !errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
			t.Fatalf("admitted %s: %v", mode, err)
		}
	}
	if _, err = ps.PublishInstanceRuntime(ctx, warm.ID, "warm", "fenced-netns", "10.0.0.1", 20001); !errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
		t.Fatalf("warm promotion: %v", err)
	}
	if err = ps.UpdateInstanceState(ctx, warm.ID, "parked"); err != nil {
		t.Fatal("cleanup blocked", err)
	}
	if _, err = s.pool.Exec(ctx, `UPDATE apps SET managed_postgres_admission_cutover_id=NULL,managed_postgres_admission_fenced_at=NULL WHERE id=$1`, c.AppID); err == nil {
		t.Fatal("live fence released manually")
	}
	_, down := cutoverMigrationStatements(t, "20261001175350459_managed_postgres_cutover_admission_fence.sql")
	if _, err = s.pool.Exec(ctx, down); err == nil {
		t.Fatal("rollback discarded a live admission fence")
	}
	now := time.Now().UTC()
	if _, err = s.RequestCutoverVerification(ctx, c.AccountID, c.ID, now); err != nil {
		t.Fatal("refresh fenced credentials", err)
	}
	if repeat, err = s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); err != nil || repeat != fence {
		t.Fatal("refresh lost existing barrier", err)
	}
	if _, err = s.CancelCutover(ctx, c.AccountID, c.ID, now); err != nil {
		t.Fatal(err)
	}
	for i, m := range c.Credentials {
		claim, err := s.ClaimCutover(ctx, c.AccountID, c.ID, uuid.NewString(), now, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if err = s.RevokeCutoverCredential(ctx, claim, m, now); err != nil {
			t.Fatal(err)
		}
		fenced, err := ps.ManagedPostgresAdmissionFenced(ctx, c.AppID)
		if err != nil || fenced != (i < len(c.Credentials)-1) {
			t.Fatalf("revocation %d fence=%v: %v", i, fenced, err)
		}
	}
	if _, err = ps.CreateInstance(ctx, c.AppID, "", "cold_booting", 256, node.ID, ""); err != nil {
		t.Fatal("cancel did not resume admission", err)
	}
}

func TestPostgresCutoverAdmissionRejectsStaleVerification(t *testing.T) {
	s, _, c, _ := admissionCutoverFixture(t)
	ctx := context.Background()
	// A fresh group stamp cannot hide a stale member, nor can a future stamp
	// extend the wall-clock evidence window.
	for _, age := range []time.Duration{-6 * time.Minute, time.Minute} {
		if _, err := s.pool.Exec(ctx, `UPDATE managed_postgres_cutover_credentials SET verified_at=$2 WHERE id=$1`, c.Credentials[0].ID, time.Now().Add(age)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); !errors.Is(err, ErrConflict) {
			t.Fatalf("age %s: %v", age, err)
		}
	}
}

func TestPostgresCutoverAdmissionFencesOldTransactions(t *testing.T) {
	for _, isolation := range []pgx.TxIsoLevel{pgx.ReadCommitted, pgx.RepeatableRead} {
		t.Run(string(isolation), func(t *testing.T) {
			s, _, c, node := admissionCutoverFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			blocker, err := s.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = blocker.Rollback(context.Background()) }()
			if _, err = blocker.Exec(ctx, `SELECT id FROM apps WHERE id=$1 FOR UPDATE`, c.AppID); err != nil {
				t.Fatal(err)
			}
			old, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: isolation})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = old.Rollback(context.Background()) }()
			// Establish the old snapshot before the fence UPDATE commits.
			if _, err = old.Exec(ctx, `SELECT status FROM apps WHERE id=$1`, c.AppID); err != nil {
				t.Fatal(err)
			}
			pid := old.Conn().PgConn().PID()
			done := make(chan error, 1)
			go func() {
				_, insertErr := old.Exec(ctx, `INSERT INTO instances(app_id,state,ram_mb,node_id) VALUES($1,'cold_booting',256,$2)`, c.AppID, node.ID)
				done <- insertErr
			}()
			waiting, admissionErr := waitForAdmissionLockOrCompletion(t, ctx, s, pid, done)
			if _, err = blocker.Exec(ctx, `UPDATE apps SET managed_postgres_admission_cutover_id=$2,managed_postgres_admission_fenced_at=clock_timestamp() WHERE id=$1`, c.AppID, c.ID); err != nil {
				t.Fatal(err)
			}
			if err = blocker.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if waiting {
				admissionErr = <-done
			}
			err = admissionErr
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || (pgErr.ConstraintName != "managed_postgres_cutover_admission_fenced" && pgErr.Code != "40001" && !(!waiting && pgErr.Code == "55P03" && pgErr.ConstraintName == "application_standard_runtime_busy")) {
				t.Fatalf("old transaction admitted a VM: %v", err)
			}
			// A NOWAIT standards guard may refuse before the cutover lock. A
			// fresh transaction must still observe the committed cutover fence.
			_, err = s.pool.Exec(ctx, `INSERT INTO instances(app_id,state,ram_mb,node_id) VALUES($1,'cold_booting',256,$2)`, c.AppID, node.ID)
			if !errors.As(err, &pgErr) || pgErr.ConstraintName != "managed_postgres_cutover_admission_fenced" {
				t.Fatalf("committed cutover did not fence fresh admission: %v", err)
			}
		})
	}
}

func TestPostgresCutoverAdmissionRechecksEvidenceAfterLockWait(t *testing.T) {
	s, _, c, _ := admissionCutoverFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	blocker, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(context.Background()) }()
	if _, err = blocker.Exec(ctx, `SELECT id FROM apps WHERE id=$1 FOR UPDATE`, c.AppID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); done <- err }()
	waitForAdmissionAppLock(t, ctx, s)
	// Evidence that was fresh when the call began is no longer valid after
	// the lock wait. Keep the intent's timestamp fresh to check every member.
	if _, err = blocker.Exec(ctx, `UPDATE managed_postgres_cutover_credentials SET verified_at=clock_timestamp()-interval '6 minutes' WHERE id=$1`, c.Credentials[0].ID); err != nil {
		t.Fatal(err)
	}
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, ErrConflict) {
		t.Fatalf("stale post-lock evidence accepted: %v", err)
	}
}

func TestPostgresCutoverAdmissionExpiredCancellationCannotReleaseFence(t *testing.T) {
	s, ps, c, _ := admissionCutoverFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := s.CancelCutover(ctx, c.AccountID, c.ID, now); err != nil {
		t.Fatal(err)
	}
	first, err := s.ClaimCutover(ctx, c.AccountID, c.ID, "first-revoke", now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeCutoverCredential(ctx, first, c.Credentials[0], now); err != nil {
		t.Fatal(err)
	}
	last, err := s.ClaimCutover(ctx, c.AccountID, c.ID, "last-revoke", now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(context.Background()) }()
	if _, err = blocker.Exec(ctx, `SELECT id FROM apps WHERE id=$1 FOR UPDATE`, c.AppID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.RevokeCutoverCredential(ctx, last, c.Credentials[1], now) }()
	waitForAdmissionAppLock(t, ctx, s)
	// Still later than the caller's pre-lock timestamp, but earlier than
	// the database clock at credential save. No replacement worker is needed
	// to demonstrate that the old token no longer grants permission to save.
	if _, err = blocker.Exec(ctx, `UPDATE managed_postgres_cutovers SET lease_until=$2 WHERE id=$1`, c.ID, now.Add(time.Microsecond)); err != nil {
		t.Fatal(err)
	}
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, ErrConflict) {
		t.Fatalf("expired cancellation saved: %v", err)
	}
	if fenced, err := ps.ManagedPostgresAdmissionFenced(ctx, c.AppID); err != nil || !fenced {
		t.Fatal("expired worker reopened admission", err)
	}
	now = time.Now().UTC()
	recovered, err := s.ClaimCutover(ctx, c.AccountID, c.ID, "recovered-revoke", now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeCutoverCredential(ctx, recovered, c.Credentials[1], now); err != nil {
		t.Fatal(err)
	}
	if fenced, err := ps.ManagedPostgresAdmissionFenced(ctx, c.AppID); err != nil || fenced {
		t.Fatal("recovered cancellation kept barrier", err)
	}
}

func waitForAdmissionAppLock(t *testing.T, ctx context.Context, s *PostgresStore) {
	t.Helper()
	for {
		var waiting bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%LockManagedPostgresCutoverAdmissionApp%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("fence did not reach app lock")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// A stricter admission trigger can reject an obsolete snapshot before reaching
// the app lock. Preserve that result so the caller still verifies refusal.
func waitForAdmissionLockOrCompletion(t *testing.T, ctx context.Context, s *PostgresStore, pid uint32, done <-chan error) (bool, error) {
	t.Helper()
	for {
		select {
		case err := <-done:
			return false, err
		default:
		}
		var waiting bool
		if err := s.pool.QueryRow(ctx, `SELECT coalesce(wait_event_type='Lock',false) FROM pg_stat_activity WHERE pid=$1`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return true, nil
		}
		select {
		case <-ctx.Done():
			t.Fatal("admission did not reach lock", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func cutoverMigrationStatements(t *testing.T, name string) (string, string) {
	t.Helper()
	migration, err := migrations.FS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(migration), "-- +goose Down", 2)
	if len(parts) != 2 {
		t.Fatal("missing cutover migration downgrade")
	}
	// Goose directives are SQL comments. Keep all statements surrounding and
	// inside its blocks when exercising the actual upgrade/downgrade chain.
	return parts[0], parts[1]
}

// adr: 568 — serving receipts prove the eligible source keys actually delivered.
// adr: 462 — release-only migration credentials cannot be serving evidence.
func TestPostgresRuntimeConfigReceiptServingCredentialAudience(t *testing.T) {
	s, ps, c, _ := admissionCutoverFixture(t)
	ctx := t.Context()
	rows, err := ps.ListAppSecretsInScope(ctx, c.AccountID, c.AppID, "default")
	if err != nil {
		t.Fatal(err)
	}
	versions := map[string]int64{}
	for _, row := range rows {
		versions[row.Key] = row.DeliveryVersion
	}
	boundary, _, err := state.RuntimeConfigChangedAtForScope(ctx, ps, c.AppID, "default")
	if err != nil {
		t.Fatal(err)
	}
	serving := state.RuntimeConfigInputs{Scope: "default", Boundary: boundary, Variables: map[string]string{},
		SecretVersions: map[string]int64{"default/DATABASE_URL": versions["DATABASE_URL"]},
		SecretRefs:     map[string]string{"DATABASE_URL": "secret:DATABASE_URL"}, AllSecrets: true}
	assertAudience := func() {
		t.Helper()
		for _, implicit := range []bool{false, true} {
			inputs := serving
			if implicit {
				inputs.SecretRefs = map[string]string{}
			}
			if fresh, err := ps.RuntimeConfigInputsFresh(ctx, c.AppID, inputs); err != nil || !fresh {
				t.Fatalf("serving implicit=%v fresh=%v err=%v", implicit, fresh, err)
			}
		}
		for _, alias := range []bool{false, true} {
			forged := serving
			forged.AllSecrets = false
			forged.SecretVersions = map[string]int64{"default/DATABASE_URL": versions["DATABASE_URL"],
				"default/MIGRATION_DATABASE_URL": versions["MIGRATION_DATABASE_URL"]}
			forged.SecretRefs = map[string]string{"DATABASE_URL": "secret:DATABASE_URL"}
			if alias {
				forged.SecretRefs["SCHEMA_DSN"] = "secret:MIGRATION_DATABASE_URL"
			}
			if fresh, err := ps.RuntimeConfigInputsFresh(ctx, c.AppID, forged); err != nil || fresh {
				t.Fatalf("migration alias=%v fresh=%v err=%v", alias, fresh, err)
			}
		}
	}
	assertAudience()
	_, down := cutoverMigrationStatements(t, "20261003214107908_environment_runtime_receipt_secret_audience.sql")
	if _, err = s.pool.Exec(ctx, down); err != nil {
		t.Fatal(err)
	}
	assertAudience()
}

func TestPostgresReviewedRestoreSwitchRejectsDriftBeforeFencing(t *testing.T) {
	s, ps, c, _ := admissionCutoverFixture(t)
	ctx := t.Context()
	live, err := ps.CreateDeployment(ctx, state.Deployment{
		AppID: c.AppID, Scope: "default", Kind: state.DeploymentKindImage,
		Status: state.DeployLive, ImageDigest: "sha256:" + strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.Get(ctx, c.AccountID, c.Source.ID)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := s.ListBindings(ctx, c.AccountID, c.Source.ID)
	if err != nil {
		t.Fatal(err)
	}
	pin := RestoreSwitchSourceHash(source, bindings)
	if _, err := ps.CreateDatabaseSwitch(ctx, state.DatabaseSwitch{
		ID: c.ID, AccountID: c.AccountID, AppID: c.AppID, Scope: c.Scope, FromDeploymentID: live.ID, TargetDeploymentID: live.ID,
		SourceDatabaseID: source.ID, TargetName: "restore", RestorePoint: time.Now().UTC().Add(-time.Minute),
		ReviewedSourceHash: "stale",
	}); err != nil {
		t.Fatal(err)
	}

	assertUnfenced := func() {
		t.Helper()
		if _, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); !errors.Is(err, ErrRestoreSwitchPlanChanged) {
			t.Fatalf("stale review fence error = %v", err)
		}
		var fenced bool
		if err := s.pool.QueryRow(ctx, `SELECT managed_postgres_admission_cutover_id IS NOT NULL FROM apps WHERE id=$1`, c.AppID).Scan(&fenced); err != nil || fenced {
			t.Fatalf("stale review fenced traffic: %t (%v)", fenced, err)
		}
	}
	assertUnfenced()
	if _, err := s.pool.Exec(ctx, `UPDATE release_database_switches SET reviewed_source_hash=$2 WHERE id=$1`, c.ID, pin); err != nil {
		t.Fatal(err)
	}
	if err := ps.MarkDeploymentSuperseded(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	assertUnfenced()
}

func TestPostgresRehearsedRestoreSwitchFencesOnlyTheReviewedConfiguration(t *testing.T) {
	s, ps, c, _ := admissionCutoverFixture(t)
	ctx := t.Context()
	createRelease := func(weight int, digest string) state.Deployment {
		t.Helper()
		d, err := ps.CreateDeployment(ctx, state.Deployment{
			AppID: c.AppID, Scope: c.Scope, Kind: state.DeploymentKindImage,
			Status: state.DeployLive, TrafficPercent: weight, TrafficPercentExplicit: true, ImageDigest: "sha256:" + strings.Repeat(digest, 64),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := ps.SetDeploymentRootfs(ctx, d.ID, "/test/"+d.ID, "test/"+d.ID, 4096); err != nil {
			t.Fatal(err)
		}
		if err := ps.UpdateDeploymentStatus(ctx, d.ID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
		return d
	}
	live := createRelease(100, "a")
	createRelease(0, "b")
	review, err := ps.ReadReleaseReview(ctx, c.AppID, c.Scope)
	if err != nil || len(review.ServingDeploymentIDs) != 1 || review.ServingDeploymentIDs[0] != live.ID {
		t.Fatalf("release review: %+v (%v)", review, err)
	}
	bindings, err := s.ListBindings(ctx, c.AccountID, c.Source.ID)
	if err != nil || len(bindings) == 0 {
		t.Fatalf("source bindings: %+v (%v)", bindings, err)
	}
	var runtimeBinding Binding
	for _, binding := range bindings {
		if binding.Access != CredentialMigration {
			runtimeBinding = binding
			break
		}
	}
	if runtimeBinding.ID == "" {
		t.Fatal("fixture needs a runtime binding")
	}
	source, err := s.Get(ctx, c.AccountID, c.Source.ID)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := state.ReadRuntimeAppConfigFingerprint(ctx, s.pool, c.AccountID, c.AppID, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	runID := uuid.NewString()
	point := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	sandbox, err := ps.CreateApp(ctx, state.App{
		AccountID: c.AccountID, Slug: "rehearsal-fence-" + runID, Type: state.AppTypeApp, RAMMB: 256,
		Manifest: state.AppManifest{APISandboxReplay: &state.APISandboxReplayBinding{
			ParentAppID: c.AppID, PostgresRehearsal: &state.PostgresAppRehearsalPin{
				RuntimeConfigFingerprint: fingerprint,
				Request: api.StartPostgresAppRehearsalRequest{
					Approved: true, AppID: c.AppID, DeploymentID: live.ID, Scope: c.Scope, ConfigurationHash: review.ConfigurationHash,
					RuntimeConfigFingerprint: fingerprint,
					SourceDatabaseID:         source.ID, SourceBindingID: runtimeBinding.ID, EnvironmentKey: runtimeBinding.EnvironmentKey,
					PointInTime: point, ProbePath: "/proof", ExpectedSHA256: strings.Repeat("a", 64),
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE apps SET status='deleted' WHERE id=$1`, sandbox.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO api_sandbox_runs
		(id, source_deployment_id, sandbox_app_id, scenario_revision, scenario_name, status, finished_at)
		VALUES ($1,$2,$3,$4,'rehearsal','passed',statement_timestamp())`, runID, live.ID, sandbox.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if _, err := ps.CreateDatabaseSwitch(ctx, state.DatabaseSwitch{
		ID: c.ID, AccountID: c.AccountID, AppID: c.AppID, Scope: c.Scope, FromDeploymentID: live.ID, TargetDeploymentID: live.ID,
		SourceDatabaseID: source.ID, TargetName: "restore", RestorePoint: point,
		ReviewedSourceHash: RestoreSwitchSourceHash(source, bindings), RehearsalRunID: runID,
	}); err != nil {
		t.Fatal(err)
	}

	// Check the admission decision without installing the fence.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	row, err := sqlc.New().GetManagedPostgresCutover(ctx, tx, sqlc.GetManagedPostgresCutoverParams{ID: c.ID, AccountID: c.AccountID})
	if err != nil {
		t.Fatal(err)
	}
	pin, err := readReviewedRestoreSwitch(ctx, tx, c.AccountID, row)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkReviewedRestoreSwitch(ctx, tx, c.AccountID, row, pin); err != nil {
		t.Fatalf("the staged zero-traffic release blocked the reviewed switch: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	const runtimeKey = "RECOVERY_MODE"
	if err := ps.UpsertAppEnvInScope(ctx, c.AccountID, c.AppID, c.Scope, runtimeKey, "changed-after-approval"); err != nil {
		t.Fatal(err)
	}
	currentReview, err := ps.ReadReleaseReview(ctx, c.AppID, c.Scope)
	if err != nil || currentReview.ConfigurationHash != review.ConfigurationHash {
		t.Fatalf("runtime drift must leave the release review unchanged: %+v (%v)", currentReview, err)
	}
	if _, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); !errors.Is(err, ErrRestoreSwitchPlanChanged) {
		t.Fatalf("fence accepted changed runtime configuration: %v", err)
	}
	if err := ps.DeleteAppEnvInScope(ctx, c.AccountID, c.AppID, c.Scope, runtimeKey); err != nil {
		t.Fatal(err)
	}

	otherDatabase := postgresReadyDatabase(t, s, c.AccountID, "reporting", time.Now().UTC().Add(-time.Hour))
	otherBinding := testBinding(c.AccountID, otherDatabase.ID, c.AppID, uuid.NewString(), time.Now().UTC())
	otherBinding.Scope, otherBinding.EnvironmentKey, otherBinding.Access = c.Scope, "REPORTING_DATABASE_URL", CredentialReadOnly
	if _, created, err := s.ReserveBinding(ctx, otherBinding); err != nil || !created {
		t.Fatalf("reserve second runtime binding: created=%t (%v)", created, err)
	}
	if _, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); !errors.Is(err, ErrRestoreSwitchPlanChanged) {
		t.Fatalf("fence accepted a new runtime binding to another database: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM managed_postgres_bindings WHERE id=$1`, otherBinding.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.pool.Exec(ctx, `UPDATE apps SET ram_mb=512 WHERE id=$1`, c.AppID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID); !errors.Is(err, ErrRestoreSwitchPlanChanged) {
		t.Fatalf("fence accepted changed configuration: %v", err)
	}
}
