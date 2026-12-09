package objectnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ScrubRepairPrimarySource records the live primary sampled for a repair batch.
type ScrubRepairPrimarySource struct {
	ScrubRepairReplicaSource
	Epoch int64 `json:"epoch"`
}

func (p *ScrubRepairPrimarySource) valid() bool {
	return p != nil && p.ScrubRepairReplicaSource.valid() && p.Epoch >= 1 && p.Epoch <= api.ObjectNodeReplicationMaxEpoch
}

func scrubRepairPrimaryPosition(head ReplicationStatus) ScrubRepairPrimarySource {
	return ScrubRepairPrimarySource{
		ScrubRepairReplicaSource: ScrubRepairReplicaSource{
			StreamID: head.StreamID, NodeID: head.NodeID, AppliedSequence: head.AppliedSequence, AppliedHash: head.AppliedHash,
		},
		Epoch: head.Epoch,
	}
}

// PrepareScrubRepairBatchFromSource reads exact payloads from a live primary
// for the findings of one paused follower.
func PrepareScrubRepairBatchFromSource(ctx context.Context, source *HTTPReplicationSource, findingsPath, bundleDir string, limits ScrubRepairBatchLimits) (ScrubRepairBatch, error) {
	return PrepareScrubRepairBatchFromSourceWithCheckpoint(ctx, source, findingsPath, bundleDir, "", limits)
}

// PrepareScrubRepairBatchFromSourceWithCheckpoint retains verified transfer
// progress in a private directory across failures. An empty directory argument
// selects transient staging.
func PrepareScrubRepairBatchFromSourceWithCheckpoint(ctx context.Context, source *HTTPReplicationSource, findingsPath, bundleDir, checkpointDir string, limits ScrubRepairBatchLimits) (ScrubRepairBatch, error) {
	if err := ctx.Err(); err != nil {
		return ScrubRepairBatch{}, err
	}
	if source == nil {
		return ScrubRepairBatch{}, ErrInvalid
	}
	selection, err := readScrubRepairBatchFindings(findingsPath, limits, true)
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	return preparePrimaryScrubRepairBatch(ctx, source, bundleDir, checkpointDir, selection, nil)
}

func preparePrimaryScrubRepairBatch(ctx context.Context, source *HTTPReplicationSource, bundleDir, checkpointDir string, selection scrubRepairBatchSelection, expected *ScrubRepairPrimarySource) (ScrubRepairBatch, error) {
	bundleDir, err := resolveBackupDestination(bundleDir)
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	var checkpoint *scrubRepairCheckpoint
	if checkpointDir != "" {
		checkpoint, err = openScrubRepairCheckpoint(checkpointDir, bundleDir, selection)
		if err != nil {
			return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: open checkpoint: %w", err)
		}
		defer func() { _ = checkpoint.lock.Close() }()
	}
	if _, err := os.Lstat(bundleDir); err == nil {
		if checkpoint != nil {
			return checkpoint.publishedBundle(ctx)
		}
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: bundle destination already exists: %w", os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return ScrubRepairBatch{}, err
	}
	head, err := source.Head(ctx)
	if err != nil {
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: read source status: %w", err)
	}
	followerID, err := verifyScrubRepairFollower(ctx, source, head, selection.findings)
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	primary := scrubRepairPrimaryPosition(head)
	if expected != nil && !scrubRepairPrimaryMatches(expected, &primary) {
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: primary identity or position changed: %w", ErrReplicationFork)
	}
	prepared := ScrubRepairBatch{
		Version: scrubRepairPrimaryBatchVersion, Primary: &primary, FollowerID: followerID,
		Entries: selection.entries, Bytes: selection.bytes,
	}
	request := ReplicationRepairRequest{Primary: primary}
	var journalTargets []ScrubTarget
	for _, entry := range prepared.Entries {
		if entry.Target.Kind == scrubJournalBlob {
			journalTargets = append(journalTargets, entry.Target)
		} else {
			request.Targets = append(request.Targets, entry.Target)
		}
	}
	var references map[string]ScrubRepairJournalReference
	resume := checkpoint != nil && checkpoint.plan.Version != 0
	if resume {
		prepared = checkpoint.plan.Batch
		if expected != nil && !scrubRepairPrimaryMatches(expected, prepared.Primary) {
			return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: checkpoint does not match the planned primary: %w", ErrReplicationFork)
		}
		references, err = resumePrimaryRepairBatch(ctx, source, head, followerID, prepared)
		if err != nil {
			return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: verify checkpoint source: %w", err)
		}
	} else {
		references, err = findPrimaryJournalRepairReferences(ctx, source, head, journalTargets)
		if err != nil {
			return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: find retained source references: %w", err)
		}
		prepared.setJournalReferences(head.BaseSequence, references)
	}
	if err := source.checkRepairObjects(ctx, request); err != nil {
		return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: check source catalog: %w", err)
	}
	stagePayloads := func(stage string) error {
		buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
		for i, entry := range prepared.Entries {
			path := filepath.Join(stage, entry.FindingID+".data")
			reader := primaryBatchRangeReader(source, primary, entry.Target)
			var err error
			if checkpoint == nil {
				err = downloadScrubRepairPayload(ctx, entry.Target, path, buffer, reader)
			} else {
				err = checkpoint.stagePayload(ctx, i, entry.Target, path, buffer, reader)
			}
			if err != nil {
				return fmt.Errorf("object scrub repair batch: download source blob for %s: %w", entry.FindingID, err)
			}
		}
		if err := source.checkRepairObjects(ctx, request); err != nil {
			return fmt.Errorf("object scrub repair batch: recheck source catalog: %w", err)
		}
		if err := confirmPrimaryJournalRepairReferences(ctx, source, head, references); err != nil {
			return fmt.Errorf("object scrub repair batch: recheck source journal: %w", err)
		}
		return nil
	}
	if checkpoint == nil {
		if err := backupSpace(filepath.Dir(bundleDir), selection.bytes); err != nil {
			return ScrubRepairBatch{}, err
		}
		return publishScrubRepairBatch(ctx, bundleDir, prepared, stagePayloads)
	}
	if !resume {
		if err := checkpoint.savePlan(bundleDir, selection, prepared); err != nil {
			return ScrubRepairBatch{}, fmt.Errorf("object scrub repair batch: save checkpoint plan: %w", err)
		}
	}
	return checkpoint.publish(ctx, stagePayloads)
}

