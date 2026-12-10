package s3gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

type heldMultipartPartBody struct {
	io.Reader
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *heldMultipartPartBody) Read(p []byte) (int, error) {
	r.once.Do(func() {
		close(r.started)
		<-r.release
	})
	return r.Reader.Read(p)
}

func TestDiskRecoveryPartCancellationWinsPublicationRace(t *testing.T) {
	ctx := t.Context()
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
	u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	old, err := store.UploadPart(ctx, bucket, key, u.ID, 1, strings.NewReader("old"), 3, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	attempt := uuid.NewString()
	request := objectrecovery.MultipartPartCancellation{
		MultipartPart: objectrecovery.MultipartPart{
			ReceiptID: u.ReceiptID, Bucket: bucket, Key: key, UploadID: u.ID, PartNumber: 1, AttemptID: attempt,
		},
		ExpiresAt: time.Now().Add(-time.Second).UTC(),
	}
	body := &heldMultipartPartBody{
		Reader: strings.NewReader("late"), started: make(chan struct{}), release: make(chan struct{}),
	}
	var unblock sync.Once
	resume := func() { unblock.Do(func() { close(body.release) }) }
	t.Cleanup(resume)
	late := make(chan error, 1)
	options := objectnode.PutOptions{MultipartPartAttempt: attempt}
	go func(store *objectnode.Store) {
		_, err := store.UploadPart(ctx, bucket, key, u.ID, 1, body, 4, options)
		late <- err
	}(store)
	select {
	case <-body.started:
	case err := <-late:
		t.Fatal("delayed writer did not reach the body", err)
	case <-time.After(5 * time.Second):
		t.Fatal("delayed writer did not reach the body")
	}
	proof, _, err := store.CancelMultipartPart(request)
	if err != nil || !proof.Cancelled || proof.MultipartPart != request.MultipartPart {
		t.Fatal("expected a durable cancellation", proof, err)
	}
	parts, _, err := store.ListParts(bucket, key, u.ID, 0, 10)
	if err != nil || len(parts) != 1 || parts[0].Object.ID != old.Object.ID {
		t.Fatal("cancellation changed the older committed part", parts, err)
	}
	replacementOptions := objectnode.PutOptions{MultipartPartAttempt: uuid.NewString()}
	replacement, err := store.UploadPart(ctx, bucket, key, u.ID, 1, strings.NewReader("new"), 3, replacementOptions)
	if err != nil {
		t.Fatal(err)
	}
	resume()
	if err := <-late; !errors.Is(err, objectnode.ErrReceiptReuse) {
		t.Fatal("delayed write crossed cancellation", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := objectnode.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	store = reopened
	replay, _, err := store.CancelMultipartPart(request)
	if err != nil || replay != proof {
		t.Fatal("restart changed the cancellation result", replay, err)
	}
	if _, err := store.UploadPart(ctx, bucket, key, u.ID, 1, strings.NewReader("late"), 4, options); !errors.Is(err, objectnode.ErrReceiptReuse) {
		t.Fatal("restart reopened the cancelled writer", err)
	}
	parts, _, err = store.ListParts(bucket, key, u.ID, 0, 10)
	if err != nil || len(parts) != 1 || parts[0].Object.ID != replacement.Object.ID {
		t.Fatal("delayed write replaced a newer part", parts, err)
	}
	request.AttemptID = replacementOptions.MultipartPartAttempt
	won, _, err := store.CancelMultipartPart(request)
	if err != nil || won.Cancelled || won.SHA256 != replacement.Object.SHA256 || won.ETag != replacement.Object.ETag {
		t.Fatal("a committed write did not win the race", won, err)
	}
}

func TestDiskRecoveryPartCancellationRequiresReplicaConfirmation(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx := t.Context()
	u, err := store.CreateMultipart("test-bucket", "key", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	baseline := confirmDiskReplica(t, follower, source)
	request := objectrecovery.MultipartPartCancellation{
		MultipartPart: objectrecovery.MultipartPart{
			ReceiptID: u.ReceiptID, Bucket: u.Bucket, Key: u.Key, UploadID: u.ID, PartNumber: 1, AttemptID: uuid.NewString(),
		},
		ExpiresAt: time.Now().Add(-time.Second).UTC(),
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	path := "/?" + objectrecovery.Query + "=" + objectrecovery.CancelMultipartPart
	headers := http.Header{"Content-Type": {"application/json"}}
	req := signedDurabilityRequest(t, ctx, http.MethodPost, path, body, headers)
	pending, cancel := context.WithCancel(ctx)
	cancel()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req.WithContext(pending))
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), request.AttemptID) {
		t.Fatal("cancellation proof escaped before replica confirmation", w.Code, w.Body.String())
	}
	replicated := confirmDiskReplica(t, follower, source)
	if replicated.ConfirmedSequence == nil || *replicated.ConfirmedSequence != baseline.Local.AppliedSequence+1 {
		t.Fatal("expected one durable cancellation record", replicated)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, ctx, http.MethodPost, path, body, headers))
	var proof objectrecovery.MultipartPartProof
	if err := json.Unmarshal(w.Body.Bytes(), &proof); err != nil || w.Code != http.StatusOK ||
		!proof.Cancelled || proof.MultipartPart != request.MultipartPart || proof.Generation != u.Generation {
		t.Fatal("confirmed cancellation did not replay", w.Code, w.Body.String(), err)
	}
	head, err := store.ReplicationStatus()
	if err != nil || head.AppliedSequence != *replicated.ConfirmedSequence {
		t.Fatal("recovery repeated the cancellation write", head, err)
	}
}

func TestDiskPartWritesClosedResponseWaitsForReplica(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx := t.Context()
	u, err := store.CreateMultipart("test-bucket", "key", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	confirmDiskReplica(t, follower, source)
	_, commit, err := store.UploadPartWithReplicaCommit(ctx, u.Bucket, u.Key, u.ID, 1, strings.NewReader("part"), 4, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	attempt := uuid.NewString()
	r := httptest.NewRequest(http.MethodPut, "/test-bucket/key", nil).WithContext(ctx)
	r.Header.Set(objectrecovery.MultipartPartAttemptHeader, attempt)
	respond := func(request *http.Request) *httptest.ResponseRecorder {
		output := httptest.NewRecorder()
		w := &replicaResponse{ResponseWriter: output, handler: h, request: request, id: "test"}
		h.writeMultipartPartFailure(w, request, "test", objectnode.ErrPartWritesClosed, commit)
		return output
	}
	pending, cancel := context.WithCancel(ctx)
	cancel()
	if w := respond(r.WithContext(pending)); w.Code != http.StatusServiceUnavailable || w.Header().Get(objectrecovery.RejectedMultipartPartAttemptHeader) != "" {
		t.Fatalf("unconfirmed response exposed a definitive rejection: %d %v", w.Code, w.Header())
	}
	confirmDiskReplica(t, follower, source)
	if w := respond(r); !objectrecovery.MultipartPartWritesClosed(w.Code, w.Header(), attempt) || !strings.Contains(w.Body.String(), objectrecovery.MultipartPartWritesClosedCode) {
		t.Fatalf("confirmed response did not bind the rejected attempt: %d %v %s", w.Code, w.Header(), w.Body)
	}
}
