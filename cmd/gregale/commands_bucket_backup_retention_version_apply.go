package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupVersionCleanupStore interface {
	bucketBackupRetentionReader
	bucketBackupPolicyStore
	OpenVersion(context.Context, string, string) (io.ReadCloser, error)
	OpenCurrentVersion(context.Context, string) (io.ReadCloser, string, error)
	PutVersion(context.Context, string, io.Reader, int64) (string, error)
	DeleteVersion(context.Context, string, string) error
	OpenNullVersion(context.Context, string) (io.ReadCloser, string, error)
	OpenNullVersionRange(context.Context, string, string, int64, int64) (io.ReadCloser, string, error)
	DeleteNullVersionMatch(context.Context, string, string) error
	QualifyVersionedCleanup(context.Context, string) error
}

type bucketBackupVersionCleanupResult struct {
	PlanSHA256       string                               `json:"plan_sha256"`
	BackupID         string                               `json:"backup_id"`
	ArchiveVersionID string                               `json:"archive_version_id"`
	Outcomes         []bucketBackupVersionDeletionOutcome `json:"outcomes"`
}

func cmdApplyBucketBackupVersionCleanup(ctx context.Context, raw []byte, digest string, legacyWritersStopped bool, cache *bucketBackupApplyPageCache) int {
	var plan bucketBackupVersionCleanupPlan
	if err := decodeBucketBackupCleanupPlan(raw, &plan); err != nil {
		return printErr("Could not read versioned cleanup plan", err)
	}
	if err := validateBucketBackupVersionCleanupPlan(plan); err != nil {
		return printErr("Could not read versioned cleanup plan", err)
	}
	target, err := openBucketBackupTarget(plan.Destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	result, applyErr := applyBucketBackupVersionCleanup(ctx, target, plan, digest, legacyWritersStopped, cache)
	if applyErr == nil || len(result.Outcomes) > 0 {
		var outputErr error
		if jsonOutput {
			outputErr = writeJSON(result)
		} else if applyErr != nil {
			_, outputErr = fmt.Fprintf(osStdout, "Verified %d deletions for backup %s before cleanup stopped\n",
				len(result.Outcomes), result.BackupID)
		} else {
			_, outputErr = fmt.Fprintf(osStdout, "Verified versioned cleanup of backup %s with %d completed deletion records\n",
				result.BackupID, len(result.Outcomes))
		}
		if outputErr != nil {
			return printErr("Could not write versioned cleanup result", errors.Join(applyErr, outputErr))
		}
	}
	if applyErr != nil {
		return printErr("Versioned backup cleanup stopped", applyErr)
	}
	return 0
}

func applyBucketBackupVersionCleanup(ctx context.Context, target bucketBackupVersionCleanupStore,
	plan bucketBackupVersionCleanupPlan, digest string, legacyWritersStopped bool, cache *bucketBackupApplyPageCache,
) (result bucketBackupVersionCleanupResult, err error) {
	result = bucketBackupVersionCleanupResult{
		BackupID: plan.BackupID, PlanSHA256: digest, ArchiveVersionID: plan.ArchiveVersionID,
		Outcomes: []bucketBackupVersionDeletionOutcome{},
	}
	base := bucketBackupPolicyKey(plan.Policy) + "cleanup/"
	if err := target.QualifyVersionedCleanup(ctx, base+"probes/"); err != nil {
		return result, fmt.Errorf("destination exact-version deletion is unverified: %w", err)
	}
	guard, err := acquireBucketBackupGuard(ctx, target, plan.Policy, "cleanup")
	if err != nil {
		return result, err
	}
	defer func() {
		if releaseErr := releaseBucketBackupGuard(ctx, target, plan.Policy, guard.Owner); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("release cleanup guard %s: %w", guard.Owner, releaseErr))
		}
	}()
	policy, etag, err := readBucketBackupRetentionPolicy(ctx, target, plan.Policy)
	if err != nil {
		return result, err
	}
	if policy.sourceIdentity() != plan.Source {
		return result, errors.New("backup policy changed after the plan was saved")
	}
	if !policy.Guarded && !legacyWritersStopped {
		return result, errors.New("drain older backup writers and pass --confirm-legacy-writers-stopped to migrate this policy")
	}

	journal := bucketBackupVersionCleanupJournal{
		store: target, base: base + digest + "/", policy: plan.Policy,
		guardOwner: guard.Owner, pageCache: cache,
	}
	intent, _, err := readBucketBackupRecord[string](ctx, target, journal.base+"intent.json", bucketBackupPolicyRecordMax)
	resume := err == nil
	switch {
	case resume && intent != digest:
		return result, errors.New("cleanup journal belongs to a different plan")
	case !resume && !errors.Is(err, s3backup.ErrMissing):
		return result, err
	case !resume && bucketBackupCleanupPlanExpired(plan.EvaluatedAt, plan.IssuedAt, time.Now()):
		return result, errors.New("review a fresh cleanup plan before starting; unused plans expire after an hour")
	}

	manifest := bucketBackupVersionDeletion{Key: plan.ManifestKey, VersionID: plan.ManifestVersionID}
	var retirement bucketBackupVersionRetirement
	if resume && plan.ArchiveVersionID == "" {
		retirement, err = journal.loadArchive(ctx, plan)
		if err != nil {
			return result, err
		}
		if retirement.ArchiveVersionID != "" {
			// Recover the receipt before rescanning. The original may have
			// disappeared while its verified archive was still journaled.
			present, err := observeExactBackupVersion(ctx, target, manifest)
			if err != nil {
				return result, err
			}
			if !present {
				requested, err := journal.requested(ctx, manifest)
				if err != nil {
					return result, err
				}
				if !requested {
					return result, errors.New("original manifest disappeared before its deletion was journaled")
				}
				if err := journal.recordRetirement(ctx, plan, retirement); err != nil {
					return result, err
				}
			}
		}
	}
	report, completed, err := recheckBucketBackupVersionCleanup(ctx, journal, plan, retirement, resume)
	// Report the confirmed payload outcomes in plan order, including those
	// recovered before an error during preflight or apply.
	defer func() {
		for _, outcome := range completed.outcomes {
			if outcome.State != "" {
				result.Outcomes = append(result.Outcomes, outcome)
			}
		}
	}()
	if err != nil {
		return result, err
	}
	if !policy.Guarded {
		if err := enableBucketBackupGuardProtocol(ctx, target, plan.Policy, policy, etag); err != nil {
			return result, err
		}
	}
	journal.warmRetiredIndex(ctx, report)
	if !resume {
		if err := saveExactVersionCleanupRecord(ctx, target, journal.base+"intent.json", digest); err != nil {
			return result, err
		}
	}
	if plan.ArchiveVersionID == "" {
		if retirement.ArchiveVersionID == "" {
			retirement, err = journal.prepareArchive(ctx, plan)
			if err != nil {
				return result, err
			}
		}
		outcome, err := journal.deleteVersion(ctx, manifest, plan.ManifestSHA256, -1)
		if !outcome.VerifiedAt.IsZero() {
			result.ArchiveVersionID = retirement.ArchiveVersionID
			result.Outcomes = append(result.Outcomes, outcome)
		}
		if err != nil {
			return result, err
		}
		if err := journal.recordRetirement(ctx, plan, retirement); err != nil {
			return result, err
		}
	}
	for offset := 0; offset < len(plan.Payloads); offset += bucketBackupCleanupBatchSize {
		end := min(offset+bucketBackupCleanupBatchSize, len(plan.Payloads))
		payloads, outcomes := plan.Payloads[offset:end], completed.outcomes[offset:end]
		checkpointed := end <= completed.checkpointed
		for i, payload := range payloads {
			if outcomes[i].State != "" {
				continue
			}
			outcome, err := journal.deleteVersion(ctx, payload.deletion(), payload.SHA256, payload.SizeBytes)
			outcomes[i] = outcome
			if err != nil {
				return result, err
			}
		}
		if !checkpointed {
			if err := journal.savePayloadBatch(ctx, offset/bucketBackupCleanupBatchSize, outcomes); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

func recheckBucketBackupVersionCleanup(ctx context.Context, journal bucketBackupVersionCleanupJournal,
	plan bucketBackupVersionCleanupPlan, retirement bucketBackupVersionRetirement, resume bool,
) (bucketBackupRetentionReport, bucketBackupCleanupProgress, error) {
	var progress bucketBackupCleanupProgress
	scan := bucketBackupRetentionScanOptions{Versioned: true, guardOwner: journal.guardOwner, applyPages: journal.pageCache}
	report, err := inspectBucketBackupRetention(ctx, journal.store, plan.Policy, plan.KeepLast, plan.KeepDays, plan.EvaluatedAt, scan, plan.BackupID)
	if err != nil {
		return report, progress, err
	}
	run, err := bucketBackupCleanupRun(report, plan.BackupID)
	if err != nil {
		return report, progress, err
	}
	if report.selectedBaseInUse {
		return report, progress, errors.New("selected backup is the frozen base of a resumable run")
	}
	if run.RunID != plan.RunID || run.ManifestSHA256 != plan.ManifestSHA256 ||
		run.ManifestVersionID != plan.ManifestVersionID || report.Source != plan.Source {
		return report, progress, errors.New("selected run or manifest changed after the plan was saved")
	}
	switch {
	case plan.ArchiveVersionID != "" && run.ArchiveVersionID != plan.ArchiveVersionID:
		return report, progress, errors.New("archived manifest version changed after the plan was saved")
	case plan.ArchiveVersionID == "" && run.ArchiveVersionID != "" &&
		(!resume || run.ArchiveVersionID != retirement.ArchiveVersionID):
		return report, progress, errors.New("retired manifest does not match the cleanup journal")
	}
	if !resume {
		raw, err := json.Marshal(report)
		if err != nil {
			return report, progress, err
		}
		if bucketBackupDigest(raw) != plan.InventorySHA {
			return report, progress, errors.New("versioned retention inventory changed; review a fresh plan")
		}
	}

	candidates, err := bucketBackupVersionCleanupCandidates(report, plan.ArchiveVersionID == "")
	if err != nil {
		return report, progress, err
	}
	eligible := make(map[bucketBackupPayloadVersion]bucketBackupVersionCandidate, len(candidates))
	for _, candidate := range candidates {
		eligible[bucketBackupPayloadVersion{candidate.Key, candidate.VersionID}] = candidate
	}
	listed := make(map[bucketBackupPayloadVersion]bool, len(report.Payloads))
	for _, payload := range report.Payloads {
		listed[bucketBackupPayloadVersion{payload.Key, payload.VersionID}] = true
	}
	progress.outcomes = make([]bucketBackupVersionDeletionOutcome, len(plan.Payloads))
	if resume {
		if err := journal.loadPayloadBatches(ctx, plan.Payloads, listed, &progress); err != nil {
			return report, progress, err
		}
	}
	offset := progress.checkpointed
	for batch := range slices.Chunk(plan.Payloads[offset:], bucketBackupRetentionParallelism) {
		checked := readBucketBackupRetentionBatch(batch, func(payload bucketBackupVersionCandidate) bucketBackupCleanupRecheck {
			id := bucketBackupPayloadVersion{payload.Key, payload.VersionID}
			if current, ok := eligible[id]; ok && current == payload {
				return bucketBackupCleanupRecheck{}
			}
			if resume && !listed[id] {
				outcome, err := journal.recoverAbsentPayload(ctx, payload.deletion())
				return bucketBackupCleanupRecheck{outcome: outcome, err: err}
			}
			return bucketBackupCleanupRecheck{err: fmt.Errorf("payload %q version %q is no longer a reviewed reclaim candidate", id.key, id.versionID)}
		})
		var failures []error
		for i, check := range checked {
			if check.err != nil {
				failures = append(failures, check.err)
			} else {
				progress.outcomes[offset+i] = check.outcome
			}
		}
		if err := errors.Join(failures...); err != nil {
			return report, progress, err
		}
		offset += len(batch)
	}
	return report, progress, nil
}
