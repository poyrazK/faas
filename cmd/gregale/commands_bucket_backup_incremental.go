package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupBase struct {
	ID                string `json:"backup_id"`
	ManifestSHA256    string `json:"manifest_sha256"`
	ManifestVersionID string `json:"manifest_version_id,omitempty"`
}

type bucketBackupTransferStats struct {
	Recorded      bool  `json:"recorded"`
	CopiedObjects int   `json:"copied_objects"`
	CopiedBytes   int64 `json:"copied_bytes"`
	ReusedObjects int   `json:"reused_objects"`
	ReusedBytes   int64 `json:"reused_bytes"`
}

func transferStatsForBucketBackup(manifest bucketBackupManifest) bucketBackupTransferStats {
	if manifest.Version != bucketBackupIncrementalVersion && !(manifest.Version == bucketBackupPinnedVersion && manifest.Incremental) {
		return bucketBackupTransferStats{}
	}
	stats := bucketBackupTransferStats{Recorded: true}
	for _, object := range manifest.Objects {
		if object.PayloadBackupID == "" {
			stats.CopiedObjects++
			stats.CopiedBytes += object.Source.SizeBytes
		} else {
			stats.ReusedObjects++
			stats.ReusedBytes += object.Source.SizeBytes
		}
	}
	return stats
}

// Freeze the base when the source snapshot is created. Retries must not
// switch to a newer policy receipt even if another run has since completed.
func verifiedBucketBackupBase(ctx context.Context, target bucketBackupPolicyStore, name string, capturedAt time.Time) bucketBackupBase {
	base := bucketBackupPolicyKey(name)
	latest, _, err := readBucketBackupRecord[bucketBackupVerifiedRun](ctx, target, base+"latest.json", bucketBackupPolicyRecordMax)
	if err != nil || validateBucketBackupVerifiedRun(name, latest) != nil || latest.VerifiedAt.After(capturedAt) {
		return bucketBackupBase{}
	}
	receiptKey := base + "runs/" + latest.RunID + "/verified.json"
	verified, _, err := readBucketBackupRecord[bucketBackupVerifiedRun](ctx, target, receiptKey, bucketBackupPolicyRecordMax)
	if err != nil || latest != verified {
		return bucketBackupBase{}
	}
	return bucketBackupBase{ID: latest.ID, ManifestSHA256: latest.ManifestSHA256, ManifestVersionID: latest.ManifestVersionID}
}

func bucketBackupReuseCandidates(ctx context.Context, target bucketBackupStore, next bucketBackupManifest, base bucketBackupBase) map[string]bucketBackupObject {
	if !validBucketUploadID(base.ID) || base.ID == next.ID || !validBucketFileHash(base.ManifestSHA256) {
		return nil
	}
	previous, err := readBucketBackupManifest(ctx, target, base.ID, base.ManifestSHA256, base.ManifestVersionID)
	if err != nil || (previous.Version == bucketBackupPinnedVersion) != (base.ManifestVersionID != "") || previous.App != next.App || previous.Bucket != next.Bucket || previous.Prefix != next.Prefix {
		return nil
	}
	objects := make(map[string]bucketBackupObject, len(previous.Objects))
	for _, object := range previous.Objects {
		objects[object.Key] = object
	}
	return objects
}

