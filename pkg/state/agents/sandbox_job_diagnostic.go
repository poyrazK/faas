package agents

import (
	"bytes"

	"github.com/onebox-faas/faas/pkg/api"
)

// Diagnose only from a retained job receipt. No raw output, source paths or
// problem details are copied into the workflow journal.
func (j SandboxJob) diagnose(v api.SandboxJob) *api.SandboxJobDiagnostic {
	if v.State == api.SandboxJobCancelled || v.CancelRequested {
		return nil
	}
	d := &api.SandboxJobDiagnostic{Confidence: "high"}
	if v.Failure == nil {
		switch {
		case v.OutputError != "":
			d.Category, d.Recommendation = "output", "Check that the declared output file contains valid structured results."
		case v.Quality != nil && v.Quality.TestGate != nil && v.Quality.TestGate.Outcome == "failed":
			d.Category, d.Recommendation = "quality_gate", "Check the JUnit report status, test thresholds and quarantine expirations."
		case v.State == api.SandboxJobSucceeded && j.Request.MissingQuality(v.Quality):
			d.Category, d.Recommendation = "quality_gate", "The required quality verdict is missing. Check worker support for the saved definition."
		case v.Quality != nil && !v.Quality.Passed:
			d.Category, d.Recommendation = "quality_gate", "Compare the reported assertion failures with the expected output fields and thresholds."
		case v.State == api.SandboxJobFailed:
			d.Category, d.Confidence, d.Recommendation = "unknown", "low", "Review the job timeline and retained logs before retrying."
		default:
			return nil
		}
		return d
	}
	f := v.Failure
	d.Evidence = api.SandboxJobEvidence{Code: f.Code, Phase: f.Phase, Signal: v.Signal, ExitCode: v.ExitCode}
	lost := f.Code == api.SandboxJobFailureNodeEvacuated || f.Code == api.SandboxJobFailureVMLost
	setup := f.Phase == api.SandboxJobPhaseProvisioning || f.Phase == api.SandboxJobPhasePreparingSource
	transient := v.Problem != nil && (v.Problem.Status == 502 || v.Problem.Status == 503 || v.Problem.Status == 504) &&
		(f.Code == api.CodeCapacity || f.Code == api.CodeSandboxWorkspaceUnavailable)
	switch {
	case f.Code == api.CodeSandboxJobQueueTimeout:
		d.Category, d.Recommendation = "timeout", "Check the concurrency group and its queue timeout."
	case f.Code == api.SandboxJobFailureTimeBudget || f.Code == api.SandboxJobFailureSessionExpired:
		d.Category, d.Recommendation = "timeout", "Check the phase durations and adjust the command timeout or session lifetime."
	case f.Phase == api.SandboxJobPhaseSavingReport:
		d.Category, d.Recommendation = "artifact_capture", "Check the declared report paths and available snapshot storage."
	case lost || f.Code == api.CodeCapacity && f.Phase == api.SandboxJobPhaseProvisioning:
		d.Category, d.Recommendation = "infrastructure", "Check sandbox availability and the command receipt before retrying."
	case f.Code == api.CodeSandboxWorkspaceUnavailable:
		d.Category, d.Recommendation = "workspace", "Check the retained snapshot and workspace storage availability."
	case f.Phase == api.SandboxJobPhasePreparingSource:
		d.Category, d.Recommendation = "checkout", "Verify repository access and availability of the pinned revision."
	case f.Code == api.SandboxJobFailureCommandExit || f.Code == api.SandboxJobFailureCommandSignaled:
		d.Category, d.Recommendation = "command", "Review the failed step and its retained stderr."
		killed := v.Signal == 9 || v.ExitCode != nil && *v.ExitCode == 137
		if m := j.Progress.Memory; killed && m != nil && m.Final && m.Samples > 0 && v.RAMMB > 0 &&
			m.PeakPrivateMB*100 >= int64(v.RAMMB)*api.SandboxJobMemoryPressurePercent {
			d.Evidence.AllocatedMB, d.Evidence.PeakMB = v.RAMMB, m.PeakPrivateMB
			d.Category, d.Confidence, d.Recommendation = "memory_pressure", "medium", "Memory peaked near the allocation. Check peak usage and consider reducing parallelism or raising RAM."
		} else if !killed && missingDependency(j.Progress.Logs.Stderr) {
			d.Category, d.Confidence, d.Recommendation = "missing_dependency", "medium", "Check the dependency installation step, lockfile and command search path."
		}
	default:
		d.Category, d.Recommendation = "setup", "Check the job configuration and the failed phase before retrying."
	}
	// Only structured infrastructure failures can authorize a retry. An
	// inferred cause from logs or memory is never sufficient.
	d.RetryEligible = (lost || setup && transient) && j.canRepeatBeforeDispatch(v)
	return d
}

func (j SandboxJob) canRepeatBeforeDispatch(v api.SandboxJob) bool {
	if v.State != api.SandboxJobFailed || v.Outcome == nil || v.Outcome.CommandStatus != api.SandboxJobCommandNotStarted ||
		v.ExitCode != nil || v.Signal != 0 || j.Progress.Handle != "" || len(j.Progress.Steps) != 0 ||
		v.Quality != nil || v.OutputError != "" || v.Failure.Phase == api.SandboxJobPhaseSavingReport {
		return false
	}
	if b := j.Request.TemplateBuild; b != nil {
		if b.StartCmd != "" || b.ReadyCmd != "" {
			return false
		}
	} else if j.Request.Template != "" || j.Request.TemplateID != "" {
		return false
	}
	return j.Request.SnapshotID != "" || pipelineDigest(j.Request.Ref, 20) ||
		v.Checkout != nil && pipelineDigest(v.Checkout.CommitSHA, 20)
}

func missingDependency(stderr []byte) bool {
	tail := bytes.ToLower(stderr[max(0, len(stderr)-api.SandboxJobDiagnosticLogBytes):])
	for _, marker := range []string{"modulenotfounderror:", "cannot find module", "command not found", "no required module provides package"} {
		if bytes.Contains(tail, []byte(marker)) {
			return true
		}
	}
	return false
}
