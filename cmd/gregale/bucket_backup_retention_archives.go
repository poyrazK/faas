package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

// Authenticate the archived root while deferring expansion of its pages.
func observeBucketBackupRetirement(ctx context.Context, target bucketBackupRetentionReader, policy bucketBackupPolicy,
	name string, run *observedBucketBackupRun,
) error {
	var version string
	if run.ManifestVersionID != "" {
		retirement, err := readBucketBackupVersionRetirement(ctx, target, name, run)
		switch {
		case err == nil:
			version = retirement.ArchiveVersionID
		case run.ManifestVersionID == s3backup.NullVersionID && errors.Is(err, s3backup.ErrMissing):
			// Unversioned cleanup archives also predate versioning.
			version = s3backup.NullVersionID
		default:
			return err
		}
	}
	wire, _, err := readBucketBackupManifestRoot(ctx, target, bucketBackupRetiredManifestKey(name, run.RunID),
		run.BackupID, run.ManifestSHA256, version)
	if err != nil {
		return err
	}
	if err := wire.validateRoot(); err != nil {
		return err
	}
	format, count := wire.Version, len(wire.Objects)
	if format == bucketBackupPagedManifestVersion {
		format, count = wire.PayloadFormat, wire.ObjectCount
	}
	if (format == bucketBackupPinnedVersion) != (run.receipt.ManifestVersionID != "") ||
		wire.App != policy.App || wire.Bucket != policy.Bucket || wire.Prefix != policy.Prefix || count != run.receipt.ObjectCount {
		return errors.New("archived manifest differs from the backup policy or receipt")
	}
	run.State, run.ArchiveVersionID = "retired", version
	run.CapturedAt = run.CapturedAt.UTC()
	return nil
}

// A selected cleanup and a frozen base still need every reference from their
// archived manifests. Other archives need only prove ownership of payloads
// still present. Deleted payloads must not consume the inventory budget.
func loadBucketBackupRetiredEvidence(ctx context.Context, target bucketBackupRetentionReader, policy bucketBackupPolicy,
	runs []*observedBucketBackupRun, report *bucketBackupRetentionReport, cleanupID string, recheck bool,
	evidence bucketBackupRetentionEvidence, scope *bucketBackupCleanupScope, indexReclaimed bool, cache *bucketBackupApplyPageCache,
) {
	full := map[string]bool{cleanupID: true}
	for _, run := range runs {
		if run.snapshot != nil {
			full[run.snapshot.Base.ID] = true
		}
	}
	var archived []*observedBucketBackupRun
	for _, run := range runs {
		if run.State == "retired" && (!run.reclaimed || full[run.BackupID]) {
			archived = append(archived, run)
		}
	}
	read := func(run *observedBucketBackupRun) error {
		if run.reclaimed {
			// A selected run or frozen base still needs its full evidence.
			observed, err := observeBucketBackupRun(ctx, target, policy, report.Policy, run.RunID, report.Versioned, cache)
			if err != nil {
				return err
			}
			if observed.bucketBackupRetentionRun != run.bucketBackupRetentionRun {
				return errors.New("reclaimed archive differs from the observed retirement")
			}
			*run = *observed
		} else if recheck {
			current := *run
			if err := observeBucketBackupRetirement(ctx, target, policy, report.Policy, &current); err != nil {
				return err
			}
			if current.ArchiveVersionID != run.ArchiveVersionID {
				return errors.New("archived manifest version changed since the checkpoint")
			}
		}
		fullEvidence := full[run.BackupID]
		if fullEvidence && run.manifest != nil {
			return nil
		}
		if !fullEvidence && !scope.includesOwner(run.BackupID) {
			return nil
		}
		return loadBucketBackupRetiredRun(ctx, target, policy, report.Policy, run, report.Versioned, fullEvidence, cache)
	}
	for batch := range slices.Chunk(archived, bucketBackupRetentionParallelism) {
		if err := ctx.Err(); err != nil {
			report.observe("archived backup inventory deadline", err)
			return
		}
		for i, err := range readBucketBackupRetentionBatch(batch, read) {
			run := batch[i]
			if err != nil {
				report.observe("archived manifest for "+run.BackupID, err)
				continue
			}
			if indexReclaimed && s3backup.ValidVersionID(run.ManifestVersionID) {
				if run.reclaimed {
					report.reclaimed = append(report.reclaimed, run.bucketBackupRetentionRun)
				} else if !scope.includesOwner(run.BackupID) && !full[run.BackupID] {
					report.archiveIndexCandidates = append(report.archiveIndexCandidates, run)
				}
			}
			scope.filter(run.manifest)
			if err := evidence.intern(run.manifest); err != nil {
				report.observe("archive inventory", err)
				return
			}
		}
	}
}

