package objectnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

const scrubRepairPlanBindingFile = "plan-sha256.json"

type ScrubRepairPlanPreparationReport struct {
	Version         int                               `json:"version"`
	FollowerID      string                            `json:"follower_id"`
	OutputDirectory string                            `json:"output_directory"`
	Passed          bool                              `json:"passed"`
	Groups          []ScrubRepairPlanPreparationGroup `json:"groups"`
	Unresolved      []ScrubRepairBatchEntry           `json:"unresolved"`
}

type ScrubRepairPlanPreparationGroup struct {
	Source       string `json:"source"`
	Status       string `json:"status"`
	Bundle       string `json:"bundle,omitempty"`
	FindingCount int    `json:"finding_count"`
	Bytes        int64  `json:"bytes"`
	Error        string `json:"error,omitempty"`
}

// PrepareScrubRepairPlan prepares and verifies each assigned bundle in a
// private output directory. Retrying with the same plan reuses verified work.
func PrepareScrubRepairPlan(ctx context.Context, planDir, outputDir string, primary *HTTPReplicationSource) (ScrubRepairPlanPreparationReport, error) {
	if err := ctx.Err(); err != nil {
		return ScrubRepairPlanPreparationReport{}, err
	}
	planDir, err := backupDirectory(planDir)
	if err != nil {
		return ScrubRepairPlanPreparationReport{}, err
	}
	plan, err := readScrubRepairPreparationPlan(planDir)
	if err != nil {
		return ScrubRepairPlanPreparationReport{}, fmt.Errorf("object scrub repair: read preparation plan: %w", err)
	}
	return prepareScrubRepairPlan(ctx, planDir, outputDir, plan, primary)
}

func prepareScrubRepairPlan(ctx context.Context, planDir, outputDir string, plan scrubRepairPreparationPlan, primary *HTTPReplicationSource) (ScrubRepairPlanPreparationReport, error) {
	output, err := openScrubRepairPlanOutput(planDir, outputDir, plan)
	if err != nil {
		return ScrubRepairPlanPreparationReport{}, fmt.Errorf("object scrub repair: open preparation output: %w", err)
	}
	defer func() { _ = output.Close() }()
	report := newScrubRepairPlanPreparationReport(plan, output.root)
	var failures int
	for i, group := range plan.groups {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		bundle := filepath.Join(output.root, group.source.ID)
		status, err := prepareScrubRepairPlanGroup(ctx, group, plan.report.FollowerID, primary, bundle)
		result := &report.Groups[i]
		if err != nil {
			failures++
			result.Status, result.Error = "failed", err.Error()
			continue
		}
		result.Status, result.Bundle = status, bundle
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	report.Passed = failures == 0
	if failures != 0 {
		return report, fmt.Errorf("object scrub repair plan: %d of %d source groups could not be prepared", failures, len(plan.groups))
	}
	return report, nil
}

func newScrubRepairPlanPreparationReport(plan scrubRepairPreparationPlan, outputDir string) ScrubRepairPlanPreparationReport {
	report := ScrubRepairPlanPreparationReport{
		Version: 1, FollowerID: plan.report.FollowerID, OutputDirectory: outputDir, Unresolved: plan.unresolved.entries,
		Groups: make([]ScrubRepairPlanPreparationGroup, len(plan.groups)),
	}
	for i, group := range plan.groups {
		report.Groups[i] = ScrubRepairPlanPreparationGroup{
			Source: group.source.ID, Status: "not_processed", FindingCount: len(group.selection.entries), Bytes: group.selection.bytes,
		}
	}
	return report
}

func openScrubRepairPlanOutput(planDir, path string, plan scrubRepairPreparationPlan) (*Store, error) {
	directories := []string{planDir}
	for _, group := range plan.groups {
		if group.source.ReplicaDir != "" {
			directories = append(directories, group.source.ReplicaDir)
		}
	}
	return openScrubRepairOutput(path, plan.digest, directories)
}

func openScrubRepairOutput(path, digest string, protectedDirectories []string) (*Store, error) {
	if path == "" {
		return nil, ErrInvalid
	}
	destination, err := resolveBackupDestination(path)
	if err != nil {
		return nil, err
	}
	for _, directory := range protectedDirectories {
		if err := checkScrubRepairOutputDisjoint(directory, destination); err != nil {
			return nil, err
		}
	}
	if err := os.Mkdir(destination, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	destination, err = backupDirectory(destination)
	if err != nil {
		return nil, err
	}
	output, err := lockStore(destination)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Store, error) {
		_ = output.Close()
		return nil, err
	}
	err = checkScrubRepairPlanBinding(destination, digest)
	if errors.Is(err, os.ErrNotExist) {
		if err := visitDirectory(destination, func(entry os.DirEntry) error {
			if entry.Name() == ".lock" {
				return nil
			}
			return validateScrubRepairCheckpointTemp(entry)
		}); err != nil {
			return fail(fmt.Errorf("preparation output already has files without a plan binding: %w", err))
		}
		if _, err := writeJSON(filepath.Join(destination, scrubRepairPlanBindingFile), digest); err != nil {
			return fail(err)
		}
	} else if err != nil {
		return fail(err)
	}
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		return fail(err)
	}
	return output, nil
}

