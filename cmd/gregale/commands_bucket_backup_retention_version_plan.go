package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const bucketBackupVersionCleanupPlanVersion = 2

type bucketBackupVersionCleanupPlan struct {
	Version           int                            `json:"version"`
	Policy            string                         `json:"policy"`
	Source            bucketBackupPolicy             `json:"source"`
	Destination       bucketBackupDestination        `json:"destination"`
	EvaluatedAt       time.Time                      `json:"evaluated_at"`
	IssuedAt          time.Time                      `json:"issued_at,omitzero"`
	KeepLast          int                            `json:"keep_last"`
	KeepDays          int                            `json:"keep_days"`
	InventorySHA      string                         `json:"inventory_sha256"`
	RunID             string                         `json:"run_id"`
	BackupID          string                         `json:"backup_id"`
	ManifestKey       string                         `json:"manifest_key"`
	ManifestSHA256    string                         `json:"manifest_sha256"`
	ManifestVersionID string                         `json:"manifest_version_id"`
	ArchiveVersionID  string                         `json:"archive_version_id,omitempty"`
	Payloads          []bucketBackupVersionCandidate `json:"payloads"`
	ReclaimableBytes  int64                          `json:"reclaimable_bytes"`
}

type bucketBackupVersionCandidate struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

func saveBucketBackupVersionCleanupPlan(ctx context.Context, target bucketBackupRetentionReader, destination bucketBackupDestination,
	name, id, out string, keepLast, keepDays int, scan bucketBackupRetentionScanOptions,
) int {
	plan, err := planBucketBackupVersionCleanup(ctx, target, destination, name, id, keepLast, keepDays, scan)
	if err != nil {
		return printErr("Could not plan versioned backup cleanup", err)
	}
	plan.IssuedAt = time.Now().UTC()
	if err := writeNewPrivateJSONFile(out, plan); err != nil {
		return printErr("Could not save versioned cleanup plan", err)
	}
	raw, err := readBucketBackupCleanupPlanFile(out)
	if err != nil {
		return printErr("Could not verify saved versioned cleanup plan", err)
	}
	var saved bucketBackupVersionCleanupPlan
	if err := decodeBucketBackupCleanupPlan(raw, &saved); err != nil {
		return printErr("Could not verify saved versioned cleanup plan", err)
	}
	if err := validateBucketBackupVersionCleanupPlan(saved); err != nil {
		return printErr("Could not verify saved versioned cleanup plan", err)
	}
	digest := bucketBackupDigest(raw)
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Path             string `json:"path"`
			SHA256           string `json:"plan_sha256"`
			Count            int    `json:"payload_count"`
			ReclaimableBytes int64  `json:"reclaimable_bytes"`
		}{out, digest, len(saved.Payloads), saved.ReclaimableBytes}))
	}
	if _, err := fmt.Fprintf(osStdout, "Saved versioned cleanup plan for %s with %d payloads (%d reclaimable bytes)\nPlan SHA-256: %s\n",
		saved.BackupID, len(saved.Payloads), saved.ReclaimableBytes, digest); err != nil {
		return printErr("Could not write versioned cleanup summary", err)
	}
	return 0
}

func planBucketBackupVersionCleanup(ctx context.Context, target bucketBackupRetentionReader, destination bucketBackupDestination,
	name, id string, keepLast, keepDays int, scan bucketBackupRetentionScanOptions,
) (bucketBackupVersionCleanupPlan, error) {
	plan := bucketBackupVersionCleanupPlan{
		Version: bucketBackupVersionCleanupPlanVersion, Policy: name, BackupID: id, Destination: destination,
		KeepLast: keepLast, KeepDays: keepDays, EvaluatedAt: time.Now().UTC(), Payloads: []bucketBackupVersionCandidate{},
	}
	scan.Versioned = true
	report, err := inspectBucketBackupRetention(ctx, target, name, keepLast, keepDays, plan.EvaluatedAt, scan, id)
	if err != nil {
		return plan, err
	}
	run, err := bucketBackupCleanupRun(report, id)
	if err != nil {
		return plan, err
	}
	if report.selectedBaseInUse {
		return plan, errors.New("selected backup is the frozen base of a resumable run")
	}
	if run.ManifestVersionID == "" || report.selected == nil || report.selected.manifest == nil {
		return plan, errors.New("versioned cleanup plans require a verified original or archived manifest")
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return plan, err
	}
	plan.Source, plan.RunID = report.Source, run.RunID
	plan.InventorySHA = bucketBackupDigest(raw)
	plan.ManifestKey, plan.ManifestSHA256 = bucketBackupManifestKey(id), run.ManifestSHA256
	plan.ManifestVersionID, plan.ArchiveVersionID = run.ManifestVersionID, run.ArchiveVersionID

	plan.Payloads, err = bucketBackupVersionCleanupCandidates(report, run.State != "retired")
	if err != nil {
		return plan, err
	}
	for _, payload := range plan.Payloads {
		plan.ReclaimableBytes += payload.SizeBytes
	}
	if run.State == "retired" && len(plan.Payloads) == 0 {
		return plan, errors.New("the selected backup is retired and has no reclaim candidates")
	}
	return plan, validateBucketBackupVersionCleanupPlan(plan)
}

