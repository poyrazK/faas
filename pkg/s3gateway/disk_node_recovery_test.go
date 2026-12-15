package s3gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func recoveryDiskFixture(t *testing.T) (*objectnode.Store, *DiskHandler) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "node")
	s, err := objectnode.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateBucket("test-bucket"); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err = objectnode.EnableReplication(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	s, err = objectnode.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err = s.EnableRecoveryRetention(); err != nil {
		t.Fatal(err)
	}
	h, err := NewDiskHandler(DiskConfig{Store: s, AccessKeyID: diskTestCredential, SecretAccessKey: diskTestCredential, Region: "us-east-1", MinFreeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	return s, h
}

func TestGatewaySettlementQueuesOnlyCommittedState(t *testing.T) {
	for _, mode := range []string{"committed", "lost acknowledgement", "settlement failure"} {
		t.Run(mode, func(t *testing.T) {
			var owner atomic.Pointer[gatewayReceiptStore]
			var attempts atomic.Int64
			h, st, s := gatewayAdmissionFixture(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Query().Has(objectrecovery.Query) {
						attempts.Add(1)
						store := owner.Load()
						var a objectrecovery.Settlement
						body, _ := io.ReadAll(r.Body)
						r.Body = io.NopCloser(bytes.NewReader(body))
						if json.Unmarshal(body, &a) != nil {
							t.Error("invalid settlement payload")
						}
						c, err := store.GetObjectUploadReceipt(r.Context(), store.bucket.AccountID, store.bucket.AppID, "", store.credential.ID, a.ID)
						if err != nil || c.Status != "completed" || c.WritePhase != state.ObjectUploadSettled {
							t.Error("acknowledgement preceded committed customer result", c, err)
						}
						if mode == "lost acknowledgement" {
							w.WriteHeader(503)
							return
						}
					}
					next.ServeHTTP(w, r)
				})
			}, true)
			owner.Store(st)
			st.finishLost = mode == "settlement failure"
			w := httptest.NewRecorder()
			h.ServeHTTP(w, admissionGatewayRequest(t, "PUT", "key", []byte("body")))
			if mode != "settlement failure" && w.Code != 200 || mode == "settlement failure" && w.Code < 500 {
				t.Fatal(mode, w.Code, w.Body.String())
			}
			proof, err := s.Receipt("physical", "key", w.Header().Get("X-Gregale-Upload-ID"))
			if err != nil || proof.SettledAt != nil || attempts.Load() != 0 {
				t.Fatal("acknowledgement ran during customer request", proof, err, attempts.Load())
			}
			jobs, err := st.ClaimObjectNodeSettlements(t.Context(), uuid.NewString(), api.ObjectNodeSettlementBatch)
			want := 1
			if mode == "settlement failure" {
				want = 0
			}
			if err != nil || len(jobs) != want {
				t.Fatal("terminal queue disagrees with owner", jobs, err)
			}
			if want == 0 {
				return
			}
			backend, err := h.registry.Default("us-east-1")
			if err != nil {
				t.Fatal(err)
			}
			job := jobs[0]
			err = backend.Provider.(*objectstorage.S3).AcknowledgeOwnedSettlement(t.Context(), job.Settlement)
			if mode == "lost acknowledgement" {
				if err == nil {
					t.Fatal("unavailable acknowledgement accepted")
				}
				if err = st.RetryObjectNodeSettlement(t.Context(), job.ID, job.LeaseToken, "unavailable", api.ObjectNodeSettlementRetryMin); err != nil {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if err = st.FinishObjectNodeSettlement(t.Context(), job.ID, job.LeaseToken); err != nil {
					t.Fatal(err)
				}
			}
			proof, err = s.Receipt("physical", "key", job.ID)
			if err != nil || (proof.SettledAt != nil) != (mode == "committed") || attempts.Load() != 1 {
				t.Fatal("wrong durable proof protection", proof, err, attempts.Load())
			}

		})
	}
}

