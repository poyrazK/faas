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
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

const (
	bucketBackupRetiredIndexMax      = 16 << 20
	bucketBackupRetiredIndexPageRuns = 512
	bucketBackupRetiredIndexStepTime = 2 * time.Second
	bucketBackupRetiredIndexReadTime = 20 * time.Second
)

type bucketBackupRetiredIndex struct {
	runs        map[string]bucketBackupRetentionRun
	lastPage    int
	pagesListed bool
}

func bucketBackupRetiredIndexKey(name string) string {
	return bucketBackupPolicyKey(name) + "cleanup/reclaimed-runs.json"
}

func bucketBackupRetiredPagesPrefix(name string) string {
	return bucketBackupPolicyKey(name) + "cleanup/reclaimed-pages/"
}

func bucketBackupRetiredPageDirectory(page int) string {
	return fmt.Sprintf("%012d/", page)
}

func bucketBackupRetiredPageKey(name string, page int) string {
	return bucketBackupRetiredPagesPrefix(name) + bucketBackupRetiredPageDirectory(page) + "runs.json"
}

// Group versions by page directory so updates to the tail do not add listing rows.
func listBucketBackupRetiredPages(ctx context.Context, target bucketBackupRetentionReader, name string) ([]int, error) {
	prefix := bucketBackupRetiredPagesPrefix(name)
	var pages []int
	seen := make(map[int]bool)
	err := walkBucketBackupRetentionVersionPages(ctx, target, prefix, "/", func(page s3backup.VersionPage) error {
		if len(page.Objects) != 0 {
			return errors.New("unexpected reclaimed backup index object")
		}
		for _, group := range page.Prefixes {
			directory, ok := strings.CutPrefix(group, prefix)
			number, err := strconv.Atoi(strings.TrimSuffix(directory, "/"))
			if !ok || err != nil || number < 1 || directory != bucketBackupRetiredPageDirectory(number) || seen[number] {
				return errors.New("unexpected or repeated reclaimed backup index page")
			}
			pages = append(pages, number)
			seen[number] = true
		}
		return nil
	})
	slices.Sort(pages)
	return pages, err
}

type bucketBackupRetiredIndexPage struct {
	runs map[string]bucketBackupRetentionRun
	etag string
}

func readBucketBackupRetiredIndexPage(ctx context.Context, target bucketBackupRecordReader, name string, number int) (bucketBackupRetiredIndexPage, error) {
	key := bucketBackupRetiredIndexKey(name)
	if number != 0 {
		key = bucketBackupRetiredPageKey(name, number)
	}
	runs, etag, err := readBucketBackupRecord[map[string]bucketBackupRetentionRun](ctx, target, key, bucketBackupRetiredIndexMax)
	if errors.Is(err, s3backup.ErrMissing) {
		return bucketBackupRetiredIndexPage{}, nil
	}
	if err != nil {
		return bucketBackupRetiredIndexPage{}, fmt.Errorf("read reclaimed backup index: %w", err)
	}
	for id, run := range runs {
		if !validBucketUploadID(id) || run.RunID != id || run.BackupID != bucketBackupPolicyID(name, id) ||
			run.State != "retired" || run.CapturedAt.IsZero() || run.SnapshotSHA256 != "" ||
			!validBucketFileHash(run.ManifestSHA256) || !s3backup.ValidVersionID(run.ManifestVersionID) ||
			!s3backup.ValidVersionID(run.ArchiveVersionID) {
			return bucketBackupRetiredIndexPage{}, errors.New("invalid run in reclaimed backup index")
		}
	}
	if runs == nil || !s3backup.ValidExactETag(etag) || number != 0 && len(runs) > bucketBackupRetiredIndexPageRuns {
		return bucketBackupRetiredIndexPage{}, errors.New("invalid reclaimed backup index")
	}
	return bucketBackupRetiredIndexPage{runs: runs, etag: etag}, nil
}

