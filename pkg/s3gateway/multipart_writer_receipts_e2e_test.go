// adr: 590
package s3gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type observingPartCopyJournal struct {
	state.ObjectMultipartUploadStore
	state.ObjectMultipartTransferStore
	state.ObjectMultipartPartMutationStore
	state.ObjectMultipartPartCopyMutationStore
	dispatched chan state.ObjectBucketMutation
}

func (s *observingPartCopyJournal) DispatchObjectMultipartPartCopyMutation(ctx context.Context, b state.ObjectBucket, id string, part int32, token string, i state.ObjectMultipartPartCopyIntent) (state.ObjectBucketMutation, error) {
	r, err := s.ObjectMultipartPartCopyMutationStore.DispatchObjectMultipartPartCopyMutation(ctx, b, id, part, token, i)
	if err == nil {
		s.dispatched <- r
	}
	return r, err
}

type observingPartPutJournal struct {
	state.ObjectMultipartUploadStore
	state.ObjectMultipartTransferStore
	state.ObjectMultipartPartMutationStore
	state.ObjectMultipartPartPutMutationStore
	dispatched chan state.ObjectBucketMutation
}

func (s *observingPartPutJournal) DispatchObjectMultipartPartPutMutation(ctx context.Context, b state.ObjectBucket, id string, part int32, token string, i state.ObjectMultipartPartPutIntent) (state.ObjectBucketMutation, error) {
	r, err := s.ObjectMultipartPartPutMutationStore.DispatchObjectMultipartPartPutMutation(ctx, b, id, part, token, i)
	if err == nil {
		saved, readErr := s.ReadObjectMultipartPartPutIntent(ctx, r)
		if readErr != nil || saved.BodySHA256 != "" || saved.ExpectedSize != 3 {
			return r, state.ErrConflict
		}
		s.dispatched <- r
	}
	return r, err
}

func TestMultipartIndependentWriterReceiptsMem(t *testing.T) {
	multipartIndependentWriterReceipts(t, func(t *testing.T) multipartCopyIntegrationStore { return state.NewMemStore() })
}

