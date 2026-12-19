package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupAbandonment struct {
	RunID          string `json:"run_id"`
	SnapshotSHA256 string `json:"snapshot_sha256"`
}

func cmdBucketBackupAbandon(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	name := args[0]
	flags := newFlagSet("bucket backup abandon", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	runID := flags.String("run-id", "", "run UUID of the unfinished backup")
	confirm := flags.Bool("confirm", false, "confirm the run can no longer resume")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !api.ValidAppSlug(name) || !validBucketUploadID(*runID) || !*confirm {
		return printErr("Invalid backup abandonment", errors.New("provide a policy, run UUID, and --confirm"))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, api.ObjectTransferTimeout)
	defer cancel()
	result, err := abandonBucketBackupRun(ctx, target, name, *runID)
	if err != nil {
		return printErr("Could not abandon backup run", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	if _, err := fmt.Fprintf(osStdout, "Abandoned backup run %s\n", result.RunID); err != nil {
		return printErr("Could not write backup abandonment", err)
	}
	return 0
}

func abandonBucketBackupRun(ctx context.Context, target bucketBackupPolicyStore, name, runID string) (result bucketBackupAbandonment, err error) {
	policy, _, err := readBucketBackupRetentionPolicy(ctx, target, name)
	if err != nil {
		return result, err
	}
	if !policy.Guarded {
		return result, errors.New("backup policy must use the cleanup guard before a run can be abandoned")
	}
	guard, err := acquireBucketBackupGuard(ctx, target, name, "backup")
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, releaseBucketBackupGuard(ctx, target, name, guard.Owner)) }()

	run := bucketBackupPolicyKey(name) + "runs/" + runID + "/"
	_, _, err = readBucketBackupRecord[bucketBackupVerifiedRun](ctx, target, run+"verified.json", bucketBackupPolicyRecordMax)
	if err == nil {
		return result, errors.New("a verified backup run cannot be abandoned")
	}
	if !errors.Is(err, s3backup.ErrMissing) {
		return result, err
	}
	key := run + "snapshot.json"
	snapshot, etag, err := readBucketBackupRecord[bucketBackupSnapshot](ctx, target, key, bucketBackupManifestMax)
	if err != nil {
		return result, fmt.Errorf("read snapshot for abandonment: %w", err)
	}
	if !validBucketBackupSnapshotHeader(snapshot, policy) {
		return result, errors.New("invalid saved backup snapshot")
	}
	alreadyAbandoned := snapshot.Abandoned
	// Every retry reads snapshot.json. Adding the field also fences
	// older workers whose snapshot decoder rejects unknown fields.
	snapshot.Abandoned = true
	raw, err := json.Marshal(snapshot)
	if err != nil || len(raw) > bucketBackupManifestMax {
		return result, errors.New("abandoned snapshot exceeds its size limit")
	}
	if !alreadyAbandoned {
		putErr := target.Replace(ctx, key, etag, bytes.NewReader(raw), int64(len(raw)))
		observed, _, err := readBucketBackupRecord[bucketBackupSnapshot](ctx, target, key, bucketBackupManifestMax)
		if err != nil {
			return result, errors.Join(putErr, err)
		}
		observedRaw, err := json.Marshal(observed)
		if err != nil || !bytes.Equal(observedRaw, raw) {
			return result, errors.Join(putErr, err, errors.New("could not confirm the abandoned snapshot"))
		}
	}
	return bucketBackupAbandonment{RunID: runID, SnapshotSHA256: bucketBackupDigest(raw)}, nil
}
