package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

const (
	bucketBackupCleanupBatchSize = 64
	// JSON can encode each byte of a 1024-byte version ID as six bytes.
	// Leave room for all 64 escaped IDs, keys, timestamps, and outcome fields.
	bucketBackupCleanupBatchMax = 512 << 10
)

type bucketBackupCleanupProgress struct {
	outcomes     []bucketBackupVersionDeletionOutcome
	checkpointed int
}

type bucketBackupCleanupRecheck struct {
	outcome bucketBackupVersionDeletionOutcome
	err     error
}

func (p bucketBackupVersionCandidate) deletion() bucketBackupVersionDeletion {
	return bucketBackupVersionDeletion{Key: p.Key, VersionID: p.VersionID}
}

func (j bucketBackupVersionCleanupJournal) payloadBatchKey(batch int) string {
	return fmt.Sprintf("%sprogress/%04d.json", j.base, batch)
}

func (j bucketBackupVersionCleanupJournal) savePayloadBatch(ctx context.Context, batch int, outcomes []bucketBackupVersionDeletionOutcome) error {
	if err := j.checkGuard(ctx); err != nil {
		return err
	}
	saved, err := saveBucketBackupRecord(ctx, j.store, j.payloadBatchKey(batch), outcomes, bucketBackupCleanupBatchMax)
	if err != nil {
		return err
	}
	if !slices.Equal(saved, outcomes) {
		return errors.New("cleanup progress differs from the verified outcomes")
	}
	return nil
}

// Each immutable batch was written after confirming absence and recording all
// its outcomes. A retry still checks the fresh inventory before accepting it.
func (j bucketBackupVersionCleanupJournal) loadPayloadBatches(ctx context.Context, payloads []bucketBackupVersionCandidate,
	listed map[bucketBackupPayloadVersion]bool, progress *bucketBackupCleanupProgress,
) error {
	for progress.checkpointed < len(payloads) {
		offset := progress.checkpointed
		batch := offset / bucketBackupCleanupBatchSize
		reviewed := payloads[offset:min(offset+bucketBackupCleanupBatchSize, len(payloads))]
		outcomes, _, err := readBucketBackupRecord[[]bucketBackupVersionDeletionOutcome](ctx, j.store, j.payloadBatchKey(batch), bucketBackupCleanupBatchMax)
		if errors.Is(err, s3backup.ErrMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(outcomes) != len(reviewed) {
			return errors.New("cleanup progress does not match the reviewed batch")
		}
		for i, payload := range reviewed {
			if !outcomes[i].matches(payload.deletion()) || listed[bucketBackupPayloadVersion{payload.Key, payload.VersionID}] {
				return fmt.Errorf("cleanup progress does not match the observed version of %q", payload.Key)
			}
		}
		copy(progress.outcomes[progress.checkpointed:], outcomes)
		progress.checkpointed += len(outcomes)
	}
	return nil
}

// A retry can also encounter outcomes written before checkpoints were
// supported, or deletions in a partially completed batch.
func (j bucketBackupVersionCleanupJournal) recoverAbsentPayload(ctx context.Context, deletion bucketBackupVersionDeletion,
) (bucketBackupVersionDeletionOutcome, error) {
	requested, err := j.requested(ctx, deletion)
	if err != nil {
		return bucketBackupVersionDeletionOutcome{}, err
	}
	if !requested {
		return bucketBackupVersionDeletionOutcome{}, fmt.Errorf("payload %q version %q disappeared before its deletion was journaled", deletion.Key, deletion.VersionID)
	}
	outcome, _, err := j.readOutcome(ctx, deletion)
	return outcome, err
}
