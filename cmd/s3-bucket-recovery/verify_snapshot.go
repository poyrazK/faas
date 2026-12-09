package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"golang.org/x/sync/errgroup"
)

type snapshotVerificationReport struct {
	recoveryReport
	SourcePrefix         string                      `json:"source_prefix,omitempty"`
	VerificationPrefixes []string                    `json:"verification_prefixes,omitempty"`
	ExpectedObjects      int                         `json:"expected_objects"`
	ExpectedBytes        int64                       `json:"expected_bytes"`
	MetadataInManifest   bool                        `json:"metadata_in_manifest"`
	ReusedObjects        int                         `json:"reused_objects"`
	ReusedBytes          int64                       `json:"reused_bytes"`
	Verified             bool                        `json:"verified"`
	Issues               []snapshotVerificationIssue `json:"issues,omitempty"`
	RepairPlan           string                      `json:"repair_plan,omitempty"`
	Receipt              string                      `json:"receipt,omitempty"`

	observeObjects func([]snapshotEntry, []snapshotVerificationResult, int)
	probe          *restoreReceiptProbe
}

type snapshotVerificationIssue struct {
	Key    string `json:"key,omitempty"`
	Reason string `json:"reason"`
}

type snapshotVerificationResult struct {
	verified bool
	reused   bool
	issue    snapshotVerificationIssue
}

type restoreAuditOptions struct {
	workers        int
	checkExtraKeys bool
	repairPlanPath string
	bucketScope    string
	probeKey       string
}

const (
	missingSnapshotObject   = "missing"
	snapshotObjectReadError = "read_error"
)

func (r *snapshotVerificationReport) setExpectedManifest(manifest snapshotManifest, total int64) {
	r.ExpectedObjects, r.ExpectedBytes = len(manifest.Objects), total
	r.SourcePrefix = manifest.SourcePrefix
	r.AsOf = manifest.AsOf
	r.MetadataInManifest = manifest.hasMetadata()
}

func verifySnapshot(ctx context.Context, vault store, keys snapshotKeySet, bound limits, report *snapshotVerificationReport, checkpoint *verifyCheckpoint, checks snapshotManifestChecks, workers int) error {
	manifest, total, err := loadSelectedSnapshotManifest(ctx, vault, report.SnapshotID, "", keys, bound, checks)
	if err != nil {
		report.Issues = append(report.Issues, snapshotVerificationIssue{Reason: "manifest_error"})
		return err
	}
	return verifyLoadedSnapshot(ctx, vault, manifest, total, report, checkpoint, workers)
}

func verifyLoadedSnapshot(ctx context.Context, vault store, manifest snapshotManifest, total int64, report *snapshotVerificationReport, checkpoint *verifyCheckpoint, workers int) error {
	report.setExpectedManifest(manifest, total)
	if checkpoint != nil {
		if err := checkpoint.bindManifest(manifest); err != nil {
			report.Issues = append(report.Issues, snapshotVerificationIssue{Reason: "checkpoint_error"})
			return err
		}
	}
	_, err := verifyManifestObjects(ctx, manifest.Objects, report, workers, "vault", func(ctx context.Context, entry snapshotEntry) (string, bool, error) {
		key := snapshotObjectKey(manifest.ID, entry.Key)
		reused, err := verifySnapshotEntry(ctx, vault, key, entry, report.MetadataInManifest, checkpoint)
		return entry.Key, reused, err
	})
	return err
}

func verifyRestore(ctx context.Context, vault, target store, selection restoreSelection, bound limits, report *snapshotVerificationReport, checks snapshotManifestChecks, options restoreAuditOptions) (snapshotManifest, error) {
	manifest, total, err := loadRestoreManifest(ctx, vault, report.SnapshotID, selection, bound, checks)
	if err != nil {
		report.Issues = append(report.Issues, snapshotVerificationIssue{Reason: "manifest_error"})
		return snapshotManifest{}, err
	}
	report.setExpectedManifest(manifest, total)
	if options.probeKey != "" {
		report.probe, err = selectRestoreReceiptProbe(manifest, selection, options.probeKey)
		if err != nil {
			report.Issues = append(report.Issues, snapshotVerificationIssue{Key: options.probeKey, Reason: "probe_key_invalid"})
			return manifest, err
		}
	}
	complete, err := verifyRestoreObjects(ctx, target, manifest, selection, report, options.workers)
	if options.checkExtraKeys {
		prefix := selection.destinationPrefix
		if prefix == "" {
			prefix = selection.prefix
		}
		listComplete, listErr := verifyExtraRestoreKeys(ctx, target, manifest.Objects, selection, prefix, report)
		complete = complete && listComplete
		report.Verified = err == nil && listErr == nil
		err = errors.Join(err, listErr)
	}
	if complete && options.repairPlanPath != "" {
		err = errors.Join(err, saveMissingRestorePlan(ctx, options.repairPlanPath, options.bucketScope, manifest, selection, report))
	}
	return manifest, err
}

func verifyRestoreObjects(ctx context.Context, target store, manifest snapshotManifest, selection restoreSelection, report *snapshotVerificationReport, workers int) (bool, error) {
	return verifyManifestObjects(ctx, manifest.Objects, report, workers, "destination", func(ctx context.Context, entry snapshotEntry) (string, bool, error) {
		key := selection.destinationKey(entry.Key)
		_, err := verifySnapshotObject(ctx, target, key, entry, manifest.hasMetadata())
		return key, false, err
	})
}

