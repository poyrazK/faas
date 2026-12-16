package main

import (
	"context"
	"errors"
	"fmt"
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
		if err != nil {
			return err
		}
		version = retirement.ArchiveVersionID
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
	if (format == bucketBackupPinnedVersion) != (run.ManifestVersionID != "") ||
		wire.App != policy.App || wire.Bucket != policy.Bucket || wire.Prefix != policy.Prefix || count != run.receipt.ObjectCount {
		return errors.New("archived manifest differs from the backup policy or receipt")
	}
	run.State, run.ArchiveVersionID = "retired", version
	return nil
}

func bucketBackupRetentionObjectCount(run *observedBucketBackupRun) int {
	if run.manifest != nil {
		return len(run.manifest.Objects)
	}
	if run.snapshot != nil {
		return len(run.snapshot.Objects)
	}
	return 0
}

// A selected cleanup and a frozen base still need every reference from their
// archived manifests. Other archives need only prove ownership of payloads
// still present. Deleted payloads must not consume the inventory budget.
func loadBucketBackupRetiredEvidence(ctx context.Context, target bucketBackupRetentionReader, policy bucketBackupPolicy,
	runs []*observedBucketBackupRun, report *bucketBackupRetentionReport, cleanupID string, recheck bool,
) {
	full := map[string]bool{cleanupID: true}
	count := 0
	for _, run := range runs {
		if run.snapshot != nil {
			full[run.snapshot.Base.ID] = true
		}
		count += bucketBackupRetentionObjectCount(run)
	}
	for _, run := range runs {
		if run.State != "retired" {
			continue
		}
		if err := ctx.Err(); err != nil {
			report.observe("archived backup inventory deadline", err)
			return
		}
		if recheck {
			current := *run
			err := observeBucketBackupRetirement(ctx, target, policy, report.Policy, &current)
			if err == nil && current.ArchiveVersionID != run.ArchiveVersionID {
				err = errors.New("archived manifest version changed since the checkpoint")
			}
			if err != nil {
				report.observe("recheck archived manifest for "+run.BackupID, err)
				continue
			}
		}
		if err := loadBucketBackupRetiredRun(ctx, target, policy, report.Policy, run, report.Versioned, full[run.BackupID]); err != nil {
			report.observe("archived manifest for "+run.BackupID, err)
			continue
		}
		count += bucketBackupRetentionObjectCount(run)
		if count > bucketBackupRetentionMaxObjects {
			report.observe("archive inventory", errors.New("backup inventory exceeds its object evidence limit"))
			return
		}
	}
}

func loadBucketBackupRetiredRun(ctx context.Context, target bucketBackupRetentionReader, policy bucketBackupPolicy,
	name string, run *observedBucketBackupRun, versioned, full bool,
) error {
	var present map[bucketBackupPayloadVersion]bool
	if !full {
		var err error
		present, err = listBucketBackupArchivedPayloads(ctx, target, run, versioned)
		if err != nil || len(present) == 0 {
			return err
		}
	}
	manifest, _, err := readBucketBackupManifestAt(ctx, target, bucketBackupRetiredManifestKey(name, run.RunID),
		run.BackupID, run.ManifestSHA256, run.ArchiveVersionID)
	if err != nil {
		return err
	}
	if err := validateBucketBackupRetentionManifest(policy, run, manifest); err != nil {
		return err
	}
	if !full {
		var owned []bucketBackupObject
		for _, object := range manifest.Objects {
			id := bucketBackupPayloadVersion{bucketBackupPayloadKey(run.BackupID, object), object.PayloadVersionID}
			if object.PayloadBackupID == "" && present[id] {
				owned = append(owned, object)
			}
		}
		manifest.Objects = owned
	}
	run.manifest = &manifest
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
		present[id] = true
		// A legacy manifest owns the key without specifying a version.
		present[bucketBackupPayloadVersion{key: key}] = true
		return nil
	}
	if versioned {
		// Confirm the original is absent from the version inventory as
		// well as unreadable, including for archives with no payloads left.
		manifest := bucketBackupManifestKey(run.BackupID)
		err := walkBucketBackupRetentionVersionPages(ctx, target, namespace, "", bucketBackupRetentionMaxPages, func(page s3backup.VersionPage) error {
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
	err := walkBucketBackupRetentionPages(ctx, target, prefix, "", bucketBackupRetentionMaxPages, func(page s3backup.ListPage) error {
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
