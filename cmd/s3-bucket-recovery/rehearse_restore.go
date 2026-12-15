package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	restoreRehearsalReceiptVersion      = 1
	restoreRehearsalProbeReceiptVersion = 2
)

type restoreRehearsalOptions struct {
	execute                  bool
	checkpoint, receipt      string
	probeKey, probePath      string
	maxDuration, probeMaxAge time.Duration
	workers                  int
	bounds                   limits
}

type restoreRehearsalReport struct {
	snapshotVerificationReport
	Version           int       `json:"version"`
	Executed          bool      `json:"executed"`
	Passed            bool      `json:"passed"`
	Code              string    `json:"code"`
	Detail            string    `json:"detail,omitempty"`
	ManifestSHA256    string    `json:"manifest_sha256"`
	BucketScopeSHA256 string    `json:"bucket_scope_sha256"`
	SelectionSHA256   string    `json:"selection_sha256"`
	RecoveryPoint     time.Time `json:"recovery_point,omitzero"`
	MaxDuration       string    `json:"max_duration,omitempty"`
	ExtraKeysChecked  bool      `json:"extra_keys_checked"`
	ProbeFile         string    `json:"probe_file,omitempty"`
	ProbeSHA256       string    `json:"probe_sha256,omitempty"`
}

func runRestoreRehearsal(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("rehearse-restore", flag.ContinueOnError)
	var primary, vault bucket
	addPrimaryFlags(fs, &primary)
	addVaultFlags(fs, &vault)
	var options restoreRehearsalOptions
	var checks snapshotManifestChecks
	addTrustedPublicKeyFlag(fs, &checks.trustedKey)
	addRecoveryBoundsFlags(fs, &options.bounds)
	planPath := fs.String("from-plan", "", "saved plan targeting the dedicated rehearsal bucket")
	fs.BoolVar(&options.execute, "execute", false, "run the restore and verify the destination")
	fs.StringVar(&options.checkpoint, "checkpoint", "", "private resumable checkpoint (required for execution)")
	fs.StringVar(&options.receipt, "save-receipt", "", "new private rehearsal receipt path (required for execution)")
	fs.DurationVar(&options.maxDuration, "max-duration", 0, "optional elapsed time budget from initial execution through verification")
	fs.IntVar(&options.workers, "workers", 1, fmt.Sprintf("concurrent object operations (1-%d)", maxSnapshotWorkers))
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-invocation timeout")
	fs.StringVar(&options.probeKey, "probe-key", "", "original selected snapshot key for a checked live-read probe")
	fs.StringVar(&options.probePath, "save-probe", "", "new private live-read probe path")
	fs.DurationVar(&options.probeMaxAge, "probe-max-age", 24*time.Hour, "checked live-read probe lifetime")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *planPath == "" {
		return errors.New("rehearse-restore requires --from-plan")
	}
	if options.bounds.objects < 1 || options.bounds.objects > maxSnapshotObjects || options.bounds.bytes < 1 || *timeout <= 0 {
		return errors.New("invalid recovery bounds or timeout")
	}
	if options.workers < 1 || options.workers > maxSnapshotWorkers {
		return fmt.Errorf("--workers must be between 1 and %d", maxSnapshotWorkers)
	}
	if options.maxDuration < 0 || options.probeMaxAge <= 0 {
		return errors.New("invalid rehearsal time budget or probe lifetime")
	}
	if (options.probeKey == "") != (options.probePath == "") {
		return errors.New("--probe-key and --save-probe must be provided together")
	}
	if options.probeKey != "" && (!validKey(options.probeKey) || !utf8.ValidString(options.probeKey)) {
		return errors.New("--probe-key requires a valid original snapshot key")
	}
	if options.execute {
		if options.checkpoint == "" || options.receipt == "" {
			return errors.New("--execute requires --checkpoint and --save-receipt")
		}
		if err := checkRehearsalOutputPaths(options); err != nil {
			return err
		}
	}

	plan, err := readRestorePlan(*planPath)
	if err != nil {
		return err
	}
	if plan.BucketScopeSHA256 != snapshotBucketScope(primary, vault) {
		return errors.New("restore plan belongs to a different vault or restore bucket")
	}
	selection, err := plan.selection()
	if err != nil {
		return err
	}
	keys := selection.sortedKeys()
	selectionSHA256, err := restoreSelectionSHA256(selection.prefix, selection.destinationPrefix, keys)
	if err != nil {
		return err
	}
	target, err := openStore(primary, "GREGALE_S3_PRIMARY_")
	if err != nil {
		return fmt.Errorf("primary: %w", err)
	}
	source, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	if err := validateRecoveryBucketPair(primary, vault); err != nil {
		return err
	}
	checks.expectedSHA256, checks.expectedSHA256Source = plan.ManifestSHA256, "restore plan"
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	report := restoreRehearsalReport{
		Version: restoreRehearsalReceiptVersion, ManifestSHA256: plan.ManifestSHA256, BucketScopeSHA256: plan.BucketScopeSHA256,
		SelectionSHA256: selectionSHA256,
		snapshotVerificationReport: snapshotVerificationReport{recoveryReport: recoveryReport{
			SnapshotID: plan.SnapshotID, Prefix: selection.prefix, DestinationPrefix: selection.destinationPrefix,
			Keys: keys, StartedAt: time.Now().UTC(),
		}},
	}
	if options.maxDuration > 0 {
		report.MaxDuration = options.maxDuration.String()
	}
	rehearsalErr := rehearseRestore(ctx, primary, source, target, selection, checks, options, &report)
	if report.CompletedAt.IsZero() {
		report.finish()
	}
	report.Passed = rehearsalErr == nil
	if rehearsalErr != nil {
		report.Detail = rehearsalErr.Error()
	}
	return errors.Join(rehearsalErr, json.NewEncoder(output).Encode(report))
}

