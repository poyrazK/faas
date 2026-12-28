package object

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type batchRecoveryReplica struct {
	signedPartDownloadHost
	planKey []byte
}

func (h batchRecoveryReplica) HostHMACKey() []byte { return h.planKey }

func TestObjectDownloadSigningBatchRecovery(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testObjectDownloadSigningBatchRecovery(t, state.NewMemStore(), nil) })
	t.Run("postgres", func(t *testing.T) {
		pool := pgtest.OpenMigrated(t)
		if err := db.MigrateUp(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
		testObjectDownloadSigningBatchRecovery(t, state.NewPgStore(pool), pool)
	})
}

func testObjectDownloadSigningBatchRecovery(t *testing.T, st state.Store, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	const count = 8
	policy := api.ObjectStoragePolicy{
		MaxAccountBytes: 1000, MaxBucketBytes: 1000, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 100,
		MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 1000, MaxReportAgeSeconds: 3600,
	}
	claimed, finish := make(chan struct{}), make(chan struct{})
	finishStream := sync.OnceFunc(func() { close(finish) })
	checksum := sha256.Sum256([]byte("a"))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/physical/object" || r.URL.Query().Get("partNumber") != "1" {
			t.Error("an unused grant reached the object provider")
			http.NotFound(w, r)
			return
		}
		close(claimed)
		select {
		case <-finish:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("ETag", `"selected"`)
		w.Header().Set("Content-Length", "1")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", count))
		w.Header().Set("X-Amz-Mp-Parts-Count", fmt.Sprint(count))
		w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(checksum[:]))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "a")
	}))
	t.Cleanup(upstream.Close)
	defer finishStream()
	config := receiptRecoveryBackend(upstream.URL, false)
	config.VerifiedDownloadSHA256, config.VerifiedMultipartDownloadSHA256 = true, true
	registry := receiptRecoveryRegistry(t, policy, config)
	registry.SignedPartDownloadsEnabled = true
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	acct, err := st.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "recover-download", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	type bucketStore interface {
		state.ObjectBucketStore
		state.ObjectStorageAccountingStore
	}
	bucket := receiptRecoveryBucket(t, st.(bucketStore), backend, acct.ID, app.ID, "assets", "physical")
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var timeShift atomic.Int64
	dataClient := newSignedDownloadGateway(t, st, registry, identity, &timeShift)
	host := signedPartDownloadHost{
		storageControlHost: &storageControlHost{store: st, registry: registry, enabled: true},
		identity:           identity, app: app,
	}
	firstKey := []byte("issuing-replica-plan-key")
	original := make(chan api.ObjectDownloadPartBatch, 1)
	replica := func(key []byte, drop bool) *httptest.Server {
		svc := &Service{Host: batchRecoveryReplica{signedPartDownloadHost: host, planKey: key}}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("slug", app.Slug)
			r.SetPathValue("bucket", bucket.ID)
			r = r.WithContext(authmw.WithPrincipal(r.Context(), acct, nil, nil))
			if strings.HasSuffix(r.URL.Path, "/release") {
				svc.ReleaseBucketDownloadParts(w, r, acct)
				return
			}
			if !drop {
				svc.SignBucketDownloadParts(w, r, acct)
				return
			}
			record := httptest.NewRecorder()
			svc.SignBucketDownloadParts(record, r, acct)
			if record.Code != http.StatusOK {
				t.Errorf("issuer returned HTTP %d: %s", record.Code, record.Body)
				w.WriteHeader(record.Code)
				return
			}
			var got api.ObjectDownloadPartBatch
			if err := json.Unmarshal(record.Body.Bytes(), &got); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			original <- got
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		}))
		t.Cleanup(server.Close)
		return server
	}
	first := replica(firstKey, true)
	second := replica([]byte("independent-replica-plan-key"), false)
	request := api.ObjectDownloadPartBatchRequest{
		ObjectDownloadPlanRequest: api.ObjectDownloadPlanRequest{Key: "object", IfMatch: `"selected"`},
		ExpiresIn:                 60, RecoveryToken: base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")),
	}
	for i := range count {
		part := int32(i + 1)
		req := objectstorage.SignRequest{Method: http.MethodGet, Key: request.Key, IfMatch: request.IfMatch, PartNumber: &part}
		proof := sealObjectDownloadPartProof(firstKey, bucket, req, "", objectDownloadPartClaims{
			Expires: time.Now().Add(time.Minute).Unix(),
			Range:   state.ObjectURLDownloadPart{Offset: int64(i), SizeBytes: 1, ObjectSizeBytes: count, PartsCount: count},
		})
		request.Parts = append(request.Parts, api.ObjectDownloadPartProof{PartNumber: part, Proof: proof})
	}
	issuer := api.NewClient(first.URL, "fixture-token")
	if _, err := issuer.SignPlannedBucketObjectParts(ctx, app.Slug, bucket.ID, request); err == nil {
		t.Fatal("the issuing replica delivered a response")
	}
	var issued api.ObjectDownloadPartBatch
	select {
	case issued = <-original:
	case <-time.After(5 * time.Second):
		t.Fatal("issuer never committed the batch")
	}
	recoverer := api.NewClient(second.URL, "fixture-token")
	got, err := recoverer.SignPlannedBucketObjectParts(ctx, app.Slug, bucket.ID, request)
	if err != nil || len(got.Parts) != count || !reflect.DeepEqual(got, issued) {
		t.Fatalf("second replica failed to return the original %d grants: %v", count, err)
	}
	authorizations := func() int64 {
		t.Helper()
		usage, err := st.(state.ObjectStorageAccountingStore).ObjectUsage(ctx, acct.ID, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return usage.Authorizations
	}
	if got := authorizations(); got != count {
		t.Fatalf("authorization ledger recorded %d grants, want %d", got, count)
	}
	if pool != nil {
		var slots int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM object_storage_s3_credentials WHERE bucket_id=$1`, bucket.ID).Scan(&slots); err != nil || slots != count {
			t.Fatalf("signed batch reserved %d slots: %v", slots, err)
		}
		var scopedID []byte
		var sealed [][]byte
		if err := pool.QueryRow(ctx, `SELECT request_id, sealed_parts FROM object_download_batch_receipts WHERE bucket_id=$1`, bucket.ID).Scan(&scopedID, &sealed); err != nil || len(sealed) != count {
			t.Fatalf("read encrypted receipt: %v", err)
		}
		for i, candidate := range sealed {
			if strings.Contains(string(candidate), got.Parts[i].Signed.URL) || strings.Contains(string(candidate), request.RecoveryToken) {
				t.Fatal("receipt persisted recovery material in plaintext")
			}
		}
	}

	requireProblem := func(client *api.Client, req api.ObjectDownloadPartBatchRequest, status int, code string) {
		t.Helper()
		_, err := client.SignPlannedBucketObjectParts(ctx, app.Slug, bucket.ID, req)
		var p *api.APIError
		if !errors.As(err, &p) || p.Problem.Status != status || p.Problem.Code != code {
			t.Fatalf("got %v, want HTTP %d %s", err, status, code)
		}
	}
	changed := request
	changed.Parts = request.Parts[1:]
	requireProblem(recoverer, changed, http.StatusConflict, "object_download_batch_changed")

	primary := startPlannedDownload(t, ctx, dataClient, got.Parts[0].Signed)
	waitForDownloadEvent(t, claimed)
	requireProblem(recoverer, request, http.StatusGone, "object_download_batch_gone")
	release := func(token string, want int64) {
		t.Helper()
		result, err := recoverer.ReleasePlannedBucketObjectParts(ctx, app.Slug, bucket.ID,
			api.ObjectDownloadPartBatchReleaseRequest{RecoveryToken: token})
		if err != nil || result.Released != want {
			t.Fatalf("released %d unused grants, want %d: %v", result.Released, want, err)
		}
	}
	beforeRelease := authorizations()
	release(request.RecoveryToken, count-1)
	release(request.RecoveryToken, 0)
	if got := authorizations(); got != beforeRelease {
		t.Fatalf("releasing unused grants changed authorization charges from %d to %d", beforeRelease, got)
	}
	requireProblem(recoverer, request, http.StatusGone, "object_download_batch_gone")
	if pool != nil {
		var slots int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM object_storage_s3_credentials WHERE bucket_id=$1`, bucket.ID).Scan(&slots)
		if err != nil || slots != 1 {
			t.Fatalf("release left %d grants while the claimed stream was active: %v", slots, err)
		}
	}

	stale := startPlannedDownload(t, ctx, dataClient, got.Parts[1].Signed)
	select {
	case result := <-stale:
		if result.status != http.StatusForbidden || result.err != nil {
			t.Fatalf("a released URL was still redeemable: %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("released URL did not fail promptly")
	}
	finishStream()
	select {
	case result := <-primary:
		if result.status != http.StatusPartialContent || result.body != "a" || result.err != nil {
			t.Fatalf("claimed stream was interrupted by release: %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("claimed stream did not finish")
	}

	late := request
	late.RecoveryToken = base64.RawURLEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
	beforeLateSigning := authorizations()
	release(late.RecoveryToken, 0)
	lateIssuer := api.NewClient(replica(firstKey, false).URL, "fixture-token")
	requireProblem(lateIssuer, late, http.StatusGone, "object_download_batch_gone")
	if got := authorizations(); got != beforeLateSigning {
		t.Fatalf("late signing changed authorization charges from %d to %d", beforeLateSigning, got)
	}
	if pool != nil {
		// Exercise the migration guard used by older replicas that still try
		// to insert an ordinary receipt after the release was recorded.
		_, err := pool.Exec(ctx, `
INSERT INTO object_download_batch_receipts (bucket_id, request_id, fingerprint, grant_ids, expires_at)
SELECT l.bucket_id, l.request_id, existing.fingerprint, existing.grant_ids, clock_timestamp() + interval '1 minute'
FROM object_download_batch_releases l
JOIN object_download_batch_receipts existing ON existing.bucket_id=l.bucket_id
WHERE l.bucket_id=$1 AND l.request_id<>existing.request_id`, bucket.ID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != "object_download_batch_released" {
			t.Fatalf("a legacy insert ignored the release fence: %v", err)
		}
	}
}
