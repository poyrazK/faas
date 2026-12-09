package objectnode

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

type ScrubRepairPlanEntry struct {
	ScrubRepairBatchEntry
	Status ScrubRepairSourceStatus `json:"status"`
}

type ScrubRepairPlan struct {
	Version          int                       `json:"version"`
	Primary          ScrubRepairPrimarySource  `json:"primary,omitzero"`
	Replica          *ScrubRepairReplicaSource `json:"replica,omitempty"`
	FollowerID       string                    `json:"follower_id"`
	AvailableCount   int                       `json:"available_count"`
	AvailableBytes   int64                     `json:"available_bytes"`
	EligibleFindings string                    `json:"eligible_findings,omitempty"`
	Entries          []ScrubRepairPlanEntry    `json:"entries"`
}

// PlanScrubRepairBatchFromSource checks source availability for the selected
// follower findings. Full payload verification still happens during preparation.
func PlanScrubRepairBatchFromSource(ctx context.Context, source *HTTPReplicationSource, findingsPath, eligiblePath string) (ScrubRepairPlan, error) {
	if err := ctx.Err(); err != nil {
		return ScrubRepairPlan{}, err
	}
	if source == nil {
		return ScrubRepairPlan{}, ErrInvalid
	}
	selection, err := readScrubRepairPlanFindings(findingsPath)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	eligiblePath, err = resolveScrubRepairPlanExport(eligiblePath)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	plan, err := probePrimaryScrubRepair(ctx, source, selection)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	return publishScrubRepairPlan(ctx, plan, selection.findings, eligiblePath)
}

func probePrimaryScrubRepair(ctx context.Context, source *HTTPReplicationSource, selection scrubRepairBatchSelection) (ScrubRepairPlan, error) {
	head, err := source.Head(ctx)
	if err != nil {
		return ScrubRepairPlan{}, fmt.Errorf("object scrub repair plan: read source status: %w", err)
	}
	followerID, err := verifyScrubRepairFollower(ctx, source, head, selection.findings)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	plan := ScrubRepairPlan{Version: 1, Primary: scrubRepairPrimaryPosition(head), FollowerID: followerID}
	var journalTargets []ScrubTarget
	for _, entry := range selection.entries {
		if entry.Target.Kind == scrubJournalBlob {
			journalTargets = append(journalTargets, entry.Target)
		}
	}
	references, err := scanPrimaryJournalRepairReferences(ctx, source, head, journalTargets)
	if err != nil {
		return ScrubRepairPlan{}, fmt.Errorf("object scrub repair plan: scan retained source references: %w", err)
	}
	request := ReplicationRepairAvailabilityRequest{Primary: plan.Primary}
	for _, entry := range selection.entries {
		if entry.Target.Kind == scrubJournalBlob {
			ref, retained := references[entry.Target.SHA256]
			if !retained {
				plan.Entries = append(plan.Entries, ScrubRepairPlanEntry{ScrubRepairBatchEntry: entry, Status: scrubRepairSourceNoReference})
				continue
			}
			entry.JournalReference = &ref
		}
		request.Entries = append(request.Entries, entry)
		plan.Entries = append(plan.Entries, ScrubRepairPlanEntry{ScrubRepairBatchEntry: entry})
	}
	probed, err := source.repairAvailability(ctx, request)
	if err != nil {
		return ScrubRepairPlan{}, fmt.Errorf("object scrub repair plan: check source availability: %w", err)
	}
	next := 0
	for i := range plan.Entries {
		if plan.Entries[i].Status == "" {
			plan.Entries[i].Status = probed[next].Status
			next++
		}
	}
	return plan, nil
}

// PlanScrubRepairBatchFromReplica checks a paused donor's exact catalog and
// retained journal payloads without reading payload contents.
func PlanScrubRepairBatchFromReplica(ctx context.Context, replicaDir, findingsPath, eligiblePath string) (ScrubRepairPlan, error) {
	if err := ctx.Err(); err != nil {
		return ScrubRepairPlan{}, err
	}
	replicaDir, err := backupDirectory(replicaDir)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	selection, err := readScrubRepairPlanFindings(findingsPath)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	eligiblePath, err = resolveScrubRepairPlanExport(eligiblePath)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	if err := checkScrubRepairPlanDestination(replicaDir, eligiblePath); err != nil {
		return ScrubRepairPlan{}, err
	}
	plan, err := probeDonorScrubRepair(ctx, replicaDir, selection)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	return publishScrubRepairPlan(ctx, plan, selection.findings, eligiblePath)
}

