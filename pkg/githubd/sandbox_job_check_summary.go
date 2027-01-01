package githubd

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	checkQueued     = "queued"
	checkInProgress = "in_progress"
	checkCompleted  = "completed"
)

// sandboxJobCheckPayload renders a run for GitHub, or reports false for a run
// that gets no Check. Checks on public repositories are public: the text never
// holds log output, output values, test names or error messages.
func sandboxJobCheckPayload(check agentstore.SandboxJobPullRequestCheck, job *agentstore.SandboxJob, pipeline *agentstore.SandboxPipelineProgress) (checkRunRequest, bool) {
	out := checkRunRequest{Name: "Gregale / " + check.Definition, Status: checkQueued}
	var scope []string
	if check.Event == agentstore.SandboxJobEventPush || check.Event == agentstore.SandboxJobEventSchedule {
		// A pull request's head can be the same commit.
		scope = append(scope, check.Event)
	}
	if check.Matrix != "" {
		scope = append(scope, strings.ReplaceAll(check.Matrix, ",", ", "))
	}
	if check.Workflow != "" {
		scope = append(scope, "pipeline "+check.Workflow)
	}
	if len(scope) > 0 {
		out.Name += " (" + strings.Join(scope, ", ") + ")"
	}
	title, text := "Queued", "The job is waiting to start."
	switch check.State {
	case agentstore.SandboxJobPullRequestDone:
		// A failed attempt may have created the Check, so it has to end.
		if check.ID == 0 && check.Attempts == 0 && neverApplied(check.Reason) {
			return out, false
		}
		out.Status, out.Conclusion = checkCompleted, check.Result
		title, text = sandboxJobCheckVerdict(check, job)
		if check.Workflow != "" {
			title, text = sandboxPipelineCheckVerdict(check, pipeline, title, text)
		}
	case agentstore.SandboxJobPullRequestRunning:
		if job != nil && job.State != api.SandboxJobQueued {
			out.Status, title, text = checkInProgress, "Running", "The job is running."
		}
		if check.Workflow != "" {
			out.Status, title, text = checkInProgress, "Running", "The pipeline is running."
		}
	}
	var b strings.Builder
	b.WriteString(text + "\n\n")
	fmt.Fprintf(&b, "- Definition: `%s`", check.Definition)
	if check.Revision > 0 {
		fmt.Fprintf(&b, ", revision %d", check.Revision)
	}
	b.WriteString("\n")
	if check.JobID != "" {
		fmt.Fprintf(&b, "- Job: `%s`\n", check.JobID)
	}
	if job != nil {
		if c := job.Progress.Checkout; c != nil && check.Event == agentstore.SandboxJobEventPullRequest && c.CommitSHA != "" && c.CommitSHA != check.HeadSHA {
			fmt.Fprintf(&b, "- Tested as merged into the base branch: %s\n", c.CommitSHA)
		}
		writeSandboxJobCheckResults(&b, job)
		out.DetailsURL = DashboardSandboxJobURL(check.JobID)
		fmt.Fprintf(&b, "\n[Read the logs on Gregale](%s), or with the CLI:\n\n```\ngregale sandbox job logs %s\n```\n", out.DetailsURL, check.JobID)
	}
	if check.WorkflowRunID != "" {
		fmt.Fprintf(&b, "- Workflow run: `%s`\n", check.WorkflowRunID)
	}
	if pipeline != nil {
		out.DetailsURL = DashboardSandboxJobURL(writeSandboxPipelineStages(&b, pipeline))
	}
	out.Output = &checkRunOutput{Title: title, Summary: b.String()}
	return out, true
}

// DashboardSandboxJobURL is the dashboard page with a job's steps and logs. Only
// the account that owns the job can read it.
func DashboardSandboxJobURL(id string) string {
	if id == "" {
		return ""
	}
	return "https://" + PlatformDomain() + "/dashboard/sandbox-jobs/" + url.PathEscape(id)
}

