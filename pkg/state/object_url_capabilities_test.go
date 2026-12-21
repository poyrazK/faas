package state_test

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type objectURLTestStore = contractTestStore

// adr: 557
func TestObjectURLCapabilitiesMem(t *testing.T) { objectURLCapabilitySuite(t, state.NewMemStore()) }
func TestObjectURLCapabilitiesPG(t *testing.T)  { st, _ := pgStore(t); objectURLCapabilitySuite(t, st) }

func objectURLCapabilitySuite(t *testing.T, st objectURLTestStore) {
	ctx := t.Context()
	b, _ := seedAccounting(t, st)
	p := accountingPolicy()
	_, hash, _ := api.GenerateAPIKey()
	k, err := st.CreateAPIKey(ctx, b.AccountID, hash, "issuer", []string{api.ScopeStorageWrite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SetObjectBucketAccessGrant(ctx, b.AccountID, b.ID, k.ID, state.ObjectBucketPermissionWrite); err != nil {
		t.Fatal(err)
	}
	access, _, err := api.GenerateObjectS3Credential()
	if err != nil {
		t.Fatal(err)
	}
	size := int64(10)
	c := state.ObjectS3Credential{ID: uuid.NewString(), AccountID: b.AccountID, BucketID: b.ID, AccessKeyID: access, SecretSealed: []byte("sealed"), KID: "recipient", Label: "url", Permission: state.ObjectBucketPermissionWrite, Status: state.ObjectS3CredentialStatusActive}
	c.URL = &state.ObjectURLCapability{Request: api.ObjectSignRequest{Method: "PUT", Key: "object", ExpiresIn: 300, SizeBytes: &size, ContentType: "application/octet-stream", Metadata: map[string]string{"color": "blue"}, Encryption: &api.ObjectEncryption{Algorithm: "AES256"}}, APIKeyID: k.ID, ReceiptID: uuid.NewString(), ExpiresAt: time.Now().UTC().Add(4 * time.Minute).Truncate(time.Microsecond)}
	c.URL.Request.IfNoneMatch = "*"
	intent := state.ObjectUploadCompletion{ID: c.URL.ReceiptID, AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID, SubjectID: c.ID, Key: "object", Bytes: 10, ContentType: c.URL.Request.ContentType, Status: "pending", Encryption: state.ObjectEncryptionSnapshot{AccountID: uuid.MustParse(b.AccountID).String(), Selection: *c.URL.Request.Encryption}}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, e := st.IssueObjectURLCredential(ctx, c, intent, p)
			if e == nil {
				wins.Add(1)
			} else if !errors.Is(e, state.ErrConflict) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal("duplicate URL admission", wins.Load())
	}
	saved, err := st.GetObjectUploadReceipt(ctx, b.AccountID, b.AppID, "", c.ID, intent.ID)
	if err != nil || !saved.RecoveryRetryAt.Equal(c.URL.ExpiresAt) || saved.WritePhase != state.ObjectUploadPrepared {
		t.Fatal("receipt deadline", saved, err)
	}
	u, err := st.ObjectUsage(ctx, b.AccountID, time.Now())
	if err != nil || u.Authorizations != 1 || u.Buckets[0].GrantedBytes != 10 {
		t.Fatal("URL double admission", u, err)
	}
	items, err := st.ListObjectS3Credentials(ctx, b.AccountID, b.ID)
	if err != nil || len(items) != 0 {
		t.Fatal("URL leaked into inventory", items, err)
	}
	if _, err = st.GetObjectS3Credential(ctx, b.AccountID, b.ID, c.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("URL projected into binding", err)
	}
	resolved, _, err := st.ResolveObjectS3Credential(ctx, access)
	if err != nil || resolved.URL == nil || resolved.URL.Request.IfNoneMatch != "*" || resolved.URL.Request.Metadata["color"] != "blue" {
		t.Fatal("URL descriptor lost", err)
	}
	resolved.URL.Request.Metadata["color"] = "red"
	*resolved.URL.Request.SizeBytes = 99
	resolved, _, err = st.ResolveObjectS3Credential(ctx, access)
	if err != nil || resolved.URL.Request.Metadata["color"] != "blue" || *resolved.URL.Request.SizeBytes != 10 {
		t.Fatal("URL aliases durable authority", err)
	}
	if _, err = st.CreateObjectS3Credential(ctx, c, 10); !errors.Is(err, state.ErrConflict) {
		t.Fatal("ordinary create bypass", err)
	}
	other := intent
	other.ID = uuid.NewString()
	if _, err = st.BeginTrackedGatewayUpload(ctx, other, p); !errors.Is(err, state.ErrConflict) {
		t.Fatal("old gateway admitted second write", err)
	}
	if err = st.DeleteObjectBucketAccessGrant(ctx, b.AccountID, b.ID, k.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.ResolveObjectS3Credential(ctx, access); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("revoked grant resolved URL", err)
	}
	if _, err = st.DispatchObjectURLUpload(ctx, b.AccountID, b.ID, intent.ID, ""); !errors.Is(err, state.ErrConflict) {
		t.Fatal("revoked grant dispatched URL", err)
	}
	if _, err = st.SetObjectBucketAccessGrant(ctx, b.AccountID, b.ID, k.ID, state.ObjectBucketPermissionWrite); err != nil {
		t.Fatal(err)
	}
	wins.Store(0)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := st.DispatchObjectURLUpload(ctx, b.AccountID, b.ID, intent.ID, "")
			if e == nil {
				wins.Add(1)
			} else if !errors.Is(e, state.ErrConflict) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal("duplicate URL dispatch", wins.Load())
	}
	rejected := saved
	rejected.Status, rejected.ErrorCode = "failed", "dispatch_failed"
	if _, err = st.FailPreparedObjectUpload(ctx, rejected); !errors.Is(err, state.ErrConflict) {
		t.Fatal("losing preflight settled a dispatched URL", err)
	}
	stillPending, err := st.GetObjectUploadReceipt(ctx, b.AccountID, b.AppID, "", c.ID, intent.ID)
	if err != nil || stillPending.Status != "pending" || stillPending.WritePhase != state.ObjectUploadDispatched {
		t.Fatal("concurrent native write lost its receipt", err)
	}
	if err = st.DeleteAPIKey(ctx, b.AccountID, k.ID); err != nil {
		t.Fatal("issuer deletion blocked by URL", err)
	}
	if _, _, err = st.ResolveObjectS3Credential(ctx, access); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("deleted issuer resolved URL", err)
	}
	done := saved
	done.Status = "completed"
	done.ETag = `"object"`
	done.VerifiedEncryption = done.Encryption.Selection
	if _, err = st.FinishTrackedObjectUpload(ctx, done); err != nil {
		t.Fatal("inflight settlement blocked after revocation", err)
	}
	if _, err = st.DispatchObjectURLUpload(ctx, b.AccountID, b.ID, intent.ID, ""); !errors.Is(err, state.ErrConflict) {
		t.Fatal("settled URL replayed", err)
	}
	preflight := c
	preflight.ID = uuid.NewString()
	preflight.AccessKeyID, _, err = api.GenerateObjectS3Credential()
	if err != nil {
		t.Fatal(err)
	}
	preflight.URL = c.URL.Clone()
	preflight.URL.APIKeyID = ""
	preflight.URL.ReceiptID = uuid.NewString()
	preflight.URL.Request.Key = "rejected"
	preparedRejection := intent
	preparedRejection.ID, preparedRejection.SubjectID, preparedRejection.Key = preflight.URL.ReceiptID, preflight.ID, "rejected"
	if _, preparedRejection, err = st.IssueObjectURLCredential(ctx, preflight, preparedRejection, p); err != nil {
		t.Fatal(err)
	}
	preparedRejection.Status, preparedRejection.ErrorCode = "failed", "dispatch_failed"
	if rejected, err := st.FailPreparedObjectUpload(ctx, preparedRejection); err != nil || rejected.Status != "failed" || rejected.WritePhase != state.ObjectUploadSettled {
		t.Fatal("unstarted URL rejection remained pending", err)
	}
	if _, err = st.DispatchObjectURLUpload(ctx, b.AccountID, b.ID, preparedRejection.ID, ""); !errors.Is(err, state.ErrConflict) {
		t.Fatal("rejected URL dispatched after settlement", err)
	}
	// A URL still being staged cannot dispatch once expiry makes its
	// prepared journal eligible for recovery.
	expired := c
	expired.ID = uuid.NewString()
	expired.AccessKeyID, _, err = api.GenerateObjectS3Credential()
	if err != nil {
		t.Fatal(err)
	}
	expired.URL = c.URL.Clone()
	expired.URL.APIKeyID = ""
	expired.URL.ReceiptID = uuid.NewString()
	expired.URL.Request.Key = "expired"
	expired.URL.Request.ExpiresIn = 1
	expired.URL.Request.IfNoneMatch = ""
	expired.URL.Request.IfMatch = `"current"`
	expired.URL.ExpiresAt = time.Now().Add(300 * time.Millisecond).UTC().Truncate(time.Microsecond)
	prepared := intent
	prepared.ID = expired.URL.ReceiptID
	prepared.SubjectID = expired.ID
	prepared.Key = "expired"
	if _, prepared, err = st.IssueObjectURLCredential(ctx, expired, prepared, p); err != nil {
		t.Fatal(err)
	}
	matched, _, err := st.ResolveObjectS3Credential(ctx, expired.AccessKeyID)
	if err != nil || matched.URL == nil || matched.URL.Request.IfMatch != `"current"` || matched.URL.Request.IfNoneMatch != "" {
		t.Fatal("replacement condition lost", err)
	}
	due, err := st.DueTrackedObjectUploads(ctx, api.ObjectUploadRecoveryBatch)
	if err != nil || len(due) != 0 {
		t.Fatal("prepared URL recovered before expiry", due, err)
	}
	time.Sleep(time.Until(expired.URL.ExpiresAt) + 10*time.Millisecond)
	if _, _, err = st.ResolveObjectS3Credential(ctx, expired.AccessKeyID); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("expired URL resolved", err)
	}
	if _, err = st.DispatchObjectURLUpload(ctx, b.AccountID, b.ID, prepared.ID, ""); !errors.Is(err, state.ErrConflict) {
		t.Fatal("expired URL dispatched", err)
	}
	failed, err := st.ClaimTrackedObjectUploadRecovery(ctx, b.AccountID, b.ID, prepared.ID, "expiry")
	if err != nil || failed.WritePhase != state.ObjectUploadSettled || failed.Status != "failed" || failed.ErrorCode != "preparation_expired" {
		t.Fatal("prepared URL expiry recovery", failed, err)
	}
	metrics, err := st.(state.ObjectStorageProviderUsageStore).ListObjectStorageProviderRequestMetrics(ctx, b.BackendID, b.BackendFingerprint, state.ObjectStoragePeriod(time.Now()))
	if err != nil || len(metrics) != 1 || metrics[0].RequestCount != 1 {
		t.Fatal("losing or expired URL metered a native attempt", metrics, err)
	}
}

