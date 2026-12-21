package object

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type multipartRecoverySlotProvider struct {
	objectstorage.Provider
	ensure func(context.Context, objectstorage.MultipartCreateRequest) (string, error)
}

func (p multipartRecoverySlotProvider) EnsureMultipartUpload(ctx context.Context, _ string, request objectstorage.MultipartCreateRequest) (string, error) {
	return p.ensure(ctx, request)
}

func TestMultipartRecoveryBackendSlotAcrossReplicasPG(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	replicaPool, err := pgxpool.NewWithConfig(t.Context(), pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(replicaPool.Close)
	first, second := state.NewPgStore(pool), state.NewPgStore(replicaPool)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	t.Cleanup(cancel)

	slowStarted, resumeSlow := make(chan struct{}), make(chan struct{})
	probeStarted, resumeProbe := make(chan struct{}), make(chan struct{})
	var slowCalls, retryCalls, throttleCalls atomic.Int32
	registry, err := objectstorage.NewRegistry(objectstorage.Config{DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "healthy"},
		Backends: []objectstorage.BackendConfig{
			{ID: "slow", Driver: "test", Region: "us-east-1", Namespace: "slow"},
			{ID: "healthy", Driver: "test", Region: "us-east-1", Namespace: "healthy"},
		}}, func(string) string { return "" }, map[string]objectstorage.Factory{
		"test": func(config objectstorage.BackendConfig, _ func(string) string) (objectstorage.Provider, error) {
			return multipartRecoverySlotProvider{ensure: func(ctx context.Context, request objectstorage.MultipartCreateRequest) (string, error) {
				if strings.HasPrefix(request.Key, "cooldown-") {
					switch throttleCalls.Add(1) {
					case 1:
						return "", &objectstorage.BackendThrottleError{RetryAfter: time.Minute}
					case 2:
						close(probeStarted)
						select {
						case <-ctx.Done():
							return "", ctx.Err()
						case <-resumeProbe:
							return "", &objectstorage.BackendThrottleError{RetryAfter: time.Minute}
						}
					default:
						return "native-" + request.SessionID, nil
					}
				}
				if request.Key == "retry" {
					switch retryCalls.Add(1) {
					case 1:
						return "", objectstorage.ErrConfiguration
					case 2:
						return "", objectstorage.ErrUnavailable
					default:
						return "native-" + request.SessionID, nil
					}
				}
				if config.ID == "slow" {
					if slowCalls.Add(1) == 1 {
						close(slowStarted)
					}
					select {
					case <-ctx.Done():
						return "", ctx.Err()
					case <-resumeSlow:
					}
				}
				return "native-" + request.SessionID, nil
			}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := first.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := first.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "recovery-slots", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	buckets := make(map[string]state.ObjectBucket)
	for _, backend := range registry.Backends() {
		b, err := first.ReserveObjectBucket(ctx, state.ObjectBucket{
			ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Name: backend.ID, Scope: "default",
			PhysicalName: backend.ID + "-physical", Region: backend.Region, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint,
		}, api.DefaultObjectBucketsPerApp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = first.ClaimObjectBucket(ctx, account.ID, app.ID, b.ID, "create", "provisioning"); err != nil {
			t.Fatal(err)
		}
		if err = first.FinishObjectBucket(ctx, b.ID, "create", "ready"); err != nil {
			t.Fatal(err)
		}
		buckets[backend.ID] = b
	}
	reserve := func(backend, key string) state.ObjectMultipartRecoveryCandidate {
		t.Helper()
		b := buckets[backend]
		u, err := first.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
			ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, BucketID: b.ID, Key: key, ExpiresAt: time.Now().Add(time.Hour),
		}, api.DefaultObjectBucketsPerApp)
		if err != nil {
			t.Fatal(err)
		}
		return state.ObjectMultipartRecoveryCandidate{Upload: u, BackendID: backend}
	}
	read := func(candidate state.ObjectMultipartRecoveryCandidate) state.ObjectMultipartUpload {
		t.Helper()
		u := candidate.Upload
		got, err := second.GetObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	owner := reserve("slow", "first")
	one := Service{Host: &storageControlHost{store: first, registry: registry, enabled: true}}
	two := Service{Host: &storageControlHost{store: second, registry: registry, enabled: true}}
	done, result := make(chan struct{}), make(chan error, 1)
	go func() {
		defer close(done)
		result <- one.ReconcileObjectMultipartUploads(ctx, nil)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-slowStarted:
	case err := <-result:
		t.Fatalf("first worker exited before dispatch: %v", err)
	case <-ctx.Done():
		t.Fatal("first worker did not dispatch")
	}
	backlog, err := second.ObjectMultipartRecoveryBacklog(ctx, false)
	if err != nil || !backlog["slow"].SlotBusy || backlog["slow"].DueUploads != 0 || !backlog["slow"].OldestDueAt.IsZero() {
		t.Fatalf("observing a busy backend with no due work: %+v, %v", backlog, err)
	}

	// This candidate models a replica reading the queue just before the slot
	// was taken. Losing the slot race must roll back its upload claim.
	waiting := reserve("slow", "second")
	if _, err = second.ClaimObjectMultipartRecovery(ctx, waiting, uuid.NewString()); !errors.Is(err, state.ErrObjectMultipartBackendBusy) {
		t.Fatalf("second worker's claim = %v, want busy", err)
	}
	healthy := reserve("healthy", "healthy")
	backlog, err = second.ObjectMultipartRecoveryBacklog(ctx, false)
	if err != nil || !backlog["slow"].SlotBusy || backlog["slow"].DueUploads != 1 || !backlog["slow"].OldestDueAt.Equal(waiting.Upload.RetryAt) ||
		backlog["healthy"].SlotBusy || backlog["healthy"].DueUploads != 1 || !backlog["healthy"].OldestDueAt.Equal(healthy.Upload.RetryAt) {
		t.Fatalf("observing due work and slot occupancy across backends: %+v, %v", backlog, err)
	}
	if err = two.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(healthy); got.State != state.ObjectMultipartActive || got.ProviderUploadID != "native-"+got.ID {
		t.Fatalf("healthy work did not finish: %s", got.State)
	}
	if got := read(waiting); got.LeaseToken != "" || got.AttemptCount != 0 || slowCalls.Load() != 1 {
		t.Fatalf("busy backend changed the waiting upload: token=%q attempts=%d calls=%d", got.LeaseToken, got.AttemptCount, slowCalls.Load())
	}

	close(resumeSlow)
	select {
	case err = <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("first worker did not finish")
	}
	if read(owner).State != state.ObjectMultipartActive || read(waiting).State != state.ObjectMultipartActive || slowCalls.Load() != 2 {
		t.Fatal("releasing the slot did not admit the next upload")
	}
	backlog, err = second.ObjectMultipartRecoveryBacklog(ctx, false)
	if err != nil || len(backlog) != 0 {
		t.Fatalf("observing the drained recovery queue: %+v, %v", backlog, err)
	}

	flaky := reserve("slow", "retry")
	healthyDuringRetry := reserve("healthy", "healthy-during-retry")
	if err = one.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	initialFailure := read(flaky)
	assertFailure := func(code string) {
		t.Helper()
		snapshot, err := second.ObjectMultipartRecoveryBacklog(ctx, false)
		want := state.ObjectMultipartRecoveryFailure{
			FirstFailedAt: initialFailure.UpdatedAt, Operation: state.ObjectMultipartInitiating, ErrorCode: code,
		}
		got := snapshot["slow"]
		if err != nil || got.DueUploads != 0 || got.SlotBusy || snapshot["healthy"] != (state.ObjectMultipartBackendBacklog{}) ||
			!got.OldestFailure.FirstFailedAt.Equal(want.FirstFailedAt) || got.OldestFailure.Operation != want.Operation || got.OldestFailure.ErrorCode != code {
			t.Fatalf("observing multipart retry backoff: got %+v, want %+v, error %v", snapshot, want, err)
		}
	}
	if got := read(healthyDuringRetry); got.State != state.ObjectMultipartActive {
		t.Fatalf("healthy work stalled behind a failing backend: %s", got.State)
	}
	assertFailure("configuration")

	page, err := second.ListOperatorMultipartRecovery(ctx, "slow", 1, 0)
	if err != nil || len(page.Items) != 1 || page.NextOffset != nil {
		t.Fatalf("operator queue = %+v, %v", page, err)
	}
	item := page.Items[0]
	if item.UploadID != flaky.Upload.ID || item.LeaseActive || item.LastErrorCode != "configuration" ||
		item.FirstFailedAt == nil || !item.FirstFailedAt.Equal(initialFailure.UpdatedAt) || !item.RetryAt.Equal(initialFailure.RetryAt) {
		t.Fatalf("operator queue did not show the backoff: %+v", item)
	}
	retry := state.OperatorMultipartRetry{UploadID: uuid.MustParse(item.UploadID), Operation: item.Operation, ExpectedRetryAt: item.RetryAt,
		ActorID: account.ID, Reason: "fixed_provider_config", PauseInitiation: true}
	if _, err := first.AdvanceOperatorMultipartRetry(ctx, retry); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("retry advanced while initiation was paused: %v", err)
	}
	retry.PauseInitiation = false
	badTrace := "invalid"
	retry.TraceID = &badTrace
	if _, err := first.AdvanceOperatorMultipartRetry(ctx, retry); err == nil {
		t.Fatal("schedule advanced despite an invalid audit entry")
	}
	validTrace := "4bf92f3577b34da6a3ce929d0e0e4736"
	retry.TraceID = &validTrace
	races := make(chan error, 2)
	for _, replica := range []*state.PgStore{first, second} {
		go func() {
			_, err := replica.AdvanceOperatorMultipartRetry(ctx, retry)
			races <- err
		}()
	}
	raceFirst, raceSecond := <-races, <-races
	if !(raceFirst == nil && errors.Is(raceSecond, state.ErrConflict) || raceSecond == nil && errors.Is(raceFirst, state.ErrConflict)) {
		t.Fatalf("concurrent operator retry results = %v, %v", raceFirst, raceSecond)
	}
	audit, err := second.ListAuditLog(ctx, state.AuditLogFilter{KindPrefix: "operator.action.object_multipart_retry", Limit: 10})
	var auditData map[string]any
	if err != nil || len(audit) != 1 || audit[0].Actor != account.ID || json.Unmarshal(audit[0].Data, &auditData) != nil ||
		auditData["trace_id"] != validTrace || auditData["reason"] != retry.Reason {
		t.Fatalf("retry must commit one trace-linked audit entry: %+v, %v", audit, err)
	}

	advanceRetry := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads SET retry_at=now()-interval '1 second' WHERE id=$1`, flaky.Upload.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Use a new Service and the other replica's pool for the retry.
	restarted := Service{Host: &storageControlHost{store: second, registry: registry, enabled: true}}
	if err = restarted.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	assertFailure("temporary")
	advanceRetry()
	if err = restarted.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	backlog, err = second.ObjectMultipartRecoveryBacklog(ctx, false)
	if err != nil || len(backlog) != 0 || read(flaky).State != state.ObjectMultipartActive || retryCalls.Load() != 3 {
		t.Fatalf("settled retry still appeared as an unresolved failure: %+v, %v", backlog, err)
	}

	queued := []state.ObjectMultipartRecoveryCandidate{
		reserve("slow", "cooldown-one"), reserve("slow", "cooldown-two"), reserve("slow", "cooldown-three"),
	}
	healthyDuringCooldown := reserve("healthy", "healthy-during-cooldown")
	if err = one.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	assertCooldown := func() {
		t.Helper()
		page, err := second.ListOperatorMultipartRecovery(ctx, "slow", 1, 0)
		if err != nil || page.CooldownUntil == nil || !page.CooldownUntil.After(time.Now().Add(40*time.Second)) || page.CooldownReason != "provider_throttled" {
			t.Fatalf("replica could not see the backend cooldown: %+v, %v", page, err)
		}
	}
	assertCooldown()
	if got := read(healthyDuringCooldown); got.State != state.ObjectMultipartActive {
		t.Fatalf("healthy work stalled during the other backend's cooldown: %s", got.State)
	}
	if err = restarted.ReconcileObjectMultipartUploads(ctx, nil); err != nil || throttleCalls.Load() != 1 {
		t.Fatalf("a replica dispatched during the cooldown: calls=%d err=%v", throttleCalls.Load(), err)
	}
	if _, err = second.ClaimObjectMultipartRecovery(ctx, queued[1], uuid.NewString()); !errors.Is(err, state.ErrObjectMultipartBackendBusy) {
		t.Fatalf("stale candidate claimed a cooling backend: %v", err)
	}
	expireCooldown := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE object_multipart_recovery_slots
		  SET lease_until=now()-interval '1 second',cooldown_until=now()-interval '1 second' WHERE backend_id='slow'`); err != nil {
			t.Fatal(err)
		}
	}
	expireCooldown()
	probeDone := make(chan error, 1)
	go func() { probeDone <- restarted.ReconcileObjectMultipartUploads(ctx, nil) }()
	select {
	case <-probeStarted:
	case err := <-probeDone:
		t.Fatalf("recovery exited before the cooldown probe: %v", err)
	case <-ctx.Done():
		t.Fatal("cooldown probe did not start")
	}
	if err := one.ReconcileObjectMultipartUploads(ctx, nil); err != nil || throttleCalls.Load() != 2 {
		t.Fatalf("another replica dispatched while the probe was in flight: calls=%d err=%v", throttleCalls.Load(), err)
	}
	var probeToken string
	if err := pool.QueryRow(ctx, `SELECT lease_token FROM object_multipart_recovery_slots WHERE backend_id='slow'`).Scan(&probeToken); err != nil {
		t.Fatal(err)
	}
	close(resumeProbe)
	select {
	case err := <-probeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("cooldown probe did not finish")
	}
	if err := first.ReleaseObjectMultipartRecoverySlot(ctx, "slow", probeToken); err != nil {
		t.Fatal(err)
	}
	assertCooldown()
	expireCooldown()
	if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads SET retry_at=now()-interval '1 second'
	  WHERE bucket_id=$1 AND object_key LIKE 'cooldown-%'`, queued[0].Upload.BucketID); err != nil {
		t.Fatal(err)
	}
	if err := one.ReconcileObjectMultipartUploads(ctx, nil); err != nil || throttleCalls.Load() != 5 {
		t.Fatalf("queue did not drain after provider recovery: calls=%d err=%v", throttleCalls.Load(), err)
	}
	for _, pending := range queued {
		if got := read(pending); got.State != state.ObjectMultipartActive {
			t.Fatalf("upload %s remained in the queue: %s", got.ID, got.State)
		}
	}
	if page, err := second.ListOperatorMultipartRecovery(ctx, "slow", 1, 0); err != nil || page.CooldownUntil != nil {
		t.Fatalf("operator queue still shows a cooldown after success: %+v, %v", page, err)
	}

	draining := reserve("slow", "draining")
	u := draining.Upload
	if _, err = first.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, "init", state.ObjectMultipartInitiating, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = first.ActivateObjectMultipartUpload(ctx, u.ID, "init", "draining-native"); err != nil {
		t.Fatal(err)
	}
	if _, err = first.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, "abort", state.ObjectMultipartAborting, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = first.RetryObjectMultipartUpload(ctx, u.ID, "abort", "cleanup_pending", time.Hour); err != nil {
		t.Fatal(err)
	}
	drain := read(draining)
	retry.UploadID, retry.Operation, retry.ExpectedRetryAt = uuid.MustParse(drain.ID), drain.State, drain.RetryAt
	if _, err = second.AdvanceOperatorMultipartRetry(ctx, retry); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("cleanup retry advanced before its wait: %v", err)
	}

	crashed := reserve("slow", "crashed")
	old, err := first.ClaimObjectMultipartRecovery(ctx, crashed, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	n, err := pool.Exec(ctx, `WITH expired AS (
		UPDATE object_multipart_recovery_slots SET lease_until=now()-interval '1 second'
		WHERE backend_id=$1 AND lease_token=$2 RETURNING lease_token
	) UPDATE object_storage_multipart_uploads u SET lease_until=now()-interval '1 second'
	  FROM expired WHERE u.id=$3 AND u.lease_token=expired.lease_token`, crashed.BackendID, old.LeaseToken, old.ID)
	if err != nil || n.RowsAffected() != 1 {
		t.Fatal("could not expire the shared slot and its upload lease", err)
	}
	replacement, err := second.ClaimObjectMultipartRecovery(ctx, crashed, uuid.NewString())
	if err != nil {
		t.Fatal("expired slot did not admit recovery", err)
	}
	// Give the in-flight row a future retry time so the refusal also
	// exercises the lease guard independently of the backoff check.
	if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads
		SET retry_at=now()+interval '1 hour',last_error_code='temporary' WHERE id=$1`, replacement.ID); err != nil {
		t.Fatal(err)
	}
	leased := read(crashed)
	retry.UploadID, retry.Operation, retry.ExpectedRetryAt = uuid.MustParse(leased.ID), leased.State, leased.RetryAt
	if _, err = first.AdvanceOperatorMultipartRetry(ctx, retry); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("operator advanced a retry under a live lease: %v", err)
	}
	if err = first.ReleaseObjectMultipartRecoverySlot(ctx, crashed.BackendID, old.LeaseToken); err != nil {
		t.Fatal(err)
	}
	next := reserve("slow", "next")
	if _, err = first.ClaimObjectMultipartRecovery(ctx, next, uuid.NewString()); !errors.Is(err, state.ErrObjectMultipartBackendBusy) {
		t.Fatalf("stale release returned %v for the replacement slot", err)
	}
	if err = second.ReleaseObjectMultipartRecoverySlot(ctx, crashed.BackendID, replacement.LeaseToken); err != nil {
		t.Fatal(err)
	}
	if _, err = first.ClaimObjectMultipartRecovery(ctx, next, uuid.NewString()); err != nil {
		t.Fatal("current owner did not release the slot", err)
	}
}