func bucketBackupVersionCleanupCandidates(report bucketBackupRetentionReport, includeArchivedReferences bool) ([]bucketBackupVersionCandidate, error) {
	archived := make(map[string]bool)
	for _, other := range report.Runs {
		archived[other.BackupID] = other.ArchiveVersionID != ""
	}
	// A selected live run may be the last reference to a version owned
	// by an already retired backup. The archive proves its ownership.
	selected := make(map[bucketBackupPayloadVersion]*bucketBackupRetentionReference, len(report.selected.manifest.Objects))
	for _, object := range report.selected.manifest.Objects {
		if object.OwnerID == report.selected.BackupID || includeArchivedReferences && archived[object.OwnerID] {
			id := object.version()
			if id.versionID == "" {
				id.versionID = s3backup.NullVersionID
			}
			selected[id] = object
		}
	}
	versions := make([]bucketBackupVersionCandidate, 0)
	for _, payload := range report.Payloads {
		object, ok := selected[bucketBackupPayloadVersion{payload.Key, payload.VersionID}]
		if !ok || payload.State != "reclaim_candidate" {
			continue
		}
		if payload.SizeBytes != object.SizeBytes || payload.sha256 != object.SHA256 {
			return nil, fmt.Errorf("version %q of payload %q differs from its ownership evidence", payload.VersionID, payload.Key)
		}
		versions = append(versions, bucketBackupVersionCandidate{
			Key: payload.Key, VersionID: payload.VersionID, SizeBytes: payload.SizeBytes, SHA256: object.SHA256,
		})
	}
	return versions, nil
}

func validateBucketBackupVersionCleanupPlan(plan bucketBackupVersionCleanupPlan) error {
	if plan.Version != bucketBackupVersionCleanupPlanVersion || !api.ValidAppSlug(plan.Policy) || !validBucketUploadID(plan.RunID) ||
		plan.BackupID != bucketBackupPolicyID(plan.Policy, plan.RunID) ||
		!validBucketBackupCleanupPlanTimes(plan.EvaluatedAt, plan.IssuedAt) ||
		plan.ManifestKey != bucketBackupManifestKey(plan.BackupID) || !validBucketFileHash(plan.InventorySHA) ||
		!validBucketFileHash(plan.ManifestSHA256) || !validBucketBackupCleanupVersion(plan.ManifestVersionID) ||
		plan.ArchiveVersionID != "" && !validBucketBackupCleanupVersion(plan.ArchiveVersionID) ||
		!validBucketBackupCleanupRules(plan.KeepLast, plan.KeepDays) ||
		plan.Payloads == nil || len(plan.Payloads) > bucketBackupPolicyMaxObjects ||
		plan.ArchiveVersionID != "" && len(plan.Payloads) == 0 {
		return errors.New("invalid versioned cleanup plan identity")
	}
	var total int64
	previous := ""
	for _, payload := range plan.Payloads {
		relative, namespaced := strings.CutPrefix(payload.Key, bucketBackupNamespace)
		owner, hash, object := strings.Cut(relative, "/objects/")
		if !namespaced || !object || !validBucketUploadID(owner) || !validBucketFileHash(hash) ||
			payload.Key <= previous || !validBucketBackupCleanupVersion(payload.VersionID) ||
			!validBucketFileHash(payload.SHA256) || payload.SizeBytes < 0 || payload.SizeBytes > api.MaxObjectUploadBytes {
			return errors.New("invalid or repeated versioned cleanup payload")
		}
		total += payload.SizeBytes
		previous = payload.Key
	}
	if total != plan.ReclaimableBytes {
		return errors.New("inconsistent versioned cleanup byte total")
	}
	return nil
}

func validBucketBackupCleanupVersion(id string) bool {
	return id == s3backup.NullVersionID || s3backup.ValidVersionID(id)
}