// Keep reading legacy entries during upgrades. A failed page read falls back
// to the authoritative records for the runs absent from the index.
func readBucketBackupRetiredIndex(ctx context.Context, target bucketBackupRetentionReader, name string) (bucketBackupRetiredIndex, error) {
	ctx, cancel := bucketBackupRetiredIndexContext(ctx, bucketBackupRetiredIndexReadTime)
	defer cancel()
	listCtx, stopListing := context.WithTimeout(ctx, bucketBackupRetiredIndexStepTime)
	pages, listErr := listBucketBackupRetiredPages(listCtx, target, name)
	stopListing()
	index := bucketBackupRetiredIndex{runs: make(map[string]bucketBackupRetentionRun), pagesListed: listErr == nil}
	if len(pages) > 0 {
		index.lastPage = pages[len(pages)-1]
		slices.Reverse(pages)
	}
	type readResult struct {
		page bucketBackupRetiredIndexPage
		err  error
	}
	errs := []error{listErr}
	for batch := range slices.Chunk(append(pages, 0), bucketBackupRetentionParallelism) {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		batchCtx, stop := context.WithTimeout(ctx, bucketBackupRetiredIndexStepTime)
		results := readBucketBackupRetentionBatch(batch, func(number int) readResult {
			page, err := readBucketBackupRetiredIndexPage(batchCtx, target, name, number)
			return readResult{page: page, err: err}
		})
		stop()
		for _, result := range results {
			maps.Copy(index.runs, result.page.runs)
			if result.err != nil {
				errs = append(errs, result.err)
			}
		}
	}
	return index, errors.Join(errs...)
}

func bucketBackupRetiredIndexContext(ctx context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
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
	warmCtx, cancel := bucketBackupRetiredIndexContext(ctx, bucketBackupRetiredIndexStepTime)
	defer cancel()
	reclaimed := report.reclaimed
	// Budget cursor maintenance and probing separately so a stalled cursor
	// leaves time to inspect candidates and publish verified retirements.
	deadline, _ := warmCtx.Deadline()
	probeBudget := time.Until(deadline) / 2
	probeCtx, stopProbes := context.WithTimeout(warmCtx, probeBudget)
	cursorCtx, stopCursor := context.WithTimeout(probeCtx, probeBudget/2)
	candidates := j.nextRetiredIndexCandidates(cursorCtx, report.archiveIndexCandidates)
	stopCursor()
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
	pageNumber := max(1, index.lastPage)
	if !index.pagesListed {
		pages, err := listBucketBackupRetiredPages(ctx, j.store, j.policy)
		if err != nil {
			return err
		}
		if len(pages) > 0 {
			pageNumber = pages[len(pages)-1]
		}
	}
	readBudget := bucketBackupRetiredIndexStepTime
	if deadline, ok := ctx.Deadline(); ok {
		readBudget = min(readBudget, time.Until(deadline)/2)
	}
	tailCtx, stopTail := context.WithTimeout(ctx, readBudget)
	page, err := readBucketBackupRetiredIndexPage(tailCtx, j.store, j.policy, pageNumber)
	stopTail()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Archive pages are a cache. Preserve the unreadable tail and
		// append to a new page using the create-only write.
		pageNumber++
		page = bucketBackupRetiredIndexPage{}
	}

	pending := make([]bucketBackupRetentionRun, 0, len(reclaimed))
	added := make(map[string]bool)
	for _, run := range reclaimed {
		if _, known := index.runs[run.RunID]; known {
			continue
		}
		if _, known := page.runs[run.RunID]; known || added[run.RunID] {
			continue
		}
		added[run.RunID] = true
		pending = append(pending, run)
	}
	for len(pending) > 0 {
		count := min(len(pending), bucketBackupRetiredIndexPageRuns-len(page.runs))
		if count > 0 {
			if page.runs == nil {
				page.runs = make(map[string]bucketBackupRetentionRun, count)
			}
			for _, run := range pending[:count] {
				page.runs[run.RunID] = run
			}
			if err := j.saveRetiredIndexPage(ctx, pageNumber, page); err != nil {
				return err
			}
			pending = pending[count:]
		}
		pageNumber++
		page = bucketBackupRetiredIndexPage{}
	}
	return nil
}

func (j bucketBackupVersionCleanupJournal) saveRetiredIndexPage(ctx context.Context, number int, page bucketBackupRetiredIndexPage) error {
	raw, err := json.Marshal(page.runs)
	if err != nil {
		return err
	}
	if len(raw) > bucketBackupRetiredIndexMax {
		return errors.New("reclaimed backup index page exceeds its record limit")
	}
	if err := j.checkGuard(ctx); err != nil {
		return err
	}
	putErr := j.putRecord(ctx, bucketBackupRetiredPageKey(j.policy, number), page.etag, raw)
	confirmed, err := readBucketBackupRetiredIndexPage(ctx, j.store, j.policy, number)
	if err != nil || !maps.Equal(confirmed.runs, page.runs) {
		return errors.Join(putErr, err, errors.New("could not confirm the reclaimed backup index page"))
	}
	return nil
}
