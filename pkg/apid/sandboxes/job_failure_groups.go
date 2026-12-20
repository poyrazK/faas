package sandboxes

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type failureGroup struct {
	api.SandboxJobFailureGroup
	first, last     int
	mixed           bool
	computeMBMillis int64
}

// Scan newest first. A later pass is evidence of intermittent behavior only
// for the same step or test. Missing observations never manufacture a pass.
type failureIndex struct {
	groups       map[api.SandboxJobFailureSignature]*failureGroup
	passedSteps  map[string]bool
	passedTests  map[ci.JUnitCaseID]bool
	completedJob bool
	position     int
	job          api.SandboxJobFailureJob
}

func jobFailureGroups(spec api.CreateSandboxJobRequest, runs []agentstore.SandboxJobReliabilityRun) ([]api.SandboxJobFailureGroup, int) {
	return indexJobFailures(spec, runs).ranked()
}

// Compare the full set of retained signatures before applying display limits.
func indexJobFailures(spec api.CreateSandboxJobRequest, runs []agentstore.SandboxJobReliabilityRun) *failureIndex {
	index := failureIndex{groups: make(map[api.SandboxJobFailureSignature]*failureGroup),
		passedSteps: make(map[string]bool), passedTests: make(map[ci.JUnitCaseID]bool)}
	for i := range runs {
		run := &runs[i]
		if run.State != api.SandboxJobFailed && run.State != api.SandboxJobSucceeded {
			continue
		}
		index.position++
		index.job = api.SandboxJobFailureJob{JobID: run.ID, JobPath: "/v1/sandbox-jobs/" + url.PathEscape(run.ID)}
		for _, policy := range spec.Steps {
			if step := recordedStep(run, policy.Name); step != nil {
				index.recordStep(step, run.RAMMB)
			}
		}
		index.recordJob(run, len(spec.Steps) == 0)
		if spec.JUnitFile != "" {
			index.recordTests(run)
		}
	}
	return &index
}

// Encoding the fields separately preserves boundaries in untrusted names.
// The digest is independent of order, job IDs, timings and counts.
func failureFingerprint(key api.SandboxJobFailureSignature) string {
	data, _ := json.Marshal(key) // Only string and integer fields.
	sum := sha256.Sum256(data)
	return "v1:" + hex.EncodeToString(sum[:])
}

func (idx *failureIndex) record(key api.SandboxJobFailureSignature, terminal, recovered, laterPass bool) *failureGroup {
	g := idx.groups[key]
	if g == nil {
		g = &failureGroup{first: idx.position}
		g.SandboxJobFailureSignature = key
		g.Fingerprint = failureFingerprint(key)
		idx.groups[key] = g
	}
	if g.last != idx.position {
		g.last = idx.position
		link := idx.job
		link.RetryRecovered = recovered
		g.Jobs = append(g.Jobs, link)
		g.AffectedJobs++
		if recovered {
			g.RetryRecoveries++
		}
		g.mixed = g.mixed || recovered || laterPass
	}
	// Only the final failing attempt can extend the current streak, even
	// if a different exit triggered an earlier retry in this job.
	if terminal && g.ConsecutiveFailures+1 == idx.position {
		g.ConsecutiveFailures++
	}
	return g
}

func (idx *failureIndex) command(name string, exit *int, signal int, terminal, recovered bool, ramMB int, durationMS int64) {
	key := api.SandboxJobFailureSignature{Category: api.SandboxJobOutcomeCommand, Phase: api.SandboxJobPhaseCommand,
		Code: api.SandboxJobFailureCommandExit, Step: name, Signal: signal}
	if exit != nil {
		key.ExitCode = *exit
	}
	if signal != 0 {
		key.Code = api.SandboxJobFailureCommandSignaled
	}
	g := idx.record(key, terminal, recovered, idx.passedSteps[name])
	g.FailedAttempts++
	if ramMB <= 0 || durationMS < 0 {
		g.UnmeasuredAttempts++
	} else {
		g.computeMBMillis += int64(ramMB) * durationMS
	}
}

func (idx *failureIndex) recordStep(step *api.SandboxJobStepResult, ramMB int) {
	if step.Attempts == 0 || step.State == api.SandboxJobStepSkipped {
		return
	}
	recovered := step.State == api.SandboxJobSucceeded
	if len(step.AttemptHistory) == 0 {
		// A legacy step reveals only the final exit. A combined duration
		// includes backoff and cannot be attributed to that exit.
		if recovered && step.ExitCode != nil && *step.ExitCode == 0 && step.Signal == 0 {
			idx.passedSteps[step.Name] = true
		}
		if step.State == api.SandboxJobFailed && failedExit(step.ExitCode, step.Signal) {
			ms := int64(-1)
			if step.Attempts == 1 && step.StartedAt != nil && step.FinishedAt != nil && !step.FinishedAt.Before(*step.StartedAt) {
				ms = step.FinishedAt.Sub(*step.StartedAt).Milliseconds()
			}
			idx.command(step.Name, step.ExitCode, step.Signal, true, false, ramMB, ms)
		}
		return
	}
	if attemptEvidenceProblem(step) != "" {
		return
	}
	for _, a := range step.AttemptHistory {
		if a.State == api.SandboxJobFailed {
			idx.command(step.Name, a.ExitCode, a.Signal, a.Attempt == step.Attempts, recovered, ramMB, a.DurationMS)
		}
	}
	if recovered {
		idx.passedSteps[step.Name] = true
	}
}

