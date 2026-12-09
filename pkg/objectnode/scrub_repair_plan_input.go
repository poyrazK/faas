package objectnode

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
)

type scrubRepairPreparationGroup struct {
	source    ScrubRepairPlanSource
	selection scrubRepairBatchSelection
}

type scrubRepairPreparationPlan struct {
	digest     string
	report     ScrubRepairMultiSourcePlan
	groups     []scrubRepairPreparationGroup
	unresolved scrubRepairBatchSelection
}

func readScrubRepairPreparationPlan(directory string) (scrubRepairPreparationPlan, error) {
	return readScrubRepairPreparationPlanAtPosition(directory, nil)
}

func readScrubRepairPreparationPlanAtPosition(directory string, position *ScrubRepairReplicaSource) (scrubRepairPreparationPlan, error) {
	var prepared scrubRepairPreparationPlan
	body, err := readScrubRepairRecord(filepath.Join(directory, "plan.json"))
	if err != nil {
		return prepared, err
	}
	plan := &prepared.report
	if decodeBackupRecord(body, plan) != nil || plan.Version != 1 ||
		!validReceiptID(plan.StreamID) || !validReceiptID(plan.FollowerID) ||
		len(plan.Entries) == 0 || len(plan.Entries) > maxScrubRepairBatchObjects || len(plan.Sources) == 0 {
		return prepared, ErrCorrupt
	}
	if position != nil && (plan.StreamID != position.StreamID || plan.FollowerID != position.NodeID) {
		return prepared, fmt.Errorf("repair plan does not match its directory's follower: %w", ErrPrecondition)
	}
	digest := sha256.New()
	_, _ = digest.Write(body)
	assignments := make(map[string][]ScrubRepairBatchEntry)
	var unresolved []ScrubRepairBatchEntry
	entries := make([]ScrubRepairBatchEntry, 0, len(plan.Entries))
	for _, entry := range plan.Entries {
		entries = append(entries, entry.ScrubRepairBatchEntry)
		if entry.Source == "" {
			unresolved = append(unresolved, entry.ScrubRepairBatchEntry)
		} else {
			assignments[entry.Source] = append(assignments[entry.Source], entry.ScrubRepairBatchEntry)
		}
	}
	if _, err := validateScrubRepairBatchEntries(entries, maxScrubRepairBatchBytes); err != nil {
		return prepared, err
	}

	var assignedCount, donorNumber int
	var assignedBytes int64
	for i, source := range plan.Sources {
		if source.ID == "primary" {
			if i != 0 {
				return prepared, ErrCorrupt
			}
		} else {
			donorNumber++
			if source.ID != fmt.Sprintf("donor-%d", donorNumber) {
				return prepared, ErrCorrupt
			}
		}
		expected := assignments[source.ID]
		if source.AssignedCount != len(expected) {
			return prepared, ErrCorrupt
		}
		if len(expected) == 0 {
			if source.AssignedFindings != "" || source.AssignedBytes != 0 {
				return prepared, ErrCorrupt
			}
			continue
		}
		filename := source.ID + ".json"
		if !validScrubRepairPreparationSource(source, plan) || filepath.Base(source.AssignedFindings) != filename {
			return prepared, ErrCorrupt
		}
		selection, err := readScrubRepairPlanSelection(directory, filename, expected, plan, position)
		if err != nil {
			return prepared, err
		}
		if selection.bytes != source.AssignedBytes {
			return prepared, ErrCorrupt
		}
		_, _ = digest.Write([]byte(scrubRepairCheckpointSelection(selection)))
		assignedCount += len(expected)
		assignedBytes += selection.bytes
		delete(assignments, source.ID)
		prepared.groups = append(prepared.groups, scrubRepairPreparationGroup{source: source, selection: selection})
	}
	if len(assignments) != 0 || assignedCount != plan.AssignedCount || assignedBytes != plan.AssignedBytes {
		return prepared, ErrCorrupt
	}
	if len(unresolved) != 0 {
		const filename = "unresolved.json"
		if filepath.Base(plan.UnresolvedFindings) != filename {
			return prepared, ErrCorrupt
		}
		selection, err := readScrubRepairPlanSelection(directory, filename, unresolved, plan, position)
		if err != nil {
			return prepared, err
		}
		_, _ = digest.Write([]byte(scrubRepairCheckpointSelection(selection)))
		prepared.unresolved = selection
	} else if plan.UnresolvedFindings != "" {
		return prepared, ErrCorrupt
	}
	prepared.digest = fmt.Sprintf("%x", digest.Sum(nil))
	return prepared, nil
}

func validScrubRepairPreparationSource(source ScrubRepairPlanSource, plan *ScrubRepairMultiSourcePlan) bool {
	if source.Error != "" {
		return false
	}
	if source.ID == "primary" {
		return source.Endpoint != "" && source.ReplicaDir == "" && source.Replica == nil && source.Primary.valid() &&
			source.Primary.StreamID == plan.StreamID && source.Primary.NodeID != plan.FollowerID
	}
	return source.Endpoint == "" && filepath.IsAbs(source.ReplicaDir) && source.Primary == nil && source.Replica.valid() &&
		source.Replica.StreamID == plan.StreamID && source.Replica.NodeID != plan.FollowerID
}

func readScrubRepairPlanSelection(directory, filename string, expected []ScrubRepairBatchEntry, plan *ScrubRepairMultiSourcePlan, position *ScrubRepairReplicaSource) (scrubRepairBatchSelection, error) {
	selection, err := readScrubRepairPlanFindings(filepath.Join(directory, filename))
	if err != nil {
		return scrubRepairBatchSelection{}, fmt.Errorf("read repair plan selection %s: %w", filename, err)
	}
	follower, err := scrubRepairFindingsFollower(selection.findings)
	if err != nil {
		return scrubRepairBatchSelection{}, err
	}
	if follower.StreamID != plan.StreamID || follower.NodeID != plan.FollowerID || len(selection.entries) != len(expected) {
		return scrubRepairBatchSelection{}, fmt.Errorf("repair plan selection %s does not match its report: %w", filename, ErrCorrupt)
	}
	for i, entry := range selection.entries {
		if entry.FindingID != expected[i].FindingID || entry.Target != expected[i].Target {
			return scrubRepairBatchSelection{}, fmt.Errorf("repair plan selection %s does not match its report: %w", filename, ErrCorrupt)
		}
		if actual := selection.findings[i].Replica; position != nil && (actual == nil || *actual != *position) {
			return scrubRepairBatchSelection{}, fmt.Errorf("repair plan selection %s does not match its directory's follower position: %w", filename, ErrPrecondition)
		}
	}
	return selection, nil
}
