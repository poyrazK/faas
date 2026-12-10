package objectnode

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

const (
	replicaVerificationBatchSize = 128
	replicaVerificationRecordMax = 4 << 10
)

var (
	replicaVerificationBucket      = []byte("replica-preflight-verification-v1")
	replicaVerificationPositionKey = []byte(":position")
)

type replicaVerificationPosition struct {
	NodeID, StreamID, PrimaryID string
	Epoch                       int64
	AppliedSequence             int64
	AppliedHash                 string
	BaseSequence                int64
	BaseHash                    string
}

type replicaVerificationProof struct {
	Fingerprint scrubFingerprint
	Digest      string
	Seal        string
}

type replicaVerificationRecord struct {
	path  string
	proof replicaVerificationProof
}

type replicaVerificationCheckpoint struct {
	db       *bolt.DB
	scope    string
	pending  []replicaVerificationRecord
	nextSync time.Time
}

func verificationPosition(status ReplicationStatus) replicaVerificationPosition {
	return replicaVerificationPosition{
		NodeID: status.NodeID, StreamID: status.StreamID, PrimaryID: status.PrimaryID,
		Epoch: status.Epoch, AppliedSequence: status.AppliedSequence, AppliedHash: status.AppliedHash,
		BaseSequence: status.BaseSequence, BaseHash: status.BaseHash,
	}
}

func (s *Store) openReplicaVerificationCheckpoint(path string) (*replicaVerificationCheckpoint, error) {
	position := verificationPosition(s.replication.ReplicationStatus)
	db, err := openReplicaVerificationDB(path, s.root, position)
	if err != nil {
		return nil, fmt.Errorf("verification checkpoint %q: %w", path, err)
	}
	return &replicaVerificationCheckpoint{db: db, scope: scrubSeal(position)}, nil
}

func openReplicaVerificationDB(path, root string, position replicaVerificationPosition) (*bolt.DB, error) {
	path, err := replicaVerificationCheckpointPath(path, root)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := createReplicaVerificationDB(path, position); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return nil, err
	}
	if !privateReplicaVerificationFile(info) || info.Size() == 0 {
		return nil, fmt.Errorf("expected a populated, private regular checkpoint file: %w", ErrInvalid)
	}
	db, err := openPrivateReplicaVerificationDB(path, info)
	if err != nil {
		return nil, err
	}
	var saved replicaVerificationPosition
	err = db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(replicaVerificationBucket)
		if bucket == nil {
			return fmt.Errorf("unrecognized checkpoint format: %w", ErrInvalid)
		}
		body := bucket.Get(replicaVerificationPositionKey)
		if len(body) > replicaVerificationRecordMax || decodeBackupRecord(body, &saved) != nil {
			return fmt.Errorf("invalid checkpoint position: %w", ErrCorrupt)
		}
		if saved.NodeID != position.NodeID || saved.StreamID != position.StreamID {
			return fmt.Errorf("checkpoint belongs to a different follower or stream: %w", ErrInvalid)
		}
		return nil
	})
	if err == nil && saved != position {
		err = resetReplicaVerificationDB(db, position)
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func replicaVerificationCheckpointPath(path, root string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	protected, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	for dir := parent; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil {
			return "", err
		}
		if os.SameFile(info, protected) {
			return "", fmt.Errorf("checkpoint must be outside the follower directory: %w", ErrInvalid)
		}
		if dir == parent && (!info.IsDir() || info.Mode().Perm()&0o022 != 0) {
			return "", fmt.Errorf("checkpoint parent must be a directory writable only by its owner: %w", ErrInvalid)
		}
		if dir == filepath.Dir(dir) {
			return filepath.Join(parent, filepath.Base(path)), nil
		}
	}
}

