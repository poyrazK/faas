package object

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

type initiationRecoveryHost struct{ multipartRecoveryHost }

func (initiationRecoveryHost) S3RuntimeEnabled() bool { return true }

func TestOwnedMultipartInitiationRecoveryAfterLostResponse(t *testing.T) {
	for _, scenario := range []string{"active", "expired", "replaced bucket"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			const physical, key = "physical", "exact/object/key"
			node, err := objectnode.Open(filepath.Join(t.TempDir(), "node"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = node.Close() })
			if err := node.CreateBucket(physical); err != nil {
				t.Fatal(err)
			}
			native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
				Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			var creates, probes atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get(objectrecovery.Query) == objectrecovery.ProveMultipartInitiation {
					probes.Add(1)
				}
				if r.Method != http.MethodPost || !r.URL.Query().Has("uploads") || creates.Add(1) != 1 {
					native.ServeHTTP(w, r)
					return
				}
				response := httptest.NewRecorder()
				native.ServeHTTP(response, r)
				if response.Code != http.StatusOK {
					t.Errorf("native initiation returned %d: %s", response.Code, response.Body)
				}
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
			}))
			t.Cleanup(upstream.Close)
			store, registry, bucket, _ := receiptRecoverySettlementFixture(t, upstream.URL, false)
			var clock atomic.Int64
			clock.Store(time.Now().UnixNano())
			store.SetClockForTest(func() time.Time { return time.Unix(0, clock.Load()) })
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
			client := s3.New(s3.Options{
				Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true, RetryMaxAttempts: 1,
				Credentials: credentials.NewStaticCredentialsProvider("GREGreceiptcustomer", "customer-secret", ""),
			})
			if _, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String("assets"), Key: aws.String(key)}); err == nil {
				t.Fatal("expected the gateway to report its lost provider response")
			}
			uploads, _, err := node.ListMultipart(ctx, physical, objectnode.MultipartListRequest{Limit: 10})
			if err != nil || len(uploads) != 1 {
				t.Fatal("expected one committed native upload", uploads, err)
			}
			original := uploads[0]
			if scenario != "active" {
				if n, err := node.ExpireMultipart(ctx, original.ExpiresAt.Add(time.Second)); err != nil || n != 1 {
					t.Fatal("expire native upload", n, err)
				}
			}
			if scenario == "replaced bucket" {
				if err := node.DeleteBucket(physical); err != nil {
					t.Fatal(err)
				}
				if err := node.CreateBucket(physical); err != nil {
					t.Fatal(err)
				}
			}
			fence, err := store.AcquireObjectBucketWriteFence(ctx, bucket, uuid.NewString())
			if err != nil {
				t.Fatal(err)
			}
			now := time.Unix(0, clock.Add(int64(state.ObjectMultipartLeaseDuration+time.Minute)))
			worker := Service{Host: initiationRecoveryHost{multipartRecoveryHost{receiptRecoveryHost{store: store, registry: registry}}}}
			if err := worker.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
				t.Fatal(err)
			}
			u, err := store.GetObjectMultipartUpload(ctx, bucket.AccountID, bucket.AppID, bucket.ID, original.ReceiptID)
			if err != nil || creates.Load() != 1 || probes.Load() != 1 {
				t.Fatal("expected one create and one proof lookup", creates.Load(), probes.Load(), u.State, err)
			}
			wantReceipts := int64(1)
			switch scenario {
			case "replaced bucket":
				if u.State != state.ObjectMultipartInitiating || u.ProviderUploadID != "" {
					t.Fatal("proof from a previous bucket generation was accepted", u)
				}
			case "active", "expired":
				if u.State != state.ObjectMultipartActive || u.ProviderUploadID != original.ID || u.ExpiresAt.After(now) != (scenario == "active") {
					t.Fatal("recovered activation or deadline was incorrect", u)
				}
				if scenario == "active" {
					if _, err := client.ListParts(ctx, &s3.ListPartsInput{
						Bucket: aws.String("assets"), Key: aws.String(key), UploadId: aws.String(u.ID),
					}); err != nil {
						t.Fatal("customer could not use the recovered upload", err)
					}
				} else {
					if err := worker.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
						t.Fatal(err)
					}
					u, err = store.GetObjectMultipartUpload(ctx, bucket.AccountID, bucket.AppID, bucket.ID, u.ID)
					if err != nil || u.State != state.ObjectMultipartAborted {
						t.Fatal("expired upload did not settle through cleanup", u, err)
					}
					wantReceipts = 0
				}
			}
			fence, err = store.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
			if err != nil || fence.Requests != wantReceipts || fence.Multipart != wantReceipts {
				t.Fatal("unexpected write fence after recovery", fence, err)
			}
		})
	}
}

