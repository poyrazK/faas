package objectnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"path/filepath"
)

type ScrubRepairPlanDirectoryPreparationReport struct {
	Version                int                               `json:"version"`
	Destination            ScrubRepairReplicaSource          `json:"destination"`
	OutputDirectory        string                            `json:"output_directory"`
	Passed                 bool                              `json:"passed"`
	UnresolvedCount        int                               `json:"unresolved_count"`
	UnresolvedBytes        int64                             `json:"unresolved_bytes"`
	Batches                []ScrubRepairPlanBatchPreparation `json:"batches"`
	RetryFindingsDirectory *ScrubRepairFindingsDirectory     `json:"retry_findings_directory,omitempty"`
}

type ScrubRepairPlanBatchPreparation struct {
	PlanDirectory string `json:"plan_directory"`
	Status        string `json:"status"`
	Error         string `json:"error,omitempty"`
	ScrubRepairPlanPreparationReport
}

type scrubRepairPreparationPlanDirectory struct {
	manifest ScrubRepairPlanDirectory
	digest   string
	batches  []scrubRepairPreparationPlan
}

type ScrubRepairPlanDirectoryPreparationOptions struct {
	// RetryFindingsDir is an optional new directory for findings without a verified bundle.
	RetryFindingsDir string
}

// PrepareScrubRepairPlans validates a plan directory before writing any bundles.
// Each batch has its own output, verified bundles and resumable checkpoints.
func PrepareScrubRepairPlans(ctx context.Context, plansDir, outputDir string, primary *HTTPReplicationSource) (ScrubRepairPlanDirectoryPreparationReport, error) {
	return PrepareScrubRepairPlansWithOptions(ctx, plansDir, outputDir, primary, ScrubRepairPlanDirectoryPreparationOptions{})
}

// PrepareScrubRepairPlansWithOptions can also export findings for another source.
func PrepareScrubRepairPlansWithOptions(ctx context.Context, plansDir, outputDir string, primary *HTTPReplicationSource, options ScrubRepairPlanDirectoryPreparationOptions) (ScrubRepairPlanDirectoryPreparationReport, error) {
	var report ScrubRepairPlanDirectoryPreparationReport
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if plansDir == "" || outputDir == "" {
		return report, ErrInvalid
	}
	plansDir, err := backupDirectory(plansDir)
	if err != nil {
		return report, err
	}
	plans, err := readScrubRepairPreparationPlanDirectory(ctx, plansDir)
	if err != nil {
		return report, fmt.Errorf("object scrub repair: validate plan directory: %w", err)
	}
	protected := []string{plansDir}
	seen := map[string]bool{plansDir: true}
	for _, plan := range plans.batches {
		for _, group := range plan.groups {
			dir := group.source.ReplicaDir
			if dir != "" && !seen[dir] {
				seen[dir] = true
				protected = append(protected, dir)
			}
		}
	}
	var retryDir string
	if options.RetryFindingsDir != "" {
		retryDir, err = scrubRepairRetryDestination(options.RetryFindingsDir, outputDir, protected)
		if err != nil {
			return report, fmt.Errorf("object scrub repair: resolve retry findings directory: %w", err)
		}
	}
	output, err := openScrubRepairOutput(outputDir, plans.digest, protected)
	if err != nil {
		return report, fmt.Errorf("object scrub repair: open plan directory output: %w", err)
	}
	defer func() { _ = output.Close() }()
	report = ScrubRepairPlanDirectoryPreparationReport{
		Version: 1, Destination: plans.manifest.Destination, OutputDirectory: output.root,
		UnresolvedCount: plans.manifest.UnresolvedCount, UnresolvedBytes: plans.manifest.UnresolvedBytes,
		Batches: make([]ScrubRepairPlanBatchPreparation, len(plans.batches)),
	}
	for i, plan := range plans.batches {
		name := plans.manifest.Batches[i].PlanDirectory
		report.Batches[i] = ScrubRepairPlanBatchPreparation{
			PlanDirectory: filepath.Join(plansDir, name), Status: "not_processed",
			ScrubRepairPlanPreparationReport: newScrubRepairPlanPreparationReport(plan, filepath.Join(output.root, name)),
		}
	}
	var failures int
	for i, plan := range plans.batches {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		batch := &report.Batches[i]
		prepared, err := prepareScrubRepairPlan(ctx, batch.PlanDirectory, batch.OutputDirectory, plan, primary)
		if prepared.Version != 0 {
			batch.ScrubRepairPlanPreparationReport = prepared
		}
		if err != nil {
			batch.Status, batch.Error = "failed", err.Error()
			failures++
			continue
		}
		batch.Status = "prepared"
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	var resultErr error
	if failures != 0 {
		resultErr = fmt.Errorf("object scrub repair plan directory: %d of %d batches could not be prepared", failures, len(plans.batches))
	}
	if retryDir != "" {
		report.RetryFindingsDirectory, err = publishScrubRepairRetryFindings(ctx, retryDir, plans, report.Batches)
		if err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("object scrub repair: publish retry findings directory: %w", err))
		}
	}
	report.Passed = resultErr == nil
	return report, resultErr
}