func rehearseRestore(ctx context.Context, primary bucket, vault, target store, selection restoreSelection, checks snapshotManifestChecks, options restoreRehearsalOptions, report *restoreRehearsalReport) error {
	report.Code = "manifest_error"
	manifest, total, err := loadRestoreManifest(ctx, vault, report.SnapshotID, selection, options.bounds, checks)
	if err != nil {
		return err
	}
	report.setExpectedManifest(manifest, total)
	report.RecoveryPoint = manifest.recoveryPoint()
	report.Code = "unsafe_destination"
	if manifest.SourceBucketSHA256 == "" {
		return errors.New("restore rehearsal requires a snapshot that records its source bucket")
	}
	if matchesRehearsalSource(primary, manifest.SourceBucketSHA256) {
		return errors.New("restore rehearsal requires a dedicated destination bucket separate from the snapshot source")
	}
	if options.probeKey != "" {
		report.Code = "probe_key_invalid"
		report.probe, err = selectRestoreReceiptProbe(manifest, selection, options.probeKey)
		if err != nil {
			return err
		}
	}
	var checkpoint *restoreCheckpoint
	resuming := false
	if options.execute {
		report.Code = "checkpoint_error"
		checkpoint, err = openRestoreCheckpoint(options.checkpoint, report.BucketScopeSHA256, manifest.ID, selection)
		if err != nil {
			return fmt.Errorf("open restore checkpoint: %w", err)
		}
		defer func() { _ = checkpoint.db.Close() }()
		start := checkpoint.state.RehearsalStartedAt
		if !start.IsZero() {
			if start.After(time.Now()) {
				return errors.New("restore rehearsal checkpoint start time is in the future")
			}
			report.StartedAt, resuming = start, true
		}
	}
	report.Code = "preflight_failed"
	report.Preflight = &restorePreflightReport{}
	if err := checkRestorePreflight(ctx, vault, target, manifest, selection, report.Preflight, options.workers); err != nil {
		return err
	}
	if _, err := verifyExtraRestoreKeys(ctx, target, manifest.Objects, selection, "", &report.snapshotVerificationReport); err != nil {
		report.Preflight.Ready = false
		return err
	}
	if !options.execute {
		report.Code = "rehearsal_ready"
		return nil
	}
	if !resuming && report.Preflight.Matching > 0 {
		report.Preflight.Ready = false
		report.Code = "destination_not_empty"
		return errors.New("a new restore rehearsal requires an empty destination bucket")
	}
	report.Code = "checkpoint_error"
	if err := checkpoint.bindManifest(manifest, selection, report.StartedAt); err != nil {
		return err
	}
	report.Executed = true
	report.Code = "restore_failed"
	if err := restoreSnapshotObjects(ctx, vault, target, manifest, selection, &checkpoint.snapshotMultipartCheckpoint, options.workers); err != nil {
		return err
	}
	report.Code = "verification_failed"
	_, verifyErr := verifyRestoreObjects(ctx, target, manifest, selection, &report.snapshotVerificationReport, options.workers)
	complete, listErr := verifyExtraRestoreKeys(ctx, target, manifest.Objects, selection, "", &report.snapshotVerificationReport)
	report.ExtraKeysChecked = complete
	report.Verified = verifyErr == nil && listErr == nil
	if err := errors.Join(verifyErr, listErr); err != nil {
		return err
	}
	report.finish()
	return saveRestoreRehearsal(primary, options, report)
}

