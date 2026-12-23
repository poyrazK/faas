package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const (
	bucketBackupRetentionMaxRuns    = 4096
	bucketBackupRetentionMaxObjects = 512 * bucketBackupLegacyPolicyMaxObjects
	bucketBackupRetentionMaxDays    = 36500
)

type bucketBackupRetentionReader interface {
	bucketBackupReader
	bucketBackupRecordReader
	List(context.Context, string, string, string) (s3backup.ListPage, error)
}

type bucketBackupRetentionReport struct {
	Policy                 string                         `json:"policy"`
	Versioned              bool                           `json:"versioned,omitempty"`
	Source                 bucketBackupPolicy             `json:"source"`
	Latest                 string                         `json:"latest_backup_id,omitempty"`
	KeepLast               int                            `json:"keep_last"`
	KeepDays               int                            `json:"keep_days,omitempty"`
	Complete               bool                           `json:"complete"`
	Runs                   []bucketBackupRetentionRun     `json:"runs"`
	Payloads               []bucketBackupRetentionPayload `json:"payloads"`
	Reclaimable            bucketBackupRetentionTotals    `json:"reclaimable"`
	Protected              bucketBackupRetentionTotals    `json:"protected"`
	Unverified             bucketBackupRetentionTotals    `json:"unverified"`
	Progress               *bucketBackupRetentionProgress `json:"progress,omitempty"`
	Issues                 []string                       `json:"issues,omitempty"`
	selected               *observedBucketBackupRun
	selectedBaseInUse      bool
	archiveIndex           bucketBackupRetiredIndex
	archiveIndexCandidates []*observedBucketBackupRun
	reclaimed              []bucketBackupRetentionRun
}

type bucketBackupRetentionProgress struct {
	ObservedRuns int `json:"observed_runs"`
	TotalRuns    int `json:"total_runs"`
}

type bucketBackupRetentionRun struct {
	RunID             string    `json:"run_id"`
	BackupID          string    `json:"backup_id"`
	CapturedAt        time.Time `json:"captured_at,omitzero"`
	State             string    `json:"state"`
	ManifestSHA256    string    `json:"manifest_sha256,omitempty"`
	ManifestVersionID string    `json:"manifest_version_id,omitempty"`
	ArchiveVersionID  string    `json:"archive_version_id,omitempty"`
	SnapshotSHA256    string    `json:"snapshot_sha256,omitempty"`
}

type bucketBackupRetentionPayload struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id,omitempty"`
	BackupID  string `json:"backup_id"`
	SizeBytes int64  `json:"size_bytes"`
	State     string `json:"state"`
	sha256    string
}

type bucketBackupRetentionTotals struct {
	Objects int   `json:"objects"`
	Bytes   int64 `json:"bytes"`
}

type observedBucketBackupRun struct {
	bucketBackupRetentionRun
	receipt   *bucketBackupVerifiedRun
	manifest  *bucketBackupRetentionManifest
	snapshot  *bucketBackupSnapshot
	reclaimed bool
}

