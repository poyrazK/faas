package objectnode

import "context"

const scrubJournalBlob = "journal_blob"

// Called under the catalog lock. The index supplies the size from the journal,
// so a missing or shortened file still becomes a scrub target.
func (s *Store) scrubJournalTargets(ctx context.Context, appendTarget func(ScrubTarget) error) error {
	if s.replication == nil {
		return nil
	}
	index, err := s.scrubJournalIndex()
	if err != nil {
		return err
	}
	base, stream := s.replication.BaseSequence, s.replication.StreamID
	for digest, ref := range index.refs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ref.lastSequence <= base {
			continue
		}
		target := ScrubTarget{Kind: scrubJournalBlob, StreamID: stream, BlobID: digest, SHA256: digest, Size: ref.size}
		if err := appendTarget(target); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) scrubJournalTargetCurrent(target ScrubTarget) (bool, error) {
	if s.replication == nil || s.replication.StreamID != target.StreamID {
		return false, nil
	}
	index, err := s.scrubJournalIndex()
	if err != nil {
		return false, err
	}
	ref := index.refs[target.SHA256]
	// Compaction publishes the new floor before removing files and crediting
	// the index. Only a reference above that floor is still replayable.
	if ref.lastSequence <= s.replication.BaseSequence {
		return false, nil
	}
	if ref.size != target.Size {
		return false, ErrCorrupt
	}
	return true, nil
}

func (s *Store) scrubJournalIndex() (*journalRetentionIndex, error) {
	index := s.retentionIndex
	if s.replicationDirty || s.authorityDirty || s.replication.ReceivedSequence != s.replication.AppliedSequence ||
		index == nil || !index.valid || index.through != s.replication.AppliedSequence {
		return nil, ErrCorrupt
	}
	return index, nil
}
