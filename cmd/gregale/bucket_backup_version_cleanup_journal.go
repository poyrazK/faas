package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupVersionDeletion struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id"`
}

type bucketBackupVersionDeletionOutcome struct {
	bucketBackupVersionDeletion
	State      string    `json:"state"`
	VerifiedAt time.Time `json:"verified_at"`
}

type bucketBackupVersionCleanupJournal struct {
	store      bucketBackupVersionCleanupStore
	base       string
	policy     string
	guardOwner string
	pageCache  *bucketBackupApplyPageCache
}

func saveExactVersionCleanupRecord[T comparable](ctx context.Context, target bucketBackupPolicyStore, key string, record T) error {
	saved, err := saveBucketBackupRecord(ctx, target, key, record, bucketBackupPolicyRecordMax)
	if err != nil {
		return err
	}
	if saved != record {
		return fmt.Errorf("stored cleanup record %q differs from the expected value", key)
	}
	return nil
}

func (j bucketBackupVersionCleanupJournal) putRecord(ctx context.Context, key, etag string, raw []byte) error {
	if etag == "" {
		return j.store.Put(ctx, key, bytes.NewReader(raw), int64(len(raw)))
	}
	return j.store.Replace(ctx, key, etag, bytes.NewReader(raw), int64(len(raw)))
}

func (j bucketBackupVersionCleanupJournal) checkGuard(ctx context.Context) error {
	_, err := readBucketBackupRetentionGuardRevision(ctx, j.store, j.policy, j.guardOwner)
	return err
}

func (j bucketBackupVersionCleanupJournal) loadArchive(ctx context.Context, plan bucketBackupVersionCleanupPlan) (bucketBackupVersionRetirement, error) {
	retirement, _, err := readBucketBackupRecord[bucketBackupVersionRetirement](ctx, j.store,
		j.base+"archive.json", bucketBackupPolicyRecordMax)
	if errors.Is(err, s3backup.ErrMissing) {
		return bucketBackupVersionRetirement{}, nil
	}
	if err != nil {
		return retirement, err
	}
	return retirement, j.verifyArchive(ctx, plan, retirement)
}

func (j bucketBackupVersionCleanupJournal) prepareArchive(ctx context.Context, plan bucketBackupVersionCleanupPlan) (bucketBackupVersionRetirement, error) {
	record := bucketBackupVersionRetirement{ManifestVersionID: plan.ManifestVersionID}
	_, data, err := readBucketBackupManifestAt(ctx, j.store, plan.ManifestKey, plan.BackupID, plan.ManifestSHA256, plan.ManifestVersionID, j.pageCache)
	if err != nil {
		return record, err
	}
	if err := j.checkGuard(ctx); err != nil {
		return record, err
	}
	key := bucketBackupRetiredManifestKey(plan.Policy, plan.RunID)
	if plan.ManifestVersionID == s3backup.NullVersionID {
		// An unversioned cleanup could have archived the manifest before
		// the bucket was switched to versioned mode.
		body, _, err := j.store.OpenNullVersion(ctx, key)
		if err == nil {
			closeBucketResource(body)
			record.ArchiveVersionID = s3backup.NullVersionID
			if err := j.verifyArchive(ctx, plan, record); err != nil {
				return record, err
			}
			return record, saveExactVersionCleanupRecord(ctx, j.store, j.base+"archive.json", record)
		}
		if !errors.Is(err, s3backup.ErrMissing) {
			return record, err
		}
	}
	body, version, err := j.store.OpenCurrentVersion(ctx, key)
	if errors.Is(err, s3backup.ErrMissing) {
		var putErr error
		version, putErr = j.store.PutVersion(ctx, key, bytes.NewReader(data), int64(len(data)))
		if putErr != nil || !s3backup.ValidVersionID(version) {
			// A prior attempt can have written the archive before the
			// provider acknowledged the new version ID.
			body, version, err = j.store.OpenCurrentVersion(ctx, key)
			if err != nil {
				return record, fmt.Errorf("write versioned ownership archive: %w", errors.Join(putErr, err))
			}
		}
	} else if err != nil {
		return record, err
	}
	if body != nil {
		closeBucketResource(body)
	}
	record.ArchiveVersionID = version
	if err := j.verifyArchive(ctx, plan, record); err != nil {
		return record, err
	}
	return record, saveExactVersionCleanupRecord(ctx, j.store, j.base+"archive.json", record)
}

