package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

const bucketBackupRetiredIndexMax = 16 << 20

type bucketBackupRetiredIndex struct {
	runs map[string]bucketBackupRetentionRun
	etag string
}

func bucketBackupRetiredIndexKey(name string) string {
	return bucketBackupPolicyKey(name) + "cleanup/reclaimed-runs.json"
}

func readBucketBackupRetiredIndex(ctx context.Context, target bucketBackupRecordReader, name string) (bucketBackupRetiredIndex, error) {
	runs, etag, err := readBucketBackupRecord[map[string]bucketBackupRetentionRun](ctx, target,
		bucketBackupRetiredIndexKey(name), bucketBackupRetiredIndexMax)
	if errors.Is(err, s3backup.ErrMissing) {
		return bucketBackupRetiredIndex{}, nil
	}
	if err != nil {
		return bucketBackupRetiredIndex{}, fmt.Errorf("read reclaimed backup index: %w", err)
	}
	for id, run := range runs {
		if !validBucketUploadID(id) || run.RunID != id || run.BackupID != bucketBackupPolicyID(name, id) ||
			run.State != "retired" || run.CapturedAt.IsZero() || run.SnapshotSHA256 != "" ||
			!validBucketFileHash(run.ManifestSHA256) || !s3backup.ValidVersionID(run.ManifestVersionID) ||
			!s3backup.ValidVersionID(run.ArchiveVersionID) {
			return bucketBackupRetiredIndex{}, errors.New("invalid run in reclaimed backup index")
		}
	}
	if runs == nil || !s3backup.ValidExactETag(etag) {
		return bucketBackupRetiredIndex{}, errors.New("invalid reclaimed backup index")
	}
	return bucketBackupRetiredIndex{runs: runs, etag: etag}, nil
}

func bucketBackupRetiredIndexContext(ctx context.Context) (context.Context, context.CancelFunc) {
	budget := 2 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/10)
	}
	return context.WithTimeout(ctx, budget)
}

// Limit optional indexing to a small fraction of the remaining apply window.
// The guarded inventory already proved the deletions selected by this plan.
func (j bucketBackupVersionCleanupJournal) warmRetiredIndex(ctx context.Context, report bucketBackupRetentionReport) {
	if len(report.reclaimed) == 0 && len(report.archiveIndexCandidates) == 0 {
		return
	}
	warmCtx, cancel := bucketBackupRetiredIndexContext(ctx)
	defer cancel()
	reclaimed := report.reclaimed
	empty := readBucketBackupRetentionBatch(report.archiveIndexCandidates, func(run *observedBucketBackupRun) bool {
		present, err := listBucketBackupArchivedPayloads(warmCtx, j.store, run, true)
		return err == nil && len(present) == 0
	})
	for i, verified := range empty {
		if verified {
			reclaimed = append(reclaimed, report.archiveIndexCandidates[i].bucketBackupRetentionRun)
		}
	}
	// A failed cache write leaves the receipts and archives available.
	_ = j.saveRetiredIndex(warmCtx, report.archiveIndex, reclaimed)
}

// Only exact-version archives qualify. Their original manifest version is
// permanently absent and a scheduled retry cannot publish that run again.
// The index is an optimization for scans. The archived manifest and its
// retirement receipt remain the source of evidence for a selected run.
func (j bucketBackupVersionCleanupJournal) saveRetiredIndex(ctx context.Context, index bucketBackupRetiredIndex,
	reclaimed []bucketBackupRetentionRun,
) error {
	if len(reclaimed) == 0 {
		return nil
	}
	runs := make(map[string]bucketBackupRetentionRun, len(index.runs)+len(reclaimed))
	maps.Copy(runs, index.runs)
	for _, run := range reclaimed {
		runs[run.RunID] = run
	}
	raw, err := json.Marshal(runs)
	if err != nil {
		return err
	}
	if len(raw) > bucketBackupRetiredIndexMax {
		return nil
	}
	if err := j.checkGuard(ctx); err != nil {
		return err
	}
	key := bucketBackupRetiredIndexKey(j.policy)
	var putErr error
	if index.etag == "" {
		putErr = j.store.Put(ctx, key, bytes.NewReader(raw), int64(len(raw)))
	} else {
		putErr = j.store.Replace(ctx, key, index.etag, bytes.NewReader(raw), int64(len(raw)))
	}
	confirmed, err := readBucketBackupRetiredIndex(ctx, j.store, j.policy)
	if err != nil || !maps.Equal(confirmed.runs, runs) {
		return errors.Join(putErr, err, errors.New("could not confirm the reclaimed backup index"))
	}
	return nil
}
