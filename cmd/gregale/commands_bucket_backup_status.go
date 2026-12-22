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
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type bucketBackupPolicyStatus struct {
	Policy           string                          `json:"policy"`
	Status           string                          `json:"status"`
	MaxAge           string                          `json:"max_age"`
	Latest           *bucketBackupVerifiedRun        `json:"latest,omitempty"`
	LastVerification *bucketBackupVerificationStatus `json:"last_verification,omitempty"`
}

type bucketBackupVerificationStatus struct {
	bucketBackupVerificationReceipt
	MatchesLatest bool `json:"matches_latest"`
}

func cmdBucketBackupStatus(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup status", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	maxAge := flags.Duration("max-age", 0, "maximum age of the last verified source snapshot")
	verificationReceipt := flags.String("verification-receipt", "", "show a saved full verification receipt")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !api.ValidAppSlug(args[0]) || *maxAge <= 0 {
		return printErr("Invalid backup status", errors.New("provide a policy name and positive --max-age"))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	result, err := readBucketBackupPolicyStatus(ctx, target, args[0], *maxAge)
	if err != nil {
		return printErr("Could not verify backup status", err)
	}
	if *verificationReceipt != "" {
		destination.Endpoint = strings.TrimSuffix(destination.Endpoint, "/")
		receipt, err := readBucketBackupVerificationReceipt(*verificationReceipt, args[0], destination)
		if err != nil {
			return printErr("Could not read backup verification receipt", err)
		}
		matchesLatest := result.Latest != nil && receipt.BackupID == result.Latest.ID &&
			receipt.ManifestSHA256 == result.Latest.ManifestSHA256 && receipt.ManifestVersionID == result.Latest.ManifestVersionID
		if matchesLatest && receipt.Objects != result.Latest.ObjectCount {
			return printErr("Invalid backup verification receipt", errors.New("receipt object count differs from the latest backup"))
		}
		result.LastVerification = &bucketBackupVerificationStatus{receipt, matchesLatest}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		if _, err := fmt.Fprintf(osStdout, "Backup policy %s is %s (maximum age %s)\n", result.Policy, result.Status, result.MaxAge); err != nil {
			return printErr("Could not write backup status", err)
		}
		if result.Latest != nil {
			if _, err := fmt.Fprintf(osStdout, "Verified %s from a snapshot captured at %s (%d objects)\nBackup ID: %s\nManifest SHA-256: %s\n",
				result.Latest.VerifiedAt.Format(time.RFC3339), result.Latest.CapturedAt.Format(time.RFC3339),
				result.Latest.ObjectCount, result.Latest.ID, result.Latest.ManifestSHA256); err != nil {
				return printErr("Could not write backup status", err)
			}
			if code := printBucketBackupManifestVersion(result.Latest.ManifestVersionID); code != 0 {
				return code
			}
		}
		if result.LastVerification != nil {
			last := result.LastVerification
			if _, err := fmt.Fprintf(osStdout, "Last full verification: %s for %s (matches latest: %t)\n",
				last.VerifiedAt.Format(time.RFC3339), last.BackupID, last.MatchesLatest); err != nil {
				return printErr("Could not write backup status", err)
			}
		}
	}
	if result.Status != "fresh" {
		return 1
	}
	return 0
}

type bucketBackupSnapshotReader interface {
	bucketBackupReader
	bucketBackupRecordReader
}

func readBucketBackupPolicyStatus(ctx context.Context, target bucketBackupSnapshotReader, name string,
	maxAge time.Duration,
) (bucketBackupPolicyStatus, error) {
	status := bucketBackupPolicyStatus{Policy: name, Status: "missing", MaxAge: maxAge.String()}
	latest, _, err := readLatestVerifiedBucketBackup(ctx, target, name)
	if err != nil || latest == nil {
		return status, err
	}
	status.Status, status.Latest = "fresh", latest
	if time.Since(latest.CapturedAt) > maxAge {
		status.Status = "stale"
	}
	return status, nil
}

func readLatestVerifiedBucketBackup(ctx context.Context, target bucketBackupSnapshotReader, name string,
) (*bucketBackupVerifiedRun, bucketBackupManifest, error) {
	latest, err := readBucketBackupRetentionLatest(ctx, target, name)
	if err != nil || latest == nil {
		return latest, bucketBackupManifest{}, err
	}
	receiptKey := bucketBackupPolicyKey(name) + "runs/" + latest.RunID + "/verified.json"
	receipt, _, err := readBucketBackupRecord[bucketBackupVerifiedRun](ctx, target, receiptKey, bucketBackupPolicyRecordMax)
	if err != nil {
		return latest, bucketBackupManifest{}, err
	}
	if receipt != *latest {
		return latest, bucketBackupManifest{}, errors.New("latest backup differs from its verified run receipt")
	}
	manifest, err := readBucketBackupManifest(ctx, target, latest.ID, latest.ManifestSHA256, latest.ManifestVersionID)
	if err != nil {
		return latest, bucketBackupManifest{}, err
	}
	if (manifest.Version == bucketBackupPinnedVersion) != (latest.ManifestVersionID != "") {
		return latest, bucketBackupManifest{}, errors.New("backup manifest version pin differs from the receipt")
	}
	if len(manifest.Objects) != latest.ObjectCount || transferStatsForBucketBackup(manifest) != latest.Transfer {
		return latest, bucketBackupManifest{}, errors.New("backup manifest counts do not match the receipt")
	}
	if latest.CapturedAt.After(time.Now()) {
		return latest, bucketBackupManifest{}, errors.New("backup snapshot time is in the future")
	}
	return latest, manifest, nil
}

func validateBucketBackupVerifiedRun(name string, record bucketBackupVerifiedRun) error {
	if !validBucketUploadID(record.RunID) || record.ID != bucketBackupPolicyID(name, record.RunID) ||
		record.ManifestKey != bucketBackupManifestKey(record.ID) || !validBucketFileHash(record.ManifestSHA256) ||
		record.ManifestVersionID != "" && !s3backup.ValidVersionID(record.ManifestVersionID) ||
		record.ObjectCount < 0 || record.ObjectCount > bucketBackupPolicyMaxObjects ||
		record.CapturedAt.IsZero() || record.VerifiedAt.Before(record.CapturedAt) {
		return errors.New("invalid verified backup record")
	}
	return nil
}

func publishBucketBackupLatest(ctx context.Context, target bucketBackupPolicyStore, name string, result bucketBackupVerifiedRun) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	key := bucketBackupPolicyKey(name) + "latest.json"
	var writeErr error
	for attempt := 0; attempt <= 4; attempt++ {
		current, etag, readErr := readBucketBackupRecord[bucketBackupVerifiedRun](ctx, target, key, bucketBackupPolicyRecordMax)
		switch {
		case readErr == nil:
			if err := validateBucketBackupVerifiedRun(name, current); err != nil {
				return err
			}
			if current.ID == result.ID {
				if current != result {
					return errors.New("latest backup disagrees with the saved run receipt")
				}
				return nil
			}
			if current.CapturedAt.After(result.CapturedAt) ||
				current.CapturedAt.Equal(result.CapturedAt) && current.ID > result.ID {
				return nil
			}
		case !errors.Is(readErr, s3backup.ErrMissing):
			return errors.Join(writeErr, readErr)
		}
		if attempt == 4 {
			break
		}
		if readErr == nil {
			writeErr = target.Replace(ctx, key, etag, bytes.NewReader(data), int64(len(data)))
		} else {
			writeErr = target.Put(ctx, key, bytes.NewReader(data), int64(len(data)))
		}
	}
	if writeErr != nil {
		return fmt.Errorf("could not update backup status: %w", writeErr)
	}
	return errors.New("could not confirm the latest backup record after conditional writes")
}