func (idx *failureIndex) recordJob(run *agentstore.SandboxJobReliabilityRun, singleCommand bool) {
	p := &run.Progress
	if run.State == api.SandboxJobSucceeded {
		idx.completedJob = true
		if singleCommand && p.ExitCode != nil && *p.ExitCode == 0 && p.Signal == 0 {
			idx.passedSteps[""] = true
		}
		return
	}
	if singleCommand && failedExit(p.ExitCode, p.Signal) {
		ms := int64(-1)
		if len(p.FailedAttemptMS) == 1 {
			ms = p.FailedAttemptMS[0]
		} else if len(p.FailedAttemptMS) == 0 {
			for _, phase := range p.Timeline {
				if phase.Name == api.SandboxJobPhaseCommand && phase.FinishedAt != nil && !phase.FinishedAt.Before(phase.StartedAt) {
					ms = phase.FinishedAt.Sub(phase.StartedAt).Milliseconds()
					break
				}
			}
		}
		idx.command("", p.ExitCode, p.Signal, true, false, run.RAMMB, ms)
	}
	f := p.Failure
	// A terminal command exit is already represented by its attempt.
	if f == nil || f.Code == "" || f.Code == api.SandboxJobFailureCommandExit || f.Code == api.SandboxJobFailureCommandSignaled {
		return
	}
	category := api.SandboxJobOutcomeUnknown
	if p.Outcome != nil && p.Outcome.Category != "" {
		category = p.Outcome.Category
	}
	key := api.SandboxJobFailureSignature{Category: category, Phase: f.Phase, Code: f.Code}
	laterPass := idx.completedJob
	// A VM can be lost during an attempt or between commands. Only attach
	// the last step when its recorded dispatch ended without an exit.
	if f.Phase == api.SandboxJobPhaseCommand && len(p.Steps) > 0 {
		last := &p.Steps[len(p.Steps)-1]
		if last.State == api.SandboxJobFailed && len(last.AttemptHistory) > 0 {
			a := last.AttemptHistory[len(last.AttemptHistory)-1]
			if a.Attempt == last.Attempts && a.State == api.SandboxJobFailed && a.ExitCode == nil && a.Signal == 0 && a.RetryAt == nil {
				key.Step = last.Name
				laterPass = idx.passedSteps[last.Name]
			}
		}
	}
	idx.record(key, true, false, laterPass)
}

func (idx *failureIndex) recordTests(run *agentstore.SandboxJobReliabilityRun) {
	if run.State != api.SandboxJobSucceeded && (run.Progress.Outcome == nil || run.Progress.Outcome.Category != api.SandboxJobOutcomeCommand) {
		return
	}
	for id, result := range retainedTestOutcomes(run) {
		switch result {
		case ci.JUnitPassed:
			idx.passedTests[id] = true
		case ci.JUnitFailed, ci.JUnitErrored, unknownTestFailure:
			key := api.SandboxJobFailureSignature{Category: "junit", Suite: id.Suite, Class: id.Class, TestName: id.Name}
			idx.record(key, true, false, idx.passedTests[id])
		}
	}
}

func (idx *failureIndex) ranked() ([]api.SandboxJobFailureGroup, int) {
	groups := make([]*failureGroup, 0, len(idx.groups))
	for _, g := range idx.groups {
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b *failureGroup) int {
		return cmp.Or(cmp.Compare(b.AffectedJobs, a.AffectedJobs), cmp.Compare(b.ConsecutiveFailures, a.ConsecutiveFailures),
			cmp.Compare(a.first, b.first), cmp.Compare(a.Fingerprint, b.Fingerprint))
	})
	n := min(len(groups), api.SandboxJobFailureGroupsMax)
	out := make([]api.SandboxJobFailureGroup, 0, n)
	for _, g := range groups[:n] {
		switch {
		case g.AffectedJobs == 1:
			g.Status = "isolated"
		case g.ConsecutiveFailures < 2 && g.mixed:
			g.Status = "intermittent"
		default:
			g.Status = "recurring"
		}
		if g.FailedAttempts > g.UnmeasuredAttempts {
			seconds := float64(g.computeMBMillis) / 1000
			g.FailedComputeMBSeconds = &seconds
		}
		out = append(out, g.SandboxJobFailureGroup)
	}
	return out, len(groups) - n
}
