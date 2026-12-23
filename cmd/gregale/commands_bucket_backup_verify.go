package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupVerificationReport struct {
	Policy            string                          `json:"policy"`
	BackupID          string                          `json:"backup_id,omitempty"`
	ManifestSHA256    string                          `json:"manifest_sha256,omitempty"`
	ManifestVersionID string                          `json:"manifest_version_id,omitempty"`
	Status            string                          `json:"status"`
	CheckedAt         time.Time                       `json:"checked_at"`
	ObjectsExpected   int                             `json:"objects_expected"`
	ObjectsChecked    int                             `json:"objects_checked"`
	ObjectsVerified   int                             `json:"objects_verified"`
	BytesVerified     int64                           `json:"bytes_verified"`
	Issues            []bucketBackupVerificationIssue `json:"issues,omitempty"`
}

type bucketBackupVerificationIssue struct {
	Key    string `json:"key,omitempty"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

func cmdBucketBackupVerify(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup verify", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	timeout := flags.Duration("timeout", 15*time.Minute, "deadline for verifying the entire snapshot")
	out := flags.String("out", "", "save a successful verification receipt to a new private file")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !api.ValidAppSlug(args[0]) || *timeout <= 0 || *timeout > api.MaxObjectTransferTimeout {
		return printErr("Invalid backup verification", fmt.Errorf("provide a policy and a positive --timeout up to %s", api.MaxObjectTransferTimeout))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	destination.Endpoint = strings.TrimSuffix(destination.Endpoint, "/")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	report := verifyBucketBackup(ctx, target, args[0])
	if report.Status == "passed" && *out != "" {
		receipt := bucketBackupVerificationReceipt{
			Version: 1, Policy: report.Policy, Destination: destination, BackupID: report.BackupID,
			ManifestSHA256: report.ManifestSHA256, ManifestVersionID: report.ManifestVersionID, VerifiedAt: report.CheckedAt,
			Objects: report.ObjectsVerified, Bytes: report.BytesVerified,
		}
		if err := writeNewPrivateJSONFile(*out, receipt); err != nil {
			return printErr("Could not save backup verification receipt", err)
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketBackupVerification(report); err != nil {
		return printErr("Could not write backup verification report", err)
	}
	if report.Status != "passed" {
		return 1
	}
	return 0
}

func verifyBucketBackup(ctx context.Context, target bucketBackupSnapshotReader, name string) (report bucketBackupVerificationReport) {
	report.Policy, report.Status = name, "incomplete"
	defer func() { report.CheckedAt = time.Now().UTC() }()
	latest, manifest, err := readLatestVerifiedBucketBackup(ctx, target, name)
	if latest != nil {
		report.BackupID, report.ManifestSHA256, report.ObjectsExpected = latest.ID, latest.ManifestSHA256, latest.ObjectCount
		report.ManifestVersionID = latest.ManifestVersionID
	}
	switch {
	case err != nil:
		report.issue("", "snapshot_read_error", err)
		return report
	case latest == nil:
		report.Status = "failed"
		report.issue("", "missing_backup", nil)
		return report
	}

	unreadable := false
	for _, object := range manifest.Objects {
		if ctx.Err() != nil {
			break
		}
		err := copyBucketBackupPayload(ctx, target, latest.ID, object, io.Discard)
		if ctx.Err() != nil {
			break
		}
		report.ObjectsChecked++
		switch {
		case err == nil:
			report.ObjectsVerified++
			report.BytesVerified += object.Source.SizeBytes
		case errors.Is(err, s3backup.ErrMissing):
			report.issue(object.Key, "missing_payload", nil)
		case errors.Is(err, errBucketBackupPayloadMismatch):
			report.issue(object.Key, "payload_mismatch", err)
		default:
			report.issue(object.Key, "payload_read_error", err)
			unreadable = true
		}
	}
	if err := ctx.Err(); err != nil {
		report.issue("", "interrupted", err)
		return report
	}
	if unreadable {
		return report
	}
	if len(report.Issues) != 0 {
		report.Status = "failed"
		return report
	}
	// A writer can publish a new latest snapshot while the scan runs. Keep
	// the original ID pinned and recheck that its live manifest is still available.
	if _, err := readBucketBackupManifest(ctx, target, latest.ID, latest.ManifestSHA256, latest.ManifestVersionID); err != nil {
		report.issue("", "snapshot_recheck_error", err)
		return report
	}
	if err := ctx.Err(); err != nil {
		report.issue("", "interrupted", err)
		return report
	}
	report.Status = "passed"
	return report
}

func (r *bucketBackupVerificationReport) issue(key, code string, err error) {
	issue := bucketBackupVerificationIssue{Key: key, Code: code}
	if err != nil {
		issue.Detail = redactErrorText(err.Error())
	}
	r.Issues = append(r.Issues, issue)
}

func renderBucketBackupVerification(report bucketBackupVerificationReport) error {
	if _, err := fmt.Fprintf(osStdout, "Backup verification for %s %s\n", report.Policy, report.Status); err != nil {
		return err
	}
	if report.BackupID != "" {
		if _, err := fmt.Fprintf(osStdout, "Backup ID: %s\nManifest SHA-256: %s\nChecked %d of %d objects. Verified %d objects and %d bytes.\n",
			report.BackupID, report.ManifestSHA256, report.ObjectsChecked, report.ObjectsExpected, report.ObjectsVerified, report.BytesVerified); err != nil {
			return err
		}
	}
	for _, issue := range report.Issues {
		if _, err := fmt.Fprintf(osStdout, "  %s %q %s\n", issue.Code, issue.Key, issue.Detail); err != nil {
			return err
		}
	}
	return nil
}
