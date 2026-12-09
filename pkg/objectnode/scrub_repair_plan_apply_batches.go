package objectnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

func readScrubRepairApplicationBatches(ctx context.Context, planDir, outputDir string, directory bool) ([]scrubRepairApplicationBatch, ScrubRepairReplicaSource, string, error) {
	if !directory {
		plan, err := readScrubRepairPreparationPlan(planDir)
		if err != nil {
			return nil, ScrubRepairReplicaSource{}, "", err
		}
		follower := ScrubRepairReplicaSource{StreamID: plan.report.StreamID, NodeID: plan.report.FollowerID}
		return []scrubRepairApplicationBatch{{plan: plan, outputDir: outputDir}}, follower, plan.digest, nil
	}
	plans, err := readScrubRepairPreparationPlanDirectory(ctx, planDir)
	if err != nil {
		return nil, ScrubRepairReplicaSource{}, "", err
	}
	batches := make([]scrubRepairApplicationBatch, len(plans.batches))
	for i, plan := range plans.batches {
		name := plans.manifest.Batches[i].PlanDirectory
		batches[i] = scrubRepairApplicationBatch{name: name, plan: plan, outputDir: filepath.Join(outputDir, name)}
	}
	return batches, plans.manifest.Destination, plans.digest, nil
}

func lockScrubRepairApplicationBatch(batch scrubRepairApplicationBatch) (*Store, error) {
	directory, err := backupDirectory(batch.outputDir)
	if err != nil {
		return nil, err
	}
	output, err := lockStore(directory)
	if err != nil {
		return nil, err
	}
	if err := checkScrubRepairPlanBinding(directory, batch.plan.digest); err != nil {
		return nil, errors.Join(err, output.Close())
	}
	return output, nil
}

func checkScrubRepairRetryPlans(batches, retryBatches []scrubRepairApplicationBatch, follower, retryPosition ScrubRepairReplicaSource) error {
	if follower.StreamID != retryPosition.StreamID || follower.NodeID != retryPosition.NodeID {
		return fmt.Errorf("object scrub repair plan: retry plans belong to a different follower: %w", ErrReplicationFork)
	}
	if follower != retryPosition {
		return fmt.Errorf("object scrub repair plan: retry plans have a different follower position: %w", ErrPrecondition)
	}
	targets := make(map[string]ScrubTarget)
	for _, batch := range batches {
		for _, entry := range batch.plan.report.Entries {
			targets[entry.FindingID] = entry.Target
		}
	}
	for _, batch := range retryBatches {
		for _, entry := range batch.plan.report.Entries {
			if target, ok := targets[entry.FindingID]; !ok || target != entry.Target {
				return fmt.Errorf("object scrub repair plan: retry finding %s is outside the original plan: %w", entry.FindingID, ErrPrecondition)
			}
		}
	}
	return nil
}

func (s *Store) repairScrubPlanBatches(ctx context.Context, batches, retryBatches []scrubRepairApplicationBatch, position ScrubRepairReplicaSource, journal map[string]scrubRepairRetainedBlob, apply bool, buffer []byte) (ScrubRepairPlanApplicationReport, error) {
	report := ScrubRepairPlanApplicationReport{Version: 1, Destination: position, Apply: apply, Entries: []ScrubRepairPlanApplicationEntry{}}
	for _, batch := range batches {
		if batch.name != "" {
			report.Batches = append(report.Batches, ScrubRepairPlanBatchApplication{
				PlanDirectory: batch.name, Status: "not_processed", FindingCount: len(batch.plan.report.Entries),
			})
		}
		for _, assignment := range batch.plan.report.Entries {
			entry := ScrubRepairPlanApplicationEntry{Batch: batch.name, Source: assignment.Source}
			entry.ScrubRepairBatchEntry = assignment.ScrubRepairBatchEntry
			entry.Status = "not_processed"
			if assignment.Source == "" {
				entry.Status, entry.sourceUnavailable = "unresolved", true
			} else if retryBatches != nil {
				entry.SourcePlan, entry.SourceBatch = "original", batch.name
			}
			report.Entries = append(report.Entries, entry)
		}
	}
	results := make(map[string]*ScrubRepairPlanApplicationEntry, len(report.Entries))
	for i := range report.Entries {
		entry := &report.Entries[i]
		results[entry.FindingID] = entry
	}
	var attempted int
	for _, batch := range batches {
		if ctx.Err() != nil {
			break
		}
		s.repairScrubPlanBatch(ctx, batch, results, journal, apply, buffer, false)
		attempted++
	}
	if retryBatches != nil && ctx.Err() == nil {
		for id, entry := range results {
			if !entry.sourceUnavailable {
				delete(results, id)
			}
		}
		for _, batch := range retryBatches {
			if ctx.Err() != nil {
				break
			}
			s.repairScrubPlanBatch(ctx, batch, results, journal, apply, buffer, true)
		}
	}
	err := errors.Join(summarizeScrubRepairPlanBatches(&report, batches[:attempted], retryBatches != nil), ctx.Err())
	report.Passed = err == nil
	return report, err
}

