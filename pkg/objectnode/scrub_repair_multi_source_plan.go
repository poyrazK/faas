package objectnode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

type ScrubRepairMultiSourcePlan struct {
	Version            int                         `json:"version"`
	StreamID           string                      `json:"stream_id"`
	FollowerID         string                      `json:"follower_id"`
	AssignedCount      int                         `json:"assigned_count"`
	AssignedBytes      int64                       `json:"assigned_bytes"`
	UnresolvedFindings string                      `json:"unresolved_findings,omitempty"`
	Sources            []ScrubRepairPlanSource     `json:"sources"`
	Entries            []ScrubRepairPlanAssignment `json:"entries"`
}

type ScrubRepairPlanSource struct {
	ID               string                    `json:"id"`
	Endpoint         string                    `json:"endpoint,omitempty"`
	ReplicaDir       string                    `json:"replica_dir,omitempty"`
	Primary          *ScrubRepairPrimarySource `json:"primary,omitempty"`
	Replica          *ScrubRepairReplicaSource `json:"replica,omitempty"`
	Error            string                    `json:"error,omitempty"`
	AssignedCount    int                       `json:"assigned_count"`
	AssignedBytes    int64                     `json:"assigned_bytes"`
	AssignedFindings string                    `json:"assigned_findings,omitempty"`
}

type ScrubRepairPlanAssignment struct {
	ScrubRepairBatchEntry
	Source string                 `json:"source,omitempty"`
	Checks []ScrubRepairPlanCheck `json:"checks"`
}

type ScrubRepairPlanCheck struct {
	Source string                  `json:"source"`
	Status ScrubRepairSourceStatus `json:"status"`
}

// PlanScrubRepairBatchFromSources assigns each finding to the first source
// that can supply it. The report and findings files are published together
// in a new private directory. Preparation must verify the payloads again.
func PlanScrubRepairBatchFromSources(ctx context.Context, primary *HTTPReplicationSource, replicaDirs []string, findingsPath, planDir string) (ScrubRepairMultiSourcePlan, error) {
	if err := ctx.Err(); err != nil {
		return ScrubRepairMultiSourcePlan{}, err
	}
	if planDir == "" || primary == nil && len(replicaDirs) == 0 {
		return ScrubRepairMultiSourcePlan{}, ErrInvalid
	}
	destination, err := backupDestination(planDir)
	if err != nil {
		return ScrubRepairMultiSourcePlan{}, fmt.Errorf("object scrub repair plan: resolve plan directory: %w", err)
	}
	selection, err := readScrubRepairPlanFindings(findingsPath)
	if err != nil {
		return ScrubRepairMultiSourcePlan{}, err
	}
	follower, err := scrubRepairFindingsFollower(selection.findings)
	if err != nil {
		return ScrubRepairMultiSourcePlan{}, err
	}
	sources, err := resolveScrubRepairPlanSources(primary, replicaDirs, destination)
	if err != nil {
		return ScrubRepairMultiSourcePlan{}, err
	}
	plan, exports, err := planScrubRepairSelection(ctx, primary, sources, follower, selection, destination)
	if err != nil {
		return ScrubRepairMultiSourcePlan{}, err
	}
	if err := publishMultiSourceScrubRepairPlan(ctx, destination, plan, exports); err != nil {
		return ScrubRepairMultiSourcePlan{}, err
	}
	return plan, nil
}

func resolveScrubRepairPlanSources(primary *HTTPReplicationSource, replicaDirs []string, destination string) ([]ScrubRepairPlanSource, error) {
	sources := make([]ScrubRepairPlanSource, 0, len(replicaDirs)+1)
	if primary != nil {
		sources = append(sources, ScrubRepairPlanSource{ID: "primary", Endpoint: primary.endpoint.String()})
	}
	for i, directory := range replicaDirs {
		path, err := backupDirectory(directory)
		if err != nil {
			return nil, fmt.Errorf("object scrub repair plan: resolve donor directory %q: %w", directory, err)
		}
		if err := checkScrubRepairPlanDestination(path, destination); err != nil {
			return nil, err
		}
		sources = append(sources, ScrubRepairPlanSource{ID: fmt.Sprintf("donor-%d", i+1), ReplicaDir: path})
	}
	return sources, nil
}