func TestDiskRecoverySettlementRequiresExactSignedPayload(t *testing.T) {
	s, h := recoveryDiskFixture(t)
	id := objectrecovery.NewID()
	o, err := s.Put(t.Context(), "test-bucket", "key", strings.NewReader("body"), 4, objectnode.PutOptions{Receipt: id})
	if err != nil {
		t.Fatal(err)
	}
	a := objectrecovery.Settlement{ID: id, Bucket: "test-bucket", Key: "key", Kind: "put", Status: "committed", Size: 4, ETag: o.ETag}
	encoded, _ := json.Marshal(a)
	for _, mode := range []string{"unsigned", "tampered", "unsigned payload", "duplicate field", "unknown field", "trailing JSON", "crossed selector", "extra query", "object path", "wrong key"} {
		t.Run(mode, func(t *testing.T) {
			path, body := "/?gregale-recovery=settle", append([]byte(nil), encoded...)
			switch mode {
			case "duplicate field":
				body = bytes.Replace(body, []byte(`"kind":"put"`), []byte(`"kind":"put","kind":"put"`), 1)
			case "unknown field":
				body = append(body[:len(body)-1], []byte(`,"extra":true}`)...)
			case "trailing JSON":
				body = append(body, []byte(`{}`)...)
			case "extra query":
				path += "&uploads="
			case "object path":
				path = "/test-bucket/key?gregale-recovery=settle"
			case "wrong key":
				body = bytes.Replace(body, []byte(`"key":"key"`), []byte(`"key":"other"`), 1)
			}
			r := signedDurabilityRequest(t, t.Context(), http.MethodPost, path, body, http.Header{"Content-Type": {"application/json"}})
			switch mode {
			case "unsigned":
				r.Header.Del("Authorization")
			case "tampered":
				r.Body = io.NopCloser(bytes.NewReader(bytes.ReplaceAll(encoded, []byte(`"key":"key"`), []byte(`"key":"bad"`))))
			case "unsigned payload":
				r.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
			case "crossed selector":
				r.Header.Set(objectstorage.OwnedNodeReceiptHeader, id)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code < 400 {
				t.Fatal("invalid settlement accepted", mode, w.Code)
			}
			proof, err := s.Receipt("test-bucket", "key", id)
			if err != nil || proof.SettledAt != nil {
				t.Fatal("invalid request acknowledged proof", proof, err)
			}
		})
	}
	setDiskAdmissionPressure(t, s, true)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, t.Context(), http.MethodPost, "/?gregale-recovery=settle", encoded, http.Header{"Content-Type": {"application/json"}}))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("recovery acknowledgement blocked under write pressure", w.Code, w.Body.String())
	}
	proof, err := s.Receipt("test-bucket", "key", id)
	if err != nil || proof.SettledAt == nil {
		t.Fatal(proof, err)
	}
}

func TestDiskRecoveryInitiationProofRequiresReplicaConfirmation(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx := t.Context()
	confirmDiskReplica(t, follower, source)
	u, err := store.CreateMultipart("test-bucket", "key", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	head, err := store.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	request := objectrecovery.MultipartInitiation{ReceiptID: u.ReceiptID, Bucket: u.Bucket, Key: u.Key}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	path := "/?" + objectrecovery.Query + "=" + objectrecovery.ProveMultipartInitiation
	req := signedDurabilityRequest(t, ctx, http.MethodPost, path, body, http.Header{"Content-Type": {"application/json"}})
	pending, cancel := context.WithCancel(ctx)
	cancel()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req.WithContext(pending))
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), u.ID) {
		t.Fatal("unconfirmed upload returned a proof", w.Code, w.Body.String())
	}
	confirmDiskReplica(t, follower, source)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, ctx, http.MethodPost, path, body, http.Header{"Content-Type": {"application/json"}}))
	var proof objectrecovery.MultipartInitiationProof
	if err := json.Unmarshal(w.Body.Bytes(), &proof); err != nil || w.Code != http.StatusOK || !proof.Matches(request) || proof.Generation != u.Generation || proof.Status != objectrecovery.MultipartInitiationActive || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("confirmed upload did not return its proof", w.Code, w.Body.String(), err)
	}
	after, err := store.ReplicationStatus()
	if err != nil || after.AppliedSequence != head.AppliedSequence || after.AppliedHash != head.AppliedHash {
		t.Fatal("proof lookup changed the replication journal", after, err)
	}
}

func TestDiskRecoveryInitiationCancellationRequiresReplicaConfirmation(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx := t.Context()
	confirmDiskReplica(t, follower, source)
	receipt := objectrecovery.NewID()
	issued, _ := objectrecovery.IssuedAt(receipt)
	request := objectrecovery.MultipartInitiationCancellation{
		MultipartInitiation: objectrecovery.MultipartInitiation{ReceiptID: receipt, Bucket: "test-bucket", Key: "cancelled"},
		ExpiresAt:           issued.Add(time.Microsecond),
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	path := "/?" + objectrecovery.Query + "=" + objectrecovery.CancelMultipartInitiation
	headers := http.Header{"Content-Type": {"application/json"}}
	pending, cancel := context.WithCancel(ctx)
	cancel()
	w := httptest.NewRecorder()
	req := signedDurabilityRequest(t, ctx, http.MethodPost, path, body, headers)
	h.ServeHTTP(w, req.WithContext(pending))
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), objectrecovery.MultipartInitiationCancelled) {
		t.Fatal("unconfirmed cancellation returned proof", w.Code, w.Body.String())
	}
	head, err := store.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	replicated := confirmDiskReplica(t, follower, source)
	if replicated.ConfirmedSequence == nil || *replicated.ConfirmedSequence != head.AppliedSequence {
		t.Fatal("cancellation record was not confirmed", replicated)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, ctx, http.MethodPost, path, body, headers))
	var proof objectrecovery.MultipartInitiationProof
	if err := json.Unmarshal(w.Body.Bytes(), &proof); err != nil || w.Code != http.StatusOK || !proof.Matches(request.MultipartInitiation) || proof.Status != objectrecovery.MultipartInitiationCancelled {
		t.Fatal("confirmed cancellation did not return its proof", w.Code, w.Body.String(), err)
	}
	after, err := store.ReplicationStatus()
	if err != nil || after.AppliedSequence != head.AppliedSequence || after.AppliedHash != head.AppliedHash {
		t.Fatal("cancellation replay changed the replication journal", after, err)
	}
}

