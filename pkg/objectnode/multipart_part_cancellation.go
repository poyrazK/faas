package objectnode

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

// Like completed part layouts, cancellation fences use nil-valued entries in
// the sealed header map so version-1 followers can still replay the session.
const cancelledPartAttemptRecordPrefix = "X-Gregale-Cancelled-Part-Attempt-V1-"
const multipartPartWritesClosedRecord = "X-Gregale-Part-Writes-Closed-V1"
const cancelledPartAttemptBytes = 18 // UUID followed by a big-endian uint16 part number.

func (u *MultipartUpload) loadCancelledPartAttempts() bool {
	for name, values := range u.Headers {
		if name == multipartPartWritesClosedRecord {
			if values != nil || u.Status != multipartActive {
				return false
			}
			u.PartWritesClosed = true
			continue
		}
		field, found := strings.CutPrefix(name, cancelledPartAttemptRecordPrefix)
		if !found {
			continue
		}
		if values != nil || len(u.CancelledPartAttempts) != 0 ||
			len(field) > base64.RawURLEncoding.EncodedLen(api.MaxMultipartParts*cancelledPartAttemptBytes) {
			return false
		}
		data, err := base64.RawURLEncoding.Strict().DecodeString(field)
		if err != nil || len(data) == 0 || len(data)%cancelledPartAttemptBytes != 0 {
			return false
		}
		u.CancelledPartAttempts = make(map[string]int32, len(data)/cancelledPartAttemptBytes)
		for record := range slices.Chunk(data, cancelledPartAttemptBytes) {
			attempt := uuid.UUID(record[:16]).String()
			part := int32(binary.BigEndian.Uint16(record[16:]))
			if !objectrecovery.ValidPartAttempt(attempt) || part < 1 || part > api.MaxMultipartParts || u.CancelledPartAttempts[attempt] != 0 {
				return false
			}
			u.CancelledPartAttempts[attempt] = part
		}
	}
	return !u.PartWritesClosed || len(u.CancelledPartAttempts) == api.MaxMultipartParts
}

func removeCancelledPartAttemptRecord(headers http.Header) {
	delete(headers, multipartPartWritesClosedRecord)
	for name := range headers {
		if strings.HasPrefix(name, cancelledPartAttemptRecordPrefix) {
			delete(headers, name)
		}
	}
}

func (u *MultipartUpload) storeCancelledPartAttempts() {
	removeCancelledPartAttemptRecord(u.Headers)
	data := make([]byte, 0, len(u.CancelledPartAttempts)*cancelledPartAttemptBytes)
	for _, attempt := range slices.Sorted(maps.Keys(u.CancelledPartAttempts)) {
		id := uuid.MustParse(attempt) // Attempts were validated on insertion or load.
		data = append(data, id[:]...)
		data = binary.BigEndian.AppendUint16(data, uint16(u.CancelledPartAttempts[attempt]))
	}
	u.Headers[cancelledPartAttemptRecordPrefix+base64.RawURLEncoding.EncodeToString(data)] = nil
}

// CheckMultipartPartWriteClosure checks for a durable rejection when the node
// cannot reserve capacity to stream a part. A nil error means there is no
// closure proof. An attempt that already published keeps its recovery proof.
func (s *Store) CheckMultipartPartWriteClosure(bucket, key, id string, number int32, attempt string) (ReplicaCommit, error) {
	if number < 1 || number > api.MaxMultipartParts || attempt != "" && !objectrecovery.ValidPartAttempt(attempt) {
		return ReplicaCommit{}, ErrInvalid
	}
	s.life.RLock()
	defer s.life.RUnlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ReplicaCommit{}, ErrClosed
	}
	u, err := s.upload(bucket, key, id)
	if err != nil {
		return ReplicaCommit{}, err
	}
	if !u.PartWritesClosed || !time.Now().Before(u.ExpiresAt) {
		return ReplicaCommit{}, nil
	}
	var commit ReplicaCommit
	err = s.closedMultipartPartLocked(u, number, attempt, &commit)
	return commit, err
}

func (s *Store) closedMultipartPartLocked(u MultipartUpload, number int32, attempt string, commit *ReplicaCommit) error {
	if err := s.servingError(); err != nil {
		return err
	}
	if err := s.requireCatalogIndex(); err != nil {
		return err
	}
	if attempt != "" {
		part, err := s.readPart(u.ID, number)
		if err != nil && !errors.Is(err, ErrInvalidPart) {
			return err
		}
		if err == nil && part.Object.Headers.Get(objectrecovery.MultipartPartAttemptHeader) == attempt {
			// The recovery lookup can still prove this already-published write.
			return ErrReceiptReuse
		}
	}
	s.captureReplicaSnapshotLocked(commit)
	return ErrPartWritesClosed
}

// CancelMultipartPart serializes with part publication. If the write won,
// return its exact proof. Otherwise the session record prevents the same
// attempt from publishing even if its request is still streaming.
func (s *Store) CancelMultipartPart(request objectrecovery.MultipartPartCancellation) (objectrecovery.MultipartPartProof, ReplicaCommit, error) {
	var zero objectrecovery.MultipartPartProof
	if !validPartProofRequest(request.MultipartPart) || request.ExpiresAt.IsZero() {
		return zero, ReplicaCommit{}, ErrInvalid
	}
	s.life.RLock()
	defer s.life.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.servingError(); err != nil {
		return zero, ReplicaCommit{}, err
	}
	if request.ExpiresAt.After(s.recoveryTime()) {
		return zero, ReplicaCommit{}, ErrInvalid
	}
	if err := s.finishPending(false); err != nil {
		return zero, ReplicaCommit{}, err
	}
	u, err := s.partProofUploadLocked(request.MultipartPart)
	if err != nil {
		return zero, ReplicaCommit{}, err
	}
	proof, snapshot, err := s.proveMultipartPartLocked(request.MultipartPart, u)
	if !errors.Is(err, ErrNoUpload) {
		return proof, snapshot, err
	}
	if part, exists := u.CancelledPartAttempts[request.AttemptID]; exists {
		if part != request.PartNumber {
			return zero, ReplicaCommit{}, ErrReceiptReuse
		}
	} else if !u.PartWritesClosed {
		if len(u.CancelledPartAttempts) < api.MaxMultipartParts {
			if u.CancelledPartAttempts == nil {
				u.CancelledPartAttempts = make(map[string]int32)
			}
			u.CancelledPartAttempts[request.AttemptID] = request.PartNumber
			u.storeCancelledPartAttempts()
		}
		if len(u.CancelledPartAttempts) == api.MaxMultipartParts {
			// Preserve existing parts, and fence every missing attempt with one
			// durable record when individual cancellation history is full.
			u.Headers[multipartPartWritesClosedRecord] = nil
			u.PartWritesClosed = true
		}
		if err := s.writeMultipart(u); err != nil {
			return zero, ReplicaCommit{}, err
		}
	}
	s.captureReplicaSnapshotLocked(&snapshot)
	return objectrecovery.MultipartPartProof{
		Version: 1, MultipartPart: request.MultipartPart, Generation: u.Generation, Cancelled: true,
	}, snapshot, nil
}
