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
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestManagedPostgresBackupCheckHTTP(t *testing.T) {
	ctx := t.Context()
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	acct, pool := *e.Acct(), *e.Pool()
	clock := time.Now().UTC().Truncate(time.Microsecond)
	provider := &restoreDrillAPIProvider{retentionSeconds: 3600, oldestRecoverable: clock.Add(-time.Hour)}
	service, _, _ := newRestoreDrillAPIService(t, *e.Pool(), provider, func() time.Time { return clock })
	(*e.S()).WithManagedPostgres(service, nil, nil, nil, nil, nil)
	db, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "backup-check", Spec: graceTestSpec(managedpostgres.ClassDevelopment)})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "/v1/postgres/databases/" + db.ID + "/backup-verifications/check"
	if rec := e.Do(t, http.MethodGet, endpoint, nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("check without an age limit = %d %s", rec.Code, rec.Body)
	}
	read := func(path, want string, headers map[string]string) api.ManagedPostgresBackupCheck {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path+"?max_age=24h", nil, headers)
		var check api.ManagedPostgresBackupCheck
		err := json.Unmarshal(rec.Body.Bytes(), &check)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || err != nil ||
			check.Status != want || check.Passed != (want == "passed") || check.MaxAgeSeconds != 86400 || !check.EvaluatedAt.Equal(clock) {
			t.Fatalf("check %q = %d %s (%v)", want, rec.Code, rec.Body, err)
		}
		return check
	}
	read(endpoint, "missing", nil)

	deliver, receipt := backupCheckEvidenceFixture(t, pool, db, func() time.Time { return clock })

	archiveA, archiveB := uuid.NewString(), uuid.NewString()
	aDelivered, aCaptured := clock.Add(-time.Hour), clock.Add(-time.Hour-time.Minute)
	deliver(archiveA, aDelivered)
	runA := receipt(archiveA, "passed", aCaptured, aDelivered, aDelivered.Add(time.Minute))
	if got := read(endpoint, "passed", nil); got.CapturedAt == nil || !got.CapturedAt.Equal(aCaptured) ||
		got.ArchiveAgeSeconds == nil || *got.ArchiveAgeSeconds != 3660 || got.Action != nil {
		t.Fatalf("A's verdict omitted its capture or age: %+v", got)
	}

	bCaptured, bDelivered := clock.Add(-2*time.Minute), clock.Add(-time.Minute)
	deliver(archiveB, bDelivered)
	unverified := read(endpoint, "unverified", nil)
	if unverified.LatestArchiveID != archiveB || unverified.LastPassed == nil || unverified.LastPassed.RunID != runA ||
		unverified.CapturedAt != nil || unverified.Action == nil ||
		!slices.Equal(unverified.Action.CommandArgs, []string{"gregale", "postgres", "backup", "status", db.ID, "--json"}) {
		t.Fatalf("B inherited A's proof or lost the read command: %+v", unverified)
	}
	runB := receipt(archiveB, "cleaning_up", bCaptured, bDelivered, clock)
	pending := read(endpoint, "cleanup_pending", nil)
	if pending.Action == nil || pending.Action.RunID != runB || !slices.Equal(pending.Action.CommandArgs,
		[]string{"gregale", "postgres", "backup", "status", db.ID, "--run-id", runB, "--json"}) {
		t.Fatalf("cleanup did not identify its exact run: %+v", pending)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications SET state='passed', finished_at=$3 WHERE database_id=$1 AND id=$2`, db.ID, runB, clock); err != nil {
		t.Fatal(err)
	}
	if got := read(endpoint, "passed", nil); got.LastPassed == nil || got.LastPassed.RunID != runB || got.CapturedAt == nil || !got.CapturedAt.Equal(bCaptured) {
		t.Fatalf("B's finished check failed to replace A's proof: %+v", got)
	}

	clock = clock.Add(25 * time.Hour)
	recheckedB := receipt(archiveB, "passed", bCaptured, bDelivered, clock)
	stale := read(endpoint, "stale", nil)
	if stale.LastPassed == nil || stale.LastPassed.RunID != recheckedB || stale.CheckedAt == nil || !stale.CheckedAt.Equal(clock) ||
		stale.ArchiveAgeSeconds == nil || *stale.ArchiveAgeSeconds != (25*time.Hour+2*time.Minute).Seconds() {
		t.Fatalf("re-verifying B refreshed the original archive age: %+v", stale)
	}

	org, err := (*e.Store()).CreateOrg(ctx, state.Org{Slug: "check-company", Name: "Check Company", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).AddOrgMember(ctx, org.ID, acct.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	companyDB, err := service.Create(managedpostgres.WithOwnership(ctx, org.ID, org.ID), managedpostgres.CreateRequest{
		AccountID: acct.ID, Name: "company-backup-check", Spec: graceTestSpec(managedpostgres.ClassDevelopment),
	})
	if err != nil {
		t.Fatal(err)
	}
	token, hashKey, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (*e.Store()).CreateOrgAPIKey(ctx, org.ID, acct.ID, hashKey, "backup check reader", []string{api.ScopeManagedPostgresRead}, nil); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	companyPath := "/v1/orgs/" + org.Slug + "/postgres/databases/" + companyDB.ID + "/backup-verifications/check"
	company := read(companyPath, "missing", headers)
	if company.Action == nil || !slices.Equal(company.Action.CommandArgs,
		[]string{"gregale", "--org", org.Slug, "postgres", "backup", "status", companyDB.ID, "--json"}) {
		t.Fatalf("organization follow-up lost its scope: %+v", company)
	}
	wrongScope := "/v1/orgs/" + org.Slug + "/postgres/databases/" + db.ID + "/backup-verifications/check?max_age=24h"
	if rec := e.Do(t, http.MethodGet, wrongScope, nil, headers); rec.Code != http.StatusNotFound {
		t.Fatalf("organization check accepted a database outside its scope: %d %s", rec.Code, rec.Body)
	}
}

func backupCheckEvidenceFixture(t *testing.T, pool *pgxpool.Pool, db managedpostgres.Database, now func() time.Time) (deliver func(string, time.Time), receipt func(string, string, time.Time, time.Time, time.Time) string) {
	t.Helper()
	return backupCheckEvidenceFixtureForBucket(t.Context(), t, pool, db, now, uuid.NewString(), uuid.NewString())
}

func backupCheckEvidenceFixtureForBucket(ctx context.Context, t *testing.T, pool *pgxpool.Pool, db managedpostgres.Database, now func() time.Time, app, bucket string) (deliver func(string, time.Time), receipt func(string, string, time.Time, time.Time, time.Time) string) {
	t.Helper()
	hash := strings.Repeat("2", 64)
	key := func(archive string) string { return "postgres-backups/" + db.ID + "/2026-12-01/" + archive + ".dump" }
	deliver = func(archive string, delivered time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_schedules
			(database_id,owner_id,org_id,bucket_account_id,bucket_app_id,bucket_id,utc_minute,next_run_at,retry_at,
			 last_success_at,last_archive_key,last_manifest_archive_key,last_manifest_sha256)
			VALUES ($1,$2,$3,$2::text::uuid,$4,$5,180,$6,$6,$7,$8,$8,$9)
			ON CONFLICT (database_id) DO UPDATE SET last_success_at=EXCLUDED.last_success_at,
			 last_archive_key=EXCLUDED.last_archive_key, last_manifest_archive_key=EXCLUDED.last_manifest_archive_key`,
			db.ID, db.AccountID, db.OrgID, app, bucket, now().Add(time.Hour), delivered, key(archive), hash); err != nil {
			t.Fatal(err)
		}
	}
	receipt = func(archive, status string, captured, delivered, checked time.Time) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_backup_verifications
			(database_id,id,owner_id,org_id,policy_subject,bucket_account_id,bucket_app_id,bucket_id,
			 archive_key,manifest_sha256,delivered_at,created_at,state,captured_at,checked_at,finished_at)
			VALUES ($1,$2,$3,$4,$3,$3::text::uuid,$5,$6,$7,$8,$9,$10,$11,$12,$10,
			 CASE WHEN $11='passed' THEN $10::timestamptz END)`,
			db.ID, id, db.AccountID, db.OrgID, app, bucket, key(archive), hash, delivered, checked, status, captured); err != nil {
			t.Fatal(err)
		}
		return id
	}

	return deliver, receipt
}
