package objectnode

import (
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

func validCancelledPartAttempts(u MultipartUpload) bool {
	if len(u.CancelledPartAttempts) > api.MaxMultipartParts {
		return false
	}
	for attempt, part := range u.CancelledPartAttempts {
		if !objectrecovery.ValidPartAttempt(attempt) || part < 1 || part > api.MaxMultipartParts {
			return false
		}
	}
	return true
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
	} else {
		if len(u.CancelledPartAttempts) >= api.MaxMultipartParts {
			return zero, ReplicaCommit{}, ErrCapacity
		}
		if u.CancelledPartAttempts == nil {
			u.CancelledPartAttempts = make(map[string]int32)
		}
		u.CancelledPartAttempts[request.AttemptID] = request.PartNumber
		if err := s.writeMultipart(u); err != nil {
			return zero, ReplicaCommit{}, err
		}
	}
	s.captureReplicaSnapshotLocked(&snapshot)
	return objectrecovery.MultipartPartProof{
		Version: 1, MultipartPart: request.MultipartPart, Generation: u.Generation, Cancelled: true,
	}, snapshot, nil
}