func planScrubRepairSelection(ctx context.Context, primary *HTTPReplicationSource, sources []ScrubRepairPlanSource, follower ScrubRepairReplicaSource, selection scrubRepairBatchSelection, destination string) (ScrubRepairMultiSourcePlan, map[string][]ScrubFindingView, error) {
	plan := ScrubRepairMultiSourcePlan{
		Version: 1, StreamID: follower.StreamID, FollowerID: follower.NodeID,
		Sources: make([]ScrubRepairPlanSource, 0, len(sources)),
		Entries: make([]ScrubRepairPlanAssignment, len(selection.entries)),
	}
	remaining := make([]int, len(selection.entries))
	for i, entry := range selection.entries {
		plan.Entries[i].ScrubRepairBatchEntry = entry
		remaining[i] = i
	}
	exports := make(map[string][]ScrubFindingView)
	for _, source := range sources {
		if len(remaining) == 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return ScrubRepairMultiSourcePlan{}, nil, err
		}
		pending := scrubRepairBatchSelection{}
		for _, i := range remaining {
			pending.findings = append(pending.findings, selection.findings[i])
			pending.entries = append(pending.entries, selection.entries[i])
		}
		var probe ScrubRepairPlan
		var err error
		if source.ReplicaDir == "" {
			probe, err = probePrimaryScrubRepair(ctx, primary, pending)
		} else {
			probe, err = probeDonorScrubRepair(ctx, source.ReplicaDir, pending)
		}
		if err != nil {
			source.Error = err.Error()
			for _, i := range remaining {
				assignment := &plan.Entries[i]
				assignment.Checks = append(assignment.Checks, ScrubRepairPlanCheck{Source: source.ID, Status: "source_unavailable"})
			}
			plan.Sources = append(plan.Sources, source)
			continue
		}
		if probe.Replica == nil {
			source.Primary = &probe.Primary
		} else {
			source.Replica = probe.Replica
		}
		unassigned := remaining[:0]
		var assigned []ScrubFindingView
		for offset, i := range remaining {
			result := probe.Entries[offset]
			assignment := &plan.Entries[i]
			assignment.Checks = append(assignment.Checks, ScrubRepairPlanCheck{Source: source.ID, Status: result.Status})
			if result.Status != scrubRepairSourceAvailable {
				unassigned = append(unassigned, i)
				continue
			}
			assignment.Source = source.ID
			assignment.JournalReference = result.JournalReference
			assigned = append(assigned, selection.findings[i])
			source.AssignedBytes += result.Target.Size
		}
		remaining = unassigned
		if len(assigned) != 0 {
			filename := source.ID + ".json"
			source.AssignedCount = len(assigned)
			source.AssignedFindings = filepath.Join(destination, filename)
			exports[filename] = assigned
			plan.AssignedCount += source.AssignedCount
			plan.AssignedBytes += source.AssignedBytes
		}
		plan.Sources = append(plan.Sources, source)
	}
	if len(remaining) != 0 {
		unresolved := make([]ScrubFindingView, 0, len(remaining))
		for _, i := range remaining {
			unresolved = append(unresolved, selection.findings[i])
		}
		exports["unresolved.json"] = unresolved
		plan.UnresolvedFindings = filepath.Join(destination, "unresolved.json")
	}
	return plan, exports, nil
}

func publishMultiSourceScrubRepairPlan(ctx context.Context, destination string, plan ScrubRepairMultiSourcePlan, exports map[string][]ScrubFindingView) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".object-scrub-repair-plan-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := writeMultiSourceScrubRepairPlan(ctx, stage, plan, exports); err != nil {
		return err
	}
	return publishBackupDirectory(ctx, stage, destination, nil)
}

func writeMultiSourceScrubRepairPlan(ctx context.Context, directory string, plan ScrubRepairMultiSourcePlan, exports map[string][]ScrubFindingView) error {
	for filename, findings := range exports {
		if err := publishScrubFindingsExport(ctx, filepath.Join(directory, filename), findings); err != nil {
			return fmt.Errorf("object scrub repair plan: write %s: %w", filename, err)
		}
	}
	if _, err := writeJSON(filepath.Join(directory, "plan.json"), plan); err != nil {
		return fmt.Errorf("object scrub repair plan: write report: %w", err)
	}
	return nil
}
