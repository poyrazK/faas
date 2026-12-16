package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

func assignBucketBackupRetention(runs []*observedBucketBackupRun, latest *bucketBackupVerifiedRun, cutoff time.Time,
	report *bucketBackupRetentionReport,
) map[string]*observedBucketBackupRun {
	byID := make(map[string]*observedBucketBackupRun)
	verified := make([]*observedBucketBackupRun, 0, len(runs))
	for _, run := range runs {
		if run.receipt != nil {
			byID[run.BackupID] = run
			if run.State != "retired" {
				verified = append(verified, run)
			}
		}
	}
	if latest == nil && len(verified) > 0 {
		report.observe("latest backup", errors.New("verified runs exist but the latest receipt is unavailable"))
	}
	if latest != nil {
		run := byID[latest.ID]
		if run == nil || run.State == "retired" || *run.receipt != *latest {
			report.observe("latest backup", errors.New("latest backup does not match a listed run receipt"))
		}
	}
	slices.SortFunc(verified, func(a, b *observedBucketBackupRun) int {
		if order := b.CapturedAt.Compare(a.CapturedAt); order != 0 {
			return order
		}
		return strings.Compare(b.BackupID, a.BackupID)
	})
	for i, run := range verified {
		if i < report.KeepLast || report.KeepDays > 0 && !run.CapturedAt.Before(cutoff) ||
			latest != nil && latest.ID == run.BackupID {
			run.State = "retained"
		} else {
			run.State = "outside_retention"
		}
	}
	return byID
}

type bucketBackupPayloadProof struct {
	size   int64
	digest string
}

func markBucketBackupRetentionPayloads(runs []*observedBucketBackupRun, byID map[string]*observedBucketBackupRun,
	report *bucketBackupRetentionReport, cleanupID string,
) (map[string]bucketBackupPayloadProof, map[string]bool) {
	owned := make(map[string]bucketBackupPayloadProof)
	protected := make(map[string]bool)
	for _, run := range runs {
		if run.manifest == nil {
			continue
		}
		for _, object := range run.manifest.Objects {
			if object.PayloadBackupID == "" {
				key := bucketBackupPayloadKey(run.BackupID, object)
				owned[key] = bucketBackupPayloadProof{size: object.Source.SizeBytes, digest: object.SHA256}
			}
		}
	}
	mark := func(manifest *bucketBackupManifest) {
		unknown := false
		for _, object := range manifest.Objects {
			key := bucketBackupPayloadKey(manifest.ID, object)
			protected[key] = true
			proof, ok := owned[key]
			if !ok || proof.size != object.Source.SizeBytes || proof.digest != object.SHA256 {
				unknown = true
			}
		}
		if unknown {
			report.observe("manifest "+manifest.ID, errors.New("a protected payload lacks matching ownership and checksum evidence"))
		}
	}
	for _, run := range runs {
		liveOutsidePlan := cleanupID != "" && run.BackupID != cleanupID && run.State == "outside_retention"
		if run.manifest != nil && (run.State == "retained" || liveOutsidePlan) {
			mark(run.manifest)
		}
		if run.snapshot == nil || run.snapshot.Base == (bucketBackupBase{}) {
			continue
		}
		// A retry may have already selected a payload or may still select
		// one. Protect everything reachable from its frozen base manifest.
		base := matchBucketBackupRetentionBase(run.snapshot, byID)
		if base == nil {
			report.observe("run "+run.RunID, errors.New("resumable run has an unverified base backup"))
			continue
		}
		mark(base.manifest)
	}
	return owned, protected
}

func matchBucketBackupRetentionBase(snapshot *bucketBackupSnapshot, byID map[string]*observedBucketBackupRun) *observedBucketBackupRun {
	base := byID[snapshot.Base.ID]
	if !snapshot.Incremental || base == nil || base.manifest == nil ||
		base.receipt.ManifestSHA256 != snapshot.Base.ManifestSHA256 ||
		base.receipt.ManifestVersionID != snapshot.Base.ManifestVersionID {
		return nil
	}
	return base
}

func collectBucketBackupRetentionPayloads(ctx context.Context, target bucketBackupRetentionReader, run *observedBucketBackupRun,
	owned map[string]bucketBackupPayloadProof, protected map[string]bool, report *bucketBackupRetentionReport,
) {
	prefix := bucketBackupNamespace + run.BackupID + "/objects/"
	seen := make(map[string]bool)
	unknown := false
	err := walkBucketBackupRetentionPages(ctx, target, prefix, "", bucketBackupRetentionMaxPages, func(page s3backup.ListPage) error {
		if len(page.Prefixes) != 0 {
			return errors.New("unexpected grouped prefix in payload inventory")
		}
		for _, object := range page.Objects {
			if !strings.HasPrefix(object.Key, prefix) || seen[object.Key] ||
				object.SizeBytes < 0 || object.SizeBytes > api.MaxObjectUploadBytes ||
				len(seen) == bucketBackupPolicyMaxObjects || len(report.Payloads) == bucketBackupRetentionMaxObjects {
				return errors.New("invalid or oversized backup payload inventory")
			}
			seen[object.Key] = true
			state := "unverified"
			proof, ok := owned[object.Key]
			switch {
			case !ok || proof.size != object.SizeBytes:
				unknown = true
			case protected[object.Key]:
				state = "protected"
			default:
				state = "reclaim_candidate"
			}
			report.Payloads = append(report.Payloads, bucketBackupRetentionPayload{
				Key: object.Key, BackupID: run.BackupID, SizeBytes: object.SizeBytes, State: state,
			})
		}
		return nil
	})
	report.observe("payload inventory for "+run.BackupID, err)
	if unknown {
		report.observe("payload inventory for "+run.BackupID, errors.New("listed payloads lack matching manifest ownership or size evidence"))
	}
	if err == nil && run.manifest != nil {
		for _, object := range run.manifest.Objects {
			key := bucketBackupPayloadKey(run.BackupID, object)
			if object.PayloadBackupID == "" && protected[key] && !seen[key] {
				report.observe("payload inventory for "+run.BackupID, errors.New("a protected payload is missing from the destination"))
				break
			}
		}
	}
}
