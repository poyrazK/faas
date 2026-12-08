package object

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type ownedCopyDispatchFixture struct {
	MemStore       *state.MemStore
	beforeDispatch func(context.Context) error
}

func (s *ownedCopyDispatchFixture) DispatchTrackedObjectUpload(ctx context.Context, account, bucket, id string) (state.ObjectUploadCompletion, error) {
	if err := s.beforeDispatch(ctx); err != nil {
		return state.ObjectUploadCompletion{}, err
	}
	return s.MemStore.DispatchTrackedObjectUpload(ctx, account, bucket, id)
}

func TestOwnedCopyObjectGatewayRecovery(t *testing.T) {
	t.Run("same bucket", func(t *testing.T) { testOwnedCopyObjectGatewayRecovery(t, false) })
	t.Run("granted cross bucket", func(t *testing.T) { testOwnedCopyObjectGatewayRecovery(t, true) })
}

func testOwnedCopyObjectGatewayRecovery(t *testing.T, cross bool) {
	t.Helper()
	ctx := t.Context()
	const physical, sourceKey, sourceBytes = "physical", "folder/a file+ç.txt", "original bytes"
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
		sourcePhysical = "physical-source"
		if err := node.CreateBucket(sourcePhysical); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256([]byte(sourceBytes))
	checksum := base64.StdEncoding.EncodeToString(sum[:])
	oldReceipt := objectstorage.NewWriteReceiptID()
	source, err := node.Put(ctx, sourcePhysical, sourceKey, strings.NewReader(sourceBytes), int64(len(sourceBytes)), objectnode.PutOptions{
		Receipt: oldReceipt, ChecksumAlgorithm: "SHA256", Checksum: checksum,
		Headers: http.Header{"Content-Type": {"text/plain"}, "Cache-Control": {"max-age=60"}, "X-Amz-Meta-Owner": {"source"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
		Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var sourceGeneration, destinationGeneration string
	if cross {
		_, file, placement, _, err := node.OpenCopySourceForDestination(sourcePhysical, sourceKey, physical)
		if err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
		sourceGeneration, destinationGeneration = placement.BucketGeneration, placement.DestinationGeneration
	}
	var attempts, proofs, snapshots atomic.Int32
	var lostReceipt atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(objectrecovery.CopySourceIDHeader) == objectrecovery.CopySourceIDSnapshot {
			snapshots.Add(1)
		}
		if r.Header.Get(objectstorage.OwnedNodeReceiptHeader) != "" {
			proofs.Add(1)
		}
		if r.Header.Get("X-Amz-Copy-Source") == "" {
			native.ServeHTTP(w, r)
			return
		}
		attempts.Add(1)
		if r.Header.Get(objectrecovery.CopySourceIDHeader) != source.ID {
			t.Error("managed CopyObject did not pin the native source")
		}
		if cross && (r.Header.Get(objectrecovery.CopySourceBucketGenerationHeader) != sourceGeneration ||
			r.Header.Get(objectrecovery.CopyDestinationBucketGenerationHeader) != destinationGeneration) {
			t.Error("granted copy reached the node without both bucket generation pins")
		}
		switch r.URL.Path {
		case "/physical/lost":
			lostReceipt.Store(r.Header.Get(objectnode.ReceiptMetadataHeader))
			reply := httptest.NewRecorder()
			native.ServeHTTP(reply, r)
			if reply.Code != http.StatusOK {
				t.Errorf("native copy returned %d: %s", reply.Code, reply.Body)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/physical/raced":
			changed, err := node.Put(r.Context(), sourcePhysical, sourceKey, strings.NewReader(sourceBytes), int64(len(sourceBytes)), objectnode.PutOptions{})
			if err != nil || changed.ETag != source.ETag || changed.ID == source.ID {
				t.Error("source replacement fixture did not preserve the ETag", changed, err)
			}
			native.ServeHTTP(w, r)
		default:
			native.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	store, registry, bucket, subject := receiptRecoveryFixture(t, upstream.URL)
	sourceSelector := "assets"
	var grant state.ObjectS3CopySource
	var revokeAtDispatch atomic.Bool
	grantSource := func() {
		t.Helper()
		var err error
		grant, err = store.SetObjectS3CopySource(ctx, bucket.AccountID, bucket.ID, subject, sourceSelector, "folder/")
		if err != nil {
			t.Fatal(err)
		}
	}
	if cross {
		backend, err := registry.Resolve(bucket.BackendID, bucket.BackendFingerprint)
		if err != nil {
			t.Fatal(err)
		}
		app, err := store.CreateApp(ctx, state.App{AccountID: bucket.AccountID, Slug: "copy-source", Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		sourceBucket := receiptRecoveryBucket(t, store, backend, bucket.AccountID, app.ID, "source", sourcePhysical)
		sourceSelector = sourceBucket.ID
	}
	dispatch := statetest.NewMem(&ownedCopyDispatchFixture{MemStore: store, beforeDispatch: func(ctx context.Context) error {
		if revokeAtDispatch.Swap(false) {
			return store.DeleteObjectS3CopySource(ctx, bucket.AccountID, bucket.ID, subject, sourceSelector)
		}
		return nil
	}})
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	store.SetClockForTest(func() time.Time { return time.Unix(0, clock.Load()).UTC() })
	newClient := func() (*s3.Client, *httptest.Server) {
		server := httptest.NewUnstartedServer(nil)
		gateway, err := s3gateway.New(s3gateway.Config{
			Registry: registry, Store: dispatch, RequestMetrics: store, Host: server.Listener.Addr().String(), Region: "us-east-1",
			SpoolDir: t.TempDir(), MinSpoolFreeBytes: 1, OpenSecret: func([]byte) (string, error) { return "customer-secret", nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		server.Config.Handler = gateway
		server.Start()
		t.Cleanup(server.Close)
		return s3.New(s3.Options{
			Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true, RetryMaxAttempts: 1,
			Credentials: credentials.NewStaticCredentialsProvider("GREGreceiptcustomer", "customer-secret", ""),
		}), server
	}
	client, gateway := newClient()
	input := &s3.CopyObjectInput{Bucket: aws.String("assets"), Key: aws.String("copied"), CopySource: aws.String(url.PathEscape(sourceSelector + "/" + sourceKey))}
	input.CopySourceIfUnmodifiedSince = aws.Time(time.Now().UTC().Add(time.Hour).Truncate(time.Second))
	if cross {
		denied := *input
		denied.Key = aws.String("denied")
		if _, err := client.CopyObject(ctx, &denied); err == nil || attempts.Load() != 0 || snapshots.Load() != 0 {
			t.Fatal("cross-bucket copy without a grant reached the node", err, attempts.Load(), snapshots.Load())
		}
		grantSource()
		denied.CopySource = aws.String(sourceSelector + "/outside-prefix")
		if _, err := client.CopyObject(ctx, &denied); err == nil || attempts.Load() != 0 || snapshots.Load() != 0 {
			t.Fatal("copy outside the source prefix reached the node", err, attempts.Load(), snapshots.Load())
		}
		denied.CopySource = input.CopySource
		revokeAtDispatch.Store(true)
		if _, err := client.CopyObject(ctx, &denied); err == nil || revokeAtDispatch.Load() || attempts.Load() != 0 || snapshots.Load() != 1 {
			t.Fatal("copy revoked after its snapshot reached native publication", err, attempts.Load(), snapshots.Load())
		}
		grantSource()
		// Equal keys in different buckets are a copy between objects.
		input.Key = aws.String(sourceKey)
	}
	response, err := client.CopyObject(ctx, input)
	if err != nil || response.CopyObjectResult == nil || aws.ToString(response.CopyObjectResult.ETag) != source.ETag || aws.ToString(response.CopyObjectResult.ChecksumSHA256) != checksum {
		t.Fatal("copy did not return the original ETag and checksum", response, err)
	}
	copied, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: input.Bucket, Key: input.Key})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(copied.Body)
	_ = copied.Body.Close()
	if err != nil || string(body) != sourceBytes || copied.Metadata["owner"] != "source" || len(copied.Metadata) != 1 || aws.ToString(copied.CacheControl) != "max-age=60" {
		t.Fatal("copy did not preserve bytes and customer metadata", string(body), copied.Metadata, copied.CacheControl, err)
	}

	replaced := *input
	replaced.Key = aws.String("replaced")
	replaced.MetadataDirective = types.MetadataDirectiveReplace
	replaced.Metadata = map[string]string{"label": "replacement"}
	replaced.ContentType = aws.String("application/json")
	if _, err := client.CopyObject(ctx, &replaced); err != nil {
		t.Fatal(err)
	}
	head, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: replaced.Bucket, Key: replaced.Key})
	if err != nil || head.Metadata["label"] != "replacement" || len(head.Metadata) != 1 || aws.ToString(head.ContentType) != "application/json" || head.CacheControl != nil {
		t.Fatal("metadata replacement retained old headers", head, err)
	}

	lost := *input
	lost.Key = aws.String("lost")
	if _, err := client.CopyObject(ctx, &lost); err == nil {
		t.Fatal("lost response was unexpectedly acknowledged")
	}
	receiptID, _ := lostReceipt.Load().(string)
	pending, err := store.GetObjectUploadReceipt(ctx, bucket.AccountID, bucket.AppID, "", subject, receiptID)
	if err != nil || pending.Origin != "gateway_copy" || pending.Status != "pending" || pending.WritePhase != state.ObjectUploadDispatched {
		t.Fatal("uncertain copy did not retain its write receipt", pending, err)
	}
	if cross {
		if pending.SourceBucketID != sourceSelector || pending.SourceCopyGrantID != grant.ID {
			t.Fatal("cross-bucket receipt lost its source authority", pending)
		}
		if err := store.DeleteObjectS3CopySource(ctx, bucket.AccountID, bucket.ID, subject, sourceSelector); err != nil {
			t.Fatal(err)
		}
	}
	nativeReceipt, err := node.Receipt(physical, "lost", receiptID)
	if err != nil || nativeReceipt.Object.ETag != source.ETag {
		t.Fatal("native copy failed to bind the new receipt", nativeReceipt, err)
	}
	if _, err := node.Put(ctx, physical, "lost", strings.NewReader("later"), 5, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	gateway.Close()
	client, _ = newClient()
	clock.Add(int64(time.Hour))
	restarted := Service{Host: receiptRecoveryHost{store: store, registry: registry}}
	if err := restarted.ReconcileObjectUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	settled, err := store.GetObjectUploadReceipt(ctx, bucket.AccountID, bucket.AppID, "", subject, receiptID)
	if err != nil || settled.Status != "completed" || settled.WritePhase != state.ObjectUploadSettled || settled.ETag != source.ETag || attempts.Load() != 3 || proofs.Load() != 1 {
		t.Fatal("copy did not recover once from its exact receipt", settled, attempts.Load(), proofs.Load(), err)
	}
	current, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: lost.Bucket, Key: lost.Key})
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(current.Body)
	_ = current.Body.Close()
	if err != nil || string(body) != "later" {
		t.Fatal("recovery changed the newer object", string(body), err)
	}

	if cross {
		grantSource()
	}
	raced := *input
	raced.Key = aws.String("raced")
	_, err = client.CopyObject(ctx, &raced)
	var failure interface{ HTTPStatusCode() int }
	if !errors.As(err, &failure) || failure.HTTPStatusCode() != http.StatusPreconditionFailed {
		t.Fatal("source changed to a new ID with the same ETag", err)
	}
	if _, file, err := node.Get(physical, "raced"); !errors.Is(err, objectnode.ErrNoObject) {
		if file != nil {
			_ = file.Close()
		}
		t.Fatal("copy published after its source was replaced", err)
	}
}
