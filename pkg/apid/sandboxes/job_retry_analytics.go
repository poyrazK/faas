package sandboxes

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func failedExit(code *int, signal int) bool { return signal != 0 || code != nil && *code != 0 }

func recordedStep(run *agentstore.SandboxJobReliabilityRun, name string) *api.SandboxJobStepResult {
	for i := range run.Progress.Steps {
		if step := &run.Progress.Steps[i]; step.Name == name {
			return step
		}
	}
	return nil
}

// A legacy aggregate cannot establish the cost of an individual attempt.
// An interrupted dispatch cannot establish a recovery or a retry decision.
func attemptEvidenceProblem(step *api.SandboxJobStepResult) string {
	history := step.AttemptHistory
	if len(history) == 0 || len(history) != step.Attempts || len(history) > api.SandboxJobStepRetriesMax+1 {
		return "incomplete_history"
	}
	for i, a := range history {
		if a.Attempt != i+1 || a.StartedAt.IsZero() || a.FinishedAt == nil || a.FinishedAt.Before(a.StartedAt) ||
			a.DurationMS != a.FinishedAt.Sub(a.StartedAt).Milliseconds() {
			return "incomplete_history"
		}
		if a.ExitCode == nil && a.Signal == 0 {
			return "unconfirmed_exit"
		}
		failed := failedExit(a.ExitCode, a.Signal)
		if failed && a.State != api.SandboxJobFailed || !failed && a.State != api.SandboxJobSucceeded {
			return "incomplete_history"
		}
		if i+1 < len(history) {
			if !failed || a.Signal != 0 || a.RetryAt == nil || a.RetrySkippedAt != nil || a.RetryAt.Before(*a.FinishedAt) || history[i+1].StartedAt.Before(*a.RetryAt) {
				return "incomplete_history"
			}
		} else if a.State != step.State || !completedRetryDecision(a) {
			return "interrupted_retry"
		}
	}
	return ""
}

func completedRetryDecision(a api.SandboxJobStepAttempt) bool {
	if a.RetrySkippedAt == nil {
		return a.RetryAt == nil
	}
	return a.RetryAt != nil && !a.RetryAt.Before(*a.FinishedAt) && !a.RetrySkippedAt.Before(*a.RetryAt) &&
		a.State == api.SandboxJobFailed && a.Signal == 0 && retryBudgetReason(a.RetryReason)
}

type retryCost struct {
	computeMBMillis int64
	backoffMS       int64
	waitMS          int64
}

// The first attempt is never a retry. Charge only the retained suffix
// after the decision, separating scheduled backoff from actual wait.
func (c *retryCost) add(history []api.SandboxJobStepAttempt, firstRetry, ramMB int) {
	for i := firstRetry; i < len(history); i++ {
		prev, attempt := history[i-1], history[i]
		c.computeMBMillis += int64(ramMB) * attempt.DurationMS
		c.backoffMS += prev.RetryAt.Sub(*prev.FinishedAt).Milliseconds()
		c.waitMS += attempt.StartedAt.Sub(*prev.FinishedAt).Milliseconds()
	}
}

func summarizeStepRetries(row *api.SandboxJobStepReliability, runs []agentstore.SandboxJobReliabilityRun) {
	if row.RetriedJobs == 0 {
		return
	}
	rate := float64(row.Recoveries) / float64(row.RetriedJobs)
	row.RecoveryRate = &rate
	codes := make(map[int]*api.SandboxJobRetryExitCode)
	var cost retryCost
	var reached [api.SandboxJobStepRetriesMax + 1]int
	needed := 0
	for i := range runs {
		run := &runs[i]
		if run.State == api.SandboxJobCancelled {
			continue
		}
		step := recordedStep(run, row.Name)
		if step == nil || step.State == api.SandboxJobStepSkipped || step.Attempts < 2 {
			continue
		}
		if attemptEvidenceProblem(step) != "" {
			row.UnmeasuredRetries += step.Attempts - 1
			continue
		}
		history := step.AttemptHistory
		cost.add(history, 1, max(run.RAMMB, 0))
		if run.RAMMB <= 0 {
			row.UnmeasuredRetries += step.Attempts - 1
		}
		recovered := step.State == api.SandboxJobSucceeded
		if recovered {
			needed = max(needed, step.Attempts-1)
		}
		seen := make(map[int]bool)
		for j := 1; j < len(history); j++ {
			reached[j]++
			if history[j].State == api.SandboxJobFailed {
				row.IneffectiveRetries++
			}
			code := *history[j-1].ExitCode
			group := codes[code]
			if group == nil {
				group = &api.SandboxJobRetryExitCode{ExitCode: code}
				codes[code] = group
			}
			group.Retries++
			if !seen[code] {
				seen[code] = true
				group.RetriedJobs++
				if recovered {
					group.Recoveries++
				}
			}
		}
	}
	row.RetryComputeMBSeconds = float64(cost.computeMBMillis) / 1000
	row.RetryBackoffMS = cost.backoffMS
	row.RetryWaitMS = cost.waitMS
	// Only suggest removing a retry after enough jobs actually used it,
	// with no observed recovery requiring that attempt or a later one.
	if row.UnmeasuredRetries == 0 && needed < api.SandboxJobStepRetriesMax && reached[needed+1] >= api.SandboxJobRecommendationMinRuns {
		row.RecommendedRetries = &needed
	}
	for _, group := range codes {
		group.RecoveryRate = float64(group.Recoveries) / float64(group.RetriedJobs)
		if row.UnmeasuredRetries == 0 && group.RetriedJobs >= api.SandboxJobRecommendationMinRuns && group.Recoveries == 0 {
			group.Recommendation = "review_exclusion"
		}
		row.RetryExitCodes = append(row.RetryExitCodes, *group)
	}
	slices.SortFunc(row.RetryExitCodes, func(a, b api.SandboxJobRetryExitCode) int { return a.ExitCode - b.ExitCode })
}
