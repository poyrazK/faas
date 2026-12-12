package objectnode

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

// ProveMultipartPart reads the current part and its replica position under
// the same catalog lock. A different attempt at the same part is no proof.
func (s *Store) ProveMultipartPart(request objectrecovery.MultipartPart) (objectrecovery.MultipartPartProof, ReplicaCommit, error) {
	var zero objectrecovery.MultipartPartProof
	if !validPartProofRequest(request) {
		return zero, ReplicaCommit{}, ErrInvalid
	}
	s.life.RLock()
	defer s.life.RUnlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, err := s.partProofUploadLocked(request)
	if err != nil {
		return zero, ReplicaCommit{}, err
	}
	return s.proveMultipartPartLocked(request, u)
}

func validPartProofRequest(request objectrecovery.MultipartPart) bool {
	return validReceiptID(request.ReceiptID) && ValidBucket(request.Bucket) && validKey(request.Key) &&
		request.UploadID == objectmultipart.NativeUploadID(request.ReceiptID) && request.PartNumber >= 1 && request.PartNumber <= api.MaxMultipartParts &&
		objectrecovery.ValidPartAttempt(request.AttemptID)
}

func (s *Store) partProofUploadLocked(request objectrecovery.MultipartPart) (MultipartUpload, error) {
	if err := s.servingError(); err != nil {
		return MultipartUpload{}, err
	}
	if err := s.requireCatalogIndex(); err != nil {
		return MultipartUpload{}, err
	}
	u, err := s.upload(request.Bucket, request.Key, request.UploadID)
	if err != nil {
		return MultipartUpload{}, err
	}
	if u.ReceiptID != request.ReceiptID || u.Status != multipartActive || !u.ExpiresAt.After(time.Now()) {
		return MultipartUpload{}, ErrNoUpload
	}
	return u, nil
}

func (s *Store) proveMultipartPartLocked(request objectrecovery.MultipartPart, u MultipartUpload) (objectrecovery.MultipartPartProof, ReplicaCommit, error) {
	var zero objectrecovery.MultipartPartProof
	part, err := s.readPart(u.ID, request.PartNumber)
	if errors.Is(err, ErrInvalidPart) {
		return zero, ReplicaCommit{}, ErrNoUpload
	}
	if err != nil {
		return zero, ReplicaCommit{}, err
	}
	attempt := part.Object.Headers.Values(objectrecovery.MultipartPartAttemptHeader)
	if part.Object.Key != u.Key || len(attempt) > 1 {
		return zero, ReplicaCommit{}, ErrCorrupt
	}
	if len(attempt) != 1 || attempt[0] != request.AttemptID {
		return zero, ReplicaCommit{}, ErrNoUpload
	}
	if _, cancelled := u.CancelledPartAttempts[request.AttemptID]; cancelled {
		return zero, ReplicaCommit{}, ErrCorrupt
	}
	if err := verifyReceiptBlob(filepath.Join(s.partPath(u.ID, part.Number), part.Object.ID+".data"), part.Object, false); err != nil {
		return zero, ReplicaCommit{}, err
	}
	source, err := partCopySource(part.Object)
	if err != nil {
		return zero, ReplicaCommit{}, err
	}
	var snapshot ReplicaCommit
	s.captureReplicaSnapshotLocked(&snapshot)
	return objectrecovery.MultipartPartProof{
		Version: 1, MultipartPart: request, Generation: u.Generation,
		Size: part.Object.Size, SHA256: part.Object.SHA256, ETag: part.Object.ETag, CopySource: source,
	}, snapshot, nil
}
