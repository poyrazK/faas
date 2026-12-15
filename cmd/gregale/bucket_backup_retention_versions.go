package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupVersionInventoryReader interface {
	ListVersions(context.Context, string, string, s3backup.VersionCursor) (s3backup.VersionPage, error)
}

func walkBucketBackupRetentionVersionPages(ctx context.Context, target bucketBackupRetentionReader, prefix, delimiter string,
	visit func(s3backup.VersionPage) error,
) error {
	reader, ok := target.(bucketBackupVersionInventoryReader)
	if !ok {
		return errors.New("backup destination does not support listing exact versions")
	}
	var cursor s3backup.VersionCursor
	seen := make(map[s3backup.VersionCursor]bool)
	for range bucketBackupRetentionMaxPages {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := reader.ListVersions(ctx, prefix, delimiter, cursor)
		if err != nil {
			return err
		}
		if err := visit(page); err != nil {
			return err
		}
		if page.Next == (s3backup.VersionCursor{}) {
			return nil
		}
		if seen[page.Next] {
			return errors.New("backup version inventory repeated a continuation cursor")
		}
		cursor = page.Next
		seen[cursor] = true
	}
	return errors.New("backup version inventory exceeded its page limit")
}

type bucketBackupPayloadVersion struct {
	key       string
	versionID string
}

var errBucketBackupVersionInventoryLimit = errors.New("backup inventory exceeds its object version limit")

type bucketBackupVersionEvidence struct {
	owned    map[bucketBackupPayloadVersion]bucketBackupPayloadProof
	required map[bucketBackupPayloadVersion]bucketBackupPayloadProof
	legacy   map[string]bool
	observed int
}

func hasVersionedBucketBackupRun(run *observedBucketBackupRun) bool {
	return run.ManifestVersionID != "" || run.snapshot != nil && (run.snapshot.Versioned || run.snapshot.Base.ManifestVersionID != "")
}

func collectBucketBackupRetentionVersions(ctx context.Context, target bucketBackupRetentionReader, runs []*observedBucketBackupRun,
	byID map[string]*observedBucketBackupRun, report *bucketBackupRetentionReport, cleanupID string, recheckArchives bool,
) {
	evidence := bucketBackupVersionEvidence{
		owned:    make(map[bucketBackupPayloadVersion]bucketBackupPayloadProof),
		required: make(map[bucketBackupPayloadVersion]bucketBackupPayloadProof),
		legacy:   make(map[string]bool),
	}
	for _, run := range runs {
		if run.manifest == nil {
			continue
		}
		for _, object := range run.manifest.Objects {
			id := bucketBackupPayloadVersion{bucketBackupPayloadKey(run.BackupID, object), object.PayloadVersionID}
			if id.versionID == "" {
				evidence.legacy[id.key] = true
			}
			if object.PayloadBackupID == "" {
				evidence.owned[id] = bucketBackupPayloadProof{object.Source.SizeBytes, object.SHA256}
			}
		}
	}
	for _, run := range runs {
		// A preview estimates retirement of all expired runs. A plan
		// selects one run, so every other live manifest is protected.
		liveOutsidePlan := cleanupID != "" && run.BackupID != cleanupID && run.State == "outside_retention"
		if run.manifest != nil && (run.State == "retained" || liveOutsidePlan) {
			evidence.protect(run.manifest, report)
		}
		if run.snapshot == nil || run.snapshot.Base == (bucketBackupBase{}) {
			continue
		}
		base := matchBucketBackupRetentionBase(run.snapshot, byID)
		if base == nil {
			report.observe("run "+run.RunID, errors.New("resumable run has an unverified base backup"))
			continue
		}
		evidence.protect(base.manifest, report)
		if cleanupID == base.BackupID && base.State != "retired" {
			report.selectedBaseInUse = true
		}
	}
	for _, run := range runs {
		if ctx.Err() != nil {
			break
		}
		if recheckArchives && run.ArchiveVersionID != "" {
			current := *run
			_, err := readBucketBackupVersionRetirement(ctx, target, report.Policy, &current)
			if err == nil && current.ArchiveVersionID != run.ArchiveVersionID {
				err = errors.New("archived manifest version changed since the checkpoint")
			}
			report.observe("recheck archived manifest for "+run.BackupID, err)
		}
		err := evidence.collectRun(ctx, target, run, report)
		report.observe("version inventory for "+run.BackupID, err)
		if errors.Is(err, errBucketBackupVersionInventoryLimit) {
			break
		}
	}
	if len(evidence.required) != 0 {
		report.observe("version inventory", fmt.Errorf("%d protected payload references are missing or have an unexpected size", len(evidence.required)))
	}
}

func (e *bucketBackupVersionEvidence) protect(manifest *bucketBackupManifest, report *bucketBackupRetentionReport) {
	unknown := false
	for _, object := range manifest.Objects {
		id := bucketBackupPayloadVersion{bucketBackupPayloadKey(manifest.ID, object), object.PayloadVersionID}
		proof := bucketBackupPayloadProof{object.Source.SizeBytes, object.SHA256}
		owned, ok := e.owned[id]
		if !ok || owned != proof {
			unknown = true
		}
		e.required[id] = proof
	}
	if unknown {
		report.observe("manifest "+manifest.ID, errors.New("a protected payload lacks matching ownership and checksum evidence"))
	}
}