func TestPostgresBackupURLStagingReservationMem(t *testing.T) {
	postgresBackupURLStagingReservation(t, state.NewMemStore())
}

func TestPostgresBackupURLStagingReservationPG(t *testing.T) {
	st, _ := pgStore(t)
	postgresBackupURLStagingReservation(t, st)
}

func postgresBackupURLStagingReservation(t *testing.T, st objectURLTestStore) {
	t.Helper()
	ctx := t.Context()
	b, _ := seedAccounting(t, st)
	const ttl = 3 * time.Second
	issue := func(key string) state.ObjectUploadCompletion {
		t.Helper()
		size := int64(10)
		access, _, err := api.GenerateObjectS3Credential()
		if err != nil {
			t.Fatal(err)
		}
		credential := state.ObjectS3Credential{
			ID: uuid.NewString(), AccountID: b.AccountID, BucketID: b.ID, AccessKeyID: access,
			SecretSealed: []byte("sealed"), KID: "recipient", Label: state.ObjectPostgresBackupURLLabel,
			Permission: state.ObjectBucketPermissionWrite, Status: state.ObjectS3CredentialStatusActive,
			URL: &state.ObjectURLCapability{
				Request: api.ObjectSignRequest{
					Method: http.MethodPut, Key: key, SizeBytes: &size, ContentType: "application/octet-stream",
					ExpiresIn: int64(ttl / time.Second),
				},
				ReceiptID: uuid.NewString(), ExpiresAt: time.Now().UTC().Add(ttl + api.ObjectPostgresBackupTransferTimeout),
			},
		}
		receipt := state.ObjectUploadCompletion{
			ID: credential.URL.ReceiptID, AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID,
			SubjectID: credential.ID, Key: key, ContentType: credential.URL.Request.ContentType, Bytes: size, Status: "pending",
		}
		_, prepared, err := st.IssueObjectURLCredential(ctx, credential, receipt, accountingPolicy())
		if err != nil {
			t.Fatal(err)
		}
		if prepared.RecoveryRetryAt.Sub(prepared.CreatedAt) > ttl+time.Second {
			t.Fatalf("unused archive has an extended deadline: %+v", prepared)
		}
		return prepared
	}
	unused := issue("postgres-backups/database/unused.dump")
	active := issue("postgres-backups/database/active.dump")
	staging, err := st.StartPostgresBackupURLUpload(ctx, b.AccountID, b.ID, active.ID, "staging-owner")
	if err != nil || staging.RecoveryToken != "staging-owner" || staging.WritePhase != state.ObjectUploadPrepared ||
		time.Until(staging.RecoveryRetryAt) < 60*time.Minute {
		t.Fatalf("staging did not claim and extend the prepared receipt: %+v (%v)", staging, err)
	}
	if _, err := st.StartPostgresBackupURLUpload(ctx, b.AccountID, b.ID, active.ID, "staging-rival"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate request acquired staging: %v", err)
	}
	stale := staging
	stale.Status, stale.ErrorCode, stale.RecoveryToken = "failed", "staging_failed", "staging-rival"
	if _, err := st.FailPreparedObjectUpload(ctx, stale); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("non-owner released the archive: %v", err)
	}
	if _, err := st.DispatchObjectURLUpload(ctx, b.AccountID, b.ID, active.ID, "staging-rival"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("non-owner dispatched the archive: %v", err)
	}
	time.Sleep(time.Until(unused.RecoveryRetryAt) + 50*time.Millisecond)
	if _, err := st.StartPostgresBackupURLUpload(ctx, b.AccountID, b.ID, unused.ID, "late"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("expired archive was allowed to start: %v", err)
	}
	if _, err := st.ClaimTrackedObjectUploadRecovery(ctx, b.AccountID, b.ID, active.ID, "early"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("recovery disturbed an active archive: %v", err)
	}
	failed, err := st.ClaimTrackedObjectUploadRecovery(ctx, b.AccountID, b.ID, unused.ID, "expired")
	if err != nil || failed.WritePhase != state.ObjectUploadSettled || failed.ErrorCode != "preparation_expired" {
		t.Fatalf("unused archive did not expire: %+v (%v)", failed, err)
	}
	issue(unused.Key)
	dispatched, err := st.DispatchObjectURLUpload(ctx, b.AccountID, b.ID, active.ID, staging.RecoveryToken)
	if err != nil || dispatched.WritePhase != state.ObjectUploadDispatched || dispatched.RecoveryToken != "" {
		t.Fatalf("staging owner could not dispatch the archive: %+v (%v)", dispatched, err)
	}
}

