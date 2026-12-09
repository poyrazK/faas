package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/objectreadprobe/handoff"
)

type restoreReceiptCheckReport struct {
	Passed           bool       `json:"passed"`
	Code             string     `json:"code"`
	Detail           string     `json:"detail,omitempty"`
	CheckedAt        time.Time  `json:"checked_at"`
	MaxAge           string     `json:"max_age"`
	RequireExtraKeys bool       `json:"require_extra_keys"`
	SnapshotID       string     `json:"snapshot_id,omitempty"`
	VerifiedAt       *time.Time `json:"verified_at,omitempty"`
	ExtraKeysChecked *bool      `json:"extra_keys_checked,omitempty"`
	ProbeFile        string     `json:"probe_file,omitempty"`
}

func runRestoreReceiptCheck(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("check-restore-receipt", flag.ContinueOnError)
	var primary, vault bucket
	addPrimaryFlags(fs, &primary)
	addVaultFlags(fs, &vault)
	receiptPath := fs.String("receipt", "", "receipt from verify-restore --save-receipt")
	planPath := fs.String("from-plan", "", "restore plan the receipt must cover")
	maxAge := fs.Duration("max-age", 0, "maximum age of a successful verification (required, e.g. 24h)")
	requireExtraKeys := fs.Bool("require-extra-keys", false, "require a successful check for unexpected destination keys")
	var probePath string
	fs.Func("save-probe", "write a private live-read probe file after the receipt passes", func(path string) error {
		if path == "" {
			return errors.New("--save-probe requires a path")
		}
		probePath = path
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *receiptPath == "" || *planPath == "" || *maxAge <= 0 {
		return errors.New("check-restore-receipt requires --receipt, --from-plan, and a positive --max-age")
	}
	if _, err := bucketEndpoint(primary); err != nil {
		return fmt.Errorf("primary: %w", err)
	}
	if _, err := bucketEndpoint(vault); err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report := restoreReceiptCheckReport{
		CheckedAt: time.Now().UTC(), MaxAge: maxAge.String(), RequireExtraKeys: *requireExtraKeys,
	}
	code, checkErr := checkRestoreReceipt(ctx, *receiptPath, *planPath, probePath, primary, vault, *maxAge, &report)
	report.Code, report.Passed = code, checkErr == nil
	if checkErr != nil {
		report.Detail = checkErr.Error()
	}
	return errors.Join(checkErr, json.NewEncoder(output).Encode(report))
}

func checkRestoreReceipt(ctx context.Context, receiptPath, planPath, probePath string, primary, vault bucket, maxAge time.Duration, report *restoreReceiptCheckReport) (string, error) {
	plan, err := readRestorePlan(planPath)
	if errors.Is(err, os.ErrNotExist) {
		return "restore_plan_missing", err
	}
	if err != nil {
		return "restore_plan_invalid", err
	}
	report.SnapshotID = plan.SnapshotID
	if plan.BucketScopeSHA256 != snapshotBucketScope(primary, vault) {
		return "restore_receipt_mismatch", errors.New("restore plan belongs to a different vault or restore bucket")
	}
	selection, err := plan.selection()
	if err != nil {
		return "restore_plan_invalid", err
	}
	keys := selection.sortedKeys()
	selectionSHA256, err := restoreSelectionSHA256(selection.prefix, selection.destinationPrefix, keys)
	if err != nil {
		return "restore_plan_invalid", err
	}

	receipt, err := readRestoreVerificationReceipt(receiptPath)
	if errors.Is(err, os.ErrNotExist) {
		return "restore_receipt_missing", err
	}
	if err != nil {
		return "restore_receipt_invalid", err
	}
	verifiedAt := receipt.VerifiedAt.UTC()
	report.VerifiedAt, report.ExtraKeysChecked = &verifiedAt, &receipt.ExtraKeysChecked
	switch {
	case receipt.VaultScopeSHA256 != snapshotBucketScope(vault) || receipt.DestinationScopeSHA256 != snapshotBucketScope(primary):
		return "restore_receipt_mismatch", errors.New("receipt belongs to a different vault or restore bucket")
	case receipt.SnapshotID != plan.SnapshotID || receipt.ManifestSHA256 != plan.ManifestSHA256:
		return "restore_receipt_mismatch", errors.New("receipt does not match the planned snapshot ID and manifest checksum")
	case receipt.SelectionSHA256 != selectionSHA256 || receipt.Prefix != selection.prefix ||
		receipt.DestinationPrefix != selection.destinationPrefix || receipt.Objects != len(keys):
		return "restore_receipt_mismatch", errors.New("receipt does not match the planned keys and prefix mapping")
	case verifiedAt.After(report.CheckedAt):
		return "restore_receipt_invalid", errors.New("receipt verification time is in the future")
	case verifiedAt.Before(report.CheckedAt.Add(-maxAge)):
		return "restore_receipt_stale", fmt.Errorf("receipt verification is older than %s", maxAge)
	case report.RequireExtraKeys && !receipt.ExtraKeysChecked:
		return "restore_receipt_extra_keys_unchecked", errors.New("receipt lacks a successful extra-key check")
	}
	if probe := receipt.Probe; probe != nil {
		if _, selected := selection.keys[probe.OriginalKey]; !selected || selection.destinationKey(probe.OriginalKey) != probe.DestinationKey {
			return "restore_receipt_mismatch", errors.New("receipt probe does not match the planned keys and prefix mapping")
		}
	}
	if err := ctx.Err(); err != nil {
		return "restore_receipt_check_cancelled", err
	}
	if probePath != "" {
		if receipt.Probe == nil {
			return "restore_probe_unavailable", errors.New("receipt lacks a probe object from verify-restore --probe-key")
		}
		if err := saveCheckedRestoreProbe(probePath, primary, receipt, verifiedAt.Add(maxAge), time.Now()); err != nil {
			return "restore_probe_save_failed", fmt.Errorf("save restore probe: %w", err)
		}
		report.ProbeFile = probePath
	}
	return "restore_receipt_fresh", nil
}

func saveCheckedRestoreProbe(path string, destination bucket, receipt restoreVerificationReceipt, expiresAt, now time.Time) error {
	body, err := checkedRestoreProbeBody(destination, receipt, expiresAt, now)
	if err != nil {
		return err
	}
	err = publishSnapshotFile(path, body)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("restore probe path already exists: %w", err)
	}
	return err
}

func checkedRestoreProbeBody(destination bucket, receipt restoreVerificationReceipt, expiresAt, now time.Time) ([]byte, error) {
	probe := receipt.Probe
	file := handoff.File{
		Version: handoff.Version, SnapshotID: receipt.SnapshotID, ManifestSHA256: receipt.ManifestSHA256,
		VerifiedAt: receipt.VerifiedAt.UTC(), ExpiresAt: expiresAt,
		Endpoint: destination.endpoint, Region: destination.region, Bucket: destination.name,
		Key: probe.DestinationKey, SHA256: probe.SHA256, Bytes: probe.Bytes,
	}
	if _, err := file.Spec("", now); err != nil {
		return nil, err
	}
	body, err := json.Marshal(file)
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}