type bucketBackupReuseChoice struct {
	PayloadBackupID string `json:"payload_backup_id,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	bucketBackupMetadata
	PayloadVersionID string `json:"payload_version_id,omitempty"`
}

func (r bucketBackupReuseChoice) equal(other bucketBackupReuseChoice) bool {
	return r.PayloadBackupID == other.PayloadBackupID && r.SHA256 == other.SHA256 &&
		r.PayloadVersionID == other.PayloadVersionID && r.bucketBackupMetadata.equal(other.bucketBackupMetadata)
}

type bucketBackupIncrementalCopy struct {
	source     bucketBackupPolicySource
	target     bucketBackupPolicyStore
	policy     bucketBackupPolicy
	current    string
	previous   string
	candidates map[string]bucketBackupObject
	base       string
	versioned  bool
}

func (c *bucketBackupIncrementalCopy) selectPayload(ctx context.Context, object *bucketBackupObject) error {
	key := c.base + bucketBackupDigest([]byte(object.Key)) + ".json"
	saved, _, err := readBucketBackupRecord[bucketBackupReuseChoice](ctx, c.target, key, bucketBackupObjectRecordMax)
	var checked bucketBackupReuseChoice
	if errors.Is(err, s3backup.ErrMissing) {
		checked = c.checkCandidate(ctx, object)
		if err := ctx.Err(); err != nil {
			return err
		}
		// Persist the full-copy decision too. Otherwise a retry could reuse
		// an old copy after this run already wrote a different manifest.
		saved, err = saveBucketBackupRecord(ctx, c.target, key, checked, bucketBackupObjectRecordMax)
	}
	if err != nil {
		return err
	}
	if saved.equal(bucketBackupReuseChoice{}) {
		return nil
	}
	if !validBucketUploadID(saved.PayloadBackupID) || saved.PayloadBackupID == c.current ||
		!validBucketFileHash(saved.SHA256) || !saved.bucketBackupMetadata.valid() ||
		c.versioned && !s3backup.ValidVersionID(saved.PayloadVersionID) || !c.versioned && saved.PayloadVersionID != "" {
		return errors.New("invalid durable backup payload selection")
	}
	object.PayloadBackupID, object.SHA256, object.PayloadVersionID = saved.PayloadBackupID, saved.SHA256, saved.PayloadVersionID
	object.bucketBackupMetadata = saved.bucketBackupMetadata
	if !saved.equal(checked) {
		if err := copyBucketBackupPayload(ctx, c.target, c.current, *object, io.Discard); err != nil {
			return fmt.Errorf("previously selected backup payload is unavailable or changed: %w", err)
		}
	}
	return nil
}

func (c *bucketBackupIncrementalCopy) checkCandidate(ctx context.Context, object *bucketBackupObject) bucketBackupReuseChoice {
	prior, found := c.candidates[object.Key]
	if !found || prior.Source.SizeBytes != object.Source.SizeBytes || c.versioned != (prior.PayloadVersionID != "") {
		return bucketBackupReuseChoice{}
	}
	// Current-key inventories do not carry immutable versions. Require the
	// full SHA-256 returned for the exact ETag selected in this snapshot.
	proof, err := c.source.GetBucketObjectSyncChecksum(ctx, c.policy.App, c.policy.Bucket, object.Key, object.Source.ETag)
	if err != nil || proof.ETag != object.Source.ETag || proof.VersionID != "" ||
		proof.SizeBytes != object.Source.SizeBytes || proof.MultipartChecksum != nil ||
		proof.SHA256 != bucketSyncDigestBase64(prior.SHA256) {
		return bucketBackupReuseChoice{}
	}
	pin := prior.PayloadBackupID
	if pin == "" {
		pin = c.previous
	}
	if pin == c.current {
		return bucketBackupReuseChoice{}
	}
	if err := copyBucketBackupPayload(ctx, c.target, c.previous, prior, io.Discard); err != nil {
		return bucketBackupReuseChoice{}
	}
	// The prior payload proves the bytes, but the live object may have
	// different metadata even when its checksum and ETag are unchanged.
	metadata, err := readBucketBackupMetadata(ctx, c.source, bucketTransferOptions{
		app: c.policy.App, bucket: c.policy.Bucket, key: object.Key,
	}, object.Source.ETag, object.Source.SizeBytes, false, api.ObjectSyncHeadVersionedTags)
	if err != nil {
		return bucketBackupReuseChoice{}
	}
	return bucketBackupReuseChoice{
		PayloadBackupID: pin, SHA256: prior.SHA256, PayloadVersionID: prior.PayloadVersionID,
		bucketBackupMetadata: metadata,
	}
}