func summarizeScrubRepairPlanBatches(report *ScrubRepairPlanApplicationReport, batches []scrubRepairApplicationBatch, retry bool) error {
	var applyErr error
	offset := 0
	for i, batch := range batches {
		end := offset + len(batch.plan.report.Entries)
		entries := report.Entries[offset:end]
		offset = end
		var unsuccessful int
		for _, entry := range entries {
			switch entry.Status {
			case "ready", "already_healthy", "repaired":
			default:
				unsuccessful++
			}
		}
		status, detail := "complete", ""
		var batchErr error
		switch {
		case batch.outputError != nil && (!retry || unsuccessful != 0):
			status, detail, batchErr = "failed", batch.outputError.Error(), batch.outputError
		case unsuccessful != 0:
			batchErr = fmt.Errorf("object scrub repair plan: %d of %d findings require attention", unsuccessful, len(entries))
			status, detail = "needs_attention", batchErr.Error()
		}
		if batch.name != "" {
			report.Batches[i].Status, report.Batches[i].Detail = status, detail
			if batchErr != nil {
				batchErr = fmt.Errorf("%s: %w", batch.name, batchErr)
			}
		}
		applyErr = errors.Join(applyErr, batchErr)
	}
	return applyErr
}

func (s *Store) repairScrubPlanBatch(ctx context.Context, batch scrubRepairApplicationBatch, results map[string]*ScrubRepairPlanApplicationEntry, journal map[string]scrubRepairRetainedBlob, apply bool, buffer []byte, retry bool) {
	for _, group := range batch.plan.groups {
		if ctx.Err() != nil {
			return
		}
		if !slices.ContainsFunc(group.selection.entries, func(entry ScrubRepairBatchEntry) bool { return results[entry.FindingID] != nil }) {
			continue
		}
		bundle := filepath.Join(batch.outputDir, group.source.ID)
		prepared, status, detail := readScrubRepairApplicationGroup(ctx, batch, group, bundle)
		for i, entry := range group.selection.entries {
			if ctx.Err() != nil {
				return
			}
			result := results[entry.FindingID]
			if result == nil {
				continue
			}
			if retry {
				result.Source, result.SourcePlan, result.SourceBatch = group.source.ID, "retry", batch.name
				result.ScrubRepairBatchEntry = entry
			}
			if status != "" {
				result.Status, result.Detail, result.sourceUnavailable = status, detail, true
				continue
			}
			result.ScrubRepairBatchEntry, result.Detail = prepared.Entries[i], ""
			source := filepath.Join(bundle, entry.FindingID+".data")
			err := s.repairScrubBatchResult(ctx, &result.ScrubRepairBatchResult, journal, source, apply, buffer, nil)
			var replacementErr scrubRepairReplacementError
			result.sourceUnavailable = errors.As(err, &replacementErr)
		}
	}
}

func readScrubRepairApplicationGroup(ctx context.Context, batch scrubRepairApplicationBatch, group scrubRepairPreparationGroup, bundle string) (ScrubRepairBatch, string, string) {
	if err := batch.outputError; err != nil {
		status := "failed"
		if errors.Is(err, os.ErrNotExist) {
			status = "not_prepared"
		}
		return ScrubRepairBatch{}, status, err.Error()
	}
	if _, err := os.Lstat(bundle); errors.Is(err, os.ErrNotExist) {
		return ScrubRepairBatch{}, "not_prepared", ""
	}
	prepared, err := readPreparedScrubRepairGroup(ctx, bundle, group, batch.plan.report.FollowerID)
	if err != nil {
		return ScrubRepairBatch{}, "failed", err.Error()
	}
	return prepared, "", ""
}
