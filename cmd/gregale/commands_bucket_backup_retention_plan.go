package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const bucketBackupCleanupPlanMax = 2 * bucketBackupManifestMax

type bucketBackupCleanupPlan struct {
	Version        int                      `json:"version"`
	Policy         string                   `json:"policy"`
	Source         bucketBackupPolicy       `json:"source"`
	Destination    bucketBackupDestination  `json:"destination"`
	EvaluatedAt    time.Time                `json:"evaluated_at"`
	IssuedAt       time.Time                `json:"issued_at,omitzero"`
	KeepLast       int                      `json:"keep_last"`
	KeepDays       int                      `json:"keep_days"`
	InventorySHA   string                   `json:"inventory_sha256"`
	RunID          string                   `json:"run_id"`
	BackupID       string                   `json:"backup_id"`
	ManifestSHA256 string                   `json:"manifest_sha256"`
	Manifest       *s3backup.ObjectIdentity `json:"manifest,omitempty"`
	Payloads       []bucketBackupDeletion   `json:"payloads"`
}

type bucketBackupDeletion struct {
	Key      string                  `json:"key"`
	Identity s3backup.ObjectIdentity `json:"identity"`
}

type bucketBackupCleanupPlanner interface {
	bucketBackupRetentionReader
	Head(context.Context, string) (s3backup.ObjectIdentity, error)
}

func cmdBucketBackupRetentionPlan(args []string) int {
	if len(args) == 0 {
		return printBucketBackupUsage()
	}
	flags := newFlagSet("bucket backup retention-plan", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	var destination bucketBackupDestination
	bindBucketBackupDestination(flags, &destination)
	var scan bucketBackupRetentionScanOptions
	scan.bind(flags)
	flags.BoolVar(&scan.Versioned, "versioned", false, "save a review plan with exact S3 versions")
	keepLast := flags.Int("keep-last", 0, "number of newest verified backups to keep")
	keepDays := flags.Int("keep-days", 0, "also keep backups captured within this many days")
	id := flags.String("backup-id", "", "older backup whose cleanup you want to review")
	out := flags.String("out", "", "write the cleanup plan to a new private file")
	timeout := flags.Duration("timeout", 5*time.Minute, "deadline for the complete inventory")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return printBucketBackupUsage()
	}
	if !api.ValidAppSlug(args[0]) || !validBucketUploadID(*id) || *out == "" ||
		!validBucketBackupCleanupRules(*keepLast, *keepDays) ||
		*timeout <= 0 || *timeout > api.MaxObjectTransferTimeout || !scan.valid() {
		return printErr("Invalid backup retention plan", errors.New("provide a policy, --backup-id, --out, and valid retention rules (a positive --batch-runs requires --state)"))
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
	if scan.Versioned {
		return saveBucketBackupVersionCleanupPlan(ctx, target, destination, args[0], *id, *out, *keepLast, *keepDays, scan)
	}
	plan, err := planBucketBackupCleanup(ctx, target, destination, args[0], *id, *keepLast, *keepDays, scan)
	if err != nil {
		return printErr("Could not plan backup cleanup", err)
	}
	plan.IssuedAt = time.Now().UTC()
	if err := writeNewPrivateJSONFile(*out, plan); err != nil {
		return printErr("Could not save backup cleanup plan", err)
	}
	_, digest, err := readBucketBackupCleanupPlan(*out)
	if err != nil {
		return printErr("Could not verify saved cleanup plan", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			Path   string `json:"path"`
			SHA256 string `json:"plan_sha256"`
			Count  int    `json:"payload_count"`
		}{*out, digest, len(plan.Payloads)}))
	}
	if _, err := fmt.Fprintf(osStdout, "Saved cleanup plan for %s with %d payloads\nPlan SHA-256: %s\n", plan.BackupID, len(plan.Payloads), digest); err != nil {
		return printErr("Could not write backup cleanup summary", err)
	}
	return 0
}

func planBucketBackupCleanup(ctx context.Context, target bucketBackupCleanupPlanner, destination bucketBackupDestination,
	name, id string, keepLast, keepDays int, scan bucketBackupRetentionScanOptions,
) (bucketBackupCleanupPlan, error) {
	plan := bucketBackupCleanupPlan{
		Version: 1, Policy: name, Destination: destination, BackupID: id,
		KeepLast: keepLast, KeepDays: keepDays, EvaluatedAt: time.Now().UTC(),
		Payloads: []bucketBackupDeletion{},
	}
	if scan.Versioned {
		return plan, errors.New("use the versioned cleanup planner for versioned inventories")
	}
	report, err := inspectBucketBackupRetention(ctx, target, name, keepLast, keepDays, plan.EvaluatedAt, scan, id)
	if err != nil {
		return plan, err
	}
	run, err := bucketBackupCleanupRun(report, id)
	if err != nil {
		return plan, err
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return plan, err
	}
	plan.Source, plan.RunID, plan.ManifestSHA256 = report.Source, run.RunID, run.ManifestSHA256
	plan.InventorySHA = bucketBackupDigest(raw)
	manifest, err := target.Head(ctx, bucketBackupManifestKey(id))
	switch {
	case err == nil:
		plan.Manifest = &manifest
	case !errors.Is(err, s3backup.ErrMissing) || run.State != "retired":
		return plan, fmt.Errorf("read backup manifest identity: %w", err)
	}
	var candidates []bucketBackupRetentionPayload
	for _, payload := range report.Payloads {
		if payload.BackupID == id && payload.State == "reclaim_candidate" {
			candidates = append(candidates, payload)
		}
	}
	type checkedCandidate struct {
		deletion bucketBackupDeletion
		err      error
	}
	for batch := range slices.Chunk(candidates, bucketBackupRetentionParallelism) {
		checked := readBucketBackupRetentionBatch(batch, func(payload bucketBackupRetentionPayload) checkedCandidate {
			identity, err := target.Head(ctx, payload.Key)
			if err != nil {
				return checkedCandidate{err: fmt.Errorf("read payload identity for %s: %w", payload.Key, err)}
			}
			if identity.SizeBytes != payload.SizeBytes {
				return checkedCandidate{err: errors.New("payload size changed during the preview")}
			}
			return checkedCandidate{deletion: bucketBackupDeletion{Key: payload.Key, Identity: identity}}
		})
		for _, item := range checked {
			if item.err != nil {
				return plan, item.err
			}
			plan.Payloads = append(plan.Payloads, item.deletion)
		}
	}
	if plan.Manifest == nil && len(plan.Payloads) == 0 {
		return plan, errors.New("the selected backup is retired and has no reclaim candidates")
	}
	return plan, nil
}

