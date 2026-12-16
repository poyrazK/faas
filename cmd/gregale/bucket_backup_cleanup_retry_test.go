package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type cleanupRetryStore struct {
	bucketBackupVersionCleanupStore
	records       map[string][]byte
	stalledRecord string
	blocked       map[string]bool
	payload       []byte
	etag          string
	rangeOffsets  []int64
	readLimit     int64
}

func (s *cleanupRetryStore) OpenWithETag(ctx context.Context, key string) (io.ReadCloser, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if key == s.stalledRecord {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	raw, found := s.records[key]
	if !found {
		return nil, "", s3backup.ErrMissing
	}
	return io.NopCloser(bytes.NewReader(raw)), cleanupRetryETag(raw), nil
}

func cleanupRetryETag(raw []byte) string { return fmt.Sprintf("%q", bucketBackupDigest(raw)) }

func (s *cleanupRetryStore) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	return s.Replace(ctx, key, "", body, size)
}

func (s *cleanupRetryStore) Replace(_ context.Context, key, etag string, body io.Reader, size int64) error {
	old, found := s.records[key]
	if found && etag != cleanupRetryETag(old) || !found && etag != "" {
		return s3backup.ErrPrecondition
	}
	raw, err := io.ReadAll(body)
	if err != nil || int64(len(raw)) != size {
		return errors.New("incomplete test write")
	}
	s.records[key] = raw
	return nil
}

func (s *cleanupRetryStore) OpenNullVersionRange(_ context.Context, _, etag string, offset, size int64) (io.ReadCloser, string, error) {
	s.rangeOffsets = append(s.rangeOffsets, offset)
	if etag != "" && etag != s.etag {
		return nil, "", s3backup.ErrPrecondition
	}
	end := size
	if s.readLimit > 0 {
		end = min(end, offset+s.readLimit)
	}
	return io.NopCloser(bytes.NewReader(s.payload[offset:end])), s.etag, nil
}

func (s *cleanupRetryStore) ListVersions(_ context.Context, prefix, delimiter string, _ s3backup.VersionCursor) (s3backup.VersionPage, error) {
	if s.blocked[prefix] {
		return s3backup.VersionPage{}, errors.New("test archive listing denied")
	}
	var page s3backup.VersionPage
	if delimiter == "/" {
		for key := range s.records {
			tail, found := strings.CutPrefix(key, prefix)
			directory, _, grouped := strings.Cut(tail, "/")
			if found && grouped {
				page.Prefixes = append(page.Prefixes, prefix+directory+"/")
			}
		}
	}
	return page, nil
}

func newCleanupRetryJournal(t *testing.T) (*cleanupRetryStore, bucketBackupVersionCleanupJournal) {
	t.Helper()
	store := &cleanupRetryStore{records: make(map[string][]byte), blocked: make(map[string]bool)}
	owner := uuid.NewString()
	guard := bucketBackupGuard{Revision: owner, Owner: owner, Action: "cleanup"}
	raw, err := json.Marshal(guard)
	if err != nil {
		t.Fatal(err)
	}
	store.records[bucketBackupGuardKey("reports")] = raw
	return store, bucketBackupVersionCleanupJournal{store: store, base: "test-cleanup/", policy: "reports", guardOwner: owner}
}