func TestConditionalObjectGETCredentialMem(t *testing.T) {
	st := state.NewMemStore()
	bucket, _ := seedAccounting(t, st)
	const etag = `"selected"`
	request := newTestDownloadURL(t, bucket, false, time.Now().Add(time.Minute))
	request.URL.Request.IfMatch = etag
	issued, _, err := st.IssueObjectURLCredential(t.Context(), request, state.ObjectUploadCompletion{}, accountingPolicy())
	if err != nil {
		t.Fatal(err)
	}
	resolved, _, err := st.ResolveObjectS3Credential(t.Context(), issued.AccessKeyID)
	if err != nil || resolved.URL == nil || resolved.URL.Request.IfMatch != etag || resolved.URL.Request.ChecksumMode != "" {
		t.Fatalf("conditional read did not round-trip through the store: %+v (%v)", resolved.URL, err)
	}
}

func TestObjectURLDownloadClaimMem(t *testing.T) {
	testObjectURLDownloadClaim(t, state.NewMemStore())
}

func TestObjectURLDownloadClaimPG(t *testing.T) {
	st, _ := pgStore(t)
	testObjectURLDownloadClaim(t, st)
}

func testObjectURLDownloadClaim(t *testing.T, st objectURLTestStore) {
	ctx := t.Context()
	bucket, _ := seedAccounting(t, st)
	claims := st.(state.ObjectURLDownloadClaimStore)
	now := time.Now().UTC().Truncate(time.Second)
	legacy := issueTestDownloadURL(t, st, bucket, accountingPolicy(), false, now.Add(2*time.Minute))
	if err := claims.ClaimObjectURLDownload(ctx, legacy.ID, time.Minute); !errors.Is(err, state.ErrConflict) {
		t.Fatal("a reusable URL admitted a single-use claim", err)
	}
	if err := claims.FinishObjectURLDownload(ctx, legacy.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ResolveObjectS3Credential(ctx, legacy.AccessKeyID); err != nil {
		t.Fatal("finishing a reusable URL removed it", err)
	}

	signed := issueTestDownloadURL(t, st, bucket, accountingPolicy(), true, now.Add(2*time.Minute))
	if err := claims.FinishObjectURLDownload(ctx, signed.ID); err != nil {
		t.Fatal(err)
	}
	if c, _, err := st.ResolveObjectS3Credential(ctx, signed.AccessKeyID); err != nil || c.URL == nil || !c.URL.SingleUseDownload {
		t.Fatal("single-use authority was lost before claim", err)
	}
	var wins atomic.Int32
	var attempts sync.WaitGroup
	for range 8 {
		attempts.Go(func() {
			switch err := claims.ClaimObjectURLDownload(ctx, signed.ID, time.Minute); {
			case err == nil:
				wins.Add(1)
			case !errors.Is(err, state.ErrConflict):
				t.Error(err)
			}
		})
	}
	attempts.Wait()
	if wins.Load() != 1 {
		t.Fatal("more than one claim was admitted", wins.Load())
	}
	if _, _, err := st.ResolveObjectS3Credential(ctx, signed.AccessKeyID); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("claimed URL resolved", err)
	}
	for range 2 {
		if err := claims.FinishObjectURLDownload(ctx, signed.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := claims.ClaimObjectURLDownload(ctx, signed.ID, time.Minute); !errors.Is(err, state.ErrConflict) {
		t.Fatal("finished URL admitted a second claim", err)
	}
}

func TestObjectURLDownloadClaimHoldsSlotThroughURLExpiryMem(t *testing.T) {
	st := state.NewMemStore()
	now := time.Now().UTC().Truncate(time.Second)
	st.SetClockForTest(func() time.Time { return now })
	bucket, _ := seedAccounting(t, st)
	policy := accountingPolicy()
	policy.MaxMonthlyAuthorizations = 10000
	policy.MaxMonthlyRequests = 10000
	for range api.MaxObjectURLCapabilitiesPerBucket - 1 {
		issueTestDownloadURL(t, st, bucket, policy, false, now.Add(10*time.Minute))
	}
	signed := issueTestDownloadURL(t, st, bucket, policy, true, now.Add(time.Minute))
	if err := st.ClaimObjectURLDownload(t.Context(), signed.ID, 3*time.Minute); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	c := newTestDownloadURL(t, bucket, false, now.Add(5*time.Minute))
	if _, _, err := st.IssueObjectURLCredential(t.Context(), c, state.ObjectUploadCompletion{}, policy); !errors.Is(err, state.ErrConflict) {
		t.Fatal("the original URL expiry released an active transfer slot", err)
	}
	now = now.Add(2 * time.Minute)
	if _, _, err := st.IssueObjectURLCredential(t.Context(), c, state.ObjectUploadCompletion{}, policy); err != nil {
		t.Fatal("the claim deadline did not recover the abandoned slot", err)
	}
	if err := st.ClaimObjectURLDownload(t.Context(), signed.ID, time.Minute); !errors.Is(err, state.ErrConflict) {
		t.Fatal("an abandoned URL could be claimed again", err)
	}
}

func issueTestDownloadURL(t *testing.T, st objectURLTestStore, bucket state.ObjectBucket, policy api.ObjectStoragePolicy, singleUse bool, expiry time.Time) state.ObjectS3Credential {
	t.Helper()
	c := newTestDownloadURL(t, bucket, singleUse, expiry)
	saved, _, err := st.IssueObjectURLCredential(t.Context(), c, state.ObjectUploadCompletion{}, policy)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func newTestDownloadURL(t *testing.T, bucket state.ObjectBucket, singleUse bool, expiry time.Time) state.ObjectS3Credential {
	t.Helper()
	access, _, err := api.GenerateObjectS3Credential()
	if err != nil {
		t.Fatal(err)
	}
	c := state.ObjectS3Credential{
		ID: uuid.NewString(), AccountID: bucket.AccountID, BucketID: bucket.ID, AccessKeyID: access,
		SecretSealed: []byte("sealed"), KID: "fixture", Label: "download", Permission: state.ObjectBucketPermissionRead,
		Status: state.ObjectS3CredentialStatusActive,
		URL:    &state.ObjectURLCapability{Request: api.ObjectSignRequest{Method: "GET", Key: "object", ExpiresIn: 600}, ExpiresAt: expiry},
	}
	if singleUse {
		part := int32(1)
		c.URL.Request.PartNumber, c.URL.Request.IfMatch = &part, `"selected"`
		c.URL.DownloadPart = &state.ObjectURLDownloadPart{SizeBytes: 1, ObjectSizeBytes: 1, PartsCount: 1}
		c.URL.SingleUseDownload = true
	}
	return c
}

func TestJobArtifactURLAdmissionMem(t *testing.T) {
	jobArtifactURLAdmissionSuite(t, state.NewMemStore())
}

func TestJobArtifactURLAdmissionPG(t *testing.T) {
	st, _ := pgStore(t)
	jobArtifactURLAdmissionSuite(t, st)
}

func jobArtifactURLAdmissionSuite(t *testing.T, st objectURLTestStore) {
	t.Helper()
	ctx := t.Context()
	b, _ := seedAccounting(t, st)
	timelines, ok := st.(state.ObjectStorageTimelineStore)
	if !ok {
		t.Fatal("Object URL store must also know the accepted timeline")
	}
	if err := timelines.BootstrapObjectStorageTimeline(ctx); err != nil {
		t.Fatal(err)
	}
	p := accountingPolicy()
	since := b.CreatedAt.Add(-time.Second)
	p.AccountingMode, p.GatewayMeteringSince, p.MaxMonthlyCostMillicents = api.ObjectStorageGatewaySafetyV1, &since, 0
	p.MaxMonthlyAuthorizations = 2
	proof := state.ObjectURLJobArtifact{SizeBytes: 3, SHA256: strings.Repeat("a", 64)}
	var issuedAccess string
	issue := func() error {
		t.Helper()
		access, _, err := api.GenerateObjectS3Credential()
		if err != nil {
			t.Fatal(err)
		}
		c := state.ObjectS3Credential{ID: uuid.NewString(), AccountID: b.AccountID, BucketID: b.ID, AccessKeyID: access,
			SecretSealed: []byte("sealed"), KID: "recipient", Label: "url", Permission: state.ObjectBucketPermissionRead,
			Status: state.ObjectS3CredentialStatusActive, URL: &state.ObjectURLCapability{
				Request:   api.ObjectSignRequest{Method: http.MethodGet, Key: "job", ExpiresIn: 300},
				ExpiresAt: time.Now().UTC().Add(4 * time.Minute), JobArtifact: &proof,
			}}
		_, _, err = st.IssueObjectURLCredential(ctx, c, state.ObjectUploadCompletion{}, p)
		if err == nil {
			issuedAccess = access
		}
		return err
	}
	if mem, ok := st.(*state.MemStore); ok {
		mem.SetObjectStorageTimelineForTest("00000002")
		if err := issue(); !errors.Is(err, state.ErrObjectStorageRestoreFenced) {
			t.Fatalf("issuance ignored closed restore fence: %v", err)
		}
		if _, err := timelines.AcceptObjectStorageTimeline(ctx, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	if err := issue(); err != nil {
		t.Fatalf("two authorizations should admit issue plus redemption: %v", err)
	}
	got, _, err := st.ResolveObjectS3Credential(ctx, issuedAccess)
	if err != nil || got.URL == nil || got.URL.JobArtifact == nil || *got.URL.JobArtifact != proof {
		t.Fatalf("Job proof did not round trip through credential storage: %v", err)
	}
	err = issue()
	var limit *state.ObjectStorageLimitError
	if !errors.Is(err, state.ErrObjectBudget) || !errors.As(err, &limit) || limit.Kind != "authorizations" {
		t.Fatalf("one authorization should refuse link issuance: %v", err)
	}
	if err := st.AdmitObjectURL(ctx, b.AccountID, b.ID, "job", 0, false, p); err != nil {
		t.Fatalf("the first link should still have a redemption authorization: %v", err)
	}
}