func matchesRehearsalSource(destination bucket, sourceScope string) bool {
	if snapshotBucketScope(destination) == sourceScope {
		return true
	}
	endpoint, err := bucketEndpoint(destination)
	if err != nil {
		return false
	}
	// Existing manifests may record either spelling of the HTTPS origin.
	switch endpoint.Port() {
	case "":
		endpoint.Host += ":443"
	case "443":
		endpoint.Host = strings.TrimSuffix(endpoint.Host, ":443")
	default:
		return false
	}
	destination.endpoint = endpoint.String()
	return snapshotBucketScope(destination) == sourceScope
}

func saveRestoreRehearsal(primary bucket, options restoreRehearsalOptions, report *restoreRehearsalReport) error {
	var rehearsalErr error
	var stagedProbe string
	report.Code = "rehearsal_passed"
	switch {
	case options.maxDuration > 0 && report.CompletedAt.Sub(report.StartedAt) > options.maxDuration:
		report.Code = "rehearsal_time_budget_exceeded"
		rehearsalErr = fmt.Errorf("restore rehearsal exceeded the %s time budget", options.maxDuration)
	case options.probePath != "":
		receipt := restoreVerificationReceipt{
			SnapshotID: report.SnapshotID, ManifestSHA256: report.ManifestSHA256,
			VerifiedAt: report.CompletedAt, Probe: report.probe,
		}
		body, err := checkedRestoreProbeBody(primary, receipt, receipt.VerifiedAt.Add(options.probeMaxAge), time.Now().UTC())
		if err == nil {
			stagedProbe, err = stageSnapshotFile(options.probePath, body)
		}
		if err != nil {
			rehearsalErr = report.failProbe(err)
		} else {
			defer func() { _ = os.Remove(stagedProbe) }()
			// A version-1 checker would accept this receipt without the probe.
			report.Version = restoreRehearsalProbeReceiptVersion
			report.ProbeFile, report.ProbeSHA256 = options.probePath, digest(body)
		}
	}
	report.Passed = rehearsalErr == nil
	if rehearsalErr != nil {
		report.Detail = rehearsalErr.Error()
	}
	stagedReceipt, err := stageRehearsalReceipt(options.receipt, report)
	if err == nil {
		defer func() { _ = os.Remove(stagedReceipt) }()
		err = linkRehearsalOutput(stagedReceipt, options.receipt)
	}
	if err != nil {
		report.Code, report.Passed = "receipt_save_failed", false
		report.ProbeFile, report.ProbeSHA256 = "", ""
		return errors.Join(rehearsalErr, fmt.Errorf("save rehearsal receipt: %w", err))
	}
	// The checker requires the exact probe named by the receipt. Publishing it
	// commits the evidence pair after the receipt has reached disk.
	if stagedProbe != "" {
		if err := linkRehearsalOutput(stagedProbe, options.probePath); err != nil {
			rehearsalErr = report.failProbe(err)
			if err := replaceRehearsalReceipt(options.receipt, stagedReceipt, report); err != nil {
				report.Code = "receipt_save_failed"
				return errors.Join(rehearsalErr, fmt.Errorf("save failed rehearsal verdict: %w", err))
			}
		}
	}
	report.Receipt = options.receipt
	return rehearsalErr
}