func createReplicaVerificationDB(path string, position replicaVerificationPosition) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".replica-verify-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() { _ = os.Remove(temp) }()
	info, err := file.Stat()
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	db, err := openPrivateReplicaVerificationDB(temp, info)
	if err != nil {
		return err
	}
	if err := errors.Join(resetReplicaVerificationDB(db, position), db.Close()); err != nil {
		return err
	}
	if err := renameNoReplace(temp, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func openPrivateReplicaVerificationDB(path string, expected os.FileInfo) (*bolt.DB, error) {
	return bolt.Open(path, 0o600, &bolt.Options{Timeout: 200 * time.Millisecond, OpenFile: func(path string, flags int, mode os.FileMode) (*os.File, error) {
		file, err := os.OpenFile(path, (flags&^os.O_CREATE)|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, mode)
		if err != nil {
			return nil, err
		}
		info, err := file.Stat()
		if err != nil {
			return nil, errors.Join(err, file.Close())
		}
		if !privateReplicaVerificationFile(info) || !os.SameFile(info, expected) || (info.Size() == 0 && expected.Size() != 0) {
			return nil, errors.Join(ErrInvalid, file.Close())
		}
		return file, nil
	}})
}

func privateReplicaVerificationFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1 && info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0
}

func resetReplicaVerificationDB(db *bolt.DB, position replicaVerificationPosition) error {
	body, err := json.Marshal(position)
	if err != nil {
		return err
	}
	return db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(replicaVerificationBucket) != nil {
			if err := tx.DeleteBucket(replicaVerificationBucket); err != nil {
				return err
			}
		}
		bucket, err := tx.CreateBucket(replicaVerificationBucket)
		if err != nil {
			return err
		}
		return bucket.Put(replicaVerificationPositionKey, body)
	})
}

func (c *replicaVerificationCheckpoint) find(path string) (replicaVerificationProof, error) {
	var proof replicaVerificationProof
	err := c.db.View(func(tx *bolt.Tx) error {
		body := tx.Bucket(replicaVerificationBucket).Get([]byte(path))
		if len(body) != 0 && len(body) <= replicaVerificationRecordMax && decodeBackupRecord(body, &proof) == nil &&
			validScrubFindingID(proof.Digest) && proof.Seal == c.seal(path, proof) {
			return nil
		}
		proof = replicaVerificationProof{}
		return nil
	})
	return proof, err
}

func (c *replicaVerificationCheckpoint) seal(path string, proof replicaVerificationProof) string {
	proof.Seal = ""
	return scrubSeal(struct {
		Scope, Path string
		Proof       replicaVerificationProof
	}{c.scope, path, proof})
}

func matchesReplicaVerificationFile(path string, fingerprint scrubFingerprint) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1 && fingerprint != (scrubFingerprint{}) && scrubFileFingerprint(info) == fingerprint
}

func (c *replicaVerificationCheckpoint) record(path string, fingerprint scrubFingerprint, digest string) error {
	proof := replicaVerificationProof{Fingerprint: fingerprint, Digest: digest}
	proof.Seal = c.seal(path, proof)
	c.pending = append(c.pending, replicaVerificationRecord{path: path, proof: proof})
	if len(c.pending) >= replicaVerificationBatchSize || !time.Now().Before(c.nextSync) {
		return c.flush()
	}
	return nil
}

func (c *replicaVerificationCheckpoint) flush() error {
	if len(c.pending) == 0 {
		return nil
	}
	records := c.pending
	c.pending = nil
	err := c.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(replicaVerificationBucket)
		for _, record := range records {
			key := []byte(record.path)
			if bucket.Get(key) == nil {
				if bucket.Sequence() >= api.ObjectNodeBackupMaxEntries {
					continue
				}
				if _, err := bucket.NextSequence(); err != nil {
					return err
				}
			}
			body, err := json.Marshal(record.proof)
			if err != nil {
				return err
			}
			if err := bucket.Put(key, body); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("persist verification checkpoint %q: %w", c.db.Path(), err)
	}
	c.nextSync = time.Now().Add(time.Second)
	return nil
}