func TestDiskRecoveryInitiationCancellationSurvivesRestart(t *testing.T) {
	root := filepath.Join(t.TempDir(), "node")
	store, err := objectnode.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const bucket, key = "assets", "key"
	if err := store.CreateBucket(bucket); err != nil {
		t.Fatal(err)
	}
	request := objectrecovery.MultipartInitiationCancellation{
		MultipartInitiation: objectrecovery.MultipartInitiation{ReceiptID: objectrecovery.NewID(), Bucket: bucket, Key: key},
		ExpiresAt:           time.Now().Add(time.Hour).UTC(),
	}
	if _, _, err := store.CancelMultipartInitiation(request); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("live admission could be cancelled", err)
	}
	issued, _ := objectrecovery.IssuedAt(request.ReceiptID)
	request.ExpiresAt = issued.Add(time.Microsecond)
	proof, _, err := store.CancelMultipartInitiation(request)
	if err != nil || !proof.Matches(request.MultipartInitiation) || proof.Status != objectrecovery.MultipartInitiationCancelled {
		t.Fatal("missing cancellation proof", proof, err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := objectnode.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	store = reopened
	replay, _, err := store.CancelMultipartInitiation(request)
	if err != nil || replay != proof {
		t.Fatal("restart changed the cancellation proof", replay, err)
	}
	options := objectnode.MultipartOptions{Headers: http.Header{http.CanonicalHeaderKey(objectnode.MultipartMetadataHeader): {request.ReceiptID}}}
	if _, err := store.CreateMultipart(bucket, key, options); !errors.Is(err, objectnode.ErrNoUpload) {
		t.Fatal("restart reopened the cancelled admission", err)
	}
	wrong := request
	wrong.Key = "other"
	if _, _, err := store.CancelMultipartInitiation(wrong); !errors.Is(err, objectnode.ErrReceiptReuse) {
		t.Fatal("cancellation could be replayed for another key", err)
	}
}

func TestDiskRecoveryPartProofRequiresReplicaConfirmation(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx := t.Context()
	const bucket, key = "test-bucket", "part-proof"
	u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	confirmDiskReplica(t, follower, source)
	attempt := uuid.NewString()
	unsignedAttempt := signedDurabilityRequest(t, ctx, http.MethodPut, "/"+bucket+"/"+key+"?uploadId="+u.ID+"&partNumber=1", []byte("part"), nil)
	unsignedAttempt.Header.Set(objectrecovery.MultipartPartAttemptHeader, attempt)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, unsignedAttempt)
	if w.Code != http.StatusForbidden {
		t.Fatal("unsigned part attempt accepted", w.Code, w.Body.String())
	}
	part, err := store.UploadPart(ctx, bucket, key, u.ID, 1, strings.NewReader("part"), 4, objectnode.PutOptions{MultipartPartAttempt: attempt})
	if err != nil {
		t.Fatal(err)
	}
	request := objectrecovery.MultipartPart{
		ReceiptID: u.ReceiptID, Bucket: u.Bucket, Key: u.Key, UploadID: u.ID, PartNumber: 1, AttemptID: attempt,
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	path := "/?" + objectrecovery.Query + "=" + objectrecovery.ProveMultipartPart
	headers := http.Header{"Content-Type": {"application/json"}}
	req := signedDurabilityRequest(t, ctx, http.MethodPost, path, body, headers)
	pending, cancel := context.WithCancel(ctx)
	cancel()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req.WithContext(pending))
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), part.Object.SHA256) {
		t.Fatal("unconfirmed part returned a proof", w.Code, w.Body.String())
	}
	confirmDiskReplica(t, follower, source)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, ctx, http.MethodPost, path, body, headers))
	var proof objectrecovery.MultipartPartProof
	if err := json.Unmarshal(w.Body.Bytes(), &proof); err != nil || w.Code != http.StatusOK || proof.Version != 1 || proof.MultipartPart != request ||
		proof.Generation != u.Generation || proof.ETag != part.Object.ETag || proof.SHA256 != part.Object.SHA256 || proof.Size != part.Object.Size ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("confirmed part did not return its proof", w.Code, w.Body.String(), err)
	}
}