func checkScrubRepairPlanDestination(replicaDir, destination string) error {
	if destination == "" {
		return nil
	}
	inside, err := directoryContainsDirectory(replicaDir, filepath.Dir(destination))
	if err != nil {
		return err
	}
	if inside {
		return fmt.Errorf("object scrub repair plan: export must be outside the donor directory: %w", ErrInvalid)
	}
	return nil
}

func probeDonorScrubRepair(ctx context.Context, replicaDir string, selection scrubRepairBatchSelection) (ScrubRepairPlan, error) {
	journal := selectedScrubRepairJournal(selection.entries)
	donor, err := openScrubRepairReplica(ctx, replicaDir, journal)
	if err != nil {
		return ScrubRepairPlan{}, fmt.Errorf("object scrub repair plan: inspect paused donor: %w", err)
	}
	defer func() { _ = donor.Close() }()
	followerID, err := donor.verifyScrubRepairDonor(ctx, selection.findings)
	if err != nil {
		return ScrubRepairPlan{}, err
	}
	position := replicaScrubPosition(donor.replication)
	plan := ScrubRepairPlan{Version: 1, Replica: &position, FollowerID: followerID, Entries: make([]ScrubRepairPlanEntry, 0, len(selection.entries))}
	for _, entry := range selection.entries {
		if err := ctx.Err(); err != nil {
			return ScrubRepairPlan{}, err
		}
		result := ScrubRepairPlanEntry{ScrubRepairBatchEntry: entry}
		result.Status, err = donor.donorRepairAvailability(&result, journal)
		if err != nil {
			return ScrubRepairPlan{}, fmt.Errorf("object scrub repair plan: check donor finding %s: %w", entry.FindingID, err)
		}
		plan.Entries = append(plan.Entries, result)
	}
	return plan, nil
}

func (s *Store) donorRepairAvailability(entry *ScrubRepairPlanEntry, journal map[string]scrubRepairRetainedBlob) (ScrubRepairSourceStatus, error) {
	target := entry.Target
	if target.Kind != scrubJournalBlob {
		// Offline preparation checks the donor's stored catalog state.
		return s.repairCatalogAvailability(target, time.Time{})
	}
	path, err := s.scrubRepairJournalPath(target, journal)
	if errors.Is(err, ErrPrecondition) {
		return scrubRepairSourceNoReference, nil
	}
	if err != nil {
		return "", err
	}
	ref := journal[target.SHA256].ref
	entry.JournalReference = &ref
	return repairSourcePayloadStatus(path, target.Size)
}

func readScrubRepairPlanFindings(path string) (scrubRepairBatchSelection, error) {
	return readScrubRepairBatchFindings(path,
		ScrubRepairBatchLimits{MaxObjects: maxScrubRepairBatchObjects, MaxBytes: maxScrubRepairBatchBytes}, true)
}

func resolveScrubRepairPlanExport(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	destination, err := backupDestination(path)
	if err != nil {
		return "", fmt.Errorf("object scrub repair plan: resolve eligible findings export: %w", err)
	}
	return destination, nil
}

func publishScrubRepairPlan(ctx context.Context, plan ScrubRepairPlan, findings []ScrubFindingView, eligiblePath string) (ScrubRepairPlan, error) {
	if err := ctx.Err(); err != nil {
		return ScrubRepairPlan{}, err
	}
	eligible := make([]ScrubFindingView, 0, len(findings))
	for i, entry := range plan.Entries {
		if entry.Status == scrubRepairSourceAvailable {
			eligible = append(eligible, findings[i])
			plan.AvailableBytes += entry.Target.Size
		}
	}
	plan.AvailableCount = len(eligible)
	if eligiblePath != "" {
		if err := publishScrubFindingsExport(ctx, eligiblePath, eligible); err != nil {
			return ScrubRepairPlan{}, fmt.Errorf("object scrub repair plan: publish eligible findings: %w", err)
		}
		plan.EligibleFindings = eligiblePath
	}
	return plan, nil
}