func TestBucketBackupVersionedProgressAcceptsEscapedVersionIDs(t *testing.T) {
	_, journal := newCleanupRetryJournal(t)
	versionID := strings.Repeat("&", 1024)
	if !s3backup.ValidVersionID(versionID) {
		t.Fatal("test needs a valid provider version ID")
	}
	payloads := make([]bucketBackupVersionCandidate, bucketBackupCleanupBatchSize)
	outcomes := make([]bucketBackupVersionDeletionOutcome, len(payloads))
	for i := range payloads {
		payloads[i] = bucketBackupVersionCandidate{
			Key: fmt.Sprintf("%s%s/objects/%064x", bucketBackupNamespace, uuid.Nil, i), VersionID: versionID,
		}
		outcomes[i] = bucketBackupVersionDeletionOutcome{
			bucketBackupVersionDeletion: payloads[i].deletion(), State: "deleted", VerifiedAt: time.Now().UTC(),
		}
	}
	if err := journal.savePayloadBatch(t.Context(), 0, outcomes); err != nil {
		t.Fatalf("save a full batch of valid version IDs: %v", err)
	}
	progress := bucketBackupCleanupProgress{outcomes: make([]bucketBackupVersionDeletionOutcome, len(payloads))}
	if err := journal.loadPayloadBatches(t.Context(), payloads, nil, &progress); err != nil {
		t.Fatalf("reload the full batch for retry: %v", err)
	}
	if progress.checkpointed != len(payloads) || !slices.Equal(progress.outcomes, outcomes) {
		t.Fatalf("checkpoint restored %d of %d outcomes", progress.checkpointed, len(outcomes))
	}
}

func TestBucketBackupRetentionPlanExpiry(t *testing.T) {
	evaluated := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	issued := evaluated.Add(2 * time.Hour)
	if bucketBackupCleanupPlanExpired(evaluated, issued, issued.Add(time.Hour)) {
		t.Fatal("long inventory shortened the review window")
	}
	if !bucketBackupCleanupPlanExpired(evaluated, issued, issued.Add(time.Hour+time.Nanosecond)) {
		t.Fatal("plan accepted after its review window expired")
	}
	if !bucketBackupCleanupPlanExpired(evaluated, time.Time{}, issued) ||
		bucketBackupCleanupPlanExpired(evaluated, time.Time{}, evaluated.Add(time.Minute)) {
		t.Fatal("legacy plan did not use the evaluation time for expiry")
	}
	if !bucketBackupCleanupPlanExpired(evaluated, issued, issued.Add(-time.Minute)) {
		t.Fatal("plan accepted before its issuance")
	}
	if validBucketBackupCleanupPlanTimes(evaluated, evaluated.Add(-time.Minute)) {
		t.Fatal("plan accepted with an issuance time before its evaluation")
	}
}

func TestBucketBackupNullVerificationResumesWithMatchingETag(t *testing.T) {
	const chunkSize = 64
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("etag_changed_%t", changed), func(t *testing.T) {
			store, journal := newCleanupRetryJournal(t)
			original := bytes.Repeat([]byte("abc"), chunkSize+2)
			store.payload, store.etag, store.readLimit = original, cleanupRetryETag(original), 2*chunkSize+1
			digest, size := bucketBackupDigest(original), int64(len(original))
			key := "before-versioning"

			if _, err := journal.verifyLargeNullVersion(t.Context(), key, digest, size, chunkSize); err == nil {
				t.Fatal("verification accepted the interrupted object read")
			}
			store.readLimit = 0
			if changed {
				// A response with the reviewed suffix and a new prefix must
				// never be combined with hash state for the original prefix.
				store.payload = bytes.Clone(original)
				store.payload[0] = 'x'
				store.etag = cleanupRetryETag(store.payload)
				_, err := journal.verifyLargeNullVersion(t.Context(), key, digest, size, chunkSize)
				if err == nil || !slices.Equal(store.rangeOffsets, []int64{0, 2 * chunkSize, 0}) {
					t.Fatalf("verification reused the original checksum state across ETags: %v %v", err, store.rangeOffsets)
				}
				return
			}
			etag, err := journal.verifyLargeNullVersion(t.Context(), key, digest, size, chunkSize)
			if err != nil || etag != store.etag || !slices.Equal(store.rangeOffsets, []int64{0, 2 * chunkSize}) {
				t.Fatalf("verification did not resume at the last stored offset: %q %v %v", etag, err, store.rangeOffsets)
			}
		})
	}
}