func TestOwnedMultipartPartClosureSettlesExactWriter(t *testing.T) {
	for _, tc := range []struct {
		name      string
		confirmed bool
	}{{name: "confirmed attempt", confirmed: true}, {name: "different attempt"}} {
		t.Run(tc.name, func(t *testing.T) {
			st := state.NewMemStore()
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Query().Has("uploads") {
					_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>native-part</UploadId></InitiateMultipartUploadResult>`)
					return
				}
				attempt := r.Header.Get(objectrecovery.MultipartPartAttemptHeader)
				if r.Method != http.MethodPut || !objectrecovery.ValidPartAttempt(attempt) {
					t.Error("invalid part request", r.Method, attempt)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				if !tc.confirmed {
					attempt = uuid.NewString()
				}
				w.Header().Set(objectrecovery.RejectedMultipartPartAttemptHeader, attempt)
				writeS3Error(w, http.StatusConflict, objectrecovery.MultipartPartWritesClosedCode, objectrecovery.MultipartPartWritesClosedMessage, r.URL.Path, "node")
			})
			f := newMultipartCopyIntegrationWithProvider(t, st, origin)
			id := f.initiate(t, "destination")
			upload, err := st.GetObjectMultipartUpload(t.Context(), f.bucket.AccountID, f.bucket.AppID, f.bucket.ID, id)
			if err != nil {
				t.Fatal(err)
			}
			provider, err := objectstorage.NewS3(objectstorage.BackendConfig{
				Endpoint: f.nativeEndpoint, S3Region: "us-east-1", PathStyle: true, OwnedNodeReceipts: true, AccessKeyEnv: "KEY", SecretKeyEnv: "SECRET",
			}, func(string) string { return "local-provider-test-credential" })
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPut, "/assets/destination", strings.NewReader("abc")).WithContext(t.Context())
			integrity, err := newRequestIntegrityReader(r.Body, r.ContentLength, "UNSIGNED-PAYLOAD", r.Header)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			f.handler.forwardMultipartPart(w, r, requestContext{bucket: f.bucket, provider: provider}, upload, 1, integrity, st)
			code := "ConditionalRequestConflict"
			if tc.confirmed {
				code = objectrecovery.MultipartPartWritesClosedCode
			}
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "<Code>"+code+"</Code>") ||
				w.Header().Get(objectrecovery.RejectedMultipartPartAttemptHeader) != "" {
				t.Fatalf("unexpected public rejection: %d %s", w.Code, w.Body.String())
			}
			pending, err := st.ListObjectMultipartPartRecovery(t.Context(), "", 10)
			if err != nil || (len(pending) == 0) != tc.confirmed {
				t.Fatalf("writer settlement did not match the provider proof: %d pending, %v", len(pending), err)
			}
		})
	}
}

func TestMultipartIndependentWriterReceiptsPG(t *testing.T) {
	multipartIndependentWriterReceipts(t, func(t *testing.T) multipartCopyIntegrationStore {
		st, _ := multipartCopyPGStore(t)
		return st
	})
}

func multipartIndependentWriterReceipts(t *testing.T, newStore func(*testing.T) multipartCopyIntegrationStore) {
	for _, copyPart := range []bool{false, true} {
		kind := "put"
		if copyPart {
			kind = "copy"
		}
		for _, outcome := range []string{"validated", "missing-etag", "invalid-etag", "duplicate-etag", "async", "lost-reply", "rejected"} {
			if !copyPart && outcome == "rejected" || copyPart && outcome == "duplicate-etag" {
				continue // HTTP status alone is not qualified negative proof.
			}
			t.Run(kind+"/"+outcome, func(t *testing.T) {
				st := newStore(t)
				fences := st.(state.ObjectBucketWriteFenceStore)
				var f *multipartCopyIntegration
				var writes atomic.Int32
				holds := make(chan state.ObjectBucketWriteFence, 1)
				copyReceipts := make(chan state.ObjectBucketMutation, 1)
				putReceipts := make(chan state.ObjectBucketMutation, 1)
				putObserved := make(chan state.ObjectBucketMutation, 1)
				origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					q := r.URL.Query()
					w.Header().Set("Content-Type", "application/xml")
					switch {
					case r.Method == http.MethodPost && q.Has("uploads"):
						_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>native-part</UploadId></InitiateMultipartUploadResult>`)
					case r.Method == http.MethodHead:
						w.Header().Set("Content-Length", strconv.FormatInt(api.MinMultipartPartBytes+10, 10))
						w.Header().Set("ETag", `"source"`)
					case r.Method == http.MethodPut && q.Get("uploadId") == "native-part":
						writes.Add(1)
						var putReceipt state.ObjectBucketMutation
						if !copyPart {
							select {
							case putReceipt = <-putReceipts:
							default:
								t.Error("PUT intent missing before IO")
								w.WriteHeader(500)
								return
							}
						}

						if copyPart {
							select {
							case receipt := <-copyReceipts:
								intent, err := st.(state.ObjectMultipartPartCopyMutationStore).ReadObjectMultipartPartCopyIntent(r.Context(), receipt)
								if err != nil || intent.SourceKey != "source" || intent.SourceETag != `"source"` || intent.SourcePhysicalName != f.bucket.PhysicalName || intent.SourceSize != api.MinMultipartPartBytes+10 || intent.ExpectedSize != 4 || !intent.HasRange || intent.RangeFirst != 1 || intent.RangeLast != 4 || intent.ProviderUploadID != "native-part" || intent.DestinationKey != "destination" {
									t.Error("copy reached IO without exact durable intent", intent, err)
									w.WriteHeader(500)
									return
								}
							default:
								t.Error("copy dispatch intent missing before IO")
								w.WriteHeader(500)
								return
							}
						}

						// The hold races the dispatched writer. Its receipt must
						// already exist before the provider receives any write.
						hold, err := fences.AcquireObjectBucketWriteFence(r.Context(), f.bucket, uuid.NewString())
						if err != nil || hold.Requests != 3 || hold.Multipart != 1 {
							t.Error("provider write escaped custody", hold, err)
							w.WriteHeader(500)
							return
						}
						holds <- hold
						_, _ = io.Copy(io.Discard, r.Body)
						if !copyPart {
							value, err := st.(state.ObjectMultipartPartPutMutationStore).ReadObjectMultipartPartPutIntent(r.Context(), putReceipt)
							sum := sha256.Sum256([]byte("abc"))
							if err != nil || value.BodySHA256 != hex.EncodeToString(sum[:]) || value.ExpectedSize != 3 {
								t.Error("native body completed without durable identity", value, err)
								w.WriteHeader(500)
								return
							}
							putObserved <- putReceipt
						}

						if outcome == "lost-reply" {
							conn, _, err := w.(http.Hijacker).Hijack()
							if err != nil {
								t.Error(err)
								return
							}
							_ = conn.Close()
							return
						}
						if outcome == "rejected" {
							w.WriteHeader(412)
							_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code></Error>`)
							return
						}
						etag := `"part"`
						if outcome == "missing-etag" {
							etag = ""
						} else if outcome == "invalid-etag" {
							etag = strings.Repeat("x", api.MaxObjectWriteETagBytes+1)
						}
						if !copyPart {
							w.Header().Set("ETag", etag)
							if outcome == "duplicate-etag" {
								w.Header().Add("ETag", `"other"`)
							}
						}
						if outcome == "async" {
							w.WriteHeader(http.StatusAccepted)
						}
						if copyPart {
							_, _ = io.WriteString(w, `<CopyPartResult><ETag>`+etag+`</ETag></CopyPartResult>`)
						}
					default:
						t.Error("unexpected provider request", r.Method, r.URL.Path)
						w.WriteHeader(500)
					}
				})
				f = newMultipartCopyIntegrationWithProvider(t, st, origin)
				id := f.initiate(t, "destination")

				if !copyPart {
					f.handler.spoolAvailable = func() (uint64, error) { return 0, nil }
					f.handler.multipartStore = &observingPartPutJournal{ObjectMultipartUploadStore: st, ObjectMultipartTransferStore: st, ObjectMultipartPartMutationStore: st.(state.ObjectMultipartPartMutationStore), ObjectMultipartPartPutMutationStore: st.(state.ObjectMultipartPartPutMutationStore), dispatched: putReceipts}
				}
				if copyPart {
					f.handler.multipartStore = &observingPartCopyJournal{ObjectMultipartUploadStore: st, ObjectMultipartTransferStore: st, ObjectMultipartPartMutationStore: st.(state.ObjectMultipartPartMutationStore), ObjectMultipartPartCopyMutationStore: st.(state.ObjectMultipartPartCopyMutationStore), dispatched: copyReceipts}
				}

				if _, err := fences.BeginObjectBucketMutation(t.Context(), f.bucket, state.ObjectBucketMutationRequest); err != nil {
					t.Fatal(err)
				}
				var err error
				if copyPart {
					_, err = f.client.UploadPartCopy(t.Context(), &awss3.UploadPartCopyInput{Bucket: aws.String("assets"), Key: aws.String("destination"), UploadId: aws.String(id), PartNumber: aws.Int32(1), CopySource: aws.String("assets/source"), CopySourceRange: aws.String("bytes=1-4")})
				} else {
					_, err = f.client.UploadPart(t.Context(), &awss3.UploadPartInput{Bucket: aws.String("assets"), Key: aws.String("destination"), UploadId: aws.String(id), PartNumber: aws.Int32(1), ContentLength: aws.Int64(3), Body: bytes.NewReader([]byte("abc"))})
				}
				if (err == nil) != (outcome == "validated") {
					t.Fatal("unexpected acknowledgment", err)
				}

				if !copyPart {
					select {
					case receipt := <-putObserved:
						saved, err := st.(state.ObjectMultipartPartPutMutationStore).ReadObjectMultipartPartPutIntent(t.Context(), receipt)
						if err != nil || saved.BodySHA256 == "" {
							t.Fatal("acknowledgment lost durable identity", saved, err)
						}
					default:
						t.Fatal("no complete PUT body observation")
					}
				}
				var hold state.ObjectBucketWriteFence
				select {
				case hold = <-holds:
				default:
					t.Fatal("provider did not observe durable receipt")
				}
				expected := int64(3)
				if outcome == "validated" || outcome == "rejected" {
					expected = 2 // Parent and unrelated writer stay outstanding.
				}
				observed, err := fences.ReadObjectBucketWriteFence(t.Context(), f.bucket, hold.Token)
				if err != nil || observed.Requests != expected || observed.Multipart != 1 || writes.Load() != 1 {
					t.Fatal("independent writer drained without proof or erased another receipt", observed, err, writes.Load())
				}
				// A held retry may not admit another independent provider write.
				_, err = f.client.UploadPart(t.Context(), &awss3.UploadPartInput{Bucket: aws.String("assets"), Key: aws.String("destination"), UploadId: aws.String(id), PartNumber: aws.Int32(2), ContentLength: aws.Int64(3), Body: bytes.NewReader([]byte("abc"))})
				if err == nil || writes.Load() != 1 {
					t.Fatal("held retry dispatched a new part", err, writes.Load())
				}
			})
		}
	}
}

func TestMultipartPartEarlyProviderACKRetainsUnobservedWriter(t *testing.T) {
	st := state.NewMemStore()
	f := newMultipartCopyIntegration(t, st)
	id := f.initiate(t, "destination")
	receipts := make(chan state.ObjectBucketMutation, 1)
	f.handler.multipartStore = &observingPartPutJournal{ObjectMultipartUploadStore: st, ObjectMultipartTransferStore: st, ObjectMultipartPartMutationStore: st, ObjectMultipartPartPutMutationStore: st, dispatched: receipts}
	holds := make(chan state.ObjectBucketWriteFence, 1)
	f.handler.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hold, err := st.AcquireObjectBucketWriteFence(r.Context(), f.bucket, uuid.NewString())
		if err != nil {
			t.Error(err)
		}
		holds <- hold
		header := http.Header{}
		header.Set("ETag", `"part"`)
		// No body is read. Even syntactically valid ACK headers cannot establish
		// complete forwarding or release the original dispatch.
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}
	_, err := f.client.UploadPart(t.Context(), &awss3.UploadPartInput{Bucket: aws.String("assets"), Key: aws.String("destination"), UploadId: aws.String(id), PartNumber: aws.Int32(1), ContentLength: aws.Int64(3), Body: bytes.NewReader([]byte("abc"))})
	if err == nil {
		t.Fatal("early ACK settled writer")
	}
	var receipt state.ObjectBucketMutation
	select {
	case receipt = <-receipts:
	default:
		t.Fatal("no original dispatch")
	}
	var hold state.ObjectBucketWriteFence
	select {
	case hold = <-holds:
	default:
		t.Fatal("no capture custody")
	}
	saved, err := st.ReadObjectMultipartPartPutIntent(t.Context(), receipt)
	if err != nil || saved.BodySHA256 != "" {
		t.Fatal("unread body adopted identity", saved, err)
	}
	got, err := st.ReadObjectBucketWriteFence(t.Context(), f.bucket, hold.Token)
	if err != nil || got.Requests != 2 {
		t.Fatal("early ACK lost custody", got, err)
	}
}