func (batch *ScrubRepairBatch) setJournalReferences(base int64, references map[string]ScrubRepairJournalReference) {
	if len(references) == 0 {
		return
	}
	batch.Version, batch.JournalBaseSequence = scrubRepairMixedBatchVersion, base
	for i, entry := range batch.Entries {
		if ref, ok := references[entry.Target.SHA256]; ok && entry.Target.Kind == scrubJournalBlob {
			batch.Entries[i].JournalReference = &ref
		}
	}
}

func resumePrimaryRepairBatch(ctx context.Context, source ReplicationSource, head ReplicationStatus, followerID string, saved ScrubRepairBatch) (map[string]ScrubRepairJournalReference, error) {
	primary := saved.Primary
	if followerID != saved.FollowerID || head.StreamID != primary.StreamID || head.NodeID != primary.NodeID || head.Epoch != primary.Epoch ||
		head.BaseSequence < saved.JournalBaseSequence {
		return nil, ErrReplicationFork
	}
	if err := checkSourcePosition(ctx, source, head, primary.AppliedSequence, primary.AppliedHash); err != nil {
		return nil, err
	}
	references := make(map[string]ScrubRepairJournalReference)
	for _, entry := range saved.Entries {
		if entry.JournalReference != nil {
			references[entry.Target.SHA256] = *entry.JournalReference
		}
	}
	return references, verifyPrimaryJournalRepairReferences(ctx, source, head, references)
}

func primaryBatchRangeReader(source *HTTPReplicationSource, primary ScrubRepairPrimarySource, target ScrubTarget) scrubRepairRangeReader {
	if target.Kind == scrubJournalBlob {
		return func(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
			return source.Blob(ctx, target.StreamID, target.SHA256, offset, length)
		}
	}
	request := ReplicationRepairRequest{Primary: primary, Targets: []ScrubTarget{target}}
	return func(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
		request.Offset, request.Length = offset, length
		return source.readRepairObjects(ctx, request)
	}
}

func verifyScrubRepairFollower(ctx context.Context, source ReplicationSource, head ReplicationStatus, findings []ScrubFindingView) (string, error) {
	if !validReplicationStatus(head) || head.Version < 2 || head.Role != "primary" {
		return "", fmt.Errorf("object scrub repair batch: expected a live primary: %w", ErrReplicationFork)
	}
	return verifyScrubRepairFindings(head, findings, func(sequence int64, hash string) error {
		return checkSourcePosition(ctx, source, head, sequence, hash)
	})
}