func TestBucketBackupNullVerificationResetsAfterChecksumFailure(t *testing.T) {
	const chunkSize = 64
	store, journal := newCleanupRetryJournal(t)
	original := bytes.Repeat([]byte("abc"), chunkSize+2)
	store.etag = cleanupRetryETag(original)
	store.payload = bytes.Clone(original)
	store.payload[0] = 'x'
	digest, size := bucketBackupDigest(original), int64(len(original))
	if _, err := journal.verifyLargeNullVersion(t.Context(), "legacy", digest, size, chunkSize); err == nil {
		t.Fatal("verification accepted a payload with an incorrect checksum")
	}
	store.payload = original
	if _, err := journal.verifyLargeNullVersion(t.Context(), "legacy", digest, size, chunkSize); err != nil ||
		!slices.Equal(store.rangeOffsets, []int64{0, 0}) {
		t.Fatalf("retry did not discard the failed checksum state: %v %v", err, store.rangeOffsets)
	}
}

func TestBucketBackupArchiveIndexMovesPastDeniedListings(t *testing.T) {
	store, journal := newCleanupRetryJournal(t)
	report := bucketBackupRetentionReport{}
	var last bucketBackupRetentionRun
	for i := 1; i <= bucketBackupRetentionParallelism+1; i++ {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		last = bucketBackupRetentionRun{
			RunID: id, BackupID: bucketBackupPolicyID(journal.policy, id), State: "retired",
			CapturedAt: time.Now().UTC(), ManifestSHA256: bucketBackupDigest(nil),
			ManifestVersionID: "original", ArchiveVersionID: "archived",
		}
		if i <= bucketBackupRetentionParallelism {
			store.blocked[bucketBackupNamespace+last.BackupID+"/"] = true
		}
		report.archiveIndexCandidates = append(report.archiveIndexCandidates, &observedBucketBackupRun{bucketBackupRetentionRun: last})
	}

	journal.warmRetiredIndex(t.Context(), report)
	index, err := readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
	if err != nil || len(index.runs) != 0 {
		t.Fatalf("first batch should encounter only denied listings: %v %v", index.runs, err)
	}
	journal.warmRetiredIndex(t.Context(), report)
	index, err = readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
	if err != nil || len(index.runs) != 1 || index.runs[last.RunID] != last {
		t.Fatalf("second batch did not reach the empty archive: %v %v", index.runs, err)
	}
}