func (report *restoreRehearsalReport) failProbe(err error) error {
	err = fmt.Errorf("save rehearsal probe: %w", err)
	report.Code, report.Passed, report.Detail = "probe_save_failed", false, err.Error()
	report.ProbeFile, report.ProbeSHA256 = "", ""
	return err
}

func stageRehearsalReceipt(path string, report *restoreRehearsalReport) (string, error) {
	body, err := json.Marshal(report)
	if err != nil {
		return "", err
	}
	return stageSnapshotFile(path, append(body, '\n'))
}

func replaceRehearsalReceipt(path, ownReceipt string, report *restoreRehearsalReport) error {
	failed, err := stageRehearsalReceipt(path, report)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(failed) }()
	if err := requireRehearsalOutputIdentity(ownReceipt, path); err != nil {
		return err
	}
	if err := os.Rename(failed, path); err != nil {
		return err
	}
	dir, _ := splitSnapshotFilePath(path)
	return syncSnapshotDirectory(dir)
}

func linkRehearsalOutput(staged, path string) error {
	if err := os.Link(staged, path); err != nil {
		return err
	}
	dir, _ := splitSnapshotFilePath(path)
	if err := syncSnapshotDirectory(dir); err != nil {
		return errors.Join(err, removeRehearsalOutput(staged, path))
	}
	return nil
}

func removeRehearsalOutput(staged, path string) error {
	if err := requireRehearsalOutputIdentity(staged, path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	dir, _ := splitSnapshotFilePath(path)
	return syncSnapshotDirectory(dir)
}

func requireRehearsalOutputIdentity(staged, path string) error {
	stage, stageErr := os.Stat(staged)
	output, outputErr := os.Lstat(path)
	if err := errors.Join(stageErr, outputErr); err != nil {
		return err
	}
	if !os.SameFile(stage, output) {
		return errors.New("rehearsal output changed during publication")
	}
	return nil
}

func checkRehearsalOutputPaths(options restoreRehearsalOptions) error {
	type outputPath struct {
		flag, leaf string
		parent     os.FileInfo
	}
	var used []outputPath
	fold := cases.Fold()
	for _, file := range []struct{ flag, path string }{
		{"--checkpoint", options.checkpoint}, {"--save-receipt", options.receipt}, {"--save-probe", options.probePath},
	} {
		if file.path == "" {
			continue
		}
		parentPath, filename := splitSnapshotFilePath(file.path)
		parent, err := os.Stat(parentPath)
		if err != nil {
			return fmt.Errorf("%s: %w", file.flag, err)
		}
		if !parent.IsDir() {
			return fmt.Errorf("%s parent must be a directory", file.flag)
		}
		// Compare directory identities and use portable filename equivalence
		// even when neither output exists yet.
		leaf := norm.NFC.String(fold.String(norm.NFC.String(filename)))
		for _, prior := range used {
			if leaf == prior.leaf && os.SameFile(parent, prior.parent) {
				return fmt.Errorf("%s and %s require distinct paths", file.flag, prior.flag)
			}
		}
		used = append(used, outputPath{flag: file.flag, leaf: leaf, parent: parent})
		if file.flag == "--checkpoint" {
			continue
		}
		if _, err := os.Lstat(file.path); err == nil {
			return fmt.Errorf("%s path already exists", file.flag)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s: %w", file.flag, err)
		}
	}
	return nil
}
