package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type cleanupRetryStore struct {
	bucketBackupVersionCleanupStore
	records      map[string][]byte
	blocked      map[string]bool
	payload      []byte
	etag         string
	rangeOffsets []int64
	readLimit    int64
}

func (s *cleanupRetryStore) OpenWithETag(_ context.Context, key string) (io.ReadCloser, string, error) {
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

func (s *cleanupRetryStore) ListVersions(_ context.Context, prefix, _ string, _ s3backup.VersionCursor) (s3backup.VersionPage, error) {
	if s.blocked[prefix] {
		return s3backup.VersionPage{}, errors.New("test archive listing denied")
	}
	return s3backup.VersionPage{}, nil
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