func (j bucketBackupVersionCleanupJournal) verifyArchive(ctx context.Context, plan bucketBackupVersionCleanupPlan, record bucketBackupVersionRetirement) error {
	if record.ManifestVersionID != plan.ManifestVersionID || !validBucketBackupRetirementArchive(record) {
		return errors.New("cleanup archive does not match the reviewed manifest version")
	}
	_, _, err := readBucketBackupManifestAt(ctx, j.store, bucketBackupRetiredManifestKey(plan.Policy, plan.RunID),
		plan.BackupID, plan.ManifestSHA256, record.ArchiveVersionID, j.pageCache)
	if err != nil {
		return fmt.Errorf("verify versioned ownership archive: %w", err)
	}
	return nil
}

func (j bucketBackupVersionCleanupJournal) recordRetirement(ctx context.Context, plan bucketBackupVersionCleanupPlan, record bucketBackupVersionRetirement) error {
	if err := j.checkGuard(ctx); err != nil {
		return err
	}
	return saveExactVersionCleanupRecord(ctx, j.store, bucketBackupVersionRetirementKey(plan.Policy, plan.RunID), record)
}

func (v bucketBackupVersionDeletion) recordID() string {
	// JSON distinguishes keys and version IDs even when either contains
	// separators that would be ambiguous in a concatenated string.
	encoded, _ := json.Marshal(v)
	return bucketBackupDigest(encoded)
}

