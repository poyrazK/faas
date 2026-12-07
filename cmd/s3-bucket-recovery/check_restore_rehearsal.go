package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const maxRestoreRehearsalReceiptSize = maxRestorePlanSize + maxSnapshotReceiptSize

type restoreRehearsalPolicy struct {
	maxAge              time.Duration
	maxDuration         time.Duration
	maxRecoveryPointAge time.Duration
}

type restoreRehearsalCheckReport struct {
	Passed                       bool      `json:"passed"`
	Code                         string    `json:"code"`
	Detail                       string    `json:"detail,omitempty"`
	CheckedAt                    time.Time `json:"checked_at"`
	MaxAge                       string    `json:"max_age"`
	MaxDuration                  string    `json:"max_duration"`
	MaxRecoveryPointAge          string    `json:"max_recovery_point_age"`
	SnapshotID                   string    `json:"snapshot_id,omitempty"`
	CompletedAt                  time.Time `json:"completed_at,omitzero"`
	RecoveryPoint                time.Time `json:"recovery_point,omitzero"`
	EvidenceAgeMilliseconds      *int64    `json:"evidence_age_ms,omitempty"`
	DurationMilliseconds         *int64    `json:"duration_ms,omitempty"`
	RecoveryPointAgeMilliseconds *int64    `json:"recovery_point_age_ms,omitempty"`
}

