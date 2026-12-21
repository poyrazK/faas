package objectnode

import (
	"context"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

func (s *Store) validateReplicationCatalog(ctx context.Context, allowFollower bool, visit directoryVisitor, checkPayload catalogPayloadCheck) error {
	return s.validateSettledReplicationJournal(ctx, allowFollower, visit, func(entry JournalEntry) error {
		return s.validateReplicationPayload(entry, checkPayload)
	})
}

func (s *Store) validateReplicationPayload(entry JournalEntry, checkPayload catalogPayloadCheck) error {
	blob := entry.Blob
	if blob == nil {
		return nil
	}
	path := "replication/blobs/" + blob.SHA256 + ".data"
	if checkPayload != nil {
		return checkPayload(path, blob.Size)
	}
	info, err := os.Lstat(filepath.Join(s.root, path))
	if err != nil || !info.Mode().IsRegular() || info.Size() != blob.Size {
		return &os.PathError{Op: "validate retained payload", Path: path, Err: ErrCorrupt}
	}
	return nil
}

// Validate retained history without opening the payload files. The visitor
// controls which referenced payloads the caller needs to inspect.
func (s *Store) validateSettledReplicationJournal(ctx context.Context, allowFollower bool, visit directoryVisitor, visitEntry func(JournalEntry) error) error {
	state, err := s.readReplicationState()
	if err != nil {
		return err
	}
	if state.Role != "primary" && (!allowFollower || state.Role != "follower") || state.ReceivedSequence != state.AppliedSequence {
		return ErrCorrupt
	}
	s.replication = &state
	if state.Checkpoint != nil && state.Checkpoint.Pruning {
		return ErrCorrupt
	}
	return s.validateRetainedReplicationJournal(ctx, state.AppliedSequence, visit, visitEntry)
}

// through is the last on-disk record. A follower can have one record beyond
// its received checkpoint if replay was interrupted during publication.
func (s *Store) validateRetainedReplicationJournal(ctx context.Context, through int64, visit directoryVisitor, visitEntry func(JournalEntry) error) error {
	state := s.replication
	for _, dir := range []string{"log", "blobs", "transfer"} {
		info, err := os.Lstat(s.replicationPath(dir))
		if err != nil || !info.IsDir() {
			return ErrCorrupt
		}
	}
	var records int64
	if err := visit(s.replicationPath("log"), func(_ os.DirEntry) error {
		records++
		if records > through-state.BaseSequence {
			return ErrCorrupt
		}
		return ctx.Err()
	}); err != nil {
		return err
	}
	if records != through-state.BaseSequence {
		return ErrCorrupt
	}
	previous, epoch := state.BaseHash, int64(1)
	for sequence := state.BaseSequence + 1; sequence <= through; sequence++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		e, err := s.readJournal(sequence)
		if err != nil || e.Previous != previous || journalEpoch(e) < epoch {
			return ErrCorrupt
		}
		previous, epoch = e.Hash, journalEpoch(e)
		if sequence == state.AppliedSequence && e.Hash != state.AppliedHash ||
			sequence == state.ReceivedSequence && e.Hash != state.ReceivedHash {
			return ErrCorrupt
		}
		if visitEntry != nil {
			if err := visitEntry(e); err != nil {
				return err
			}
		}
	}
	if err := s.validatePromotionPosition(); err != nil {
		return err
	}
	if err := s.validateDurabilityPosition(); err != nil {
		return err
	}
	return s.validateFollowerPositions()
}

// BootstrapReplica binds a verified snapshot to its exact primary stream and
// position. Format-4 restores are always fenced followers, including via restore.
func BootstrapReplica(ctx context.Context, backup, destination string) (BackupInfo, error) {
	info, err := readBackupInfo(backup)
	if err != nil {
		return BackupInfo{}, err
	}
	if info.FormatVersion < 4 {
		return BackupInfo{}, ErrReplicationOff
	}
	return RestoreBackup(ctx, backup, destination)
}

func prepareReplicaBootstrap(stage string) (*Store, error) {
	s, err := lockStore(stage)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Store, error) { _ = s.Close(); return nil, err }
	state, err := s.readReplicationState()
	if err != nil {
		return fail(err)
	}
	if state.Role != "primary" || state.ReceivedSequence != state.AppliedSequence {
		return fail(ErrCorrupt)
	}
	// The baseline already contains all applied catalog changes. Old journal
	// payloads are unnecessary on this non-serving follower and cannot establish
	// authority for promotion or downstream replication.
	for _, dir := range []string{"log", "blobs", "transfer"} {
		if err = os.RemoveAll(s.replicationPath(dir)); err != nil {
			return fail(err)
		}
		if err = os.Mkdir(s.replicationPath(dir), 0o700); err != nil {
			return fail(err)
		}
	}
	state.Role, state.BaseSequence, state.BaseHash = "follower", state.AppliedSequence, state.AppliedHash
	state.Version, state.Epoch, state.PrimaryID, state.NodeID = 2, replicationEpoch(state.ReplicationStatus), state.NodeID, uuid.NewString()
	state.Checkpoint, state.Followers = nil, nil
	state.Durability = nil // The snapshot never clones the primary's acknowledgement authority.
	if err = s.saveReplicationState(state); err != nil {
		return fail(err)
	}
	if err = syncDirectory(filepath.Join(stage, "replication")); err != nil {
		return fail(err)
	}
	return s, nil
}