func checkScrubRepairPlanBinding(directory, digest string) error {
	var saved string
	if err := readScrubRepairCheckpointRecord(filepath.Join(directory, scrubRepairPlanBindingFile), &saved); err != nil {
		return err
	}
	if saved != digest {
		return fmt.Errorf("preparation output belongs to a different repair plan: %w", ErrPrecondition)
	}
	return nil
}

func checkScrubRepairOutputDisjoint(directory, output string) error {
	if !backupPathsDisjoint(directory, output) {
		return fmt.Errorf("preparation output must be separate from the plan and donor directories: %w", ErrInvalid)
	}
	if _, err := os.Stat(directory); errors.Is(err, os.ErrNotExist) {
		return nil // An unavailable donor is reported when its group is prepared.
	} else if err != nil {
		return err
	}
	if err := checkScrubRepairPlanDestination(directory, output); err != nil {
		return err
	}
	if _, err := os.Lstat(output); err == nil {
		return checkDisjointRepairDirectories(directory, output)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func prepareScrubRepairPlanGroup(ctx context.Context, group scrubRepairPreparationGroup, followerID string, primary *HTTPReplicationSource, bundle string) (string, error) {
	if _, err := os.Lstat(bundle); err == nil {
		if err := verifyPreparedScrubRepairGroup(ctx, bundle, group, followerID); err != nil {
			return "", fmt.Errorf("verify existing bundle: %w", err)
		}
		return "already_prepared", nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	source := group.source
	if source.Primary != nil {
		if primary == nil || primary.endpoint.String() != source.Endpoint {
			return "", fmt.Errorf("specify --source with the planned primary endpoint %q: %w", source.Endpoint, ErrInvalid)
		}
		checkpoint := filepath.Join(filepath.Dir(bundle), ".checkpoint-primary")
		if _, err := preparePrimaryScrubRepairBatch(ctx, primary, bundle, checkpoint, group.selection, source.Primary); err != nil {
			return "", err
		}
	} else if _, err := prepareLocalScrubRepairBatch(ctx, source.ReplicaDir, bundle, group.selection, true, source.Replica); err != nil {
		return "", err
	}
	return "prepared", nil
}

func verifyPreparedScrubRepairGroup(ctx context.Context, path string, group scrubRepairPreparationGroup, followerID string) error {
	batch, err := readPreparedScrubRepairGroup(ctx, path, group, followerID)
	if err != nil {
		return err
	}
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	for _, entry := range batch.Entries {
		if err := verifyScrubRepairBlob(ctx, filepath.Join(path, entry.FindingID+".data"), entry.Target, buffer); err != nil {
			return err
		}
	}
	return syncDirectory(filepath.Dir(path))
}

func readPreparedScrubRepairGroup(ctx context.Context, path string, group scrubRepairPreparationGroup, followerID string) (ScrubRepairBatch, error) {
	directory, err := backupDirectory(path)
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	batch, err := readScrubRepairBatch(ctx, directory)
	if err != nil {
		return ScrubRepairBatch{}, err
	}
	source := group.source
	matches := scrubRepairPrimaryMatches(source.Primary, batch.Primary) && batch.FollowerID == followerID ||
		scrubRepairSourceMatches(source.Replica, batch.Replica) &&
			(batch.Version == scrubRepairReplicaBatchVersion || batch.FollowerID == followerID)
	if !matches || batch.Bytes != group.selection.bytes || len(batch.Entries) != len(group.selection.entries) {
		return ScrubRepairBatch{}, fmt.Errorf("existing bundle does not match the planned group: %w", ErrPrecondition)
	}
	for i, entry := range batch.Entries {
		expected := group.selection.entries[i]
		if entry.FindingID != expected.FindingID || entry.Target != expected.Target {
			return ScrubRepairBatch{}, fmt.Errorf("existing bundle selection changed: %w", ErrPrecondition)
		}
	}
	return batch, nil
}

func scrubRepairPrimaryMatches(expected, actual *ScrubRepairPrimarySource) bool {
	return expected != nil && actual != nil && expected.Epoch == actual.Epoch &&
		scrubRepairSourceMatches(&expected.ScrubRepairReplicaSource, &actual.ScrubRepairReplicaSource)
}

func scrubRepairSourceMatches(expected, actual *ScrubRepairReplicaSource) bool {
	return expected != nil && actual != nil && expected.StreamID == actual.StreamID && expected.NodeID == actual.NodeID &&
		(actual.AppliedSequence > expected.AppliedSequence ||
			actual.AppliedSequence == expected.AppliedSequence && actual.AppliedHash == expected.AppliedHash)
}