// neverApplied reports a run its trigger turned out not to cover: the pull
// request became a draft or changed its base branch before a job started.
func neverApplied(reason string) bool {
	return reason == agentstore.SandboxJobPullRequestDraft || reason == agentstore.SandboxJobPullRequestBaseBranch ||
		reason == agentstore.SandboxJobPullRequestTriggerRemoved
}

var sandboxJobCheckReasons = map[string][2]string{
	agentstore.SandboxJobPullRequestSuperseded:        {"Replaced by a newer commit", "A newer commit replaced this run."},
	agentstore.SandboxJobPullRequestClosed:            {"Pull request closed", "The pull request was closed before the job finished."},
	agentstore.SandboxJobPullRequestDraft:             {"Pull request is a draft", "The pull request became a draft before the job started."},
	agentstore.SandboxJobPullRequestBaseBranch:        {"Base branch changed", "The trigger does not cover the pull request's new base branch."},
	agentstore.SandboxJobPullRequestTriggerRemoved:    {"Trigger removed", "The trigger was removed before the job started."},
	agentstore.SandboxJobPullRequestDisabled:          {"GitHub jobs are off", "Gregale turned off jobs on GitHub events before this one started."},
	agentstore.SandboxJobPullRequestFork:              {"Forks do not run", "The pull request comes from a fork. Gregale does not run a fork's code in your account. To test it, push its commits to a branch of this repository and open a pull request from there."},
	agentstore.SandboxJobPullRequestDefinitionSecrets: {"The definition uses secrets", "The saved definition, or a stage of its pipeline, uses secrets that the trigger does not allow. Pull requests never get secrets. Remove them, or use a trigger that runs only on pushes and a schedule."},
	api.CodeSandboxJobSecretUnavailable:               {"A secret is missing", "A secret of the saved definition does not exist or was revoked. Set it again, then re-run this Check."},
	agentstore.SandboxJobPullRequestRunLimit:          {"Too many waiting runs", "The account reached its limit for GitHub runs that wait to start. Re-run this Check when earlier runs have finished."},
	agentstore.SandboxJobPullRequestGitHubUnavailable: {"Could not read GitHub", "Gregale could not read the commit's state from GitHub, so the job did not start. The commit was not tested. Re-run this Check to try again."},
	agentstore.SandboxJobPullRequestNoCapacity:        {"No capacity", "Gregale had no capacity to start the job. This is a problem at Gregale, not in the commit. Re-run this Check to try again."},
	agentstore.SandboxJobPullRequestMergeConflict:     {"Merge conflict", "The job tests the pull request as merged into its base branch, and the two conflict. Resolve the conflict and push."},
	agentstore.SandboxJobPullRequestMergeUnknown:      {"No merge result", "The job tests the pull request as merged into its base branch, and GitHub gave no merge result. Re-run this Check to try again."},
	agentstore.SandboxJobPullRequestBranchDeleted:     {"Branch deleted", "The branch was deleted before the job started."},
	"job_unavailable":                                 {"The job is gone", "Gregale lost the job's record. This is a problem at Gregale, not in the commit. Re-run this Check to try again."},
	"job_cancelled":                                   {"Cancelled", "The job was cancelled."},
	"account_inactive":                                {"The account cannot run jobs", "The Gregale account cannot start jobs at the moment. Check its status in the dashboard."},
	"definition_invalid":                              {"The definition is not valid", "The saved definition is no longer valid. Save a new revision."},
	"sandbox_quality_unavailable":                     {"No quality result", "The job finished without the quality result its definition requires."},
	api.CodeSandboxJobQueueTimeout:                    {"Timed out in the queue", "The job waited too long for its concurrency group."},
	api.SandboxJobFailureTimeBudget:                   {"Timed out", "The job used all of its time."},
	api.SandboxJobFailureSessionExpired:               {"Timed out", "The job's sandbox reached the end of its lifetime."},
	api.SandboxJobFailureCommandExit:                  {"Failed", "A command failed."},
	api.SandboxJobFailureCommandSignaled:              {"Failed", "A command was stopped by a signal."},
	"quality_gate":                                    {"A quality gate failed", "The commands passed, but the results do not meet the definition's gates."},
	"output":                                          {"No valid output", "The job did not write a valid output file."},
}