func loadBucketBackupRetiredRun(ctx context.Context, target bucketBackupRetentionReader, policy bucketBackupPolicy,
	name string, run *observedBucketBackupRun, versioned, full bool, cache *bucketBackupApplyPageCache,
) error {
	var present map[bucketBackupPayloadVersion]bool
	if !full {
		var err error
		present, err = listBucketBackupArchivedPayloads(ctx, target, run, versioned)
		if err != nil || len(present) == 0 {
			run.reclaimed = err == nil && versioned && s3backup.ValidVersionID(run.ManifestVersionID)
			return err
		}
	}
	manifest, _, err := readBucketBackupManifestAt(ctx, target, bucketBackupRetiredManifestKey(name, run.RunID),
		run.BackupID, run.ManifestSHA256, run.ArchiveVersionID, cache)
	if err != nil {
		return err
	}
	if err := validateBucketBackupRetentionManifest(policy, run, manifest); err != nil {
		return err
	}
	run.manifest = backupRetentionManifest(manifest, present)
	return nil
}

func listBucketBackupArchivedPayloads(ctx context.Context, target bucketBackupRetentionReader, run *observedBucketBackupRun,
	versioned bool,
) (map[bucketBackupPayloadVersion]bool, error) {
	namespace := bucketBackupNamespace + run.BackupID + "/"
	prefix := namespace + "objects/"
	present := make(map[bucketBackupPayloadVersion]bool)
	add := func(key, version string) error {
		if !strings.HasPrefix(key, prefix) {
			return fmt.Errorf("unexpected key %q in archived payload inventory", key)
		}
		id := bucketBackupPayloadVersion{key: key, versionID: version}
		if present[id] {
			return errors.New("repeated row in archived payload inventory")
		}
		if len(present) >= 2*bucketBackupRetentionMaxObjects {
			return errBucketBackupVersionInventoryLimit
		}
		present[id] = true
		// A legacy manifest owns the key without specifying a version.
		present[bucketBackupPayloadVersion{key: key}] = true
		return nil
	}
	if versioned {
		// Confirm the original is absent from the version inventory as
		// well as unreadable, including for archives with no payloads left.
		manifest := bucketBackupManifestKey(run.BackupID)
		err := walkBucketBackupRetentionVersionPages(ctx, target, namespace, "", func(page s3backup.VersionPage) error {
			if len(page.Prefixes) != 0 {
				return errors.New("unexpected grouped prefix in archived payload inventory")
			}
			for _, entry := range page.Objects {
				if !strings.HasPrefix(entry.Key, namespace) {
					return fmt.Errorf("unexpected key %q in archived version inventory", entry.Key)
				}
				if entry.DeleteMarker {
					continue
				}
				if entry.Key == manifest && entry.VersionID == run.ManifestVersionID {
					return errors.New("an archived backup still has its original manifest version")
				}
				if strings.HasPrefix(entry.Key, prefix) {
					if err := add(entry.Key, entry.VersionID); err != nil {
						return err
					}
				}
			}
			return nil
		})
		return present, err
	}
	err := walkBucketBackupRetentionPages(ctx, target, prefix, "", func(page s3backup.ListPage) error {
		if len(page.Prefixes) != 0 {
			return errors.New("unexpected grouped prefix in archived payload inventory")
		}
		for _, entry := range page.Objects {
			if err := add(entry.Key, ""); err != nil {
				return err
			}
		}
		return nil
	})
	return present, err
}