func (e *bucketBackupVersionEvidence) collectRun(ctx context.Context, target bucketBackupRetentionReader,
	run *observedBucketBackupRun, report *bucketBackupRetentionReport,
) error {
	prefix := bucketBackupNamespace + run.BackupID + "/"
	manifestKey := bucketBackupManifestKey(run.BackupID)
	sawManifest := false
	seen := make(map[bucketBackupPayloadVersion]bool)
	latest := make(map[string]bool)
	reclaimable := run.State == "outside_retention" || run.State == "retired"
	err := walkBucketBackupRetentionVersionPages(ctx, target, prefix, "", func(page s3backup.VersionPage) error {
		if len(page.Prefixes) != 0 {
			return errors.New("unexpected grouped prefix in payload version inventory")
		}
		for _, version := range page.Objects {
			id := bucketBackupPayloadVersion{version.Key, version.VersionID}
			if e.observed == bucketBackupRetentionMaxObjects {
				return errBucketBackupVersionInventoryLimit
			}
			if seen[id] || version.Latest && latest[id.key] ||
				version.SizeBytes < 0 || version.SizeBytes > api.MaxObjectUploadBytes {
				return errors.New("invalid, repeated or oversized backup version inventory")
			}
			e.observed++
			seen[id] = true
			if version.Latest {
				latest[id.key] = true
			}
			if version.DeleteMarker {
				continue
			}
			if id.key == manifestKey && id.versionID == run.ManifestVersionID {
				sawManifest = true
			}
			if !strings.HasPrefix(id.key, prefix+"objects/") {
				continue
			}
			proof, owned := e.owned[id]
			required, exact := e.required[id]
			state := "unverified"
			switch {
			case exact && version.SizeBytes != required.size || owned && version.SizeBytes != proof.size:
				report.observe("payload "+id.key, errors.New("listed version size differs from manifest evidence"))
			case exact || e.legacy[id.key] || run.snapshot != nil || owned && !reclaimable:
				state = "protected"
			case owned:
				state = "reclaim_candidate"
			}
			if exact && version.SizeBytes == required.size {
				delete(e.required, id)
			}
			current := bucketBackupPayloadVersion{key: id.key}
			if legacy, ok := e.required[current]; ok && version.Latest && version.SizeBytes == legacy.size {
				delete(e.required, current)
			}
			report.Payloads = append(report.Payloads, bucketBackupRetentionPayload{
				Key: id.key, VersionID: id.versionID, BackupID: run.BackupID, SizeBytes: version.SizeBytes, State: state, sha256: proof.digest,
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if run.ManifestVersionID != "" {
		switch {
		case run.ArchiveVersionID != "" && sawManifest:
			return errors.New("an archived backup still has its original manifest version")
		case run.ArchiveVersionID == "" && !sawManifest:
			return errors.New("recorded backup manifest version is missing from the version inventory")
		}
	}
	return nil
}

// A completed retirement binds the verified original to an immutable copy of
// its manifest. The archive remains the ownership proof for shared payloads.
type bucketBackupVersionRetirement struct {
	ManifestVersionID string `json:"manifest_version_id"`
	ArchiveVersionID  string `json:"archive_version_id"`
}

func bucketBackupVersionRetirementKey(name, runID string) string {
	return bucketBackupPolicyKey(name) + "runs/" + runID + "/version-retirement.json"
}

// Called only after the exact original manifest version has disappeared.
func readBucketBackupVersionRetirement(ctx context.Context, target bucketBackupRetentionReader,
	name string, run *observedBucketBackupRun,
) (bucketBackupManifest, error) {
	retirement, _, err := readBucketBackupRecord[bucketBackupVersionRetirement](ctx, target,
		bucketBackupVersionRetirementKey(name, run.RunID), bucketBackupPolicyRecordMax)
	if err != nil {
		return bucketBackupManifest{}, fmt.Errorf("missing original manifest version and no readable retirement receipt: %w", err)
	}
	if retirement.ManifestVersionID != run.ManifestVersionID || !s3backup.ValidVersionID(retirement.ArchiveVersionID) {
		return bucketBackupManifest{}, errors.New("retirement receipt differs from the verified manifest version")
	}
	manifest, err := readBucketBackupVersionArchive(ctx, target, name, run, retirement.ArchiveVersionID)
	if err != nil {
		return bucketBackupManifest{}, err
	}
	run.State, run.ArchiveVersionID = "retired", retirement.ArchiveVersionID
	return manifest, nil
}

func readBucketBackupVersionArchive(ctx context.Context, target bucketBackupReader,
	name string, run *observedBucketBackupRun, versionID string,
) (bucketBackupManifest, error) {
	manifest, _, err := readBucketBackupManifestAt(ctx, target, bucketBackupRetiredManifestKey(name, run.RunID),
		run.BackupID, run.ManifestSHA256, versionID)
	return manifest, err
}