func TestBucketBackupArchiveIndexRollsOverWhileReadingLegacyRecords(t *testing.T) {
	store, journal := newCleanupRetryJournal(t)
	run := func(i int) bucketBackupRetentionRun {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		return bucketBackupRetentionRun{
			RunID: id, BackupID: bucketBackupPolicyID(journal.policy, id), State: "retired",
			CapturedAt: time.Unix(1, 0).UTC(), ManifestSHA256: bucketBackupDigest(nil),
			ManifestVersionID: "original", ArchiveVersionID: "archived",
		}
	}
	legacy := run(1)
	raw, err := json.Marshal(map[string]bucketBackupRetentionRun{legacy.RunID: legacy})
	if err != nil {
		t.Fatal(err)
	}
	legacyKey := bucketBackupRetiredIndexKey(journal.policy)
	store.records[legacyKey] = raw
	index, err := readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
	if err != nil || index.runs[legacy.RunID] != legacy {
		t.Fatalf("missing legacy index record: %v", err)
	}

	first := make([]bucketBackupRetentionRun, bucketBackupRetiredIndexPageRuns-1)
	for i := range first {
		first[i] = run(i + 2)
	}
	if err := journal.saveRetiredIndex(t.Context(), index, first); err != nil {
		t.Fatal(err)
	}
	index, err = readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
	if err != nil || index.lastPage != 1 {
		t.Fatalf("missing first page: %v", err)
	}
	added := []bucketBackupRetentionRun{run(len(first) + 2), run(len(first) + 3)}
	if err := journal.saveRetiredIndex(t.Context(), index, append([]bucketBackupRetentionRun{legacy, first[0]}, added...)); err != nil {
		t.Fatal(err)
	}
	index, err = readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
	if err != nil || index.lastPage != 2 || len(index.runs) != len(first)+len(added)+1 ||
		index.runs[legacy.RunID] != legacy || index.runs[added[1].RunID] != added[1] || !bytes.Equal(store.records[legacyKey], raw) {
		t.Fatalf("rollover lost records or rewrote the legacy index: page %d, runs %d (%v)", index.lastPage, len(index.runs), err)
	}
	key := bucketBackupRetiredPageKey(journal.policy, 1)
	fullPage := bytes.Clone(store.records[key])
	if err := journal.saveRetiredIndex(t.Context(), index, []bucketBackupRetentionRun{run(len(first) + 4)}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(store.records[key], fullPage) {
		t.Fatal("appending to the tail rewrote a full index page")
	}
}

func TestArchiveIndexCanAppendAfterUnreadableTail(t *testing.T) {
	for _, stall := range []bool{false, true} {
		t.Run(fmt.Sprintf("stalled_%t", stall), func(t *testing.T) {
			store, journal := newCleanupRetryJournal(t)
			store.records[bucketBackupRetiredPageKey(journal.policy, 1)] = []byte("{")
			index, readErr := readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
			if readErr == nil || !index.pagesListed || index.lastPage != 1 {
				t.Fatalf("failed to set up an invalid tail: %+v %v", index, readErr)
			}
			id := uuid.NewString()
			reclaimed := bucketBackupRetentionRun{
				RunID: id, BackupID: bucketBackupPolicyID(journal.policy, id), State: "retired",
				CapturedAt: time.Now().UTC(), ManifestSHA256: bucketBackupDigest(nil),
				ManifestVersionID: "original", ArchiveVersionID: "archived",
			}
			if stall {
				store.stalledRecord = bucketBackupRetiredPageKey(journal.policy, 1)
			}
			journal.warmRetiredIndex(t.Context(), bucketBackupRetentionReport{archiveIndex: index, reclaimed: []bucketBackupRetentionRun{reclaimed}})
			store.stalledRecord = ""
			refreshed, _ := readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
			if refreshed.lastPage != 2 || refreshed.runs[id] != reclaimed {
				t.Fatalf("bad tail prevented caching a newly reclaimed run: last page %d", refreshed.lastPage)
			}
			if string(store.records[bucketBackupRetiredPageKey(journal.policy, 1)]) != "{" {
				t.Fatal("cleanup overwrote the unreadable archive index page")
			}
		})
	}
}

func TestBucketBackupArchiveIndexPublishesWhenCursorStalls(t *testing.T) {
	store, journal := newCleanupRetryJournal(t)
	store.stalledRecord = bucketBackupPolicyKey(journal.policy) + "cleanup/reclaimed-scan-cursor.json"
	retiredRun := func() bucketBackupRetentionRun {
		id := uuid.NewString()
		return bucketBackupRetentionRun{
			RunID: id, BackupID: bucketBackupPolicyID(journal.policy, id), State: "retired",
			CapturedAt: time.Now().UTC(), ManifestSHA256: bucketBackupDigest(nil),
			ManifestVersionID: "original", ArchiveVersionID: "archive",
		}
	}
	verified := retiredRun()
	candidates := make([]*observedBucketBackupRun, bucketBackupRetentionParallelism+1)
	for i := range candidates {
		candidates[i] = &observedBucketBackupRun{bucketBackupRetentionRun: retiredRun()}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	journal.warmRetiredIndex(ctx, bucketBackupRetentionReport{
		archiveIndex: bucketBackupRetiredIndex{pagesListed: true},
		reclaimed:    []bucketBackupRetentionRun{verified}, archiveIndexCandidates: candidates,
	})
	index, err := readBucketBackupRetiredIndex(t.Context(), store, journal.policy)
	if err != nil || index.runs[verified.RunID] != verified || len(index.runs) != 1+bucketBackupRetentionParallelism {
		t.Fatalf("archive indexing after the cursor stalled got %d runs and %v", len(index.runs), err)
	}
}
