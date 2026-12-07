package objectnode

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ScrubRepairFindingsDirectory describes an atomic export of planner-sized
// findings files. Batch filenames are relative to Directory.
type ScrubRepairFindingsDirectory struct {
	Version                    int                      `json:"version"`
	Directory                  string                   `json:"directory"`
	Destination                ScrubRepairReplicaSource `json:"destination"`
	Count                      int                      `json:"count"`
	Bytes                      int64                    `json:"bytes"`
	Batches                    []ReplicaScrubExport     `json:"batches"`
	Verification               *ReplicaDataVerification `json:"verification,omitempty"`
	VerificationPositionSHA256 string                   `json:"verification_position_sha256,omitempty"`
}

func readScrubRepairFindingsDirectory(ctx context.Context, directory string) (ScrubRepairFindingsDirectory, []scrubRepairBatchSelection, error) {
	var manifest ScrubRepairFindingsDirectory
	body, err := readScrubRepairRecord(filepath.Join(directory, "manifest.json"))
	if err != nil {
		return manifest, nil, err
	}
	if decodeBackupRecord(body, &manifest) != nil || manifest.Version != 1 || !manifest.Destination.valid() ||
		manifest.Count < 0 || manifest.Bytes < 0 ||
		manifest.VerificationPositionSHA256 != "" && !validScrubFindingID(manifest.VerificationPositionSHA256) {
		return manifest, nil, ErrCorrupt
	}
	selections := make([]scrubRepairBatchSelection, 0, len(manifest.Batches))
	var entries []ScrubRepairBatchEntry
	var bytes int64
	for i, batch := range manifest.Batches {
		if err := ctx.Err(); err != nil {
			return manifest, nil, err
		}
		name := fmt.Sprintf("findings-%03d.json", i+1)
		if batch.File != name || batch.Count < 1 || batch.Count > manifest.Count-len(entries) ||
			batch.Bytes < 0 || batch.Bytes > manifest.Bytes-bytes {
			return manifest, nil, fmt.Errorf("invalid findings batch %d in manifest: %w", i+1, ErrCorrupt)
		}
		selection, err := readScrubRepairPlanFindings(filepath.Join(directory, name))
		if err != nil {
			return manifest, nil, fmt.Errorf("read findings batch %s: %w", name, err)
		}
		if len(selection.entries) != batch.Count || selection.bytes != batch.Bytes {
			return manifest, nil, fmt.Errorf("findings batch %s does not match manifest totals: %w", name, ErrCorrupt)
		}
		for _, finding := range selection.findings {
			if finding.Replica == nil || *finding.Replica != manifest.Destination ||
				finding.Target.Kind == scrubJournalBlob && finding.Target.StreamID != manifest.Destination.StreamID {
				return manifest, nil, fmt.Errorf("findings batch %s does not match the manifest follower position: %w", name, ErrPrecondition)
			}
		}
		entries = append(entries, selection.entries...)
		bytes += selection.bytes
		selections = append(selections, selection)
	}
	if len(entries) != manifest.Count || bytes != manifest.Bytes {
		return manifest, nil, fmt.Errorf("findings directory does not match manifest totals: %w", ErrCorrupt)
	}
	if _, err := validateScrubRepairBatchEntries(entries, manifest.Bytes); err != nil {
		return manifest, nil, err
	}
	return manifest, selections, nil
}

func publishScrubRepairFindingsDirectory(ctx context.Context, findings []ScrubFindingView, export ScrubRepairFindingsDirectory) (*ScrubRepairFindingsDirectory, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(export.Directory), ".object-scrub-repair-findings-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	export.Version = 1
	export.Count = len(findings)
	export.Bytes = 0
	export.Batches = make([]ReplicaScrubExport, 0)
	slices.SortFunc(findings, func(a, b ScrubFindingView) int { return strings.Compare(a.ID, b.ID) })
	for len(findings) != 0 {
		count, batchBytes, err := scrubRepairFindingsBatchSize(findings)
		if err != nil {
			return nil, err
		}
		name := fmt.Sprintf("findings-%03d.json", len(export.Batches)+1)
		if err := publishScrubFindingsExport(ctx, filepath.Join(stage, name), findings[:count]); err != nil {
			return nil, err
		}
		export.Batches = append(export.Batches, ReplicaScrubExport{File: name, Count: count, Bytes: batchBytes})
		export.Bytes += batchBytes
		findings = findings[count:]
	}
	if _, err := writeJSON(filepath.Join(stage, "manifest.json"), export); err != nil {
		return nil, err
	}
	if err := publishBackupDirectory(ctx, stage, export.Directory, nil); err != nil {
		return nil, err
	}
	return &export, nil
}

func scrubRepairFindingsBatchSize(findings []ScrubFindingView) (int, int64, error) {
	var count int
	var payloadBytes int64
	jsonBytes := 2 // Array brackets.
	for _, finding := range findings[:min(len(findings), maxScrubRepairBatchObjects)] {
		record, err := json.Marshal(finding)
		if err != nil {
			return 0, 0, err
		}
		recordBytes := len(record)
		if count > 0 {
			recordBytes++ // Comma before the next record.
		}
		if recordBytes > maxRecordBytes-jsonBytes || finding.Target.Size > maxScrubRepairBatchBytes-payloadBytes {
			break
		}
		count++
		payloadBytes += finding.Target.Size
		jsonBytes += recordBytes
	}
	if count == 0 {
		return 0, 0, fmt.Errorf("object scrub repair plan: finding exceeds export batch limits: %w", ErrCapacity)
	}
	return count, payloadBytes, nil
}
