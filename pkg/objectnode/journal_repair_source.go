package objectnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

// JournalRepairPrimarySource records the sampled primary and the retained
// journal entry that identified the exact replacement bytes.
type JournalRepairPrimarySource struct {
	ScrubRepairReplicaSource
	Epoch             int64  `json:"epoch"`
	BaseSequence      int64  `json:"base_sequence"`
	ReferenceSequence int64  `json:"reference_sequence"`
	ReferenceHash     string `json:"reference_hash"`
}

func (p *JournalRepairPrimarySource) valid() bool {
	return p != nil && p.ScrubRepairReplicaSource.valid() &&
		p.Epoch >= 1 && p.Epoch <= api.ObjectNodeReplicationMaxEpoch &&
		p.BaseSequence >= 0 && p.ReferenceSequence > p.BaseSequence && p.ReferenceSequence <= p.AppliedSequence &&
		validScrubFindingID(p.ReferenceHash) && (p.ReferenceSequence != p.AppliedSequence || p.ReferenceHash == p.AppliedHash)
}

// PrepareJournalRepairFromSource uses signed replication reads from a live
// primary to prepare a bundle for a follower's journal scrub finding.
func PrepareJournalRepairFromSource(ctx context.Context, source ReplicationSource, findingPath, bundleDir string) (JournalRepairBundle, error) {
	if err := ctx.Err(); err != nil {
		return JournalRepairBundle{}, err
	}
	if source == nil {
		return JournalRepairBundle{}, ErrInvalid
	}
	bundleDir, err := backupDestination(bundleDir)
	if err != nil {
		return JournalRepairBundle{}, err
	}
	finding, err := readExportedRepairFinding(findingPath)
	if err != nil {
		return JournalRepairBundle{}, err
	}
	if finding.Target.Kind != scrubJournalBlob || !finding.Replica.valid() || finding.Replica.StreamID != finding.Target.StreamID {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: expected a follower's current journal scrub finding: %w", ErrInvalid)
	}
	head, err := source.Head(ctx)
	if err != nil {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: read source status: %w", err)
	}
	if !validReplicationStatus(head) || head.Role != "primary" || head.Version < 2 ||
		head.StreamID != finding.Replica.StreamID || head.NodeID == finding.Replica.NodeID {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: source must be a primary in the finding's replication stream: %w", ErrReplicationFork)
	}
	if err := checkSourcePosition(ctx, source, head, finding.Replica.AppliedSequence, finding.Replica.AppliedHash); err != nil {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: verify the follower's journal position at the source: %w", err)
	}
	references, err := findPrimaryJournalRepairReferences(ctx, source, head, []ScrubTarget{finding.Target})
	if err != nil {
		return JournalRepairBundle{}, fmt.Errorf("object journal repair: find retained source reference: %w", err)
	}
	reference := references[finding.Target.SHA256]
	bundle := JournalRepairBundle{
		Version: journalRepairPrimaryVersion, FindingID: finding.ID, Target: finding.Target,
		Primary: &JournalRepairPrimarySource{
			ScrubRepairReplicaSource: ScrubRepairReplicaSource{
				StreamID: head.StreamID, NodeID: head.NodeID, AppliedSequence: head.AppliedSequence, AppliedHash: head.AppliedHash,
			},
			Epoch: head.Epoch, BaseSequence: head.BaseSequence,
			ReferenceSequence: reference.Sequence, ReferenceHash: reference.Hash,
		},
	}
	return publishJournalRepairBundle(ctx, bundleDir, bundle, func(path string) error {
		if err := backupSpace(filepath.Dir(path), finding.Target.Size); err != nil {
			return err
		}
		buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
		if err := downloadScrubRepairPayload(ctx, finding.Target, path, buffer, func(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
			return source.Blob(ctx, finding.Target.StreamID, finding.Target.SHA256, offset, length)
		}); err != nil {
			return err
		}
		return confirmPrimaryJournalRepairReferences(ctx, source, head, references)
	})
}

