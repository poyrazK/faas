package objectnode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

func newMultipart(t *testing.T, s *Store, policy objectchecksum.Policy) MultipartUpload {
	t.Helper()
	u, err := s.CreateMultipart("test-bucket", "key", MultipartOptions{Headers: http.Header{"Content-Type": {"text/plain"}}, Checksum: policy})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func multipartPart(t *testing.T, s *Store, u MultipartUpload, number int32, body []byte) MultipartPart {
	t.Helper()
	options := PutOptions{}
	if !u.Checksum.Empty() {
		h := objectchecksum.NewHash(u.Checksum.Algorithm)
		h.Write(body)
		options.ChecksumAlgorithm, options.Checksum = u.Checksum.Algorithm, base64.StdEncoding.EncodeToString(h.Sum(nil))
	}
	p, err := s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, number, bytes.NewReader(body), int64(len(body)), options)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func completion(parts ...MultipartPart) MultipartCompletion {
	r := MultipartCompletion{}
	for _, p := range parts {
		r.Parts = append(r.Parts, objectmultipart.Part{PartNumber: p.Number, ETag: p.Object.ETag})
	}
	return r
}

func TestMultipartCancellationLimitPreservesCommittedParts(t *testing.T) {
	s := testStore(t)
	u := newMultipart(t, s, objectchecksum.Policy{})
	attempt := uuid.NewString()
	part, err := s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 1, strings.NewReader("original"), 8, PutOptions{MultipartPartAttempt: attempt})
	if err != nil {
		t.Fatal(err)
	}
	// Seed the full history from a session written by the older node.
	u.CancelledPartAttempts = make(map[string]int32, api.MaxMultipartParts)
	for range api.MaxMultipartParts {
		u.CancelledPartAttempts[uuid.NewString()] = 1
	}
	u.storeCancelledPartAttempts()
	if err := s.writeMultipart(u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckMultipartPartWriteClosure(u.Bucket, u.Key, u.ID, 1, uuid.NewString()); err != nil {
		t.Fatalf("full history marked writes closed before the durable fence: %v", err)
	}
	request := objectrecovery.MultipartPartCancellation{
		MultipartPart: objectrecovery.MultipartPart{
			ReceiptID: u.ReceiptID, Bucket: u.Bucket, Key: u.Key, UploadID: u.ID, PartNumber: 1, AttemptID: uuid.NewString(),
		},
		ExpiresAt: time.Now().UTC().Add(-time.Second),
	}
	if proof, _, err := s.CancelMultipartPart(request); err != nil || !proof.Cancelled {
		t.Fatalf("could not cancel an expired retry after the record filled: %+v, %v", proof, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if proof, _, err := s.CancelMultipartPart(request); err != nil || !proof.Cancelled {
		t.Fatalf("cancellation did not survive restart: %+v, %v", proof, err)
	}
	request.AttemptID = uuid.NewString()
	if proof, _, err := s.CancelMultipartPart(request); err != nil || !proof.Cancelled {
		t.Fatalf("outstanding attempts could not drain: %+v, %v", proof, err)
	}
	if _, err := s.CheckMultipartPartWriteClosure(u.Bucket, u.Key, u.ID, 1, request.AttemptID); !errors.Is(err, ErrPartWritesClosed) {
		t.Fatalf("capacity check missed the durable fence after restart: %v", err)
	}
	if _, err := s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 1, strings.NewReader("replacement"), 11,
		PutOptions{MultipartPartAttempt: request.AttemptID}); !errors.Is(err, ErrPartWritesClosed) {
		t.Fatalf("closed session accepted a new write: %v", err)
	}
	request.AttemptID = attempt
	if _, err := s.CheckMultipartPartWriteClosure(u.Bucket, u.Key, u.ID, 1, attempt); !errors.Is(err, ErrReceiptReuse) {
		t.Fatalf("capacity check misclassified a committed attempt: %v", err)
	}
	if proof, _, err := s.CancelMultipartPart(request); err != nil || proof.Cancelled || proof.ETag != part.Object.ETag {
		t.Fatalf("previously committed part lost its proof: %+v, %v", proof, err)
	}
	if _, err := s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 1, strings.NewReader("original"), 8,
		PutOptions{MultipartPartAttempt: attempt}); !errors.Is(err, ErrReceiptReuse) {
		t.Fatalf("already published attempt got a definitive negative acknowledgement: %v", err)
	}
	completed, err := s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(part), nil)
	if err != nil || completed.Size != part.Object.Size {
		t.Fatalf("could not complete with the committed part: %+v, %v", completed, err)
	}
	if _, private := completed.Headers[multipartPartWritesClosedRecord]; private {
		t.Fatal("part write state leaked into the completed object")
	}
}

