//go:build metal && linux && managed_postgres_backup_acceptance

package e2e_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestManagedPostgresBackupVerificationMetal(t *testing.T) {
	hosts := os.Getenv("GREGALE_BACKUP_VERIFY_HOSTS")
	testHosts, err := os.Stat(hosts)
	if err != nil {
		t.Fatal("run this test with scripts/test-postgres-backup-verification-native.sh")
	}
	systemHosts, err := os.Stat("/etc/hosts")
	if err != nil || !os.SameFile(testHosts, systemHosts) {
		t.Fatal("fixture hosts file is not mounted over /etc/hosts in the private namespace")
	}
	workdir, guestInit, bins := os.Getenv("FAAS_DBNODE_E2E_WORKDIR"), os.Getenv("FAAS_GUEST_INIT"), os.Getenv("FAAS_E2E_BIN_DIR")
	if workdir == "" || guestInit == "" || bins == "" {
		t.Fatal("native database node fixtures are missing")
	}

	pool := pgtest.OpenMigrated(t)
	if err := dbMigrateUp(t, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	backupAcceptanceFlags(t, store)
	objects := startBranchObjectGateway(t, store)
	tmp := t.TempDir()
	ca := filepath.Join(tmp, "gateway.pem")
	if err := os.WriteFile(ca, objects.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(objects.env, "SSL_CERT_FILE="+ca, "FAAS_STORAGE_BACKEND=local")
	h, backend, _, proxy, runDir := startDbNodeHarness(t, pool, workdir, guestInit, bins, env...)
	t.Cleanup(func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	key := h.SeedAccount(ctx, api.PlanPro, "backup-verify")
	account, err := store.AccountByEmail(ctx, "e2e+pro+backup-verify@test.example")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkAccountEmailVerified(ctx, account.ID); err != nil {
		t.Fatal(err)
	}
	const appSlug = "backup-verify-app"
	app := seedApp(t, ctx, h, account.ID, appSlug)
	bucket := createObjectStorageBucket(t, objectStorageE2EEnv{h: h}, key, appSlug, "portable-backups")
	nativeBucket, err := store.GetObjectBucket(ctx, account.ID, app.ID, bucket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if nativeBucket.PublicRead || nativeBucket.ServeAt != "" {
		t.Fatal("acceptance fixture requires a private bucket")
	}

	source := createDbNodeDatabase(t, h, key, api.CreateManagedPostgresDatabaseRequest{
		Name: "orders", Region: backend.Region, PostgresMajor: 17, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 86400,
	})
	migrationURL, binding := bindDbNodeDatabase(t, h, key, objects.identity, account.ID, app.ID, source.ID, "DATABASE_MIGRATION_URL", managedpostgres.CredentialMigration)
	dbNodeExec(t, migrationURL, proxy, "CREATE TABLE public.backup_orders (id integer PRIMARY KEY, state text); INSERT INTO public.backup_orders VALUES (7, 'paid')")
	sourceVM := dbNodeProviderID(t, pool, source.ID)

	// Make the first delivery due now in the disposable catalogue. The
	// stock scheduler still exports and publishes both objects.
	schedulePath := "/v1/postgres/databases/" + source.ID + "/backup-schedule"
	raw, code := doReq(t, h, key, http.MethodPut, schedulePath, api.SetManagedPostgresBackupScheduleRequest{
		DailyAtUTC: "03:00", BucketApp: appSlug, BucketID: bucket.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("configure scheduled delivery: %d %s", code, raw)
	}
	if tag, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET next_run_at=clock_timestamp(), retry_at=clock_timestamp()
		WHERE database_id=$1 AND run_id IS NULL AND last_success_at IS NULL`, source.ID); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("make first delivery due: %v, %v", tag, err)
	}

	var delivery api.ManagedPostgresBackupSchedule
	deliveryCtx, stopDelivery := context.WithTimeout(ctx, 3*time.Minute)
	defer stopDelivery()
	var lastError string
	backupAcceptanceWait(deliveryCtx, t, "scheduled backup delivery", func() bool {
		raw, code := doReqContext(t, ctx, h, key, http.MethodGet, schedulePath, nil)
		if code != http.StatusOK || json.Unmarshal(raw, &delivery) != nil {
			t.Fatalf("read delivery status: %d %s", code, raw)
		}
		if delivery.LastError != "" && delivery.LastError != lastError {
			t.Logf("scheduled backup retry recorded %s", delivery.LastError)
		}
		lastError = delivery.LastError
		return delivery.LastSuccessAt != nil && delivery.LastArchive != ""
	})
	stopDelivery()
	body, ok := objects.stub.object(nativeBucket.PhysicalName, delivery.LastArchive)
	meta, metaOK := objects.stub.object(nativeBucket.PhysicalName, delivery.LastArchive+".manifest.json")
	var manifest api.ManagedPostgresExportManifest
	sum := sha256.Sum256(body)
	if !ok || !metaOK || json.Unmarshal(meta, &manifest) != nil || manifest.SHA256 != hex.EncodeToString(sum[:]) ||
		manifest.SizeBytes != int64(len(body)) || manifest.RestoreReceipt == "" {
		t.Fatal("scheduled delivery did not publish a matching dump and restore manifest")
	}

	// The verification target UUID is derived from the database and admitted
	// run ID. Populate the private resolver before the worker can connect.
	request := uuid.NewString()
	target := backupAcceptanceTarget(source.ID, request)
	hostsFile, err := os.OpenFile(hosts, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := hostsFile.WriteString("\n127.0.0.1 " + target + "." + dbNodeSuffix + " " + target + "-pooler." + dbNodeSuffix + "\n")
	if err := errors.Join(writeErr, hostsFile.Close()); err != nil {
		t.Fatal(err)
	}
	cliHome := filepath.Join(tmp, "cli")
	if err := os.Mkdir(cliHome, 0o700); err != nil {
		t.Fatal(err)
	}
	cli := func(wantExit int, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, filepath.Join(bins, "gregale"), append([]string{"postgres", "backup"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + cliHome, "XDG_CONFIG_HOME=" + cliHome,
			"FAAS_API=" + h.APIDURL, "FAAS_TOKEN=" + key, "NO_COLOR=1"}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != wantExit {
				t.Fatalf("backup %s: expected exit %d, got %v (%s)", args[0], wantExit, err, strings.ReplaceAll(stderr.String(), key, "[redacted]"))
			}
		} else if wantExit != 0 {
			t.Fatalf("backup %s: succeeded, expected exit %d", args[0], wantExit)
		}
		return out
	}
	verify := func(id string, wait bool, wantExit int) api.ManagedPostgresBackupVerification {
		t.Helper()
		args := []string{"verify", source.ID, "--latest", "--run-id", id, "--json"}
		if wait {
			args = append(args, "--wait", "--timeout", "5m")
		}
		var receipt api.ManagedPostgresBackupVerification
		if err := json.Unmarshal(cli(wantExit, args...), &receipt); err != nil || receipt.RunID != id ||
			receipt.DatabaseID != source.ID || receipt.ArchiveID != strings.TrimSuffix(path.Base(delivery.LastArchive), ".dump") ||
			!receipt.DeliveredAt.Equal(*delivery.LastSuccessAt) {
			t.Fatalf("backup receipt did not identify its pinned delivery: %+v, %v", receipt, err)
		}
		return receipt
	}
	started := verify(request, false, 0)
	backupAcceptanceRestartAfterImport(ctx, t, h, source.ID, request, target)
	passed := verify(request, true, 0)
	if passed.State != "passed" || !passed.CreatedAt.Equal(started.CreatedAt) ||
		passed.CapturedAt == nil || passed.CheckedAt == nil || passed.FinishedAt == nil || passed.CleanupCode != "" {
		t.Fatalf("verification did not pass after restart: %+v", passed)
	}
	backupAcceptanceTargetGone(ctx, t, pool, target, sourceVM, runDir)

	// Corrupt only the owned stub object while leaving the pinned manifest.
	// Backdate the completed fixture's cooldown so a second manual run can start.
	corrupt := bytes.Clone(body)
	corrupt[len(corrupt)-1] ^= 1
	objects.stub.putObject(nativeBucket.PhysicalName, delivery.LastArchive, corrupt)
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications SET created_at=clock_timestamp()-interval '2 minutes'
		WHERE database_id=$1 AND id=$2 AND state='passed'`, source.ID, request); err != nil {
		t.Fatal(err)
	}
	corruptRun := uuid.NewString()
	failed := verify(corruptRun, true, 1)
	if failed.State != "failed" || failed.ErrorCode != "archive_integrity_failed" || failed.CheckedAt != nil {
		t.Fatalf("corrupt archive was not rejected before restore: %+v", failed)
	}
	var reservations int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM managed_postgres_databases WHERE account_id=$1 AND id<>$2`,
		account.ID, source.ID).Scan(&reservations); err != nil || reservations != 1 {
		t.Fatalf("expected exactly one temporary database across both runs: %d, %v", reservations, err)
	}
	var status api.ManagedPostgresBackupVerificationStatus
	if err := json.Unmarshal(cli(0, "status", source.ID, "--json"), &status); err != nil ||
		status.VerifiedLatest || status.LastPassed == nil || status.LastPassed.RunID != request ||
		status.LatestRun == nil || status.LatestRun.RunID != corruptRun {
		t.Fatalf("status lost the verification history: %+v, %v", status, err)
	}

	if got := dbNodeQuery(t, migrationURL, proxy, "SELECT state FROM public.backup_orders WHERE id=7"); got != "paid" {
		t.Fatalf("verification changed the source row: %q", got)
	}
	if raw, status := doReq(t, h, key, http.MethodDelete, schedulePath, nil); status != http.StatusNoContent {
		t.Fatalf("disable test schedule: %d %s", status, raw)
	}
	if raw, status := doReq(t, h, key, http.MethodDelete, "/v1/postgres/bindings/"+binding, nil); status >= 300 {
		t.Fatalf("remove test binding: %d %s", status, raw)
	}
	deleteDbNodeDatabase(t, h, key, source.ID, "?purge=true")
}

func backupAcceptanceFlags(t *testing.T, store *state.PgStore) {
	t.Helper()
	flag, ok := platformflags.CapabilityFlag("native-postgres-operations")
	if !ok {
		t.Fatal("native PostgreSQL preview flag is missing")
	}
	for key, value := range map[string]json.RawMessage{
		"s3_enabled": json.RawMessage(`true`), platformflags.ConfigKey(flag): json.RawMessage(`{"enabled":true,"default":true}`),
	} {
		row, err := store.UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: key, Scope: state.RuntimeConfigScopeGlobal,
			DesiredValue: value, ApplyMode: state.RuntimeConfigApplyHot, Reason: "portable backup verification acceptance"})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkRuntimeConfigApplied(t.Context(), row.Key, row.Scope, row.ScopeID, row.Version, value, ""); err != nil {
			t.Fatal(err)
		}
	}
}

func backupAcceptanceTarget(source, run string) string {
	return uuid.NewSHA1(uuid.MustParse(source), []byte("portable-backup-verification:"+run)).String()
}

func backupAcceptanceWait(ctx context.Context, t *testing.T, what string, ready func() bool) {
	t.Helper()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("wait for %s: %v", what, ctx.Err())
		case <-ticker.C:
		}
	}
}

func backupAcceptanceRestartAfterImport(ctx context.Context, t *testing.T, h *e2etest.Harness, source, run, target string) {
	t.Helper()
	tx, err := h.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	// Hold the persisted checking stage as soon as the import is done.
	// Workers skip locked claims, so cleanup cannot race the interruption.
	backupAcceptanceWait(ctx, t, "completed import before SQL check", func() bool {
		var stage string
		err := tx.QueryRow(ctx, `SELECT state FROM native_postgres_backup_verifications
			WHERE database_id=$1 AND id=$2 AND state='checking' AND lease_token IS NULL FOR UPDATE SKIP LOCKED`, source, run).Scan(&stage)
		if err == nil {
			return true
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		var code string
		if err := tx.QueryRow(ctx, `SELECT state, error_code FROM native_postgres_backup_verifications
			WHERE database_id=$1 AND id=$2`, source, run).Scan(&stage, &code); err != nil {
			t.Fatal(err)
		}
		if stage == "failed" || stage == "passed" || stage == "cleaning_up" {
			t.Fatalf("verification passed the restart boundary before it could be held: %s %s", stage, code)
		}
		return false
	})
	rpc, err := grpc.NewClient("unix://"+h.ScheddSock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer rpc.Close() //nolint:errcheck
	client := scheddpb.NewScheddClient(rpc)
	progress, err := client.DatabaseImportStatus(ctx, &scheddpb.DatabaseRef{DatabaseId: target})
	if err != nil || progress.GetOperationId() != run || progress.GetState() != string(managedpostgres.ImportDone) {
		t.Fatalf("native target did not commit the pinned import: %v, %v", progress, err)
	}
	check, err := client.DatabaseAdmin(ctx, &scheddpb.DatabaseAdminRequest{DatabaseId: target, Sql: `\connect gregale
		DO $$
		BEGIN
			IF (SELECT state FROM public.backup_orders WHERE id=7) IS DISTINCT FROM 'paid' THEN
				RAISE EXCEPTION 'restored row is missing';
			END IF;
		END $$;`})
	if err != nil || check.GetErrorCode() != "" {
		t.Fatalf("native target did not contain the archived row: %v, %v", check, err)
	}
	if err := h.KillAPID(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.RestartAPID(); err != nil {
		t.Fatal(err)
	}
}

func backupAcceptanceTargetGone(ctx context.Context, t *testing.T, pool *pgxpool.Pool, target, sourceVM, workdir string) {
	t.Helper()
	var state string
	var targetPresent, sourcePresent bool
	if err := pool.QueryRow(ctx, `SELECT state,
		EXISTS (SELECT 1 FROM database_vms WHERE database_id=$1),
		EXISTS (SELECT 1 FROM database_vms WHERE database_id=$2)
		FROM managed_postgres_databases WHERE id=$1`, target, sourceVM).Scan(&state, &targetPresent, &sourcePresent); err != nil ||
		state != "deleted" || targetPresent || !sourcePresent {
		t.Fatalf("unexpected native cleanup state: target=%s VM=%t source VM=%t err=%v", state, targetPresent, sourcePresent, err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "v", target+".img")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verification target volume survived cleanup: %v", err)
	}
}