func findPrimaryJournalRepairReferences(ctx context.Context, source ReplicationSource, head ReplicationStatus, targets []ScrubTarget) (map[string]ScrubRepairJournalReference, error) {
	references, err := scanPrimaryJournalRepairReferences(ctx, source, head, targets)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		if _, found := references[target.SHA256]; !found {
			return nil, fmt.Errorf("payload %s has no retained source journal reference: %w", target.SHA256, ErrPrecondition)
		}
	}
	return references, nil
}

func scanPrimaryJournalRepairReferences(ctx context.Context, source ReplicationSource, head ReplicationStatus, targets []ScrubTarget) (map[string]ScrubRepairJournalReference, error) {
	remaining := make(map[string]int64, len(targets))
	for _, target := range targets {
		remaining[target.SHA256] = target.Size
	}
	references := make(map[string]ScrubRepairJournalReference, len(targets))
	previous := head.BaseHash
	sequence := head.BaseSequence + 1
	for len(remaining) > 0 && sequence <= head.AppliedSequence {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		limit := min(api.ObjectNodeReplicationBatch, int(head.AppliedSequence-sequence+1))
		entries, requested, err := fetchReplicationEntries(ctx, source, head.StreamID, sequence, limit, nil)
		if err != nil {
			return nil, err
		}
		if len(entries) == 0 || len(entries) > requested {
			return nil, ErrReplicationFork
		}
		for _, entry := range entries {
			if !validJournalEntry(entry) || !journalAuthority(entry, head) || entry.StreamID != head.StreamID ||
				entry.Sequence != sequence || entry.Previous != previous || sequence == head.AppliedSequence && entry.Hash != head.AppliedHash {
				return nil, ErrReplicationFork
			}
			if blob := entry.Blob; blob != nil {
				if size, wanted := remaining[blob.SHA256]; wanted {
					if size != blob.Size {
						return nil, ErrCorrupt
					}
					references[blob.SHA256] = ScrubRepairJournalReference{Sequence: entry.Sequence, Hash: entry.Hash}
					delete(remaining, blob.SHA256)
					if len(remaining) == 0 {
						break
					}
				}
			}
			previous, sequence = entry.Hash, sequence+1
		}
	}
	return references, nil
}

func confirmPrimaryJournalRepairReferences(ctx context.Context, source ReplicationSource, head ReplicationStatus, references map[string]ScrubRepairJournalReference) error {
	if len(references) == 0 {
		return nil
	}
	current, err := source.Head(ctx)
	if err != nil {
		return err
	}
	if !validReplicationStatus(current) || current.Role != "primary" || current.StreamID != head.StreamID ||
		current.NodeID != head.NodeID || current.Epoch != head.Epoch || current.BaseSequence < head.BaseSequence ||
		current.AppliedSequence < head.AppliedSequence || current.AppliedSequence == head.AppliedSequence && current.AppliedHash != head.AppliedHash {
		return ErrReplicationFork
	}
	return verifyPrimaryJournalRepairReferences(ctx, source, current, references)
}

func verifyPrimaryJournalRepairReferences(ctx context.Context, source ReplicationSource, current ReplicationStatus, references map[string]ScrubRepairJournalReference) error {
	for digest, reference := range references {
		if reference.Sequence <= current.BaseSequence {
			return fmt.Errorf("source journal reference for %s was pruned during transfer: %w", digest, ErrPrecondition)
		}
		entry, err := source.Entry(ctx, current.StreamID, reference.Sequence)
		if errors.Is(err, ErrReplicaReseed) {
			return fmt.Errorf("source journal reference for %s was pruned during transfer: %w", digest, ErrPrecondition)
		}
		if err != nil {
			return err
		}
		if !validJournalEntry(entry) || entry.StreamID != current.StreamID || entry.Sequence != reference.Sequence || entry.Hash != reference.Hash {
			return ErrReplicationFork
		}
	}
	return nil
}