func bucketBackupCleanupRun(report bucketBackupRetentionReport, id string) (bucketBackupRetentionRun, error) {
	if !report.Complete {
		return bucketBackupRetentionRun{}, fmt.Errorf("backup inventory is incomplete: %s", strings.Join(report.Issues, "; "))
	}
	for _, run := range report.Runs {
		if run.BackupID == id && (run.State == "outside_retention" || run.State == "retired") {
			return run, nil
		}
	}
	return bucketBackupRetentionRun{}, errors.New("selected backup is protected or absent from the policy inventory")
}

func validBucketBackupCleanupPlanTimes(evaluatedAt, issuedAt time.Time) bool {
	return !evaluatedAt.IsZero() && (issuedAt.IsZero() || !issuedAt.Before(evaluatedAt))
}

func bucketBackupCleanupPlanExpired(evaluatedAt, issuedAt, now time.Time) bool {
	if issuedAt.IsZero() {
		issuedAt = evaluatedAt
	}
	age := now.Sub(issuedAt)
	return age < 0 || age > time.Hour
}

func validBucketBackupCleanupRules(keepLast, keepDays int) bool {
	return keepLast >= 1 && keepLast <= bucketBackupRetentionMaxRuns &&
		keepDays >= 0 && keepDays <= bucketBackupRetentionMaxDays
}

func readBucketBackupCleanupPlan(path string) (bucketBackupCleanupPlan, string, error) {
	var plan bucketBackupCleanupPlan
	raw, err := readBucketBackupCleanupPlanFile(path)
	if err != nil {
		return plan, "", err
	}
	plan, err = parseBucketBackupCleanupPlan(raw)
	if err != nil {
		return plan, "", err
	}
	return plan, bucketBackupDigest(raw), nil
}

func parseBucketBackupCleanupPlan(raw []byte) (bucketBackupCleanupPlan, error) {
	var plan bucketBackupCleanupPlan
	if err := decodeBucketBackupCleanupPlan(raw, &plan); err != nil {
		return plan, err
	}
	if plan.Version != 1 || !api.ValidAppSlug(plan.Policy) || !validBucketUploadID(plan.RunID) ||
		plan.BackupID != bucketBackupPolicyID(plan.Policy, plan.RunID) ||
		!validBucketBackupCleanupPlanTimes(plan.EvaluatedAt, plan.IssuedAt) ||
		!validBucketFileHash(plan.InventorySHA) || !validBucketFileHash(plan.ManifestSHA256) ||
		!validBucketBackupCleanupRules(plan.KeepLast, plan.KeepDays) ||
		len(plan.Payloads) > bucketBackupPolicyMaxObjects || (plan.Manifest == nil && len(plan.Payloads) == 0) {
		return plan, errors.New("invalid backup cleanup plan identity")
	}
	if plan.Manifest != nil && !validBucketBackupDeletionIdentity(*plan.Manifest, bucketBackupManifestMax) {
		return plan, errors.New("invalid manifest deletion identity")
	}
	prefix := bucketBackupNamespace + plan.BackupID + "/objects/"
	previous := ""
	for _, payload := range plan.Payloads {
		key, ok := strings.CutPrefix(payload.Key, prefix)
		if !ok || !validBucketFileHash(key) || payload.Key <= previous ||
			!validBucketBackupDeletionIdentity(payload.Identity, api.MaxObjectUploadBytes) {
			return plan, errors.New("invalid or repeated payload deletion identity")
		}
		previous = payload.Key
	}
	return plan, nil
}

func readBucketBackupCleanupPlanFile(path string) ([]byte, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer closeBucketResource(file)
	raw, err := io.ReadAll(io.LimitReader(file, bucketBackupCleanupPlanMax+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > bucketBackupCleanupPlanMax {
		return nil, errors.New("backup cleanup plan exceeds its size limit")
	}
	return raw, nil
}

func decodeBucketBackupCleanupPlan(raw []byte, plan any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(plan); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("backup cleanup plan contains trailing data")
	}
	return nil
}

func validBucketBackupDeletionIdentity(identity s3backup.ObjectIdentity, limit int64) bool {
	return s3backup.ValidExactETag(identity.ETag) && identity.SizeBytes >= 0 && identity.SizeBytes <= limit
}