func scrubRepairRetryDestination(path, outputDir string, protected []string) (string, error) {
	destination, err := backupDestination(path)
	if err != nil {
		return "", err
	}
	output, err := resolveBackupDestination(outputDir)
	if err != nil {
		return "", err
	}
	for _, directory := range append(protected, output) {
		if err := checkScrubRepairOutputDisjoint(directory, destination); err != nil {
			return "", err
		}
	}
	return destination, nil
}

func publishScrubRepairRetryFindings(ctx context.Context, destination string, plans scrubRepairPreparationPlanDirectory, batches []ScrubRepairPlanBatchPreparation) (*ScrubRepairFindingsDirectory, error) {
	var findings []ScrubFindingView
	for i, plan := range plans.batches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		findings = append(findings, plan.unresolved.findings...)
		for j, group := range plan.groups {
			switch batches[i].Groups[j].Status {
			case "prepared", "already_prepared":
				continue
			}
			findings = append(findings, group.selection.findings...)
		}
	}
	return publishScrubRepairFindingsDirectory(ctx, findings, ScrubRepairFindingsDirectory{
		Directory: destination, Destination: plans.manifest.Destination,
		Verification: plans.manifest.Verification, VerificationPositionSHA256: plans.manifest.VerificationPositionSHA256,
	})
}

func readScrubRepairPreparationPlanDirectory(ctx context.Context, directory string) (scrubRepairPreparationPlanDirectory, error) {
	var plans scrubRepairPreparationPlanDirectory
	body, err := readScrubRepairRecord(filepath.Join(directory, "manifest.json"))
	if err != nil {
		return plans, err
	}
	manifest := &plans.manifest
	if decodeBackupRecord(body, manifest) != nil || manifest.Version != 1 || !manifest.Destination.valid() ||
		manifest.AssignedCount < 0 || manifest.AssignedBytes < 0 || manifest.UnresolvedCount < 0 || manifest.UnresolvedBytes < 0 ||
		manifest.VerificationPositionSHA256 != "" && !validScrubFindingID(manifest.VerificationPositionSHA256) {
		return plans, ErrCorrupt
	}
	remaining := *manifest
	digest := sha256.New()
	_, _ = digest.Write(body)
	var entries []ScrubRepairBatchEntry
	plans.batches = make([]scrubRepairPreparationPlan, 0, len(manifest.Batches))
	for i, batch := range manifest.Batches {
		if err := ctx.Err(); err != nil {
			return plans, err
		}
		name := fmt.Sprintf("batch-%03d", i+1)
		if batch.PlanDirectory != name || batch.FindingsFile != fmt.Sprintf("findings-%03d.json", i+1) {
			return plans, fmt.Errorf("invalid repair plan batch %d in manifest: %w", i+1, ErrCorrupt)
		}
		path, err := backupDirectory(filepath.Join(directory, name))
		if err != nil {
			return plans, err
		}
		plan, err := readScrubRepairPreparationPlanAtPosition(path, &manifest.Destination)
		if err != nil {
			return plans, fmt.Errorf("read repair plan %s: %w", name, err)
		}
		if batch.AssignedCount != plan.report.AssignedCount || batch.AssignedBytes != plan.report.AssignedBytes ||
			batch.UnresolvedCount != len(plan.unresolved.entries) || batch.UnresolvedBytes != plan.unresolved.bytes ||
			batch.AssignedCount > remaining.AssignedCount || batch.AssignedBytes > remaining.AssignedBytes ||
			batch.UnresolvedCount > remaining.UnresolvedCount || batch.UnresolvedBytes > remaining.UnresolvedBytes {
			return plans, fmt.Errorf("repair plan %s does not match manifest totals: %w", name, ErrCorrupt)
		}
		remaining.AssignedCount -= batch.AssignedCount
		remaining.AssignedBytes -= batch.AssignedBytes
		remaining.UnresolvedCount -= batch.UnresolvedCount
		remaining.UnresolvedBytes -= batch.UnresolvedBytes
		for _, entry := range plan.report.Entries {
			entries = append(entries, entry.ScrubRepairBatchEntry)
		}
		_, _ = digest.Write([]byte(plan.digest))
		plans.batches = append(plans.batches, plan)
	}
	if remaining.AssignedCount != 0 || remaining.AssignedBytes != 0 || remaining.UnresolvedCount != 0 || remaining.UnresolvedBytes != 0 {
		return plans, fmt.Errorf("repair plans do not match manifest totals: %w", ErrCorrupt)
	}
	if _, err := validateScrubRepairBatchEntries(entries, math.MaxInt64); err != nil {
		return plans, err
	}
	plans.digest = fmt.Sprintf("%x", digest.Sum(nil))
	return plans, nil
}
