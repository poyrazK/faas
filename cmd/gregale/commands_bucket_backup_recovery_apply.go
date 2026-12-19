package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const backupRecoveryDefaultStagingBytes int64 = 8 << 30

type bucketBackupRecoveryClient interface {
	bucketBackupRecoveryPlanner
	bucketTransferClient
	GetObjectWriteReceipt(context.Context, string, string, string) (api.ObjectWriteReceipt, error)
}

type bucketBackupRecoveryResult struct {
	Key       string `json:"key"`
	Status    string `json:"status"`
	ETag      string `json:"etag,omitempty"`
	Detail    string `json:"detail,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
}

type bucketBackupRecoveryReport struct {
	BackupID   string                       `json:"backup_id"`
	Target     bucketBackupRecoveryTarget   `json:"target"`
	PlanSHA256 string                       `json:"plan_sha256"`
	Results    []bucketBackupRecoveryResult `json:"results"`
}

type bucketBackupRecoveryOptions struct {
	State             string
	Scratch           string
	MaxStagingBytes   int64
	Timeout           time.Duration
	Resume            bool
	portableMultipart bool
	run               bucketBackupRecoveryRun
}

type bucketBackupRecoveryRun struct {
	Version         int    `json:"version"`
	PlanSHA256      string `json:"plan_sha256"`
	ID              string `json:"run_id"`
	LegacyMultipart bool   `json:"legacy_multipart,omitempty"`
}

func bindReviewedBucketApplyFlags(flags *flag.FlagSet, options *bucketBackupRecoveryOptions) (*bool, *string) {
	confirm := flags.Bool("confirm", false, "apply the reviewed plan")
	reviewed := flags.String("plan-sha256", "", "SHA-256 of the reviewed plan file")
	flags.StringVar(&options.State, "state", "", "private checkpoint directory")
	flags.StringVar(&options.Scratch, "scratch", os.TempDir(), "directory for staging one verified object at a time")
	flags.Int64Var(&options.MaxStagingBytes, "max-staging-bytes", backupRecoveryDefaultStagingBytes, "maximum bytes to stage for one object")
	flags.DurationVar(&options.Timeout, "timeout", api.ObjectTransferTimeout, "deadline per object")
	flags.BoolVar(&options.Resume, "resume", false, "continue using the original checkpoint directory")
	return confirm, reviewed
}

func (o bucketBackupRecoveryOptions) valid() bool {
	return o.State != "" && o.Scratch != "" && o.MaxStagingBytes >= 0 &&
		o.Timeout > 0 && o.Timeout <= api.MaxObjectTransferTimeout
}

func cmdBucketBackupRestoreToBucketApply(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup restore-to-bucket-apply", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var options bucketBackupRecoveryOptions
	confirm, reviewed := bindReviewedBucketApplyFlags(flags, &options)
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !*confirm || !validBucketFileHash(*reviewed) || !options.valid() {
		return printErr("Invalid backup recovery request", errors.New("provide --confirm, the reviewed --plan-sha256, and --state, with a valid staging budget and timeout"))
	}
	plan, digest, err := readBucketBackupRecoveryPlan(args[0])
	if err != nil {
		return printErr("Could not read backup recovery plan", err)
	}
	if digest != *reviewed {
		return printErr("Backup recovery plan changed", errors.New("plan file does not match the reviewed SHA-256"))
	}
	source, err := openBucketBackupTarget(plan.Backup)
	if err != nil {
		return printErr("Invalid offsite backup bucket", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in to the recovery destination", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := applyBackupRecovery(ctx, source, client, plan, digest, options)
	if err != nil {
		return printErr("Could not apply backup recovery plan", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		for _, result := range report.Results {
			if _, err := fmt.Fprintf(osStdout, "%s %q %s\n", result.Status, result.Key, result.Detail); err != nil {
				return printErr("Could not display backup recovery report", err)
			}
		}
	}
	for _, result := range report.Results {
		if result.Status != "restored" && result.Status != "verified" {
			return 1
		}
	}
	return 0
}

func applyBackupRecovery(ctx context.Context, source bucketBackupReader, client bucketBackupRecoveryClient,
	plan bucketBackupRecoveryPlan, digest string, options bucketBackupRecoveryOptions,
) (bucketBackupRecoveryReport, error) {
	report := bucketBackupRecoveryReport{
		BackupID: plan.BackupID, Target: plan.Target, PlanSHA256: digest,
		Results: make([]bucketBackupRecoveryResult, len(plan.Entries)),
	}
	setup, cancel := context.WithTimeout(ctx, options.Timeout)
	catalog, bucket, err := backupRecoveryBucketCatalog(setup, client, plan.Target)
	if err != nil {
		cancel()
		return report, err
	}
	manifest, err := readBucketBackupManifest(setup, source, plan.BackupID, plan.ManifestSHA256, plan.ManifestVersionID)
	cancel()
	if err != nil {
		return report, err
	}
	if manifest.Bucket == plan.Target.Bucket || len(manifest.Objects) != len(plan.Entries) {
		return report, errors.New("recovery plan differs from the pinned manifest or names the original source bucket")
	}
	for i, entry := range plan.Entries {
		object := manifest.Objects[i]
		if object.Key != entry.Key || object.Source.SizeBytes != entry.SizeBytes || object.SHA256 != entry.SHA256 ||
			!object.equal(entry.bucketBackupMetadata) {
			return report, fmt.Errorf("recovery plan differs from the pinned manifest at object %q", entry.Key)
		}
	}
	err = applyReviewedBucketObjects(ctx, readBackupRecoveryPayload(source, plan.BackupID), client, plan.Target, catalog, bucket,
		plan.Entries, manifest.Objects, report.Results, digest, options)
	return report, err
}

func applyReviewedBucketObjects(ctx context.Context, readPayload reviewedBucketPayload, client bucketBackupRecoveryClient,
	target bucketBackupRecoveryTarget, catalog api.ObjectBucketList, bucket api.ObjectBucket,
	entries []bucketBackupRecoveryEntry, objects []bucketBackupObject, results []bucketBackupRecoveryResult,
	digest string, options bucketBackupRecoveryOptions,
) error {
	for i, entry := range entries {
		results[i] = bucketBackupRecoveryResult{Key: entry.Key, SizeBytes: entry.SizeBytes, Status: "not_attempted"}
		if entry.Action != "create" {
			results[i].Status, results[i].Detail = "conflict", "destination was occupied when reviewed"
			continue
		}
		// A resume can have a settled or still-active upload under the old
		// limits. Reconcile it before validating any replacement upload.
		if !options.Resume {
			if err := validateBackupRecoveryUpload(catalog, bucket, entry); err != nil {
				return err
			}
		}
	}
	state, err := filepath.Abs(options.State)
	if err != nil {
		return err
	}
	options.State = state
	if !options.Resume {
		if err := os.MkdirAll(state, 0700); err != nil {
			return err
		}
	}
	if err := checkBucketSyncCheckpointDirectory(state); err != nil {
		return err
	}
	runFile, description, entryPrefix := "backup-recovery.json", "backup recovery", "recovery-"
	if options.portableMultipart {
		runFile, description, entryPrefix = "bucket-copy.json", "bucket copy", "copy-"
	}
	runPath := filepath.Join(state, runFile)
	lock, err := lockBucketCheckpoint(runPath, description)
	if err != nil {
		return err
	}
	defer closeBucketResource(lock)
	options.run, err = startBackupRecoveryCheckpoint(runPath, digest, options.Resume)
	if err != nil {
		return err
	}
	for i, entry := range entries {
		if entry.Action == "conflict" {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		path := filepath.Join(state, entryPrefix+bucketBackupDigest([]byte(entry.Key))+".json")
		objectCtx, cancel := context.WithTimeout(ctx, options.Timeout)
		etag, status, err := recoverReviewedBucketObject(objectCtx, readPayload, client, target, objects[i],
			catalog, bucket, path, options)
		cancel()
		row := &results[i]
		row.Status, row.ETag = status, etag
		if err != nil {
			row.Detail = redactErrorText(err.Error())
		}
		if status == "pending" || status == "failed" {
			break
		}
	}
	return nil
}

func startBackupRecoveryCheckpoint(path, digest string, resume bool) (bucketBackupRecoveryRun, error) {
	var saved bucketBackupRecoveryRun
	err := readBucketSyncCheckpoint(path, &saved)
	switch {
	case errors.Is(err, os.ErrNotExist) && !resume:
		run := bucketBackupRecoveryRun{Version: bucketSyncCheckpointVersion, PlanSHA256: digest, ID: uuid.NewString()}
		return run, writeBucketSyncCheckpoint(path, run)
	case errors.Is(err, os.ErrNotExist):
		return saved, errors.New("no recovery checkpoint in the specified state directory")
	case err != nil:
		return saved, err
	case saved.Version != bucketSyncCheckpointVersion || saved.PlanSHA256 != digest:
		return saved, errors.New("recovery checkpoint belongs to a different reviewed plan")
	case !resume:
		return saved, errors.New("the recovery checkpoint already exists; rerun with --resume")
	case saved.ID == "":
		saved.ID, saved.LegacyMultipart = uuid.NewString(), true
		return saved, writeBucketSyncCheckpoint(path, saved)
	case !validBucketUploadID(saved.ID):
		return saved, errors.New("invalid recovery run ID in checkpoint")
	default:
		return saved, nil
	}
}