func sandboxJobCheckVerdict(check agentstore.SandboxJobPullRequestCheck, job *agentstore.SandboxJob) (string, string) {
	if check.Reason == agentstore.SandboxJobPullRequestPathsUnchanged {
		return "Nothing to test", "The commit changes no file that the job is set to test, so it did not run. Re-run this Check to run it anyway."
	}
	if check.Result == agentstore.SandboxJobPullRequestSuccess {
		return "Passed", "The job passed."
	}
	known, ok := sandboxJobCheckReasons[check.Reason]
	if !ok {
		known = [2]string{"Failed", "The job failed."}
		if check.JobID == "" {
			known = [2]string{"Did not start", "The job did not start."}
		}
		if api.ValidSandboxJobFieldName(check.Reason) {
			known[1] += " Reason: `" + check.Reason + "`."
		}
	}
	title, text := known[0], known[1]
	if job == nil || check.Result != agentstore.SandboxJobPullRequestFailure {
		return title, text
	}
	if d := job.View().Diagnostic; d != nil && (d.Category == "infrastructure" || d.Category == "workspace") {
		return "Failed because of Gregale", text + " This is a problem at Gregale, not in the commit. Re-run this Check to try again."
	}
	for _, step := range job.StepResults() {
		if step.State == api.SandboxJobFailed {
			return "Step " + step.Name + " failed", text
		}
	}
	return title, text
}

func writeSandboxJobCheckResults(b *strings.Builder, job *agentstore.SandboxJob) {
	view := job.View()
	if len(view.Steps) > 0 {
		b.WriteString("\n| Step | Result | Exit code | Duration |\n|---|---|---|---|\n")
		for _, step := range view.Steps {
			duration := "–"
			if step.FinishedAt != nil {
				duration = (time.Duration(step.DurationMS) * time.Millisecond).Round(100 * time.Millisecond).String()
			}
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n", step.Name, step.State, exitText(step.ExitCode, step.Signal), duration)
		}
	} else if view.Done() && (view.ExitCode != nil || view.Signal != 0) {
		fmt.Fprintf(b, "- Exit code: %s\n", exitText(view.ExitCode, view.Signal))
	}
	writeSandboxJobCheckTests(b, job)
	if q := view.Quality; q != nil {
		checked := q.Checked
		if q.TestGate != nil && q.TestGate.Outcome != "not_evaluated" {
			checked-- // The gate counts as one check and has its own line.
		}
		if checked > 0 {
			fmt.Fprintf(b, "\nOutput checks: %d of %d passed.\n", checked-len(q.Failures), checked)
		}
	}
}

func exitText(code *int, signal int) string {
	switch {
	case signal != 0:
		return fmt.Sprintf("signal %d", signal)
	case code != nil:
		return fmt.Sprint(*code)
	}
	return "–"
}

func writeSandboxJobCheckTests(b *strings.Builder, job *agentstore.SandboxJob) {
	report := job.Progress.JUnit
	if report == nil {
		return
	}
	if t := report.Totals; t != nil {
		fmt.Fprintf(b, "\nTests: %d run, %d failed, %d errors, %d skipped.\n", t.Executed, t.Failures, t.Errors, t.Skipped)
	} else if api.ValidSandboxJobFieldName(report.Status) {
		fmt.Fprintf(b, "\nTest report: %s.\n", report.Status)
	}
	if q := job.Progress.Quality; q != nil && q.TestGate != nil {
		fmt.Fprintf(b, "\nTest gate: %s", strings.ReplaceAll(q.TestGate.Outcome, "_", " "))
		if n := len(q.TestGate.Quarantined); n > 0 {
			fmt.Fprintf(b, ", with %d quarantined tests left out", n)
		}
		b.WriteString(".\n")
	}
}
