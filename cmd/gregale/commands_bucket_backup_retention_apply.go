package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupCleanupStore interface {
	bucketBackupCleanupPlanner
	bucketBackupPolicyStore
	RequireUnversioned(context.Context) error
	DeleteMatch(context.Context, string, string) error
}

type bucketBackupCleanupResult struct {
	PlanSHA256 string                        `json:"plan_sha256"`
	BackupID   string                        `json:"backup_id"`
	Outcomes   []bucketBackupDeletionOutcome `json:"outcomes"`
}

type bucketBackupDeletionOutcome struct {
	bucketBackupDeletion
	State      string    `json:"state"`
	VerifiedAt time.Time `json:"verified_at"`
}

func cmdBucketBackupRetentionApply(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup retention-apply", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	confirm := flags.Bool("confirm", false, "apply this reviewed backup cleanup plan")
	digest := flags.String("plan-sha256", "", "SHA-256 of the reviewed plan file")
	legacy := flags.Bool("confirm-legacy-writers-stopped", false, "confirm older backup writers have drained before migrating an existing policy")
	timeout := flags.Duration("timeout", 15*time.Minute, "deadline for the cleanup operation")
	state := flags.String("state", "", "private directory for reusing verified manifest pages on retry")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !*confirm || !validBucketFileHash(*digest) || *timeout <= 0 || *timeout > api.ObjectTransferTimeout {
		return printErr("Invalid backup cleanup request", errors.New("provide --confirm, --plan-sha256, and a positive timeout up to 30m"))
	}
	raw, err := readBucketBackupCleanupPlanFile(args[0])
	if err != nil {
		return printErr("Could not read backup cleanup plan", err)
	}
	observed := bucketBackupDigest(raw)
	if observed != *digest {
		return printErr("Backup cleanup plan changed", errors.New("plan file does not match the reviewed SHA-256"))
	}
	cache, err := openBucketBackupApplyPageCache(*state)
	if err != nil {
		return printErr("Could not open backup cleanup state", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var header struct{ Version int }
	if json.Unmarshal(raw, &header) == nil && header.Version == bucketBackupVersionCleanupPlanVersion {
		return cmdApplyBucketBackupVersionCleanup(ctx, raw, observed, *legacy, cache)
	}
	plan, err := parseBucketBackupCleanupPlan(raw)
	if err != nil {
		return printErr("Could not read backup cleanup plan", err)
	}
	target, err := openBucketBackupTarget(plan.Destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	result, applyErr := applyBucketBackupCleanup(ctx, target, plan, observed, *legacy, cache)
	if applyErr == nil || len(result.Outcomes) > 0 {
		var outputErr error
		if jsonOutput {
			outputErr = writeJSON(result)
		} else if applyErr != nil {
			_, outputErr = fmt.Fprintf(osStdout, "Verified %d deletions for backup %s before cleanup stopped\n",
				len(result.Outcomes), result.BackupID)
		} else {
			_, outputErr = fmt.Fprintf(osStdout, "Verified cleanup of backup %s with %d completed deletion records\n",
				result.BackupID, len(result.Outcomes))
		}
		if outputErr != nil {
			return printErr("Could not write backup cleanup result", errors.Join(applyErr, outputErr))
		}
	}
	if applyErr != nil {
		return printErr("Backup cleanup stopped", applyErr)
	}
	return 0
}

func applyBucketBackupCleanup(ctx context.Context, target bucketBackupCleanupStore, plan bucketBackupCleanupPlan,
	digest string, legacyWritersStopped bool, cache *bucketBackupApplyPageCache,
) (result bucketBackupCleanupResult, err error) {
	result = bucketBackupCleanupResult{PlanSHA256: digest, BackupID: plan.BackupID, Outcomes: []bucketBackupDeletionOutcome{}}
	if err := target.RequireUnversioned(ctx); err != nil {
		return result, err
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
	journal := bucketBackupPolicyKey(plan.Policy) + "cleanup/" + digest + "/"
	intent, _, err := readBucketBackupRecord[string](ctx, target, journal+"intent.json", bucketBackupPolicyRecordMax)
	resume := err == nil
	switch {
	case resume && intent != digest:
		return result, errors.New("cleanup journal belongs to a different plan")
	case !resume && !errors.Is(err, s3backup.ErrMissing):
		return result, err
	case !resume && bucketBackupCleanupPlanExpired(plan.EvaluatedAt, plan.IssuedAt, time.Now()):
		return result, errors.New("review a fresh cleanup plan before starting; unused plans expire after an hour")
	}
	scan := bucketBackupRetentionScanOptions{guardOwner: guard.Owner, applyPages: cache}
	if err := recheckBucketBackupCleanup(ctx, target, plan, resume, scan); err != nil {
		return result, err
	}
	if err := qualifyBucketBackupCleanup(ctx, target, bucketBackupPolicyKey(plan.Policy)+"cleanup/probes/"+uuid.NewString()); err != nil {
		return result, fmt.Errorf("destination conditional requests are unverified: %w", err)
	}
	if !policy.Guarded {
		if err := enableBucketBackupGuardProtocol(ctx, target, plan.Policy, policy, etag); err != nil {
			return result, err
		}
	}
	if !resume {
		intent, err := saveBucketBackupRecord(ctx, target, journal+"intent.json", digest, bucketBackupPolicyRecordMax)
		if err != nil {
			return result, err
		}
		if intent != digest {
			return result, errors.New("cleanup intent does not match the reviewed plan")
		}
	}
	if err := retainBucketBackupOwnership(ctx, target, plan, cache); err != nil {
		return result, err
	}
	if plan.Manifest != nil {
		outcome, err := deleteBucketBackupWithJournal(ctx, target, journal, bucketBackupDeletion{
			Key: bucketBackupManifestKey(plan.BackupID), Identity: *plan.Manifest,
		})
		if !outcome.VerifiedAt.IsZero() {
			result.Outcomes = append(result.Outcomes, outcome)
		}
		if err != nil {
			return result, err
		}
	}
	// Each reviewed payload has its own key and outcome record. Bound the
	// work per batch so retries can get past already completed deletions.
	type checkedDeletion struct {
		outcome bucketBackupDeletionOutcome
		err     error
	}
	for batch := range slices.Chunk(plan.Payloads, bucketBackupRetentionParallelism) {
		outcomes := readBucketBackupRetentionBatch(batch, func(deletion bucketBackupDeletion) checkedDeletion {
			outcome, err := deleteBucketBackupWithJournal(ctx, target, journal, deletion)
			return checkedDeletion{outcome: outcome, err: err}
		})
		var failures []error
		for _, item := range outcomes {
			if item.err != nil {
				failures = append(failures, item.err)
			}
			if !item.outcome.VerifiedAt.IsZero() {
				result.Outcomes = append(result.Outcomes, item.outcome)
			}
		}
		if err := errors.Join(failures...); err != nil {
			return result, err
		}
	}
	return result, nil
}

func recheckBucketBackupCleanup(ctx context.Context, target bucketBackupCleanupPlanner, plan bucketBackupCleanupPlan, resume bool, scan bucketBackupRetentionScanOptions) error {
	report, err := inspectBucketBackupRetention(ctx, target, plan.Policy, plan.KeepLast, plan.KeepDays, plan.EvaluatedAt, scan, plan.BackupID)
	if err != nil {
		return err
	}
	run, err := bucketBackupCleanupRun(report, plan.BackupID)
	if err != nil {
		return err
	}
	if run.RunID != plan.RunID || run.ManifestSHA256 != plan.ManifestSHA256 || report.Source != plan.Source {
		return errors.New("selected run or manifest changed after the plan was saved")
	}
	if !resume {
		data, err := json.Marshal(report)
		if err != nil {
			return err
		}
		if bucketBackupDigest(data) != plan.InventorySHA {
			return errors.New("retention inventory changed; review a fresh plan")
		}
	}
	current := make(map[string]bucketBackupRetentionPayload)
	for _, payload := range report.Payloads {
		current[payload.Key] = payload
	}
	for batch := range slices.Chunk(plan.Payloads, bucketBackupRetentionParallelism) {
		checked := readBucketBackupRetentionBatch(batch, func(deletion bucketBackupDeletion) error {
			payload, listed := current[deletion.Key]
			if listed && (payload.State != "reclaim_candidate" || payload.SizeBytes != deletion.Identity.SizeBytes) {
				return fmt.Errorf("payload %s is no longer a reclaim candidate", deletion.Key)
			}
			identity, err := target.Head(ctx, deletion.Key)
			if !listed && resume && errors.Is(err, s3backup.ErrMissing) {
				return nil
			}
			if err != nil || !listed || identity != deletion.Identity {
				return errors.Join(fmt.Errorf("payload identity changed for %s", deletion.Key), err)
			}
			return nil
		})
		for _, err := range checked {
			if err != nil {
				return err
			}
		}
	}
	manifest, err := target.Head(ctx, bucketBackupManifestKey(plan.BackupID))
	if errors.Is(err, s3backup.ErrMissing) && run.State == "retired" && (resume || plan.Manifest == nil) {
		return nil
	}
	if err != nil || plan.Manifest == nil || manifest != *plan.Manifest {
		return errors.Join(errors.New("manifest deletion identity changed"), err)
	}
	return nil
}

func enableBucketBackupGuardProtocol(ctx context.Context, target bucketBackupPolicyStore, name string,
	policy bucketBackupPolicy, etag string,
) error {
	policy.Guarded = true
	data, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	putErr := target.Replace(ctx, bucketBackupPolicyKey(name)+"policy.json", etag, bytes.NewReader(data), int64(len(data)))
	persisted, _, err := readBucketBackupRetentionPolicy(ctx, target, name)
	if err != nil || persisted != policy {
		return errors.Join(errors.New("could not confirm the guarded backup policy migration"), putErr, err)
	}
	return nil
}

func retainBucketBackupOwnership(ctx context.Context, target bucketBackupStore, plan bucketBackupCleanupPlan, cache *bucketBackupApplyPageCache) error {
	key := bucketBackupRetiredManifestKey(plan.Policy, plan.RunID)
	_, _, err := readBucketBackupManifestAt(ctx, target, key, plan.BackupID, plan.ManifestSHA256, "", cache)
	if !errors.Is(err, s3backup.ErrMissing) {
		return err
	}
	_, data, err := readBucketBackupManifestAt(ctx, target, bucketBackupManifestKey(plan.BackupID), plan.BackupID, plan.ManifestSHA256, "", cache)
	if err != nil {
		return err
	}
	putErr := target.Put(ctx, key, bytes.NewReader(data), int64(len(data)))
	if _, _, err := readBucketBackupManifestAt(ctx, target, key, plan.BackupID, plan.ManifestSHA256, "", cache); err != nil {
		return fmt.Errorf("could not verify the retired backup ownership record: %w", errors.Join(putErr, err))
	}
	return nil
}

func deleteBucketBackupWithJournal(ctx context.Context, target bucketBackupCleanupStore, journal string,
	deletion bucketBackupDeletion,
) (bucketBackupDeletionOutcome, error) {
	key := journal + "outcomes/" + bucketBackupDigest([]byte(deletion.Key)) + ".json"
	var outcome bucketBackupDeletionOutcome
	saved, _, err := readBucketBackupRecord[bucketBackupDeletionOutcome](ctx, target, key, bucketBackupPolicyRecordMax)
	recorded := err == nil
	if recorded && (saved.bucketBackupDeletion != deletion || saved.VerifiedAt.IsZero() || !validBucketBackupDeletionOutcome(saved.State)) {
		return outcome, errors.New("cleanup outcome differs from the reviewed deletion")
	}
	if !recorded && !errors.Is(err, s3backup.ErrMissing) {
		return outcome, err
	}
	identity, err := target.Head(ctx, deletion.Key)
	if !errors.Is(err, s3backup.ErrMissing) {
		if err != nil || recorded || identity != deletion.Identity {
			return outcome, errors.Join(fmt.Errorf("deletion identity changed for %s", deletion.Key), err)
		}
		deleteErr := target.DeleteMatch(ctx, deletion.Key, deletion.Identity.ETag)
		_, verifyErr := target.Head(ctx, deletion.Key)
		if !errors.Is(verifyErr, s3backup.ErrMissing) {
			return outcome, errors.Join(fmt.Errorf("could not confirm deletion of %s", deletion.Key), deleteErr, verifyErr)
		}
		outcome.State = "deleted"
		if deleteErr != nil {
			outcome.State = "verified_absent"
		}
	} else if recorded {
		return saved, nil
	} else {
		outcome.State = "verified_absent"
	}
	outcome.bucketBackupDeletion, outcome.VerifiedAt = deletion, time.Now().UTC()
	persisted, err := saveBucketBackupRecord(ctx, target, key, outcome, bucketBackupPolicyRecordMax)
	if err != nil || persisted != outcome {
		return outcome, errors.Join(errors.New("could not confirm the deletion outcome journal"), err)
	}
	return outcome, nil
}

func validBucketBackupDeletionOutcome(value string) bool {
	return value == "deleted" || value == "verified_absent"
}

func qualifyBucketBackupCleanup(ctx context.Context, target bucketBackupCleanupStore, key string) (err error) {
	body := []byte("gregale-retention-condition-check-" + uuid.NewString())
	other := []byte("gregale-condition-must-reject-" + uuid.NewString())
	seedErr := target.Put(ctx, key, bytes.NewReader(body), int64(len(body)))
	if errors.Is(seedErr, s3backup.ErrPrecondition) {
		return seedErr
	}
	// The initial PUT may have committed even when its response was lost.
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if cleanupErr := removeBucketBackupCleanupProbe(cleanupCtx, target, key, body, other); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("clean up qualification key %q: %w", key, cleanupErr))
		}
	}()
	if seedErr != nil {
		return seedErr
	}
	identity, err := target.Head(ctx, key)
	if err != nil {
		return err
	}
	badETag := "\"" + bucketBackupDigest(other)[:32] + "\""
	if badETag == identity.ETag {
		return errors.New("could not generate a different probe ETag")
	}
	putErr := target.Put(ctx, key, bytes.NewReader(other), int64(len(other)))
	replaceErr := target.Replace(ctx, key, badETag, bytes.NewReader(other), int64(len(other)))
	deleteErr := target.DeleteMatch(ctx, key, badETag)
	present, headErr := target.Head(ctx, key)
	if !errors.Is(putErr, s3backup.ErrPrecondition) || !errors.Is(replaceErr, s3backup.ErrPrecondition) ||
		!errors.Is(deleteErr, s3backup.ErrPrecondition) || headErr != nil || present != identity {
		return errors.Join(errors.New("destination failed a conditional write or delete probe"), headErr)
	}
	return nil
}

func removeBucketBackupCleanupProbe(ctx context.Context, target bucketBackupCleanupStore, key string, initial, alternate []byte) error {
	body, etag, err := target.OpenWithETag(ctx, key)
	if errors.Is(err, s3backup.ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(body, int64(max(len(initial), len(alternate)))+1))
	closeBucketResource(body)
	if err != nil {
		return err
	}
	if !s3backup.ValidExactETag(etag) || (!bytes.Equal(raw, initial) && !bytes.Equal(raw, alternate)) {
		return errors.New("qualification object no longer matches the probe")
	}
	deleteErr := target.DeleteMatch(ctx, key, etag)
	if _, err := target.Head(ctx, key); !errors.Is(err, s3backup.ErrMissing) {
		return errors.Join(deleteErr, err, errors.New("cleanup probe still exists"))
	}
	return nil
}

func cmdBucketBackupRetentionUnlock(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup retention-unlock", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	owner := flags.String("owner", "", "observed guard owner UUID")
	stopped := flags.Bool("confirm-stopped", false, "confirm the guard owner and its requests have stopped")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !api.ValidAppSlug(args[0]) || !validBucketUploadID(*owner) || !*stopped {
		return printErr("Invalid backup guard recovery", errors.New("provide the policy, exact --owner, and --confirm-stopped"))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	if err := releaseBucketBackupGuard(context.Background(), target, args[0], *owner); err != nil {
		return printErr("Could not recover backup guard", err)
	}
	if _, err := fmt.Fprintln(osStdout, "Released backup policy guard"); err != nil {
		return printErr("Could not write backup guard result", err)
	}
	return 0
}