func runRestoreRehearsalCheck(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("check-restore-rehearsal", flag.ContinueOnError)
	var primary, vault bucket
	addPrimaryFlags(fs, &primary)
	addVaultFlags(fs, &vault)
	planPath := fs.String("from-plan", "", "restore plan the rehearsal must cover")
	receiptPath := fs.String("receipt", "", "receipt from rehearse-restore --save-receipt")
	var policy restoreRehearsalPolicy
	fs.DurationVar(&policy.maxAge, "max-age", 0, "maximum age of the rehearsal evidence (required)")
	fs.DurationVar(&policy.maxDuration, "max-duration", 0, "maximum restore and verification time (required)")
	fs.DurationVar(&policy.maxRecoveryPointAge, "max-recovery-point-age", 0, "maximum age of the recovery point at rehearsal start (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *planPath == "" || *receiptPath == "" {
		return errors.New("check-restore-rehearsal requires --from-plan and --receipt")
	}
	if policy.maxAge <= 0 || policy.maxDuration <= 0 || policy.maxRecoveryPointAge <= 0 {
		return errors.New("check-restore-rehearsal requires positive --max-age, --max-duration, and --max-recovery-point-age")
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
	report := restoreRehearsalCheckReport{
		CheckedAt: time.Now().UTC(), MaxAge: policy.maxAge.String(),
		MaxDuration: policy.maxDuration.String(), MaxRecoveryPointAge: policy.maxRecoveryPointAge.String(),
	}
	code, err := checkRestoreRehearsal(*planPath, *receiptPath, snapshotBucketScope(primary, vault), policy, &report)
	report.Code, report.Passed = code, err == nil
	if err != nil {
		report.Detail = err.Error()
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}

func checkRestoreRehearsal(planPath, receiptPath, bucketScope string, policy restoreRehearsalPolicy, report *restoreRehearsalCheckReport) (string, error) {
	plan, err := readRestorePlan(planPath)
	if errors.Is(err, os.ErrNotExist) {
		return "restore_plan_missing", err
	}
	if err != nil {
		return "restore_plan_invalid", err
	}
	report.SnapshotID = plan.SnapshotID
	if plan.BucketScopeSHA256 != bucketScope {
		return "restore_rehearsal_receipt_mismatch", errors.New("restore plan belongs to a different vault or rehearsal bucket")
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
	receipt, err := readRestoreRehearsalReceipt(receiptPath)
	if errors.Is(err, os.ErrNotExist) {
		return "restore_rehearsal_receipt_missing", err
	}
	if err != nil {
		return "restore_rehearsal_receipt_invalid", err
	}
	switch {
	case receipt.BucketScopeSHA256 != bucketScope:
		return "restore_rehearsal_receipt_mismatch", errors.New("receipt belongs to a different vault or rehearsal bucket")
	case receipt.SnapshotID != plan.SnapshotID || receipt.ManifestSHA256 != plan.ManifestSHA256:
		return "restore_rehearsal_receipt_mismatch", errors.New("receipt does not match the planned snapshot ID and manifest checksum")
	case receipt.SelectionSHA256 != selectionSHA256 || receipt.Prefix != selection.prefix ||
		receipt.DestinationPrefix != selection.destinationPrefix || !slices.Equal(receipt.Keys, keys) || receipt.ExpectedObjects != len(keys):
		return "restore_rehearsal_receipt_mismatch", errors.New("receipt does not match the planned keys and prefix mapping")
	case !receipt.Executed || !receipt.Verified || !receipt.MetadataInManifest || !receipt.ExtraKeysChecked || len(receipt.Issues) != 0:
		return "restore_rehearsal_not_passed", errors.New("receipt must record a completed rehearsal with byte, metadata, and whole-bucket verification")
	case receipt.Objects != receipt.ExpectedObjects || receipt.Bytes != receipt.ExpectedBytes:
		return "restore_rehearsal_receipt_invalid", errors.New("receipt verification counts differ from the expected counts")
	}

	return checkRestoreRehearsalPolicy(receipt, policy, report)
}

func checkRestoreRehearsalPolicy(receipt restoreRehearsalReport, policy restoreRehearsalPolicy, report *restoreRehearsalCheckReport) (string, error) {
	if receipt.CompletedAt.After(report.CheckedAt) {
		return "restore_rehearsal_receipt_invalid", errors.New("receipt completion time is in the future")
	}
	point := receipt.RecoveryPoint
	if point.IsZero() {
		// Receipts that predate recovery_point may still have a historical cutoff.
		point = receipt.AsOf
	}
	if point.After(receipt.StartedAt) || (!receipt.AsOf.IsZero() && !point.Equal(receipt.AsOf)) {
		return "restore_rehearsal_receipt_invalid", errors.New("receipt has an inconsistent recovery point")
	}
	report.CompletedAt = receipt.CompletedAt.UTC()
	report.RecoveryPoint = point.UTC()
	ageMilliseconds := report.CheckedAt.Sub(receipt.CompletedAt).Milliseconds()
	report.EvidenceAgeMilliseconds = &ageMilliseconds
	report.DurationMilliseconds = &receipt.DurationMilliseconds
	if !point.IsZero() {
		pointAgeMilliseconds := receipt.StartedAt.Sub(point).Milliseconds()
		report.RecoveryPointAgeMilliseconds = &pointAgeMilliseconds
	}

	switch {
	case receipt.CompletedAt.Before(report.CheckedAt.Add(-policy.maxAge)):
		return "restore_rehearsal_stale", fmt.Errorf("rehearsal evidence is older than %s", policy.maxAge)
	case receipt.CompletedAt.After(receipt.StartedAt.Add(policy.maxDuration)):
		return "restore_rehearsal_duration_exceeded", fmt.Errorf("restore and verification took longer than %s", policy.maxDuration)
	case point.IsZero():
		return "restore_rehearsal_recovery_point_missing", errors.New("receipt lacks a recovery point or historical cutoff")
	case point.Before(receipt.StartedAt.Add(-policy.maxRecoveryPointAge)):
		return "restore_rehearsal_recovery_point_too_old", fmt.Errorf("recovery point was older than %s when the rehearsal began", policy.maxRecoveryPointAge)
	case !receipt.Passed || receipt.Code != "rehearsal_passed":
		return "restore_rehearsal_not_passed", errors.New("the original rehearsal did not pass")
	default:
		return "restore_rehearsal_passed", nil
	}
}

func readRestoreRehearsalReceipt(path string) (restoreRehearsalReport, error) {
	var receipt restoreRehearsalReport
	body, err := readSnapshotFile(path, "restore rehearsal receipt", maxRestoreRehearsalReceiptSize)
	if err != nil {
		return receipt, err
	}
	if !utf8.Valid(body) {
		return receipt, errors.New("restore rehearsal receipt must contain valid UTF-8")
	}
	if err := json.Unmarshal(body, &receipt); err != nil {
		return receipt, fmt.Errorf("decode restore rehearsal receipt: %w", err)
	}
	if receipt.Version != restoreRehearsalReceiptVersion || !validSnapshotID(receipt.SnapshotID) {
		return receipt, errors.New("invalid restore rehearsal receipt version or snapshot identity")
	}
	for _, checksum := range []string{receipt.BucketScopeSHA256, receipt.ManifestSHA256, receipt.SelectionSHA256} {
		if !objectchecksum.ValidPart("SHA256", checksum) {
			return receipt, errors.New("invalid SHA-256 value in restore rehearsal receipt")
		}
	}
	if receipt.StartedAt.IsZero() || receipt.CompletedAt.IsZero() || receipt.CompletedAt.Before(receipt.StartedAt) ||
		receipt.DurationMilliseconds != receipt.CompletedAt.Sub(receipt.StartedAt).Milliseconds() {
		return receipt, errors.New("invalid or inconsistent restore rehearsal timing")
	}
	if !validRehearsalCounts(receipt.Objects, receipt.Bytes) || !validRehearsalCounts(receipt.ExpectedObjects, receipt.ExpectedBytes) {
		return receipt, errors.New("invalid restore rehearsal object or byte count")
	}
	// Missing numeric fields must be distinguishable from valid zero counts and durations.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return receipt, err
	}
	for _, field := range []string{"objects", "bytes", "expected_objects", "expected_bytes", "duration_ms"} {
		if value := fields[field]; len(value) == 0 || string(value) == "null" {
			return receipt, fmt.Errorf("missing %q in restore rehearsal receipt", field)
		}
	}
	return receipt, nil
}

func validRehearsalCounts(objects int, bytes int64) bool {
	return objects >= 0 && objects <= maxSnapshotObjects && bytes >= 0 && bytes <= int64(objects)*maxSnapshotObjectBytes
}