func (j bucketBackupVersionCleanupJournal) requested(ctx context.Context, deletion bucketBackupVersionDeletion) (bool, error) {
	record, _, err := readBucketBackupRecord[bucketBackupVersionDeletion](ctx, j.store,
		j.base+"requests/"+deletion.recordID()+".json", bucketBackupPolicyRecordMax)
	if errors.Is(err, s3backup.ErrMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if record != deletion {
		return false, errors.New("recorded deletion request differs from the reviewed version")
	}
	return true, nil
}

func (j bucketBackupVersionCleanupJournal) deleteVersion(ctx context.Context,
	deletion bucketBackupVersionDeletion, digest string, size int64,
) (bucketBackupVersionDeletionOutcome, error) {
	// Only return a populated outcome after the exact version is confirmed
	// absent. Its record may still fail to persist.
	var outcome bucketBackupVersionDeletionOutcome
	saved, recorded, err := j.readOutcome(ctx, deletion)
	if err != nil {
		return outcome, err
	}
	requested, err := j.requested(ctx, deletion)
	if err != nil {
		return outcome, err
	}
	present, err := observeExactBackupVersion(ctx, j.store, deletion)
	if err != nil {
		return outcome, err
	}
	switch {
	case recorded && (!requested || present):
		return outcome, errors.New("recorded deletion outcome does not match the observed version")
	case recorded:
		return saved, nil
	case !present && !requested:
		return outcome, errors.New("reviewed version disappeared before its deletion was journaled")
	}

	var etag string
	if present && deletion.VersionID == s3backup.NullVersionID {
		if size > bucketBackupNullVerifyChunkSize {
			etag, err = j.verifyLargeNullVersion(ctx, deletion.Key, digest, size, bucketBackupNullVerifyChunkSize)
		} else {
			etag, err = j.verifyNullVersion(ctx, deletion.Key, digest, size)
		}
		if err != nil {
			return outcome, fmt.Errorf("verify %q version %q: %w", deletion.Key, deletion.VersionID, err)
		}
	}
	if err := j.checkGuard(ctx); err != nil {
		return outcome, err
	}
	state := "verified_absent"
	if present {
		if !requested {
			if err := saveExactVersionCleanupRecord(ctx, j.store, j.base+"requests/"+deletion.recordID()+".json", deletion); err != nil {
				return outcome, err
			}
		}
		var deleteErr error
		if etag != "" {
			deleteErr = j.store.DeleteNullVersionMatch(ctx, deletion.Key, etag)
		} else {
			deleteErr = j.store.DeleteVersion(ctx, deletion.Key, deletion.VersionID)
		}
		if errors.Is(deleteErr, s3backup.ErrVersionDeleteRejected) {
			return outcome, fmt.Errorf("delete %q version %q: %w", deletion.Key, deletion.VersionID, deleteErr)
		}
		stillPresent, verifyErr := observeExactBackupVersion(ctx, j.store, deletion)
		if verifyErr != nil || stillPresent {
			return outcome, errors.Join(fmt.Errorf("could not confirm deletion of %q version %q", deletion.Key, deletion.VersionID), deleteErr, verifyErr)
		}
		if deleteErr == nil {
			state = "deleted"
		}
	}
	outcome = bucketBackupVersionDeletionOutcome{
		bucketBackupVersionDeletion: deletion, State: state, VerifiedAt: time.Now().UTC(),
	}
	return outcome, saveExactVersionCleanupRecord(ctx, j.store, j.outcomeKey(deletion), outcome)
}

// S3 can reuse a null version ID when versioning is suspended. Verify its
// bytes before journaling the request, and return the ETag for the condition.
func (j bucketBackupVersionCleanupJournal) verifyNullVersion(ctx context.Context, key, digest string, size int64) (string, error) {
	body, etag, err := j.store.OpenNullVersion(ctx, key)
	if err != nil {
		return "", err
	}
	defer closeBucketResource(body)
	limit := size
	if size < 0 {
		limit = bucketBackupManifestMax
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(body, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit || size >= 0 && n != size || hex.EncodeToString(hash.Sum(nil)) != digest {
		return "", errors.New("null backup version differs from the reviewed checksum or size")
	}
	return etag, nil
}

func (j bucketBackupVersionCleanupJournal) outcomeKey(deletion bucketBackupVersionDeletion) string {
	return j.base + "outcomes/" + deletion.recordID() + ".json"
}

func (j bucketBackupVersionCleanupJournal) readOutcome(ctx context.Context, deletion bucketBackupVersionDeletion,
) (bucketBackupVersionDeletionOutcome, bool, error) {
	outcome, _, err := readBucketBackupRecord[bucketBackupVersionDeletionOutcome](ctx, j.store, j.outcomeKey(deletion), bucketBackupPolicyRecordMax)
	switch {
	case errors.Is(err, s3backup.ErrMissing):
		return outcome, false, nil
	case err != nil:
		return outcome, false, err
	case !outcome.matches(deletion):
		return outcome, false, errors.New("cleanup outcome differs from the reviewed version")
	}
	return outcome, true, nil
}

func (o bucketBackupVersionDeletionOutcome) matches(deletion bucketBackupVersionDeletion) bool {
	return o.bucketBackupVersionDeletion == deletion && !o.VerifiedAt.IsZero() && validBucketBackupDeletionOutcome(o.State)
}

// Verify absence through both exact-version reads and version listings. An
// acknowledgement or a current-key delete marker alone is insufficient.
func observeExactBackupVersion(ctx context.Context, target bucketBackupRetentionReader,
	deletion bucketBackupVersionDeletion,
) (bool, error) {
	listed := false
	err := walkBucketBackupRetentionVersionPages(ctx, target, deletion.Key, "", func(page s3backup.VersionPage) error {
		for _, item := range page.Objects {
			if item.Key == deletion.Key && item.VersionID == deletion.VersionID {
				if item.DeleteMarker || listed {
					return errors.New("reviewed object version is a marker or appears more than once")
				}
				listed = true
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	body, err := openBucketBackupObject(ctx, target, deletion.Key, deletion.VersionID)
	if err != nil && !errors.Is(err, s3backup.ErrMissing) {
		return false, err
	}
	if body != nil {
		closeBucketResource(body)
	}
	if listed != (err == nil) {
		return false, errors.New("exact-version inventory and reads disagree")
	}
	return listed, nil
}
