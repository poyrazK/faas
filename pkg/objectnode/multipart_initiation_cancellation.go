package objectnode

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

// CancelMultipartInitiation decides an expired admission under the same lock
// as native creation. An aborted session record permanently closes the receipt
// until normal terminal settlement and the replay barrier allow collection.
func (s *Store) CancelMultipartInitiation(request objectrecovery.MultipartInitiationCancellation) (objectrecovery.MultipartInitiationProof, ReplicaCommit, error) {
	var zero objectrecovery.MultipartInitiationProof
	issued, bounded := objectrecovery.IssuedAt(request.ReceiptID)
	if !bounded || !ValidBucket(request.Bucket) || !validKey(request.Key) || !request.ExpiresAt.After(issued) {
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
	if err := s.requireCatalogIndex(); err != nil {
		return zero, ReplicaCommit{}, err
	}
	b, err := s.bucket(request.Bucket)
	if err != nil {
		return zero, ReplicaCommit{}, err
	}
	id := objectmultipart.NativeUploadID(request.ReceiptID)
	u, err := s.readMultipart(id)
	switch {
	case err == nil:
		if u.ReceiptID != request.ReceiptID || u.Bucket != b.Name || u.Generation != b.Generation || u.Key != request.Key {
			return zero, ReplicaCommit{}, ErrReceiptReuse
		}
		switch u.Status {
		case multipartActive, multipartExpired, multipartAborted:
		default:
			return zero, ReplicaCommit{}, ErrReceiptReuse
		}
	case errors.Is(err, ErrNoUpload):
		if _, err := s.readReceipt(request.ReceiptID); !errors.Is(err, ErrNoReceipt) {
			if err != nil {
				return zero, ReplicaCommit{}, err
			}
			return zero, ReplicaCommit{}, ErrReceiptReuse
		}
		// A receipt beyond the first-use window may have been collected
		// after settlement. Absence alone cannot recreate its history.
		if err := s.checkNewReceiptID(request.ReceiptID); err != nil {
			return zero, ReplicaCommit{}, err
		}
		u = MultipartUpload{
			Version: 1, ID: id, ReceiptID: request.ReceiptID, Bucket: b.Name, Generation: b.Generation, Key: request.Key,
			Status: multipartAborted, CreatedAt: issued, ExpiresAt: request.ExpiresAt.UTC(),
			Headers: http.Header{http.CanonicalHeaderKey(MultipartMetadataHeader): {request.ReceiptID}}, MaxBytes: api.MaxObjectUploadBytes,
		}
		if err := s.writeCancelledMultipartInitiation(u); err != nil {
			return zero, ReplicaCommit{}, err
		}
	default:
		return zero, ReplicaCommit{}, err
	}
	proof, snapshot := s.multipartInitiationProofLocked(request.MultipartInitiation, u)
	return proof, snapshot, nil
}

func (s *Store) writeCancelledMultipartInitiation(u MultipartUpload) error {
	dir := s.multipartPath(u.ID)
	// Parts without their session record indicate a damaged catalog.
	if err := visitDirectory(filepath.Join(dir, "parts"), func(os.DirEntry) error { return ErrCorrupt }); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(dir)); err != nil {
		return err
	}
	return s.writeMultipart(u)
}

func (s *Store) multipartInitiationProofLocked(request objectrecovery.MultipartInitiation, u MultipartUpload) (objectrecovery.MultipartInitiationProof, ReplicaCommit) {
	proof := objectrecovery.MultipartInitiationProof{
		Version: 1, MultipartInitiation: request, UploadID: u.ID, Generation: u.Generation,
		Status: objectrecovery.MultipartInitiationActive,
	}
	switch {
	case u.Status == multipartAborted:
		proof.Status = objectrecovery.MultipartInitiationCancelled
	case u.Status == multipartExpired || !u.ExpiresAt.After(time.Now()):
		proof.Status = objectrecovery.MultipartInitiationExpired
	}
	var snapshot ReplicaCommit
	s.captureReplicaSnapshotLocked(&snapshot)
	return proof, snapshot
}
