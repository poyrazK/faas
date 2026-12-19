package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

type bucketCopyReport struct {
	Source     bucketBackupRecoveryTarget   `json:"source"`
	Target     bucketBackupRecoveryTarget   `json:"target"`
	PlanSHA256 string                       `json:"plan_sha256"`
	Results    []bucketBackupRecoveryResult `json:"results"`
}

func cmdBucketCopyApply(args []string) int {
	flags := newFlagSet("bucket copy apply", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var options bucketBackupRecoveryOptions
	confirm, reviewed := bindReviewedBucketApplyFlags(flags, &options)
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketCopyUsage()
	}
	if !*confirm || !validBucketFileHash(*reviewed) || !options.valid() {
		return printErr("Invalid bucket copy request", errors.New("provide --confirm, the reviewed --plan-sha256, and --state, with a valid staging budget and timeout"))
	}
	plan, digest, err := readBucketCopyPlan(args[0])
	if err != nil {
		return printErr("Could not read bucket copy plan", err)
	}
	if digest != *reviewed {
		return printErr("Bucket copy plan changed", errors.New("plan file does not match the reviewed SHA-256"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := applyBucketCopy(ctx, client, plan, digest, options)
	if err != nil {
		return printErr("Could not apply bucket copy plan", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		for _, row := range report.Results {
			if _, err := fmt.Fprintf(osStdout, "%s %q %s\n", row.Status, row.Key, row.Detail); err != nil {
				return printErr("Could not display bucket copy report", err)
			}
		}
	}
	for _, row := range report.Results {
		if row.Status != "copied" && row.Status != "verified" {
			return 1
		}
	}
	return 0
}

func applyBucketCopy(ctx context.Context, client bucketCopyClient, plan bucketCopyPlan, digest string,
	options bucketBackupRecoveryOptions,
) (bucketCopyReport, error) {
	report := bucketCopyReport{
		Source: plan.Source, Target: plan.Target, PlanSHA256: digest,
		Results: make([]bucketBackupRecoveryResult, len(plan.Entries)),
	}
	setup, cancel := context.WithTimeout(ctx, options.Timeout)
	catalog, bucket, err := backupRecoveryBucketCatalog(setup, client, plan.Target)
	cancel()
	if err != nil {
		return report, err
	}
	entries := make([]bucketBackupRecoveryEntry, len(plan.Entries))
	objects := make([]bucketBackupObject, len(plan.Entries))
	for i, entry := range plan.Entries {
		entries[i], objects[i] = entry.bucketBackupRecoveryEntry, bucketCopyObject(entry)
	}
	readPayload := func(ctx context.Context, object bucketBackupObject, dst io.Writer) error {
		metadata, err := bucketCopySourceMetadata(ctx, client, plan.Source, object.Key, object.Source.ETag, object.Source.SizeBytes)
		if err != nil {
			return err
		}
		if !metadata.equal(object.bucketBackupMetadata) {
			return fmt.Errorf("%w: source headers, metadata, or tags changed after review", errBucketSyncPullRemote)
		}
		digest, err := readBucketCopyPayload(ctx, client, plan.Source, object, dst)
		if err != nil {
			return err
		}
		if digest != object.SHA256 {
			return fmt.Errorf("%w: source bytes differ from the reviewed SHA-256", errBucketSyncPullRemote)
		}
		return nil
	}
	options.portableMultipart = true
	err = applyReviewedBucketObjects(ctx, readPayload, client, plan.Target, catalog, bucket,
		entries, objects, report.Results, digest, options)
	for i := range report.Results {
		if report.Results[i].Status == "restored" {
			report.Results[i].Status = "copied"
		}
	}
	return report, err
}