func cmdBucketBackupRetentionPreview(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup retention-preview", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	var scan bucketBackupRetentionScanOptions
	scan.bind(flags)
	flags.BoolVar(&scan.Versioned, "versioned", false, "inspect exact payload versions in a versioned backup bucket")
	keepLast := flags.Int("keep-last", 0, "number of newest verified backups to keep")
	keepDays := flags.Int("keep-days", 0, "also keep backups captured within this many days")
	timeout := flags.Duration("timeout", 5*time.Minute, "deadline for the complete inventory")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !api.ValidAppSlug(args[0]) || *keepLast < 1 || *keepLast > bucketBackupRetentionMaxRuns ||
		*keepDays < 0 || *keepDays > bucketBackupRetentionMaxDays || *timeout <= 0 || *timeout > api.MaxObjectTransferTimeout || !scan.valid() {
		return printErr("Invalid backup retention preview", fmt.Errorf("provide a policy, --keep-last from 1 to %d, --keep-days from 0 to %d, and a positive timeout up to %s (a positive --batch-runs requires --state)",
			bucketBackupRetentionMaxRuns, bucketBackupRetentionMaxDays, api.MaxObjectTransferTimeout))
	}
	target, err := openBucketBackupTarget(destination)
	if err != nil {
		return printErr("Invalid backup destination", err)
	}
	destination.Endpoint = strings.TrimSuffix(destination.Endpoint, "/")
	scan.Destination = destination
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	report, err := previewBucketBackupRetention(ctx, target, args[0], *keepLast, *keepDays, time.Now().UTC(), scan)
	if err != nil {
		return printErr("Could not inspect backup retention", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketBackupRetention(report); err != nil {
		return printErr("Could not write backup retention preview", err)
	}
	if !report.Complete {
		return 1
	}
	return 0
}

func renderBucketBackupRetention(report bucketBackupRetentionReport) error {
	protected := "Protected in older runs"
	if report.Versioned {
		protected = "Protected across all runs"
	}
	if _, err := fmt.Fprintf(osStdout, "Read-only retention preview for %s\nEstimated reclaimable: %d bytes across %d payloads\n%s: %d bytes across %d payloads\nUnverified: %d bytes across %d payloads\n",
		report.Policy, report.Reclaimable.Bytes, report.Reclaimable.Objects, protected, report.Protected.Bytes, report.Protected.Objects,
		report.Unverified.Bytes, report.Unverified.Objects); err != nil {
		return err
	}
	if report.Progress != nil {
		if _, err := fmt.Fprintf(osStdout, "Observed %d of %d backup runs\n", report.Progress.ObservedRuns, report.Progress.TotalRuns); err != nil {
			return err
		}
	}
	for _, run := range report.Runs {
		if _, err := fmt.Fprintf(osStdout, "%s  %s\n", run.BackupID, run.State); err != nil {
			return err
		}
	}
	for _, issue := range report.Issues {
		if _, err := fmt.Fprintf(osStdout, "  %s\n", issue); err != nil {
			return err
		}
	}
	return nil
}

func previewBucketBackupRetention(ctx context.Context, target bucketBackupRetentionReader,
	name string, keepLast, keepDays int, evaluatedAt time.Time, scan bucketBackupRetentionScanOptions,
) (bucketBackupRetentionReport, error) {
	return inspectBucketBackupRetention(ctx, target, name, keepLast, keepDays, evaluatedAt, scan, "")
}

func inspectBucketBackupRetention(ctx context.Context, target bucketBackupRetentionReader,
	name string, keepLast, keepDays int, evaluatedAt time.Time, scan bucketBackupRetentionScanOptions, cleanupID string,
) (bucketBackupRetentionReport, error) {
	report := bucketBackupRetentionReport{
		Policy: name, KeepLast: keepLast, KeepDays: keepDays, Complete: true, Versioned: scan.Versioned,
		Runs: []bucketBackupRetentionRun{}, Payloads: []bucketBackupRetentionPayload{},
	}
	base := bucketBackupPolicyKey(name)
	policy, _, err := readBucketBackupRetentionPolicy(ctx, target, name)
	if err != nil {
		return report, err
	}
	report.Source = policy.sourceIdentity()
	cutoff := evaluatedAt.AddDate(0, 0, -keepDays)
	var guardRevision string
	if scan.StateDir != "" && !policy.Guarded {
		return report, errors.New("retention checkpoints require the guarded backup policy format")
	}
	allowMissingGuard := !policy.Guarded && scan.StateDir == "" && scan.guardOwner == ""
	if scan.StateDir != "" || scan.Versioned || scan.guardOwner != "" {
		guardRevision, err = readBucketBackupRetentionGuardRevision(ctx, target, name, scan.guardOwner)
		if err != nil && (!allowMissingGuard || !errors.Is(err, s3backup.ErrMissing)) {
			return report, err
		}
	}
	latest, err := readBucketBackupRetentionLatest(ctx, target, name)
	report.observe("latest backup", err)
	if latest != nil {
		report.Latest = latest.ID
	}
	if scan.Versioned && policy.Guarded {
		// The index only avoids redundant reads of already reclaimed archives.
		report.archiveIndex, _ = readBucketBackupRetiredIndex(ctx, target, name)
	}
	runIDs, inventoryErr := listBucketBackupRetentionRuns(ctx, target, base, scan.Versioned)
	report.observe("run inventory", inventoryErr)
	var checkpoint *bucketBackupRetentionCheckpoint
	if scan.StateDir != "" {
		if !report.Complete {
			return report, nil
		}
		opened, closeCheckpoint, err := openBucketBackupRetentionCheckpoint(scan, policy, name, guardRevision, latest, runIDs)
		if err != nil {
			return report, err
		}
		defer closeCheckpoint()
		checkpoint = opened
	}
	scope, selected, err := readBucketBackupCleanupScope(ctx, target, policy, name, runIDs, checkpoint, cleanupID, scan.Versioned, scan.applyPages)
	if err != nil {
		return report, err
	}
	evidence := make(bucketBackupRetentionEvidence)
	runs := scanBucketBackupRetentionRuns(ctx, target, policy, runIDs, checkpoint, scan.BatchRuns, evidence, scope, selected, &report, scan.applyPages)
	if len(runs) != len(runIDs) {
		for _, run := range runs {
			report.Runs = append(report.Runs, run.bucketBackupRetentionRun)
		}
		return report, nil
	}

	loadBucketBackupRetiredEvidence(ctx, target, policy, runs, &report, cleanupID, checkpoint != nil, evidence, scope, scan.guardOwner != "", scan.applyPages)
	byID := assignBucketBackupRetention(runs, latest, cutoff, &report)
	report.selected = byID[cleanupID]
	for _, run := range runs {
		report.Runs = append(report.Runs, run.bucketBackupRetentionRun)
	}
	if scan.Versioned {
		if guardRevision == "" && slices.ContainsFunc(runs, hasVersionedBucketBackupRun) {
			report.observe("backup guard", errors.New("versioned backup records exist without a policy guard"))
		}
		collectBucketBackupRetentionVersions(ctx, target, runs, byID, &report, cleanupID, scope)
	} else {
		owned, protected := markBucketBackupRetentionPayloads(runs, byID, &report, cleanupID)
		for _, run := range runs {
			if scope.includesOwner(run.BackupID) && run.manifest != nil &&
				(run.State == "outside_retention" || run.State == "retired") && ctx.Err() == nil {
				collectBucketBackupRetentionPayloads(ctx, target, run, owned, protected, &report, scope)
			}
		}
	}
	if inventoryErr == nil && ctx.Err() == nil {
		currentRuns, err := listBucketBackupRetentionRuns(ctx, target, base, scan.Versioned)
		report.observe("recheck run inventory", err)
		if err == nil && !slices.Equal(runIDs, currentRuns) {
			report.observe("recheck run inventory", errors.New("backup runs changed during the inventory"))
		}
	}
	if ctx.Err() == nil {
		currentLatest, err := readBucketBackupRetentionLatest(ctx, target, name)
		report.observe("recheck latest backup", err)
		if err == nil && ((latest == nil) != (currentLatest == nil) ||
			latest != nil && currentLatest != nil && *latest != *currentLatest) {
			report.observe("recheck latest backup", errors.New("latest backup changed during the inventory"))
		}
	}
	if (guardRevision != "" || scan.Versioned) && ctx.Err() == nil {
		current, err := readBucketBackupRetentionGuardRevision(ctx, target, name, scan.guardOwner)
		if guardRevision == "" && allowMissingGuard && errors.Is(err, s3backup.ErrMissing) {
			err = nil
		}
		report.observe("recheck backup guard", err)
		if err == nil && current != guardRevision {
			report.observe("recheck backup guard", errors.New("backup policy changed during the inventory"))
		}
	}
	report.observe("inventory deadline", ctx.Err())
	report.summarizePayloads()
	return report, nil
}

func readBucketBackupRetentionPolicy(ctx context.Context, target bucketBackupRecordReader, name string) (bucketBackupPolicy, string, error) {
	key := bucketBackupPolicyKey(name) + "policy.json"
	policy, etag, err := readBucketBackupRecord[bucketBackupPolicy](ctx, target, key, bucketBackupPolicyRecordMax)
	if err != nil {
		return policy, "", fmt.Errorf("read backup policy: %w", err)
	}
	endpoint, err := validateConfigAPIBase(policy.APIBase)
	if err != nil || endpoint != policy.APIBase || policy.Version != bucketBackupVersion ||
		!api.ValidAppSlug(policy.App) || !validBucketUploadID(policy.Bucket) ||
		!strings.HasSuffix(policy.Prefix, "/") || !objectstorage.ValidRequestKey(policy.Prefix) {
		return policy, "", errors.New("invalid backup policy identity")
	}
	return policy, etag, nil
}

func (r *bucketBackupRetentionReport) observe(scope string, err error) {
	if err != nil {
		r.Complete = false
		r.Issues = append(r.Issues, scope+": "+redactErrorText(err.Error()))
	}
}

func (r *bucketBackupRetentionReport) summarizePayloads() {
	slices.SortFunc(r.Payloads, func(a, b bucketBackupRetentionPayload) int {
		return cmp.Or(strings.Compare(a.Key, b.Key), strings.Compare(a.VersionID, b.VersionID))
	})
	for i := range r.Payloads {
		payload := &r.Payloads[i]
		if !r.Complete && payload.State == "reclaim_candidate" {
			payload.State = "unverified"
		}
		var totals *bucketBackupRetentionTotals
		switch payload.State {
		case "protected":
			totals = &r.Protected
		case "reclaim_candidate":
			totals = &r.Reclaimable
		default:
			totals = &r.Unverified
		}
		totals.Objects++
		totals.Bytes += payload.SizeBytes
	}
}

func readBucketBackupRetentionLatest(ctx context.Context, target bucketBackupRecordReader, name string) (*bucketBackupVerifiedRun, error) {
	latest, _, err := readBucketBackupRecord[bucketBackupVerifiedRun](ctx, target, bucketBackupPolicyKey(name)+"latest.json", bucketBackupPolicyRecordMax)
	if errors.Is(err, s3backup.ErrMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := validateBucketBackupVerifiedRun(name, latest); err != nil {
		return nil, err
	}
	return &latest, nil
}

func listBucketBackupRetentionRuns(ctx context.Context, target bucketBackupRetentionReader, base string, versioned bool) ([]string, error) {
	prefix := base + "runs/"
	ids := make([]string, 0)
	seen := make(map[string]bool)
	visit := func(prefixes []string, objects int) error {
		if objects != 0 {
			return errors.New("unexpected object outside a backup run directory")
		}
		for _, key := range prefixes {
			relative, ok := strings.CutPrefix(key, prefix)
			id, ends := strings.CutSuffix(relative, "/")
			if !ok || !ends || !validBucketUploadID(id) || seen[id] {
				return errors.New("invalid or repeated backup run directory")
			}
			ids = append(ids, id)
			seen[id] = true
		}
		return nil
	}
	var err error
	if versioned {
		err = walkBucketBackupRetentionVersionPages(ctx, target, prefix, "/", func(page s3backup.VersionPage) error {
			return visit(page.Prefixes, len(page.Objects))
		})
	} else {
		err = walkBucketBackupRetentionPages(ctx, target, prefix, "/", func(page s3backup.ListPage) error {
			return visit(page.Prefixes, len(page.Objects))
		})
	}
	slices.Sort(ids)
	return ids, err
}

func walkBucketBackupRetentionPages(ctx context.Context, target bucketBackupRetentionReader, prefix, delimiter string,
	visit func(s3backup.ListPage) error,
) error {
	cursor := ""
	seen := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := target.List(ctx, prefix, delimiter, cursor)
		if err != nil {
			return err
		}
		if err := visit(page); err != nil {
			return err
		}
		if page.NextCursor == "" {
			return nil
		}
		if seen[page.NextCursor] {
			return errors.New("backup inventory repeated a continuation cursor")
		}
		cursor = page.NextCursor
		seen[cursor] = true
	}
}

func observeBucketBackupRun(ctx context.Context, target bucketBackupRetentionReader,
	policy bucketBackupPolicy, name, id string, versioned bool, cache ...*bucketBackupApplyPageCache,
) (*observedBucketBackupRun, error) {
	run := &observedBucketBackupRun{bucketBackupRetentionRun: bucketBackupRetentionRun{
		RunID: id, BackupID: bucketBackupPolicyID(name, id), State: "unverified",
	}}
	base := bucketBackupPolicyKey(name) + "runs/" + id + "/"
	receipt, _, err := readBucketBackupRecord[bucketBackupVerifiedRun](ctx, target, base+"verified.json", bucketBackupPolicyRecordMax)
	if errors.Is(err, s3backup.ErrMissing) {
		snapshot, _, err := readBucketBackupRecord[bucketBackupSnapshot](ctx, target, base+"snapshot.json", bucketBackupManifestMax)
		if err != nil {
			return run, fmt.Errorf("read resumable snapshot: %w", err)
		}
		if !validBucketBackupSnapshotHeader(snapshot, policy) {
			return run, errors.New("invalid resumable backup snapshot")
		}
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return run, err
		}
		run.CapturedAt, run.SnapshotSHA256 = snapshot.CapturedAt, bucketBackupDigest(raw)
		if snapshot.Abandoned {
			run.State = "abandoned"
			return run, nil
		}
		if !versioned && (snapshot.Versioned || snapshot.Base.ManifestVersionID != "") {
			return run, errors.New("version-pinned backups require version-aware retention")
		}
		// The sealed snapshot digest and frozen base are sufficient for retention.
		snapshot.Objects = nil
		run.snapshot, run.State = &snapshot, "resumable"
		return run, nil
	}
	if err != nil {
		return run, err
	}
	if err := validateBucketBackupVerifiedRun(name, receipt); err != nil || receipt.RunID != id {
		return run, errors.New("invalid backup receipt for the listed run")
	}
	if !versioned && receipt.ManifestVersionID != "" {
		return run, errors.New("version-pinned backups require version-aware retention")
	}
	run.receipt, run.CapturedAt, run.ManifestSHA256 = &receipt, receipt.CapturedAt, receipt.ManifestSHA256
	run.ManifestVersionID = receipt.ManifestVersionID
	if versioned && run.ManifestVersionID == "" {
		run.ManifestVersionID = s3backup.NullVersionID
	}
	manifest, err := readBucketBackupManifest(ctx, target, receipt.ID, receipt.ManifestSHA256, run.ManifestVersionID, cache...)
	if errors.Is(err, s3backup.ErrMissing) {
		return run, observeBucketBackupRetirement(ctx, target, policy, name, run)
	}
	if err != nil {
		return run, err
	}
	if err := validateBucketBackupRetentionManifest(policy, run, manifest); err != nil {
		return run, err
	}
	run.manifest = backupRetentionManifest(manifest, nil)
	return run, nil
}

func validateBucketBackupRetentionManifest(policy bucketBackupPolicy, run *observedBucketBackupRun, manifest bucketBackupManifest) error {
	if (manifest.Version == bucketBackupPinnedVersion) != (run.receipt.ManifestVersionID != "") {
		return errors.New("backup manifest version pin differs from the receipt")
	}
	if manifest.App != policy.App || manifest.Bucket != policy.Bucket || manifest.Prefix != policy.Prefix ||
		len(manifest.Objects) != run.receipt.ObjectCount || transferStatsForBucketBackup(manifest) != run.receipt.Transfer {
		return errors.New("backup manifest differs from the policy or receipt")
	}
	return nil
}

func bucketBackupRetiredManifestKey(name, runID string) string {
	return bucketBackupPolicyKey(name) + "runs/" + runID + "/retired-manifest.json"
}
