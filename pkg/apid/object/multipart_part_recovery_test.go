package object

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

type ownedPartRecoveryStore interface {
	s3gateway.Store
	state.ObjectBucketStore
	state.ObjectBucketWriteFenceStore
	state.ObjectStorageAccountingStore
	state.ObjectStorageProviderUsageStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateApp(context.Context, state.App) (state.App, error)
}

func TestOwnedMultipartPartRecovery(t *testing.T) {
	for _, scenario := range []string{"lost reply", "identical older part", "late acknowledgement", "copy lost reply", "copy overwritten source", "cross copy lost reply"} {
		t.Run(scenario, func(t *testing.T) {
			testOwnedMultipartPartRecovery(t, state.NewMemStore(), scenario)
		})
	}
}

func TestOwnedMultipartPartRecoveryPG(t *testing.T) {
	for _, scenario := range []string{"late acknowledgement", "copy late acknowledgement", "cross copy late acknowledgement"} {
		t.Run(scenario, func(t *testing.T) {
			pool := pgtest.OpenMigrated(t)
			if err := db.MigrateUp(t.Context(), pool); err != nil {
				t.Fatal(err)
			}
			testOwnedMultipartPartRecovery(t, state.NewPgStore(pool), scenario)
		})
	}
}

func testOwnedMultipartPartRecovery(t *testing.T, base state.Store, scenario string) {
	t.Helper()
	store := base.(ownedPartRecoveryStore)
	ctx := t.Context()
	const key, sourceKey = "object/key", "object/source"
	physical := "physical-" + uuid.NewString()
	credentialID := uuid.New()
	customerKey := "GRGA" + base32.StdEncoding.EncodeToString(credentialID[:])[:16]
	cross := strings.HasPrefix(scenario, "cross copy ")
	copyPart := strings.HasPrefix(scenario, "copy ") || cross
	invalidProofs := int32(0)
	switch scenario {
	case "copy lost reply":
		invalidProofs = 1
	case "cross copy lost reply":
		invalidProofs = 3
	}
	lateAck := strings.HasSuffix(scenario, "late acknowledgement")
	sourceBytes := "ABCD" + strings.Repeat("x", int(api.MinMultipartPartBytes))
	node, err := objectnode.Open(filepath.Join(t.TempDir(), "node"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Close() })
	if err := node.CreateBucket(physical); err != nil {
		t.Fatal(err)
	}
	sourcePhysical := physical
	if cross {
		sourcePhysical = "source-" + uuid.NewString()
		if err := node.CreateBucket(sourcePhysical); err != nil {
			t.Fatal(err)
		}
	}
	var sourceID string
	var placement objectnode.ObjectCopySource
	if copyPart {
		source, err := node.Put(ctx, sourcePhysical, sourceKey, strings.NewReader(sourceBytes), int64(len(sourceBytes)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		sourceID = source.ID
		if cross {
			_, file, scoped, _, err := node.OpenCopySourceForDestination(sourcePhysical, sourceKey, physical)
			if err != nil {
				t.Fatal(err)
			}
			_ = file.Close()
			placement = scoped
		}
	}
	native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
		Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var writes, lookups atomic.Int32
	committed := make(chan struct{})
	releaseReply := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(releaseReply) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(objectrecovery.Query) == objectrecovery.ProveMultipartPart && lookups.Add(1) <= invalidProofs {
			reply := httptest.NewRecorder()
			native.ServeHTTP(reply, r)
			var proof objectrecovery.MultipartPartProof
			if err := json.Unmarshal(reply.Body.Bytes(), &proof); reply.Code != http.StatusOK || err != nil || proof.CopySource == nil {
				t.Errorf("native copy proof was incomplete: %d %s", reply.Code, reply.Body)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if cross {
				if proof.CopySource.Bucket != sourcePhysical || proof.CopySource.BucketGeneration != placement.BucketGeneration ||
					proof.Generation != placement.DestinationGeneration {
					t.Error("part proof did not preserve both bucket generations", proof)
				}
				switch lookups.Load() {
				case 1:
					proof.CopySource.Bucket = "different-source"
				case 2:
					proof.CopySource.BucketGeneration = uuid.NewString()
				case 3:
					proof.Generation = uuid.NewString()
				}
			} else {
				proof.CopySource.First++
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(proof)
			return
		}
		if r.Method != http.MethodPut || !r.URL.Query().Has("partNumber") {
			native.ServeHTTP(w, r)
			return
		}
		attempt := writes.Add(1)
		if !objectrecovery.ValidPartAttempt(r.Header.Get(objectrecovery.MultipartPartAttemptHeader)) {
			t.Error("managed part reached the node without its attempt identity")
		}
		if copyPart && r.Header.Get(objectrecovery.CopySourceIDHeader) != sourceID {
			t.Error("managed copy reached the node without the pinned source")
		}
		if cross && (r.Header.Get(objectrecovery.CopySourceBucketGenerationHeader) != placement.BucketGeneration ||
			r.Header.Get(objectrecovery.CopyDestinationBucketGenerationHeader) != placement.DestinationGeneration) {
			t.Error("cross-bucket part reached the node without the captured generations")
		}
		if scenario == "copy overwritten source" {
			// Keep size and ETag identical so only the immutable locator detects
			// replacement between HEAD and the start of the native copy.
			if _, err := node.Put(r.Context(), physical, sourceKey, strings.NewReader(sourceBytes), int64(len(sourceBytes)), objectnode.PutOptions{}); err != nil {
				t.Error(err)
			}
			native.ServeHTTP(w, r)
			return
		}
		if scenario == "identical older part" {
			if attempt == 1 {
				native.ServeHTTP(w, r)
				return
			}
			// Consume the second valid body without publishing it at the node.
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		record := httptest.NewRecorder()
		native.ServeHTTP(record, r)
		if record.Code != http.StatusOK {
			t.Errorf("native part write returned %d: %s", record.Code, record.Body)
			w.WriteHeader(record.Code)
			return
		}
		if lateAck {
			close(committed)
			select {
			case <-releaseReply:
			case <-r.Context().Done():
				return
			}
			for key, values := range record.Header() {
				w.Header()[key] = values
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.Copy(w, record.Body)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(unblock)
	registry, bucket, _ := seedOwnedPartRecoveryBucket(t, store, upstream.URL, physical)
	if _, err := store.CreateObjectS3Credential(ctx, state.ObjectS3Credential{
		ID: credentialID.String(), AccountID: bucket.AccountID, BucketID: bucket.ID, AccessKeyID: customerKey,
		SecretSealed: []byte("sealed"), KID: "test", Label: "test", Permission: state.ObjectBucketPermissionReadWrite, Status: state.ObjectS3CredentialStatusActive,
	}, 10); err != nil {
		t.Fatal(err)
	}
	sourceSelector := "assets"
	var copyGrants state.ObjectS3CopySourceStore
	if cross {
		backend, err := registry.Resolve(bucket.BackendID, bucket.BackendFingerprint)
		if err != nil {
			t.Fatal(err)
		}
		logicalSource := receiptRecoveryBucket(t, store, backend, bucket.AccountID, bucket.AppID, "source", sourcePhysical)
		sourceSelector = logicalSource.ID
		copyGrants = store.(state.ObjectS3CopySourceStore)
		if _, err := copyGrants.SetObjectS3CopySource(ctx, bucket.AccountID, bucket.ID, credentialID.String(), sourceSelector, "object/"); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewUnstartedServer(nil)
	gateway, err := s3gateway.New(s3gateway.Config{
		Registry: registry, Store: store, RequestMetrics: store, Host: server.Listener.Addr().String(), Region: "us-east-1",
		SpoolDir: t.TempDir(), MinSpoolFreeBytes: 1, OpenSecret: func([]byte) (string, error) { return "customer-secret", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = gateway
	server.Start()
	t.Cleanup(server.Close)
	t.Cleanup(unblock)
	client := s3.New(s3.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true, RetryMaxAttempts: 1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		Credentials:                credentials.NewStaticCredentialsProvider(customerKey, "customer-secret", ""),
	})
	create := &s3.CreateMultipartUploadInput{Bucket: aws.String("assets"), Key: aws.String(key)}
	if copyPart {
		create.ChecksumAlgorithm = types.ChecksumAlgorithmSha256
		create.ChecksumType = types.ChecksumTypeComposite
	}
	created, err := client.CreateMultipartUpload(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	write := func() error {
		if copyPart {
			_, err := client.UploadPartCopy(ctx, &s3.UploadPartCopyInput{
				Bucket: aws.String("assets"), Key: aws.String(key), UploadId: created.UploadId, PartNumber: aws.Int32(1),
				CopySource: aws.String(sourceSelector + "/" + sourceKey), CopySourceRange: aws.String("bytes=1-3"),
				CopySourceIfUnmodifiedSince: aws.Time(time.Now().UTC().Add(time.Hour).Truncate(time.Second)),
			})
			return err
		}
		_, err := client.UploadPart(ctx, &s3.UploadPartInput{
			Bucket: aws.String("assets"), Key: aws.String(key), UploadId: created.UploadId,
			PartNumber: aws.Int32(1), Body: bytes.NewReader([]byte("identical bytes")),
		})
		return err
	}
	if scenario == "identical older part" {
		if err := write(); err != nil {
			t.Fatal("could not seed older identical part", err)
		}
	}
	if scenario == "copy overwritten source" {
		err := write()
		var response interface{ HTTPStatusCode() int }
		if !errors.As(err, &response) || response.HTTPStatusCode() != http.StatusPreconditionFailed || writes.Load() != 1 {
			t.Fatal("same-ETag replacement did not reject the copy", writes.Load(), err)
		}
		items, err := client.ListParts(ctx, &s3.ListPartsInput{Bucket: aws.String("assets"), Key: aws.String(key), UploadId: created.UploadId})
		if err != nil || len(items.Parts) != 0 {
			t.Fatal("copy published a part after its source was replaced", items, err)
		}
		fence, err := store.AcquireObjectBucketWriteFence(ctx, bucket, uuid.NewString())
		if err != nil || fence.Requests != 1 {
			t.Fatal("definite copy rejection left the part fence active", fence, err)
		}
		return
	}
	reply := make(chan error, 1)
	go func() { reply <- write() }()
	if lateAck {
		select {
		case <-committed:
		case err := <-reply:
			t.Fatal("part did not reach the node", err)
		case <-time.After(10 * time.Second):
			t.Fatal("part commit did not arrive")
		}
	} else if err := <-reply; err == nil {
		t.Fatal("expected the proxy to lose the acknowledgement")
	}
	if cross {
		if err := copyGrants.DeleteObjectS3CopySource(ctx, bucket.AccountID, bucket.ID, credentialID.String(), sourceSelector); err != nil {
			t.Fatal(err)
		}
		if err := node.Delete(sourcePhysical, sourceKey); err != nil {
			t.Fatal(err)
		}
		if err := node.DeleteBucket(sourcePhysical); err != nil {
			t.Fatal(err)
		}
		if err := node.CreateBucket(sourcePhysical); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.BeginObjectBucketMutation(ctx, bucket, state.ObjectBucketMutationRequest); err != nil {
		t.Fatal(err)
	}
	fence, err := store.AcquireObjectBucketWriteFence(ctx, bucket, uuid.NewString())
	if err != nil || fence.Requests != 3 {
		t.Fatal("expected parent, part and unrelated receipts", fence, err)
	}
	// This worker has no access to the original request or its in-memory result.
	host := &storageControlHost{store: base, registry: registry, enabled: true}
	for checked := int32(0); checked <= invalidProofs; checked++ {
		worker := Service{Host: host}
		if _, err := worker.reconcileMultipartPartWrites(ctx, "", nil); err != nil {
			t.Fatal(err)
		}
		if checked < invalidProofs {
			fence, err = store.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
			if err != nil || fence.Requests != 3 || lookups.Load() != checked+1 {
				t.Fatal("mismatched copy proof released the part writer", fence, lookups.Load(), err)
			}
		}
	}
	wantLookups := invalidProofs + 1
	wantReceipts, wantWrites := int64(2), int32(1)
	if scenario == "identical older part" {
		wantReceipts, wantWrites = 3, 2
	}
	fence, err = store.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
	if err != nil || fence.Requests != wantReceipts || fence.Multipart != 1 || lookups.Load() != wantLookups || writes.Load() != wantWrites {
		t.Fatal("part recovery changed the wrong receipt or repeated a write", fence, lookups.Load(), writes.Load(), err)
	}
	if lateAck {
		unblock()
		if err := <-reply; err != nil {
			t.Fatal("a recovered part's late successful acknowledgement failed", err)
		}
	}
	if scenario == "identical older part" {
		return
	}
	items, err := client.ListParts(ctx, &s3.ListPartsInput{Bucket: aws.String("assets"), Key: aws.String(key), UploadId: created.UploadId})
	if err != nil || len(items.Parts) != 1 {
		t.Fatal("customer could not list the recovered part", items, err)
	}
	part := types.CompletedPart{PartNumber: aws.Int32(1), ETag: items.Parts[0].ETag}
	if copyPart {
		part.ChecksumSHA256 = items.Parts[0].ChecksumSHA256
		if aws.ToString(part.ChecksumSHA256) != "7/H3yDvY9pGFcaddbhkFzJfCRsXUz18W767rmgFB7bs=" {
			t.Fatal("copied range checksum does not match BCD", aws.ToString(part.ChecksumSHA256))
		}
	}
	if _, err := client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String("assets"), Key: aws.String(key), UploadId: created.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{part}},
	}); err != nil {
		t.Fatal("customer could not complete the recovered upload", err)
	}
	if copyPart {
		_, file, err := node.Get(physical, key)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		got, err := io.ReadAll(file)
		if err != nil || string(got) != "BCD" {
			t.Fatal("completed copy contains the wrong bytes", string(got), err)
		}
	}
	fence, err = store.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
	if err != nil || fence.Requests != 1 || fence.Multipart != 0 || writes.Load() != 1 {
		t.Fatal("completion changed unrelated custody or resent the part", fence, writes.Load(), err)
	}
}

func seedOwnedPartRecoveryBucket(t *testing.T, store ownedPartRecoveryStore, endpoint, physical string) (*objectstorage.Registry, state.ObjectBucket, api.ObjectStoragePolicy) {
	t.Helper()
	ctx := t.Context()
	policy := api.ObjectStoragePolicy{
		MaxAccountBytes: 1000, MaxBucketBytes: 1000, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 100,
		MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 3600,
	}
	registry := receiptRecoveryRegistry(t, policy, receiptRecoveryBackend(endpoint, false))
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "part-recovery", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	bucket, err := store.ReserveObjectBucket(ctx, state.ObjectBucket{
		ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Name: "assets", Scope: "default",
		PhysicalName: physical, Region: backend.Region, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint,
	}, api.DefaultObjectBucketsPerApp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimObjectBucket(ctx, account.ID, app.ID, bucket.ID, "create", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishObjectBucket(ctx, bucket.ID, "create", "ready"); err != nil {
		t.Fatal(err)
	}
	bucket.State = "ready"
	if err := store.ClaimObjectInventory(ctx, bucket.ID, "initial"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishObjectInventory(ctx, bucket.ID, "initial", 0, 0); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.RecordObjectUsageReport(ctx, api.ObjectStorageUsageReport{
		AccountID: account.ID, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint,
		Source: "provider", PeriodStart: state.ObjectStoragePeriod(now), ObservedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return registry, bucket, policy
}
