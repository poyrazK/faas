package objectnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

type ScrubRepairVerificationRecheck struct {
	ReplicaVerificationIssue
	FindingID string `json:"finding_id,omitempty"`
	Status    string `json:"status"`
	Detail    string `json:"detail,omitempty"`
}

func (s *Store) exportRemainingScrubRepairFindings(ctx context.Context, path string, batched bool, report *ScrubRepairPlanApplicationReport, journal map[string]scrubRepairRetainedBlob, buffer []byte) error {
	findings := make([]ScrubFindingView, 0, len(report.Entries))
	selected := make(map[string]bool)
	var bytes int64
	var failures int
	for i := range report.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := &report.Entries[i]
		switch entry.Status {
		case "repaired", "already_healthy":
			entry.RemainingStatus = "healthy"
			continue
		case "superseded":
			entry.RemainingStatus = "superseded"
			continue
		}
		finding, destination, err := s.currentScrubRepairFinding(entry.FindingID, entry.Target.Kind, journal)
		if errors.Is(err, ErrPrecondition) {
			entry.RemainingStatus = "superseded"
			continue
		}
		if err == nil && finding.Target != entry.Target {
			err = fmt.Errorf("plan and on-node finding disagree: %w", ErrCorrupt)
		}
		var reason, digest string
		if err == nil {
			reason, digest, err = scrubRepairPayloadDamage(ctx, destination, finding.Target, buffer)
		}
		if err != nil {
			failures++
			entry.RemainingStatus, entry.RemainingDetail = "failed", err.Error()
			continue
		}
		if reason == "" {
			entry.RemainingStatus = "healthy"
			continue
		}
		if !batched && len(findings) >= maxScrubRepairBatchObjects {
			entry.RemainingStatus = "export_limit_reached"
			continue
		}
		entry.RemainingStatus = "damaged"
		findings = append(findings, remainingScrubFinding(finding.ScrubFinding, &report.Destination, reason, digest))
		selected[finding.ID] = true
		bytes += finding.Target.Size
	}
	if issues := verificationScrubIssues(report.Verification); len(issues) != 0 {
		// Record new detections separately from any resumable scrub worklist.
		run := scrubState{ScrubStatus: ScrubStatus{RunID: uuid.NewString(), Replica: &report.Destination}}
		report.VerificationRechecks = make([]ScrubRepairVerificationRecheck, 0, len(issues))
		for _, issue := range issues {
			if err := ctx.Err(); err != nil {
				return err
			}
			limitReached := !batched && len(findings) >= maxScrubRepairBatchObjects
			finding, result := s.recheckVerificationFinding(ctx, issue, run, selected, limitReached, buffer)
			report.VerificationRechecks = append(report.VerificationRechecks, result)
			if result.Status == "failed" {
				failures++
			}
			if result.Status == "damaged" {
				findings = append(findings, finding)
				selected[finding.ID] = true
				bytes += finding.Target.Size
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if batched {
		export, err := publishScrubRepairFindingsDirectory(ctx, findings, ScrubRepairFindingsDirectory{
			Directory: path, Destination: report.Destination,
			Verification: report.Verification, VerificationPositionSHA256: report.VerificationPositionSHA256,
		})
		if err != nil {
			return fmt.Errorf("object scrub repair plan: publish remaining findings directory: %w", err)
		}
		report.RemainingFindingsDirectory = export
	} else {
		if err := publishScrubFindingsExport(ctx, path, findings); err != nil {
			return fmt.Errorf("object scrub repair plan: publish remaining findings: %w", err)
		}
		report.RemainingFindings = &ReplicaScrubExport{File: path, Count: len(findings), Bytes: bytes}
	}
	if failures != 0 {
		return fmt.Errorf("object scrub repair plan: %d findings could not be confirmed for export", failures)
	}
	return nil
}

func (s *Store) recheckVerificationFinding(ctx context.Context, issue ReplicaVerificationIssue, run scrubState, selected map[string]bool, limitReached bool, buffer []byte) (ScrubFindingView, ScrubRepairVerificationRecheck) {
	result := ScrubRepairVerificationRecheck{ReplicaVerificationIssue: issue}
	target, err := s.verificationIssueTarget(issue)
	if err != nil {
		result.Status, result.Detail = "failed", err.Error()
		if errors.Is(err, ErrPrecondition) {
			result.Status = "superseded"
		}
		return ScrubFindingView{}, result
	}
	result.FindingID = scrubSeal(target)
	if selected[result.FindingID] {
		result.Status = "already_exported"
		return ScrubFindingView{}, result
	}
	if limitReached {
		result.Status = "export_limit_reached"
		return ScrubFindingView{}, result
	}
	current, err := s.checkScrubTargetCurrent(target, false, time.Now())
	if err != nil {
		result.Status, result.Detail = "failed", err.Error()
		return ScrubFindingView{}, result
	}
	if !current {
		result.Status = "superseded"
		return ScrubFindingView{}, result
	}
	reason, digest, err := scrubRepairPayloadDamage(ctx, filepath.Join(s.root, issue.Path), target, buffer)
	if err != nil {
		result.Status, result.Detail = "failed", err.Error()
		return ScrubFindingView{}, result
	}
	if reason == "" {
		result.Status = "healthy"
		return ScrubFindingView{}, result
	}
	finding, err := s.recordVerificationFinding(run, target, reason, digest)
	if err != nil {
		result.Status, result.Detail = "failed", err.Error()
		return ScrubFindingView{}, result
	}
	result.Status = "damaged"
	return remainingScrubFinding(finding, run.Replica, reason, digest), result
}

func (s *Store) recordVerificationFinding(run scrubState, target ScrubTarget, reason, digest string) (ScrubFinding, error) {
	id := scrubSeal(target)
	finding, err := s.readScrubFinding(id)
	if err == nil && finding.State == "detected" {
		return finding.ScrubFinding, nil // Keep the original worklist's detection.
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ScrubFinding{}, err
	}
	if err := s.saveScrubFinding(run, target, reason, digest); err != nil {
		return ScrubFinding{}, err
	}
	finding, err = s.readScrubFinding(id)
	return finding.ScrubFinding, err
}

func remainingScrubFinding(finding ScrubFinding, position *ScrubRepairReplicaSource, reason, digest string) ScrubFindingView {
	finding.Replica = position
	finding.State, finding.Reason, finding.ObservedSHA256 = "detected", reason, digest
	if checkedAt := time.Now().UTC(); checkedAt.After(finding.LastDetectedAt) {
		finding.LastDetectedAt = checkedAt
	}
	return ScrubFindingView{ScrubFinding: finding, Current: true, CurrentKnown: true}
}