// A completed audit can return an error for confirmed object differences.
func verifyManifestObjects(ctx context.Context, objects []snapshotEntry, report *snapshotVerificationReport, workers int, location string, verify func(context.Context, snapshotEntry) (string, bool, error)) (bool, error) {
	group, workerContext := errgroup.WithContext(ctx)
	group.SetLimit(workers)
	results := make([]snapshotVerificationResult, len(objects))
	for i, entry := range objects {
		if workerContext.Err() != nil {
			break
		}
		group.Go(func() error {
			select {
			case <-workerContext.Done():
				return nil
			default:
			}
			key, reused, err := verify(workerContext, entry)
			if err == nil {
				results[i] = snapshotVerificationResult{verified: true, reused: reused}
				return nil
			}
			reason := snapshotVerificationErrorReason(err)
			if reason != snapshotObjectReadError {
				results[i].issue = snapshotVerificationIssue{Key: key, Reason: reason}
				return nil
			}
			// The first fatal read cancels its siblings. Report the cause
			// rather than errors from reads interrupted by that cancellation.
			if workerContext.Err() != nil && ctx.Err() == nil {
				return nil
			}
			results[i].issue = snapshotVerificationIssue{Key: key, Reason: reason}
			return fmt.Errorf("verify %s object %q: %w", location, key, err)
		})
	}
	readErr := group.Wait()
	firstIssue := len(report.Issues)
	for i, result := range results {
		entry := objects[i]
		if result.issue.Reason != "" {
			report.Issues = append(report.Issues, result.issue)
		}
		if result.verified {
			report.Objects++
			report.Bytes += entry.Bytes
			if result.reused {
				report.ReusedObjects++
				report.ReusedBytes += entry.Bytes
			}
		}
	}
	if report.observeObjects != nil {
		report.observeObjects(objects, results, firstIssue)
	}
	if readErr != nil {
		return false, readErr
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if len(report.Issues) != 0 {
		return true, fmt.Errorf("%d snapshot objects failed verification", len(report.Issues))
	}
	report.Verified = true
	return true, nil
}

func snapshotVerificationErrorReason(err error) string {
	switch {
	case isMissingS3Object(err):
		return missingSnapshotObject
	case errors.Is(err, errSnapshotResponseLength) || errors.Is(err, errSnapshotBodyLength):
		return "size_mismatch"
	case errors.Is(err, errSnapshotSHA256):
		return "sha256_mismatch"
	case errors.Is(err, errSnapshotMetadata):
		return "metadata_mismatch"
	default:
		return snapshotObjectReadError
	}
}

func verifySnapshotEntry(ctx context.Context, vault store, key string, entry snapshotEntry, checkMetadata bool, checkpoint *verifyCheckpoint) (bool, error) {
	if checkpoint == nil {
		_, err := verifySnapshotObject(ctx, vault, key, entry, checkMetadata)
		return false, err
	}
	saved, err := checkpoint.readProof(entry.Key)
	if err != nil {
		return false, fmt.Errorf("read verification checkpoint: %w", err)
	}
	hadProof := saved.valid()
	if hadProof && saved.Bytes == entry.Bytes && (!checkMetadata || saved.MetadataSHA256 == entry.MetadataSHA256) {
		current, err := headSnapshotRanges(ctx, vault, key, entry.Bytes, "", "")
		if err == nil && snapshotObjectProof(current.version, current.etag, current.size, current.headers) == saved {
			return true, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	proof, err := verifySnapshotObject(ctx, vault, key, entry, checkMetadata)
	if err != nil && ctx.Err() != nil {
		// Keep the prior proof so a future retry can check it against HEAD.
		return false, err
	}
	if hadProof || proof.valid() {
		if saveErr := checkpoint.saveProof(entry.Key, proof); saveErr != nil {
			return false, fmt.Errorf("save verification checkpoint: %w", saveErr)
		}
	}
	return false, err
}

func verifySnapshotObject(ctx context.Context, source store, key string, entry snapshotEntry, checkMetadata bool) (snapshotVerificationProof, error) {
	if usesSnapshotMultipart(entry.Bytes) {
		object, err := verifySnapshotRanges(ctx, source, key, entry, checkMetadata)
		if err != nil {
			return snapshotVerificationProof{}, err
		}
		return snapshotObjectProof(object.version, object.etag, object.size, object.headers), nil
	}
	object, err := source.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(source.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return snapshotVerificationProof{}, err
	}
	if object == nil || object.Body == nil {
		return snapshotVerificationProof{}, errSnapshotResponseLength
	}
	defer func() { _ = object.Body.Close() }()
	if object.ContentLength == nil || *object.ContentLength != entry.Bytes || aws.ToBool(object.DeleteMarker) {
		return snapshotVerificationProof{}, errSnapshotResponseLength
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(object.Body, entry.Bytes+1))
	if err != nil {
		return snapshotVerificationProof{}, err
	}
	if n != entry.Bytes {
		return snapshotVerificationProof{}, errSnapshotBodyLength
	}
	if base64.StdEncoding.EncodeToString(hash.Sum(nil)) != entry.SHA256 {
		return snapshotVerificationProof{}, errSnapshotSHA256
	}
	if checkMetadata && snapshotMetadataDigest(object) != entry.MetadataSHA256 {
		return snapshotVerificationProof{}, errSnapshotMetadata
	}
	return snapshotObjectProof(aws.ToString(object.VersionId), aws.ToString(object.ETag), entry.Bytes, object), nil
}