func verifyScrubRepairFindings(head ReplicationStatus, findings []ScrubFindingView, checkPosition func(int64, string) error) (string, error) {
	follower, err := scrubRepairFindingsFollower(findings)
	if err != nil {
		return "", err
	}
	if follower.StreamID != head.StreamID || follower.NodeID == head.NodeID {
		return "", fmt.Errorf("object scrub repair batch: expected findings from another follower in the source's replication stream: %w", ErrReplicationFork)
	}
	verified := make(map[ScrubRepairReplicaSource]bool)
	for _, finding := range findings {
		position := finding.Replica
		if verified[*position] {
			continue
		}
		if err := checkPosition(position.AppliedSequence, position.AppliedHash); err != nil {
			return "", fmt.Errorf("object scrub repair batch: verify follower position: %w", err)
		}
		verified[*position] = true
	}
	return follower.NodeID, nil
}

func scrubRepairFindingsFollower(findings []ScrubFindingView) (ScrubRepairReplicaSource, error) {
	if len(findings) == 0 || !findings[0].Replica.valid() {
		return ScrubRepairReplicaSource{}, fmt.Errorf("object scrub repair batch: expected findings from a follower: %w", ErrInvalid)
	}
	follower := *findings[0].Replica
	for _, finding := range findings {
		position := finding.Replica
		if !position.valid() {
			return ScrubRepairReplicaSource{}, fmt.Errorf("object scrub repair batch: expected findings from a follower: %w", ErrInvalid)
		}
		if position.StreamID != follower.StreamID || position.NodeID != follower.NodeID {
			return ScrubRepairReplicaSource{}, fmt.Errorf("object scrub repair batch: expected findings from one follower: %w", ErrReplicationFork)
		}
		if finding.Target.Kind == scrubJournalBlob && finding.Target.StreamID != follower.StreamID {
			return ScrubRepairReplicaSource{}, fmt.Errorf("object scrub repair batch: journal finding belongs to a different stream: %w", ErrReplicationFork)
		}
	}
	return follower, nil
}

const ReplicationRepairObjects = "repair-objects"

// ReplicationRepairRequest verifies a set of current catalog entries under one
// read lock. A positive Length also opens one exact immutable blob for reading.
type ReplicationRepairRequest struct {
	Primary ScrubRepairPrimarySource `json:"primary"`
	Targets []ScrubTarget            `json:"targets"`
	Offset  int64                    `json:"offset"`
	Length  int64                    `json:"length"`
}

func (r ReplicationRepairRequest) valid() bool {
	if !r.Primary.valid() || len(r.Targets) == 0 || len(r.Targets) > maxScrubRepairBatchObjects ||
		r.Offset < 0 || r.Length < 0 || r.Length > api.ObjectNodeReplicationChunkBytes {
		return false
	}
	if r.Length == 0 && r.Offset != 0 ||
		r.Length > 0 && (len(r.Targets) != 1 || r.Offset > r.Targets[0].Size || r.Length > r.Targets[0].Size-r.Offset) {
		return false
	}
	for _, target := range r.Targets {
		if !validScrubRepairCatalogTarget(target) {
			return false
		}
	}
	return true
}

// OpenReplicationRepair checks the sampled authority and opens catalog blobs
// while their current identities are protected by the catalog lock. For an
// identity check without a range it verifies availability and returns nil.
func (s *Store) OpenReplicationRepair(ctx context.Context, request ReplicationRepairRequest) (*os.File, error) {
	if !request.valid() {
		return nil, ErrInvalid
	}
	s.life.RLock()
	defer s.life.RUnlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkReplicationRepairPrimary(request.Primary); err != nil {
		return nil, err
	}
	at := time.Now()
	for _, target := range request.Targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := s.openReplicationRepairBlob(target, at)
		if err != nil {
			return nil, err
		}
		if request.Length > 0 {
			return file, nil
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (s *Store) checkReplicationRepairPrimary(primary ScrubRepairPrimarySource) error {
	if s.closed {
		return ErrClosed
	}
	if s.replicationDirty || s.authorityDirty {
		return ErrCorrupt
	}
	current := s.replication
	if current == nil || current.Role != "primary" || current.StreamID != primary.StreamID ||
		current.NodeID != primary.NodeID || current.Epoch != primary.Epoch || current.AppliedSequence < primary.AppliedSequence ||
		current.AppliedSequence == primary.AppliedSequence && current.AppliedHash != primary.AppliedHash {
		return ErrReplicationFork
	}
	return nil
}

func (s *Store) openReplicationRepairBlob(target ScrubTarget, at time.Time) (*os.File, error) {
	path, err := s.scrubRepairBlobPath(target, at)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrPrecondition
	}
	if err != nil {
		return nil, err
	}
	file, err := openBackupFile(path)
	if err != nil {
		return nil, fmt.Errorf("open catalog payload: %w", errors.Join(ErrCorrupt, err))
	}
	info, err := file.Stat()
	if err != nil || info.Size() != target.Size {
		_ = file.Close()
		return nil, ErrCorrupt
	}
	return file, nil
}
