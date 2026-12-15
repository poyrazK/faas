package objectnode

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

type ScrubRepairPlanApplicationReport struct {
	Version                    int                               `json:"version"`
	Destination                ScrubRepairReplicaSource          `json:"destination"`
	Apply                      bool                              `json:"apply"`
	Passed                     bool                              `json:"passed"`
	Entries                    []ScrubRepairPlanApplicationEntry `json:"entries"`
	Batches                    []ScrubRepairPlanBatchApplication `json:"batches,omitempty"`
	RemainingFindings          *ReplicaScrubExport               `json:"remaining_findings,omitempty"`
	RemainingFindingsDirectory *ScrubRepairFindingsDirectory     `json:"remaining_findings_directory,omitempty"`
	Verification               *ReplicaDataVerification          `json:"verification,omitempty"`
	VerificationRechecks       []ScrubRepairVerificationRecheck  `json:"verification_rechecks,omitempty"`
	// VerificationPositionSHA256 covers the applied position and journal floor.
	VerificationPositionSHA256 string `json:"verification_position_sha256,omitempty"`
}

type ScrubRepairPlanApplicationOptions struct {
	Apply                bool
	RemainingFindings    string
	RemainingFindingsDir string
	RetryPlansDir        string
	RetryOutputDir       string
	Verification         ReplicaPreflightOptions
}

type ScrubRepairPlanApplicationEntry struct {
	ScrubRepairBatchResult
	Batch             string `json:"batch,omitempty"`
	Source            string `json:"source,omitempty"`
	SourcePlan        string `json:"source_plan,omitempty"`
	SourceBatch       string `json:"source_batch,omitempty"`
	RemainingStatus   string `json:"remaining_status,omitempty"`
	RemainingDetail   string `json:"remaining_detail,omitempty"`
	sourceUnavailable bool
}

type ScrubRepairPlanBatchApplication struct {
	PlanDirectory string `json:"plan_directory"`
	Status        string `json:"status"`
	FindingCount  int    `json:"finding_count"`
	Detail        string `json:"detail,omitempty"`
}

type scrubRepairApplicationBatch struct {
	name        string
	outputDir   string
	plan        scrubRepairPreparationPlan
	outputError error
}

// ReplicaScrubRepairFromPlan previews or applies prepared bundles under one
// follower lock and one scrub evidence lock. Each entry is verified separately.
func ReplicaScrubRepairFromPlan(ctx context.Context, dataDir, planDir, outputDir, scrubStateDir string, apply bool) (ScrubRepairPlanApplicationReport, error) {
	return ReplicaScrubRepairFromPlanWithExport(ctx, dataDir, planDir, outputDir, scrubStateDir, "", apply)
}

// ReplicaScrubRepairFromPlanWithExport can write current, damaged findings
// for a follow-up plan while the target and evidence remain locked.
func ReplicaScrubRepairFromPlanWithExport(ctx context.Context, dataDir, planDir, outputDir, scrubStateDir, remainingPath string, apply bool) (ScrubRepairPlanApplicationReport, error) {
	return ReplicaScrubRepairFromPlanWithOptions(ctx, dataDir, planDir, outputDir, scrubStateDir,
		ScrubRepairPlanApplicationOptions{Apply: apply, RemainingFindings: remainingPath})
}

// ReplicaScrubRepairFromPlanWithOptions can also verify the follower's full
// local catalog and payloads at the same locked journal position.
func ReplicaScrubRepairFromPlanWithOptions(ctx context.Context, dataDir, planDir, outputDir, scrubStateDir string, options ScrubRepairPlanApplicationOptions) (ScrubRepairPlanApplicationReport, error) {
	return replicaScrubRepairFromPlans(ctx, dataDir, planDir, outputDir, scrubStateDir, options, false)
}

// ReplicaScrubRepairFromPlansWithOptions applies the same checks across a
// prepared directory while holding one follower and evidence lock.
func ReplicaScrubRepairFromPlansWithOptions(ctx context.Context, dataDir, plansDir, outputDir, scrubStateDir string, options ScrubRepairPlanApplicationOptions) (ScrubRepairPlanApplicationReport, error) {
	return replicaScrubRepairFromPlans(ctx, dataDir, plansDir, outputDir, scrubStateDir, options, true)
}

