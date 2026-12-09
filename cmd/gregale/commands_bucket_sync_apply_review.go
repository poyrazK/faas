package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func cmdBucketSyncApplyReview(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	flags := newFlagSet("bucket sync apply-review", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	confirm := flags.Bool("confirm", false, "apply the reviewed recovery candidates")
	receiptPath := flags.String("receipt", "", "verify replacements against an exported restore receipt")
	reviewPath := flags.String("review", "", "apply a saved recovery review")
	backupPath := flags.String("backup-directory", "", "keep displaced files in a separate backup directory")
	resume := flags.Bool("resume", false, "continue the saved recovery apply run")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	if !*confirm || *receiptPath == "" || *reviewPath == "" || *backupPath == "" {
		return printErr("Could not apply recovery review", errors.New("supply --confirm and paths for --receipt, --review, and --backup-directory"))
	}
	if !bucketSyncReviewSwapSupported {
		return printErr("Could not apply recovery review", errors.New("atomic recovery replacement requires macOS or Linux"))
	}
	review, reviewDigest, err := readBucketSyncReviewInputs(args[0], *receiptPath, *reviewPath)
	if err != nil {
		return printErr("Could not apply recovery review", err)
	}
	backup, err := filepath.Abs(*backupPath)
	if err != nil {
		return printErr("Could not resolve backup directory", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := applyBucketSyncCandidateReview(ctx, review, reviewDigest, backup, *resume)
	if err != nil {
		return printErr("Could not apply recovery review", err)
	}
	return writeBucketSyncReviewRunReport(report)
}

func writeBucketSyncReviewRunReport(report bucketSyncApplyReport) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketSyncApply(osStdout, report); err != nil {
		return printErr("Could not write recovery results", err)
	}
	for _, entry := range report.Entries {
		if entry.Status != "completed" && entry.Status != "skipped" {
			return 1
		}
	}
	return 0
}

func readBucketSyncReviewInputs(planPath, receiptPath, reviewPath string) (bucketSyncCandidateReview, string, error) {
	review, reviewDigest, err := readBucketSyncCandidateReview(reviewPath)
	if err != nil {
		return review, "", fmt.Errorf("read recovery review: %w", err)
	}
	plan, digest, err := readSavedBucketSyncPlanAt(planPath, review.Directory)
	if err != nil {
		return review, "", fmt.Errorf("read bucket sync plan: %w", err)
	}
	if plan.Direction != "pull" {
		return review, "", errors.New("recovery review requires a saved pull plan")
	}
	checksums, err := readBucketSyncRestoreReceipt(receiptPath, plan, digest)
	if err != nil {
		return review, "", fmt.Errorf("read bucket sync restore receipt: %w", err)
	}
	if err := validateBucketSyncCandidateReview(review, plan, digest, checksums); err != nil {
		return review, "", err
	}
	return review, reviewDigest, nil
}

func readBucketSyncCandidateReview(path string) (bucketSyncCandidateReview, string, error) {
	var review bucketSyncCandidateReview
	file, err := openCustomerFile(path)
	if err != nil {
		return review, "", err
	}
	defer closeBucketResource(file)
	hash := sha256.New()
	decoder := json.NewDecoder(io.TeeReader(file, hash))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&review); err != nil {
		return review, "", fmt.Errorf("decode review: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return review, "", errors.New("review must contain exactly one JSON object")
	}
	if review.Version != bucketSyncCandidateReviewVersion ||
		!filepath.IsAbs(review.Directory) || filepath.Clean(review.Directory) != review.Directory ||
		!filepath.IsAbs(review.CandidateDirectory) || filepath.Clean(review.CandidateDirectory) != review.CandidateDirectory {
		return review, "", errors.New("invalid recovery review version or directories")
	}
	return review, hex.EncodeToString(hash.Sum(nil)), nil
}

func validateBucketSyncCandidateReview(review bucketSyncCandidateReview, plan bucketSyncPlan, digest string, checksums map[string]string) error {
	if review.PlanSHA256 != digest || review.App != plan.App || review.Bucket != plan.Bucket || !review.AsOf.Equal(plan.AsOf) {
		return errors.New("recovery review does not match the saved pull plan")
	}
	if review.Entries == nil || len(review.Entries) != len(checksums) {
		return errors.New("recovery review does not cover the saved downloads")
	}
	var i, ready int
	for _, entry := range plan.Entries {
		if entry.Action != "would_download" {
			continue
		}
		expected := bucketSyncFileFingerprint{SizeBytes: entry.Remote.SizeBytes, SHA256: checksums[entry.Path]}
		row := review.Entries[i]
		i++
		if row.Path != entry.Path || row.Key != entry.Key || row.VersionID != entry.Remote.VersionID || row.Expected != expected {
			return fmt.Errorf("recovery review does not match the plan and receipt for %q", entry.Path)
		}
		if row.Status != "ready" {
			continue
		}
		if row.Local.Status != "changed" || row.Local.Fingerprint == nil || row.Local.Fingerprint.SizeBytes < 0 ||
			!validBucketFileHash(row.Local.Fingerprint.SHA256) || *row.Local.Fingerprint == expected ||
			row.Candidate.Status != "verified" || row.Candidate.Fingerprint == nil || *row.Candidate.Fingerprint != expected {
			return fmt.Errorf("recovery review has invalid ready fingerprints for %q", entry.Path)
		}
		ready++
	}
	if ready != review.Ready {
		return errors.New("recovery review ready count does not match its entries")
	}
	return nil
}

type bucketSyncReviewApplyRoots struct {
	restore, candidates, backup *os.Root
}

type bucketSyncReviewPaths struct {
	restore, candidates, backup string
}

func resolveBucketSyncReviewPaths(review bucketSyncCandidateReview, backupPath string) (bucketSyncReviewPaths, error) {
	restorePath, err := bucketSyncResolveDirectory(review.Directory)
	if err != nil {
		return bucketSyncReviewPaths{}, err
	}
	candidatePath, err := resolveBucketSyncCandidateDirectory(restorePath, review.CandidateDirectory)
	if err != nil {
		return bucketSyncReviewPaths{}, err
	}
	backupPath, err = bucketSyncResolveDirectory(backupPath)
	if err != nil {
		return bucketSyncReviewPaths{}, err
	}
	for _, directory := range []string{restorePath, candidatePath} {
		if bucketSyncDirectoryContains(directory, backupPath) || bucketSyncDirectoryContains(backupPath, directory) {
			return bucketSyncReviewPaths{}, errors.New("the backup directory must be separate from the restore and candidate directories")
		}
	}
	return bucketSyncReviewPaths{restore: restorePath, candidates: candidatePath, backup: backupPath}, nil
}

func bucketSyncReviewApplyID(reviewDigest string, paths bucketSyncReviewPaths) string {
	scope := sha256.Sum256([]byte("gregale-bucket-sync-apply-review-v1\x00" + reviewDigest + "\x00" + paths.restore + "\x00" + paths.candidates + "\x00" + paths.backup))
	return hex.EncodeToString(scope[:])
}

func bucketSyncReviewTargetLockPath(checkpointDir, restorePath string) string {
	targetID := sha256.Sum256([]byte(restorePath))
	return filepath.Join(filepath.Dir(checkpointDir), "review-target-"+hex.EncodeToString(targetID[:]))
}

func applyBucketSyncCandidateReview(ctx context.Context, review bucketSyncCandidateReview, reviewDigest, backupPath string, resume bool) (bucketSyncApplyReport, error) {
	paths, err := resolveBucketSyncReviewPaths(review, backupPath)
	if err != nil {
		return bucketSyncApplyReport{}, err
	}
	report := bucketSyncApplyReport{
		App: review.App, Bucket: review.Bucket, Direction: "pull", AsOf: review.AsOf, BackupDirectory: paths.backup,
		Entries: make([]bucketSyncApplyResult, 0, len(review.Entries)),
	}
	var roots bucketSyncReviewApplyRoots
	var checkpointDir string
	if review.Ready != 0 {
		roots.restore, err = openBucketSyncRoot(paths.restore)
		if err != nil {
			return report, err
		}
		defer closeBucketResource(roots.restore)
		roots.candidates, err = openBucketSyncPullRoot(paths.candidates, false)
		if err != nil {
			return report, err
		}
		if roots.candidates != nil {
			defer closeBucketResource(roots.candidates)
		}
		id := bucketSyncReviewApplyID(reviewDigest, paths)
		run := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewApplySHA256: id}
		dir, lock, err := openBucketSyncRunCheckpoint("review-"+id, run, resume)
		if err != nil {
			return report, err
		}
		defer closeBucketResource(lock)
		checkpointDir = dir
		targetLock, err := lockBucketCheckpoint(bucketSyncReviewTargetLockPath(dir, paths.restore), "recovery target")
		if err != nil {
			return report, err
		}
		defer closeBucketResource(targetLock)
		roots.backup, err = openBucketSyncPullRoot(paths.backup, true)
		if err != nil {
			return report, err
		}
		defer closeBucketResource(roots.backup)
	}
	for i, entry := range review.Entries {
		result := bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Version: entry.VersionID, Action: "replace"}
		if entry.Status != "ready" {
			result.Status, result.Detail = "skipped", entry.Status
		} else if err := ctx.Err(); err != nil {
			result.Status, result.Detail = "not_attempted", err.Error()
		} else {
			replacement := bucketSyncReviewedReplacement{path: entry.Path, before: *entry.Local.Fingerprint, after: entry.Expected}
			err := applyBucketSyncReviewedFile(ctx, roots, replacement, bucketSyncEntryCheckpointPath(checkpointDir, i))
			recordBucketSyncReviewReplacementOutcome(&result, err)
		}
		report.Entries = append(report.Entries, result)
	}
	return report, nil
}

func recordBucketSyncReviewReplacementOutcome(result *bucketSyncApplyResult, err error) {
	switch {
	case err == nil:
		result.Status = "completed"
	case errors.Is(err, errBucketSyncReviewConflict):
		result.Status = "conflict"
	default:
		result.Status, result.Resumable = "failed", true
	}
	if err != nil {
		result.Detail = redactErrorText(err.Error())
	}
}