func TestOwnedMultipartInitiationCancellation(t *testing.T) {
	for _, scenario := range []string{"cancellation wins with lost reply", "create wins between probe and cancellation"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			const physical, key = "physical", "expired/key"
			node, err := objectnode.Open(filepath.Join(t.TempDir(), "node"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = node.Close() })
			if err := node.CreateBucket(physical); err != nil {
				t.Fatal(err)
			}
			native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
				Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			var creates, cancellations atomic.Int32
			var delayed atomic.Pointer[http.Request]
			createWins := scenario == "create wins between probe and cancellation"
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Query().Has("uploads") {
					creates.Add(1)
					request := r.Clone(ctx)
					request.Body = http.NoBody
					delayed.Store(request)
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if r.URL.Query().Get(objectrecovery.Query) == objectrecovery.CancelMultipartInitiation && cancellations.Add(1) == 1 {
					if createWins {
						record := httptest.NewRecorder()
						native.ServeHTTP(record, delayed.Load())
						if record.Code != http.StatusOK {
							t.Errorf("delayed create returned %d: %s", record.Code, record.Body)
						}
					} else {
						record := httptest.NewRecorder()
						native.ServeHTTP(record, r)
						if record.Code != http.StatusOK {
							t.Errorf("cancellation returned %d: %s", record.Code, record.Body)
						}
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
				}
				native.ServeHTTP(w, r)
			}))
			t.Cleanup(upstream.Close)
			store, registry, bucket, _ := receiptRecoverySettlementFixture(t, upstream.URL, false)
			receiptID := objectrecovery.NewID()
			issued, _ := objectrecovery.IssuedAt(receiptID)
			deadline := issued.Add(time.Microsecond)
			var clock atomic.Int64
			clock.Store(deadline.Add(-time.Minute).UnixNano())
			store.SetClockForTest(func() time.Time { return time.Unix(0, clock.Load()) })
			u, err := store.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
				ID: receiptID, AccountID: bucket.AccountID, AppID: bucket.AppID, BucketID: bucket.ID, Key: key, ExpiresAt: deadline,
			}, 10)
			if err != nil {
				t.Fatal(err)
			}
			u, err = store.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, "original", state.ObjectMultipartInitiating, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			host := initiationRecoveryHost{multipartRecoveryHost{receiptRecoveryHost{store: store, registry: registry}}}
			first := Service{Host: host}
			if err := first.ExecuteObjectMultipartOperation(ctx, store, bucket, u); !errors.Is(err, objectstorage.ErrUnavailable) || delayed.Load() == nil {
				t.Fatal("expected an uncertain dispatch before the node saw create", err)
			}
			fence, err := store.AcquireObjectBucketWriteFence(ctx, bucket, uuid.NewString())
			if err != nil {
				t.Fatal(err)
			}
			assertFence := func(want int64) {
				t.Helper()
				current, err := store.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
				if err != nil || current.Requests != want || current.Multipart != want {
					t.Fatal("wrong fence state", current, err)
				}
			}
			readUpload := func(wantState, wantID string) {
				t.Helper()
				got, err := store.GetObjectMultipartUpload(ctx, bucket.AccountID, bucket.AppID, bucket.ID, receiptID)
				if err != nil || got.State != wantState || got.ProviderUploadID != wantID {
					t.Fatal("unexpected journal state", got, err)
				}
			}
			nativeID := objectmultipart.NativeUploadID(receiptID)
			clock.Add(int64(2 * time.Hour))
			restarted := Service{Host: host}
			if err := restarted.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
				t.Fatal(err)
			}
			assertFence(1)
			if !createWins {
				readUpload(state.ObjectMultipartInitiating, "")
				late := httptest.NewRecorder()
				native.ServeHTTP(late, delayed.Load())
				if late.Code < 400 {
					t.Fatal("late create crossed the durable cancellation", late.Code, late.Body.String())
				}
				clock.Add(int64(2 * time.Hour))
				if err := restarted.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
					t.Fatal(err)
				}
				assertFence(1)
			}
			readUpload(state.ObjectMultipartActive, nativeID)
			items, _, err := node.ListMultipart(ctx, physical, objectnode.MultipartListRequest{Limit: 10})
			if err != nil || (createWins && (len(items) != 1 || items[0].ID != nativeID)) || (!createWins && len(items) != 0) {
				t.Fatal("wrong live uploads after the race", items, err)
			}
			if err := restarted.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
				t.Fatal(err)
			}
			readUpload(state.ObjectMultipartAborted, nativeID)
			assertFence(0)
			items, _, err = node.ListMultipart(ctx, physical, objectnode.MultipartListRequest{Limit: 10})
			wantCancellations := int32(1)
			if !createWins {
				wantCancellations = 2
			}
			if err != nil || len(items) != 0 || creates.Load() != 1 || cancellations.Load() != wantCancellations {
				t.Fatal("recovery left a live upload or retried creation", items, creates.Load(), cancellations.Load(), err)
			}
		})
	}
}
