package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

type debugVerificationResume struct {
	IncidentSHA256      string                                  `json:"incident_sha256"`
	After               *time.Time                              `json:"after,omitempty"`
	RollbackOperationID string                                  `json:"rollback_operation_id,omitempty"`
	Rollout             *mcpmanagement.RecoveryRolloutReference `json:"rollout,omitempty"`
	StartupGroup        string                                  `json:"startup_group,omitempty"`
}

func debugVerificationIncidentDigest(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func newDebugVerificationResume(digest string, opts mcpmanagement.RecoveryVerificationOptions, out *mcpmanagement.RecoveryVerification) *debugVerificationResume {
	resume := &debugVerificationResume{
		IncidentSHA256: digest, StartupGroup: opts.StartupGroup,
		RollbackOperationID: opts.RollbackOperationID, Rollout: opts.ExpectedRollout,
	}
	if opts.After != "" {
		after, err := time.Parse(time.RFC3339Nano, opts.After)
		if err != nil {
			return nil
		}
		resume.After = new(after.UTC())
	}
	if out != nil {
		resume.StartupGroup = out.StartupGroup
		if rollout := out.RolloutForResume(); rollout != nil {
			resume.Rollout = rollout
		}
	}
	checked, err := resume.options(time.Now())
	if err != nil {
		return nil // A wait can expire before the first check validates its inputs.
	}
	resume.RollbackOperationID = checked.RollbackOperationID
	return resume
}

func (report debugVerificationReport) resumeOptions(digest string) (mcpmanagement.RecoveryVerificationOptions, error) {
	if report.Verdict != "inconclusive" {
		return mcpmanagement.RecoveryVerificationOptions{}, errors.New("resume requires an inconclusive verification report")
	}
	if report.Resume == nil {
		return mcpmanagement.RecoveryVerificationOptions{}, errors.New("this report has no resume metadata. Run verification with --from and save a new report using --output")
	}
	saved, err := report.bundleDigest()
	if err != nil {
		return mcpmanagement.RecoveryVerificationOptions{}, err
	}
	if saved != digest {
		return mcpmanagement.RecoveryVerificationOptions{}, errors.New("use the original incident bundle to match the saved report")
	}
	if report.Resume.StartupGroup != report.StartupGroup {
		return mcpmanagement.RecoveryVerificationOptions{}, errors.New("the saved startup group does not match the verification report")
	}
	return report.Resume.options(time.Now())
}

// The caller has already matched the reports to the same saved capture.
func (report debugVerificationReport) canUseRetryFrom(other debugVerificationReport, pinned bool) bool {
	if other.RetryAt == nil || (report.RetryAt != nil && !other.RetryAt.After(*report.RetryAt)) {
		return false
	}
	sameObservation := report.CheckedAt.Equal(other.CheckedAt) && report.Reason == other.Reason
	newerPinnedCheck := pinned && other.CheckedAt.After(report.CheckedAt)
	return (sameObservation || newerPinnedCheck) && report.matchesVerificationRetry(other, newerPinnedCheck)
}

func (report debugVerificationReport) matchesVerificationRetry(other debugVerificationReport, newerPinnedCheck bool) bool {
	if report.Verdict != "inconclusive" || other.Verdict != "inconclusive" {
		return false
	}
	a, b := report.Resume, other.Resume
	if a == nil || b == nil || a.RollbackOperationID != b.RollbackOperationID || a.StartupGroup != b.StartupGroup {
		return false
	}
	if a.After != b.After && (a.After == nil || b.After == nil || !a.After.Equal(*b.After)) {
		return false
	}
	if a.Rollout == b.Rollout {
		return true
	}
	if a.Rollout == nil || b.Rollout == nil || a.Rollout.DeploymentID != b.Rollout.DeploymentID {
		return false
	}
	// A newer check can confirm completion for the same pending deployment.
	return a.Rollout.CompletedAt.Equal(b.Rollout.CompletedAt) || (newerPinnedCheck && a.Rollout.CompletedAt.IsZero())
}

func (report debugVerificationReport) shouldResumeRollout() bool {
	return report.Resume != nil && report.Resume.Rollout != nil &&
		(report.WaitTimedOut || report.Reason == "rollout_pending") &&
		debugVerificationCanWait(*report.RecoveryVerification)
}

func (resume debugVerificationResume) options(now time.Time) (mcpmanagement.RecoveryVerificationOptions, error) {
	opts := mcpmanagement.RecoveryVerificationOptions{StartupGroup: resume.StartupGroup, ExpectedRollout: resume.Rollout}
	if opts.StartupGroup != "" && !api.ValidDebugRouteStartupGroup(opts.StartupGroup) {
		return opts, errors.New("the report has an invalid startup group")
	}
	if resume.After != nil {
		if resume.After.IsZero() || resume.After.After(now) || resume.RollbackOperationID != "" || resume.Rollout != nil {
			return opts, errors.New("the report has an invalid saved change time")
		}
		opts.After = resume.After.Format(time.RFC3339Nano)
	}
	if resume.RollbackOperationID != "" {
		id, err := uuid.Parse(resume.RollbackOperationID)
		if err != nil || id == uuid.Nil || resume.Rollout != nil {
			return opts, errors.New("the report has an invalid saved rollback operation")
		}
		opts.RollbackOperationID = id.String()
	}
	if rollout := resume.Rollout; rollout != nil && (rollout.DeploymentID == "" || rollout.CompletedAt.After(now)) {
		return opts, errors.New("the report has an invalid saved rollout")
	}
	return opts, nil
}

func debugVerificationResumeCommand(bundlePath, reportPath string, wait time.Duration) string {
	command := deployRecoveryCLI() + " debug verify --from " + recoveryArgument(bundlePath) + " --resume " + recoveryArgument(reportPath)
	if wait > 0 {
		command += " --wait " + recoveryArgument(wait.String())
	}
	output := filepath.Join(filepath.Dir(reportPath), debugIncidentArtifactName("recovery-"))
	return command + " --output " + recoveryArgument(output)
}