func replicaScrubRepairFromPlans(ctx context.Context, dataDir, planDir, outputDir, scrubStateDir string, options ScrubRepairPlanApplicationOptions, directory bool) (ScrubRepairPlanApplicationReport, error) {
	var report ScrubRepairPlanApplicationReport
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := options.Verification.Validate(); err != nil {
		return report, err
	}
	if options.RemainingFindings != "" && options.RemainingFindingsDir != "" {
		return report, fmt.Errorf("object scrub repair plan: select either --remaining-findings or --remaining-findings-dir: %w", ErrInvalid)
	}
	retry := options.RetryPlansDir != "" || options.RetryOutputDir != ""
	if retry && (!directory || options.RetryPlansDir == "" || options.RetryOutputDir == "") {
		return report, fmt.Errorf("object scrub repair plan: --retry-plans-dir and --retry-output-dir must be used together with --plans-dir: %w", ErrInvalid)
	}
	if dataDir == "" || planDir == "" || outputDir == "" {
		return report, ErrInvalid
	}
	planDir, err := backupDirectory(planDir)
	if err != nil {
		return report, err
	}
	outputDir, err = backupDirectory(outputDir)
	if err != nil {
		return report, err
	}
	dataDir, err = backupDirectory(dataDir)
	if err != nil {
		return report, err
	}
	sourceDirs := []string{outputDir, planDir}
	if retry {
		retryPlans, err := backupDirectory(options.RetryPlansDir)
		if err != nil {
			return report, fmt.Errorf("object scrub repair: open retry plans: %w", err)
		}
		retryOutput, err := backupDirectory(options.RetryOutputDir)
		if err != nil {
			return report, fmt.Errorf("object scrub repair: open retry preparation output: %w", err)
		}
		sourceDirs = append(sourceDirs, retryPlans, retryOutput)
	}
	dirs := append([]string{dataDir}, sourceDirs...)
	for i, dir := range dirs {
		for _, other := range dirs[:i] {
			if err := checkDisjointRepairDirectories(other, dir); err != nil {
				return report, err
			}
		}
	}
	batches, follower, digest, err := readScrubRepairApplicationBatches(ctx, planDir, outputDir, directory)
	if err != nil {
		return report, fmt.Errorf("object scrub repair: read saved repair plan: %w", err)
	}
	outputs := []struct{ path, digest string }{{outputDir, digest}}
	var retryBatches []scrubRepairApplicationBatch
	if retry {
		retryPlans, retryOutput := sourceDirs[2], sourceDirs[3]
		var retryPosition ScrubRepairReplicaSource
		var retryDigest string
		retryBatches, retryPosition, retryDigest, err = readScrubRepairApplicationBatches(ctx, retryPlans, retryOutput, true)
		if err != nil {
			return report, fmt.Errorf("object scrub repair: read retry plans: %w", err)
		}
		if err := checkScrubRepairRetryPlans(batches, retryBatches, follower, retryPosition); err != nil {
			return report, err
		}
		outputs = append(outputs, struct{ path, digest string }{retryOutput, retryDigest})
	}
	// Preparation holds the output locks while publishing bundles. Hold all of
	// them through verification and application so the repair sees stable inputs.
	for _, root := range outputs {
		output, err := lockStore(root.path)
		if err != nil {
			return report, err
		}
		defer func() { _ = output.Close() }()
		if err := checkScrubRepairPlanBinding(root.path, root.digest); err != nil {
			return report, fmt.Errorf("object scrub repair: verify preparation output %q: %w", root.path, err)
		}
	}
	// Both slices share their backing arrays with the batches used below.
	batchSets := [][]scrubRepairApplicationBatch{batches, retryBatches}
	if directory {
		// A single-batch preparer can also publish into a child directory
		// directly. Take its output lock before acquiring the follower lock.
		for _, set := range batchSets {
			for i := range set {
				if err := ctx.Err(); err != nil {
					return report, err
				}
				child, err := lockScrubRepairApplicationBatch(set[i])
				if err != nil {
					set[i].outputError = err
					continue
				}
				defer func() { _ = child.Close() }()
			}
		}
	}
	node, err := lockStore(dataDir)
	if err != nil {
		return report, err
	}
	defer func() { _ = node.Close() }()
	state, err := node.lockReplicaRepairEvidence(outputDir, scrubStateDir, sourceDirs[1:]...)
	if err != nil {
		return report, err
	}
	defer func() { _ = state.Close() }()
	remainingPath := options.RemainingFindings
	batchedExport := options.RemainingFindingsDir != ""
	if batchedExport {
		remainingPath = options.RemainingFindingsDir
	}
	if remainingPath != "" {
		remainingPath, err = resolveReplicaScrubExport(remainingPath, append([]string{state.root}, dirs...)...)
		if err != nil {
			return report, err
		}
	}
	if checkpoint := options.Verification.VerifyCheckpoint; checkpoint != "" {
		resolved, err := replicaVerificationCheckpointPath(checkpoint, dataDir)
		if err != nil {
			return report, err
		}
		if remainingPath == resolved {
			return report, fmt.Errorf("verification checkpoint and remaining findings need distinct paths: %w", ErrInvalid)
		}
		options.Verification.VerifyCheckpoint = resolved
	}

	journal := make(map[string]scrubRepairRetainedBlob)
	for _, set := range batchSets {
		for _, batch := range set {
			for _, entry := range batch.plan.report.Entries {
				if entry.Target.Kind == scrubJournalBlob && (entry.Source != "" || remainingPath != "") {
					journal[entry.Target.SHA256] = scrubRepairRetainedBlob{}
				}
			}
		}
	}
	combineFindings := remainingPath != "" && options.Apply && options.Verification.VerifyData
	var observeJournalEntry func(JournalEntry)
	if combineFindings {
		observeJournalEntry = node.trackRetentionEntry
	}
	if err := node.checkScrubRepairCatalog(ctx, journal, false, observeJournalEntry); err != nil {
		return report, fmt.Errorf("object scrub repair: inspect paused follower: %w", err)
	}
	if node.replication == nil || node.replication.Role != "follower" {
		return report, fmt.Errorf("object scrub repair plan: destination must be a paused follower: %w", ErrInvalid)
	}
	position := replicaScrubPosition(node.replication)
	if !position.valid() {
		return report, ErrCorrupt
	}
	if position.NodeID != follower.NodeID || position.StreamID != follower.StreamID {
		return report, fmt.Errorf("object scrub repair plan: plan belongs to a different follower: %w", ErrReplicationFork)
	}
	if combineFindings && node.retentionIndex == nil {
		node.initRetentionIndex()
	}
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	report, repairErr := node.repairScrubPlanBatches(ctx, batches, retryBatches, position, journal, options.Apply, buffer)
	if remainingPath != "" && !combineFindings && ctx.Err() == nil {
		repairErr = errors.Join(repairErr, node.exportRemainingScrubRepairFindings(ctx, remainingPath, batchedExport, &report, journal, buffer))
		report.Passed = repairErr == nil
	}
	if !options.Verification.VerifyData {
		return report, repairErr
	}
	if err := ctx.Err(); err != nil {
		report.Passed = false
		report.Verification = &ReplicaDataVerification{State: "skipped"}
		return report, errors.Join(repairErr, err)
	}
	// Full verification reads the on-disk catalog, including its local scrub
	// state. Repair uses the separate evidence directory held by state's lock.
	node.scrubRoot = ""
	report.VerificationPositionSHA256 = scrubSeal(verificationPosition(node.replication.ReplicationStatus))
	verification, verifyErr := node.verifyPromotionData(ctx, false, options.Verification)
	node.scrubRoot = state.root
	report.Verification = &verification
	if verifyErr != nil {
		report.Passed = false
		verifyErr = fmt.Errorf("object scrub repair plan: verify local data: %w", verifyErr)
	}
	var exportErr error
	if combineFindings && ctx.Err() == nil {
		exportErr = node.exportRemainingScrubRepairFindings(ctx, remainingPath, batchedExport, &report, journal, buffer)
		report.Passed = report.Passed && exportErr == nil
	}
	return report, errors.Join(repairErr, verifyErr, exportErr)
}
