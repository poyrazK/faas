package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sort"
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
	candidates := j.nextRetiredIndexCandidates(warmCtx, report.archiveIndexCandidates)
	// Reserve time for publishing the archives that were verified, even
	// when some listings consume their entire probe window.
	deadline, _ := warmCtx.Deadline()
	probeCtx, stopProbes := context.WithTimeout(warmCtx, time.Until(deadline)/2)
	empty := readBucketBackupRetentionBatch(candidates, func(run *observedBucketBackupRun) bool {
		present, err := listBucketBackupArchivedPayloads(probeCtx, j.store, run, true)
		return err == nil && len(present) == 0
	})
	stopProbes()
	for i, verified := range empty {
		if verified {
			reclaimed = append(reclaimed, candidates[i].bucketBackupRetentionRun)
		}
	}
	// A failed cache write leaves the receipts and archives available.
	_ = j.saveRetiredIndex(warmCtx, report.archiveIndex, reclaimed)
}

// Advance the cursor before probing. A slow or unreadable archive can consume
// the probe budget without keeping the next apply on the same candidates.
func (j bucketBackupVersionCleanupJournal) nextRetiredIndexCandidates(ctx context.Context,
	candidates []*observedBucketBackupRun,
) []*observedBucketBackupRun {
	if len(candidates) <= bucketBackupRetentionParallelism {
		return candidates
	}
	key := bucketBackupPolicyKey(j.policy) + "cleanup/reclaimed-scan-cursor.json"
	cursor, etag, err := readBucketBackupRecord[string](ctx, j.store, key, bucketBackupPolicyRecordMax)
	start := 0
	switch {
	case err == nil && validBucketUploadID(cursor) && s3backup.ValidExactETag(etag):
		// The retention scan collects candidates in run ID order.
		start = sort.Search(len(candidates), func(i int) bool { return candidates[i].RunID > cursor }) % len(candidates)
	case errors.Is(err, s3backup.ErrMissing):
		etag = ""
	default:
		// The index remains useful on destinations that deny cursor storage.
		return retiredIndexCandidateWindow(candidates, rand.IntN(len(candidates)))
	}
	batch := retiredIndexCandidateWindow(candidates, start)
	raw, _ := json.Marshal(batch[len(batch)-1].RunID)
	if err := j.checkGuard(ctx); err != nil {
		return nil
	}
	if err := j.putRecord(ctx, key, etag, raw); err != nil {
		return retiredIndexCandidateWindow(candidates, rand.IntN(len(candidates)))
	}
	return batch
}

func retiredIndexCandidateWindow(candidates []*observedBucketBackupRun, start int) []*observedBucketBackupRun {
	end := start + bucketBackupRetentionParallelism
	if end <= len(candidates) {
		return candidates[start:end]
	}
	return slices.Concat(candidates[start:], candidates[:end-len(candidates)])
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
	putErr := j.putRecord(ctx, key, index.etag, raw)
	confirmed, err := readBucketBackupRetiredIndex(ctx, j.store, j.policy)
	if err != nil || !maps.Equal(confirmed.runs, runs) {
		return errors.Join(putErr, err, errors.New("could not confirm the reclaimed backup index"))
	}
	return nil
}
