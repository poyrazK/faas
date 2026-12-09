package objectnode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// ScrubRepairPlanDirectory summarizes the plans for a batched findings export.
// Each PlanDirectory in Batches is relative to Directory.
type ScrubRepairPlanDirectory struct {
	Version                    int                      `json:"version"`
	Directory                  string                   `json:"directory"`
	Destination                ScrubRepairReplicaSource `json:"destination"`
	AssignedCount              int                      `json:"assigned_count"`
	AssignedBytes              int64                    `json:"assigned_bytes"`
	UnresolvedCount            int                      `json:"unresolved_count"`
	UnresolvedBytes            int64                    `json:"unresolved_bytes"`
	Batches                    []ScrubRepairPlanBatch   `json:"batches"`
	Verification               *ReplicaDataVerification `json:"verification,omitempty"`
	VerificationPositionSHA256 string                   `json:"verification_position_sha256,omitempty"`
}

type ScrubRepairPlanBatch struct {
	FindingsFile    string `json:"findings_file"`
	PlanDirectory   string `json:"plan_directory"`
	AssignedCount   int    `json:"assigned_count"`
	AssignedBytes   int64  `json:"assigned_bytes"`
	UnresolvedCount int    `json:"unresolved_count"`
	UnresolvedBytes int64  `json:"unresolved_bytes"`
}

// PlanScrubRepairFindingsDirectory validates the whole export before probing
// sources. It publishes all batch plans and their summary together.
func PlanScrubRepairFindingsDirectory(ctx context.Context, primary *HTTPReplicationSource, replicaDirs []string, findingsDir, planDir string) (ScrubRepairPlanDirectory, error) {
	var result ScrubRepairPlanDirectory
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if findingsDir == "" || planDir == "" || primary == nil && len(replicaDirs) == 0 {
		return result, ErrInvalid
	}
	findingsDir, err := backupDirectory(findingsDir)
	if err != nil {
		return result, err
	}
	destination, err := backupDestination(planDir)
	if err != nil {
		return result, fmt.Errorf("object scrub repair plan: resolve plan directory: %w", err)
	}
	if err := checkScrubRepairPlanDestination(findingsDir, destination); err != nil {
		return result, err
	}
	manifest, selections, err := readScrubRepairFindingsDirectory(ctx, findingsDir)
	if err != nil {
		return result, fmt.Errorf("object scrub repair plan: validate findings directory: %w", err)
	}
	sources, err := resolveScrubRepairPlanSources(primary, replicaDirs, destination)
	if err != nil {
		return result, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".object-scrub-repair-plan-directory-")
	if err != nil {
		return result, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	summary := ScrubRepairPlanDirectory{
		Version: 1, Directory: destination, Destination: manifest.Destination,
		Batches:      make([]ScrubRepairPlanBatch, 0, len(selections)),
		Verification: manifest.Verification, VerificationPositionSHA256: manifest.VerificationPositionSHA256,
	}
	for i, selection := range selections {
		batch := fmt.Sprintf("batch-%03d", i+1)
		plan, exports, err := planScrubRepairSelection(ctx, primary, sources, manifest.Destination, selection, filepath.Join(destination, batch))
		if err != nil {
			return result, err
		}
		batchStage := filepath.Join(stage, batch)
		if err := os.Mkdir(batchStage, 0o700); err != nil {
			return result, err
		}
		if err := writeMultiSourceScrubRepairPlan(ctx, batchStage, plan, exports); err != nil {
			return result, err
		}
		summary.Batches = append(summary.Batches, ScrubRepairPlanBatch{
			FindingsFile: manifest.Batches[i].File, PlanDirectory: batch,
			AssignedCount: plan.AssignedCount, AssignedBytes: plan.AssignedBytes,
			UnresolvedCount: len(selection.entries) - plan.AssignedCount, UnresolvedBytes: selection.bytes - plan.AssignedBytes,
		})
		summary.AssignedCount += plan.AssignedCount
		summary.AssignedBytes += plan.AssignedBytes
	}
	summary.UnresolvedCount = manifest.Count - summary.AssignedCount
	summary.UnresolvedBytes = manifest.Bytes - summary.AssignedBytes
	if _, err := writeJSON(filepath.Join(stage, "manifest.json"), summary); err != nil {
		return result, err
	}
	if err := publishBackupDirectory(ctx, stage, destination, nil); err != nil {
		return result, err
	}
	return summary, nil
}