func TestMultipartResumeAndCompleteAcrossRestart(t *testing.T) {
	s := testStore(t)
	u := newMultipart(t, s, objectchecksum.Policy{})
	firstBody := bytes.Repeat([]byte("a"), int(api.MinMultipartPartBytes))
	first := multipartPart(t, s, u, 1, firstBody)
	if _, _, err := s.Get(u.Bucket, u.Key); !errors.Is(err, ErrNoObject) {
		t.Fatal("part became visible as an object", err)
	}
	if err := s.DeleteBucket(u.Bucket); !errors.Is(err, ErrNotEmpty) {
		t.Fatal("bucket deletion orphaned active upload", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	parts, truncated, err := reopened.ListParts(u.Bucket, u.Key, u.ID, 0, 1)
	if err != nil || truncated || len(parts) != 1 || parts[0].Object.ETag != first.Object.ETag {
		t.Fatal(parts, truncated, err)
	}
	last := multipartPart(t, reopened, u, 2, []byte("tail"))
	o, err := reopened.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(first, last), nil)
	if err != nil || o.Size != int64(len(firstBody))+4 || !strings.HasSuffix(o.ETag, `-2"`) {
		t.Fatal(o, err)
	}
	_, file, err := reopened.Get(u.Bucket, u.Key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	file.Close()
	if err != nil || !bytes.Equal(data, append(firstBody, []byte("tail")...)) {
		t.Fatal("wrong assembled bytes", err)
	}
	if _, _, err = reopened.ListParts(u.Bucket, u.Key, u.ID, 0, 100); !errors.Is(err, ErrNoUpload) {
		t.Fatal("completed parts still active", err)
	}
	if entries, err := os.ReadDir(filepath.Join(reopened.multipartPath(u.ID), "parts")); !errors.Is(err, os.ErrNotExist) || len(entries) != 0 {
		t.Fatal("completed part files retained", err)
	}
	putText(t, reopened, u.Key, "replacement")
	replay, err := reopened.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(first, last), nil)
	if err != nil || replay.ID != o.ID || readText(t, reopened, u.Key) != "replacement" {
		t.Fatal("completion replay changed current object", replay, err)
	}
	if err = reopened.Delete(u.Bucket, u.Key); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(first, last), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err = reopened.Get(u.Bucket, u.Key); !errors.Is(err, ErrNoObject) {
		t.Fatal("replay resurrected bytes", err)
	}
	proof, err := reopened.MultipartReceipt(u.Bucket, u.Key, u.ReceiptID)
	if err != nil || proof.Status != ReceiptCommitted || proof.Object.ETag != o.ETag {
		t.Fatal(proof, err)
	}
	if _, err = reopened.Receipt(u.Bucket, u.Key, u.ID); !errors.Is(err, ErrNoReceipt) {
		t.Fatal("multipart outcome became a PUT proof", err)
	}
}

func TestLegacyMultipartObjectWithoutCompletedParts(t *testing.T) {
	s := testStore(t)
	u := newMultipart(t, s, objectchecksum.Policy{})
	part := multipartPart(t, s, u, 4, []byte("legacy"))
	if _, err := s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(part), nil); err != nil {
		t.Fatal(err)
	}
	receipt, err := s.readReceipt(u.ReceiptID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	body, err := os.ReadFile(filepath.Join(s.objectPath(u.Bucket, u.Key), "current.json"))
	if err != nil {
		t.Fatal(err)
	}
	// The previous reader checks the exact version-1 field set and requires
	// canonical re-encoding when a follower receives the record.
	var legacy struct {
		Version           int         `json:"version"`
		ID                string      `json:"id"`
		Key               string      `json:"key"`
		Size              int64       `json:"size"`
		ETag              string      `json:"etag"`
		SHA256            string      `json:"sha256"`
		Modified          time.Time   `json:"modified"`
		Headers           http.Header `json:"headers"`
		ChecksumAlgorithm string      `json:"checksum_algorithm,omitempty"`
		Checksum          string      `json:"checksum,omitempty"`
		ChecksumType      string      `json:"checksum_type,omitempty"`
		MultipartParts    int         `json:"multipart_parts,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&legacy); err != nil {
		t.Fatalf("version-1 reader rejected completed object: %v", err)
	}
	if err := decodeBackupRecord(body, &legacy); err != nil {
		t.Fatalf("version-1 follower rejected completed object: %v", err)
	}
	var responseHeaders bytes.Buffer
	if err := legacy.Headers.Write(&responseHeaders); err != nil || strings.Contains(responseHeaders.String(), completedPartsRecordPrefix) {
		t.Fatalf("layout escaped into HTTP headers: %v", err)
	}
	if len(receipt.Object.CompletedParts) != 1 {
		t.Fatal("completed part layout was not recovered")
	}

	// Match a record written before layout support.
	receipt.Object.CompletedParts = nil
	for name := range receipt.Object.Headers {
		if strings.HasPrefix(name, completedPartsRecordPrefix) {
			delete(receipt.Object.Headers, name)
		}
	}
	receipt.RequestHash = receiptRequestHash(receipt)
	if _, err := writeJSON(s.receiptPath(u.ReceiptID), sealReceipt(receipt)); err != nil {
		t.Fatal(err)
	}
	if _, err := writeJSON(filepath.Join(s.objectPath(u.Bucket, u.Key), "current.json"), receipt.Object); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	o, file, err := reopened.Get(u.Bucket, u.Key)
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	if o.MultipartParts != 1 || o.Size != int64(len("legacy")) || o.ETag != receipt.Object.ETag || len(o.CompletedParts) != 0 {
		t.Fatal("legacy object metadata changed", o)
	}
}

func TestMultipartChecksumPolicies(t *testing.T) {
	for _, policy := range []objectchecksum.Policy{{Algorithm: "CRC32", Type: objectchecksum.Composite}, {Algorithm: "CRC32C", Type: objectchecksum.FullObject}, {Algorithm: "CRC64NVME", Type: objectchecksum.FullObject}, {Algorithm: "SHA1", Type: objectchecksum.Composite}, {Algorithm: "SHA256", Type: objectchecksum.Composite}} {
		t.Run(policy.Algorithm+policy.Type, func(t *testing.T) {
			s := testStore(t)
			u := newMultipart(t, s, policy)
			first := multipartPart(t, s, u, 1, bytes.Repeat([]byte("x"), int(api.MinMultipartPartBytes)))
			last := multipartPart(t, s, u, 2, []byte("last"))
			snapshot, err := objectchecksum.Build(policy, []objectchecksum.Part{{Number: 1, Size: first.Object.Size, Value: first.Object.Checksum}, {Number: 2, Size: last.Object.Size, Value: last.Object.Checksum}})
			if err != nil {
				t.Fatal(err)
			}
			r := completion(first, last)
			r.Checksum = snapshot.Digest
			o, err := s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, r, nil)
			if err != nil || o.Checksum != snapshot.Value || o.ChecksumType != policy.Type {
				t.Fatal(o, err)
			}
			if _, err = s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, r, nil); err != nil {
				t.Fatal("checksum completion replay", err)
			}
		})
	}
}

func TestMultipartSelectionFailuresPreserveParts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*MultipartCompletion)
		want   error
	}{
		{"order", func(r *MultipartCompletion) { r.Parts[0], r.Parts[1] = r.Parts[1], r.Parts[0] }, ErrPartOrder},
		{"missing", func(r *MultipartCompletion) { r.Parts[1].PartNumber = 3 }, ErrInvalidPart},
		{"etag", func(r *MultipartCompletion) { r.Parts[1].ETag = `"incorrect"` }, ErrInvalidPart},
		{"size", func(r *MultipartCompletion) { n := int64(1); r.ExpectedSize = &n }, ErrDigest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			u := newMultipart(t, s, objectchecksum.Policy{})
			first := multipartPart(t, s, u, 1, bytes.Repeat([]byte("a"), int(api.MinMultipartPartBytes)))
			last := multipartPart(t, s, u, 2, []byte("tail"))
			r := completion(first, last)
			tc.change(&r)
			if _, err := s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, r, nil); !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			parts, _, err := s.ListParts(u.Bucket, u.Key, u.ID, 0, 100)
			if err != nil || len(parts) != 2 {
				t.Fatal("invalid selection lost parts", parts, err)
			}
		})
	}
	s := testStore(t)
	u := newMultipart(t, s, objectchecksum.Policy{})
	first, last := multipartPart(t, s, u, 1, []byte("small")), multipartPart(t, s, u, 2, []byte("last"))
	if _, err := s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(first, last), nil); !errors.Is(err, ErrPartSmall) {
		t.Fatal(err)
	}
}

func TestMultipartCompletionPinsBeforeAssemblyAndAbort(t *testing.T) {
	s := testStore(t)
	u := newMultipart(t, s, objectchecksum.Policy{})
	p := multipartPart(t, s, u, 1, []byte("original"))
	entered, resume := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(p), func(int64) (func(), error) { close(entered); <-resume; return func() {}, nil })
		result <- err
	}()
	<-entered
	if err := s.AbortMultipart(u.Bucket, u.Key, u.ID); !errors.Is(err, ErrUploadBusy) {
		t.Error("abort crossed assembly", err)
	}
	if _, err := s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 1, strings.NewReader("changed"), 7, PutOptions{}); !errors.Is(err, ErrNoUpload) {
		t.Error("part crossed frozen manifest", err)
	}
	if n, err := s.ExpireMultipart(t.Context(), time.Now().Add(48*time.Hour)); err != nil || n != 0 {
		t.Error("expiry crossed assembly", n, err)
	}
	close(resume)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := s.AbortMultipart(u.Bucket, u.Key, u.ID); !errors.Is(err, ErrNoUpload) {
		t.Fatal(err)
	}
	if readText(t, s, u.Key) != "original" {
		t.Fatal("abort deleted committed bytes")
	}
}

func TestMultipartAssemblyReservationRechecksSelection(t *testing.T) {
	for _, mode := range []string{"replace part", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s := testStore(t)
			u := newMultipart(t, s, objectchecksum.Policy{})
			const payload = "selected"
			part := multipartPart(t, s, u, 1, []byte(payload))
			request := completion(part)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := ErrInvalidPart
			if mode == "cancel" {
				want = context.Canceled
			}
			var released int
			_, _, err := s.CompleteMultipartWithAssemblyReservation(ctx, u.Bucket, u.Key, u.ID, request, func(size int64) (func(), error) {
				if size != part.Object.Size || !s.mu.TryLock() {
					t.Fatal("reservation received the wrong size or ran under the catalog lock", size)
				}
				s.mu.Unlock()
				if mode == "cancel" {
					cancel()
				} else {
					replacement := multipartPart(t, s, u, 1, []byte(payload))
					if replacement.Object.ID == part.Object.ID || replacement.Object.ETag != part.Object.ETag {
						t.Fatal("expected a new part version with the same ETag", replacement)
					}
				}
				return func() { released++ }, nil
			})
			if !errors.Is(err, want) || released != 1 {
				t.Fatal("completion did not reject the reservation and release it once", err, released)
			}
			current, err := s.MultipartInfo(u.Bucket, u.Key, u.ID)
			if err != nil || current.Status != multipartActive || current.Completion != nil {
				t.Fatal("an invalid reservation froze the upload", current, err)
			}
			_, _, err = s.CompleteMultipartWithAssemblyReservation(t.Context(), u.Bucket, u.Key, u.ID, request, func(int64) (func(), error) {
				return func() { released++ }, nil
			})
			if err != nil || released != 2 || readText(t, s, u.Key) != payload {
				t.Fatal("a fresh reservation did not complete and release", err, released)
			}
		})
	}
}

func TestMultipartAbortExpiryAndCapacity(t *testing.T) {
	s := testStore(t)
	u, err := s.CreateMultipart("test-bucket", "key", MultipartOptions{MaxBytes: 8})
	if err != nil {
		t.Fatal(err)
	}
	multipartPart(t, s, u, 1, []byte("original"))
	if _, err = s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 2, strings.NewReader("x"), 1, PutOptions{}); !errors.Is(err, ErrCapacity) {
		t.Fatal("multipart bytes exceeded cap", err)
	}
	// Replacing a part accounts for the selected version, rather than charging twice.
	multipartPart(t, s, u, 1, []byte("new"))
	if count, err := s.ExpireMultipart(t.Context(), time.Now().Add(48*time.Hour)); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, _, err = s.ListParts(u.Bucket, u.Key, u.ID, 0, 10); !errors.Is(err, ErrNoUpload) {
		t.Fatal(err)
	}
	u = newMultipart(t, s, objectchecksum.Policy{})
	multipartPart(t, s, u, 1, []byte("abort"))
	if err = s.AbortMultipart(u.Bucket, u.Key, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, MultipartCompletion{}, nil); !errors.Is(err, ErrNoUpload) {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if items, _, err := reopened.ListMultipart(t.Context(), "test-bucket", MultipartListRequest{Limit: 100}); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}

func TestMultipartPendingCompletionRecoversBeforeGC(t *testing.T) {
	for _, failure := range []string{"current.json", "terminal receipt", "terminal session"} {
		t.Run(failure, func(t *testing.T) {
			s := testStore(t)
			u := newMultipart(t, s, objectchecksum.Policy{})
			p := multipartPart(t, s, u, 1, []byte("committed"))
			s.persist = func(path string, value any) (bool, error) {
				fail := failure == "current.json" && path == filepath.Join(s.objectPath(u.Bucket, u.Key), "current.json")
				if r, ok := value.(writeReceipt); ok && failure == "terminal receipt" && r.Status == ReceiptCommitted {
					fail = true
				}
				if session, ok := value.(MultipartUpload); ok && failure == "terminal session" && session.Status == multipartCompleted {
					fail = true
				}
				if fail {
					return false, errors.New("injected commit interruption")
				}
				return writeJSON(path, value)
			}
			if _, err := s.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(p), nil); err == nil {
				t.Fatal("fault not reached")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(s.root)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if readText(t, reopened, u.Key) != "committed" {
				t.Fatal("restart lost completed bytes")
			}
			proof, err := reopened.MultipartReceipt(u.Bucket, u.Key, u.ReceiptID)
			if err != nil || proof.Status != ReceiptCommitted {
				t.Fatal(proof, err)
			}
			if _, err = reopened.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, completion(p), nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMultipartInterruptedAssemblyResumesAfterRestart(t *testing.T) {
	for _, mode := range []string{"local", "replica"} {
		t.Run(mode, func(t *testing.T) {
			var s *Store
			var follower string
			if mode == "replica" {
				s, follower = durableReplicationPair(t)
			} else {
				s = testStore(t)
			}
			policy := objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
			u := newMultipart(t, s, policy)
			const payload = "durable part"
			p := multipartPart(t, s, u, 1, []byte(payload))
			request := completion(p)
			expected, err := objectchecksum.Build(policy, []objectchecksum.Part{{Number: p.Number, Size: p.Object.Size, Value: p.Object.Checksum}})
			if err != nil {
				t.Fatal(err)
			}
			var before ReplicationStatus
			if mode == "replica" {
				before, err = s.ReplicationStatus()
				if err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err = s.CompleteMultipart(ctx, u.Bucket, u.Key, u.ID, request, func(int64) (func(), error) {
				cancel()
				return func() {}, nil
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			var frozen ReplicationStatus
			if mode == "replica" {
				frozen, err = s.ReplicationStatus()
				if err != nil || frozen.AppliedSequence != before.AppliedSequence+1 {
					t.Fatal("the interrupted completion did not publish one freeze record", before, frozen, err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(s.root)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			conflict := request
			conflict.IfNoneMatch = "*"
			if _, err := reopened.CompleteMultipart(t.Context(), u.Bucket, u.Key, u.ID, conflict, nil); !errors.Is(err, ErrReceiptReuse) {
				t.Fatal("a different request reused the frozen manifest", err)
			}
			var freezeWrites int
			if mode == "local" {
				persist := reopened.persist
				reopened.persist = func(path string, value any) (bool, error) {
					if session, ok := value.(MultipartUpload); ok && session.ID == u.ID && session.Status == multipartCompleting {
						freezeWrites++
					}
					return persist(path, value)
				}
			}
			o, commit, err := reopened.CompleteMultipartWithReplicaCommit(t.Context(), u.Bucket, u.Key, u.ID, request, func(size int64) (func(), error) {
				if size != p.Object.Size || freezeWrites != 0 {
					t.Fatal("retry rewrote the frozen session or reserved the wrong size", freezeWrites, size)
				}
				if mode == "replica" {
					head, err := reopened.ReplicationStatus()
					if err != nil || head.AppliedSequence != frozen.AppliedSequence || head.AppliedHash != frozen.AppliedHash {
						t.Fatal("retry advanced the journal before assembly", frozen, head, err)
					}
				}
				return func() {}, nil
			})
			if err != nil || o.Size != p.Object.Size || o.ChecksumAlgorithm != expected.Algorithm ||
				o.ChecksumType != expected.Type || o.Checksum != expected.Value || readText(t, reopened, u.Key) != payload {
				t.Fatal("resumed completion returned unexpected bytes or checksum", o, err)
			}
			if mode == "replica" {
				if commit.store != reopened || commit.target.sequence <= frozen.AppliedSequence {
					t.Fatal("resumed completion did not capture its terminal position", commit)
				}
				progress := catchUpTestReplica(t, reopened, follower)
				if progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != commit.target.sequence {
					t.Fatal("the replica did not confirm the resumed completion", progress)
				}
			}
		})
	}
}

func TestMultipartExpirySkipsUnpublishedInitiation(t *testing.T) {
	s := testStore(t)
	// A failed initial session publication leaves only an empty staging layout.
	if err := os.MkdirAll(filepath.Join(s.multipartPath(uuid.NewString()), "parts"), 0o700); err != nil {
		t.Fatal(err)
	}
	u := newMultipart(t, s, objectchecksum.Policy{})
	multipartPart(t, s, u, 1, []byte("expired"))
	if count, err := s.ExpireMultipart(t.Context(), time.Now().Add(48*time.Hour)); err != nil || count != 1 {
		t.Fatal("unpublished initiation blocked expiry", count, err)
	}
}

func TestMultipartAbortRetriesPhysicalCleanup(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires ordinary directory permissions")
	}
	for _, sweep := range []bool{false, true} {
		t.Run(map[bool]string{false: "abort retry", true: "expiry sweep"}[sweep], func(t *testing.T) {
			s := testStore(t)
			u := newMultipart(t, s, objectchecksum.Policy{})
			multipartPart(t, s, u, 1, []byte("cleanup"))
			dir := s.partPath(u.ID, 1)
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			if err := s.AbortMultipart(u.Bucket, u.Key, u.ID); err == nil {
				t.Fatal("cleanup fault not reached")
			}
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if sweep {
				if _, err := s.ExpireMultipart(t.Context(), time.Now()); err != nil {
					t.Fatal(err)
				}
			} else if err := s.AbortMultipart(u.Bucket, u.Key, u.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(s.multipartPath(u.ID), "parts")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("terminal cleanup not retried", err)
			}
		})
	}
}

func TestMultipartAbortCleanupRetryCapturesCommit(t *testing.T) {
	primary, _ := durableReplicationPair(t)
	u := newMultipart(t, primary, objectchecksum.Policy{})
	multipartPart(t, primary, u, 1, []byte("part"))
	path := "multipart/" + u.ID + "/parts"
	fault := errors.New("part cleanup journal write failed")
	persist := primary.replicationPersist
	primary.replicationPersist = func(file string, value any) (bool, error) {
		if entry, ok := value.(JournalEntry); ok && entry.Remove && entry.Path == path {
			return false, fault
		}
		return persist(file, value)
	}
	failed, err := primary.AbortMultipartWithReplicaCommit(u.Bucket, u.Key, u.ID)
	primary.replicationPersist = persist
	if !errors.Is(err, fault) || failed != (ReplicaCommit{}) {
		t.Fatal("interrupted cleanup produced a commit", failed, err)
	}
	if parts, err := os.ReadDir(filepath.Join(primary.multipartPath(u.ID), "parts")); err != nil || len(parts) == 0 {
		t.Fatal("expected outstanding parts after the cleanup fault", err)
	}
	before, err := primary.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := primary.AbortMultipartWithReplicaCommit(u.Bucket, u.Key, u.ID)
	if err != nil || commit.store != primary || commit.target.sequence != before.AppliedSequence+1 {
		t.Fatal("cleanup retry did not capture the removal position", commit.target, err)
	}
	entry, err := primary.ReplicationEntry(before.StreamID, commit.target.sequence)
	if err != nil || !entry.Remove || entry.Path != path {
		t.Fatal("cleanup retry did not journal the part removal", entry, err)
	}
	replayed, err := primary.AbortMultipartWithReplicaCommit(u.Bucket, u.Key, u.ID)
	if err != nil || replayed != (ReplicaCommit{}) {
		t.Fatal("abort replay returned a commit", replayed, err)
	}
}
