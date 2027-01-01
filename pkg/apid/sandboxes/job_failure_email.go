package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// jobFailureEmailStore holds what each push branch and schedule last did
// (ADR-20261223224611 amendment 8).
type jobFailureEmailStore interface {
	RecordSandboxJobBranchHealth(context.Context) (int64, error)
	ClaimSandboxJobBranchNotice(context.Context) (agentstore.SandboxJobBranchNotice, error)
	SandboxJobBranchFailures(context.Context, agentstore.SandboxJobBranchNotice) ([]agentstore.SandboxJobBranchFailure, error)
	SaveSandboxJobBranchNotice(context.Context, agentstore.SandboxJobBranchNotice) error
	FinishSandboxJobBranchNotice(context.Context, agentstore.SandboxJobBranchNotice, string, time.Duration) error
}

var _ jobFailureEmailStore = (*agentstore.Store)(nil)

// JobFailureMail emails the people of the account that owns a saved job.
type JobFailureMail struct {
	// Enabled is read before every pass, so the switch works without a restart.
	Enabled func() bool
	// Send returns how many people got the email. key lets the mail service drop
	// a repeated one.
	Send func(ctx context.Context, accountID, key, subject, body string) (int, error)
	// JobURL is a job's page in the dashboard.
	JobURL func(id string) string
}

func (h *Handler) runJobFailureEmails(ctx context.Context) {
	ticker := time.NewTicker(api.SandboxJobFailureEmailCheckSeconds * time.Second)
	defer ticker.Stop()
	for {
		if err := h.ProcessJobFailureEmails(ctx); err != nil && ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, "sandbox job failure emails", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessJobFailureEmails records which branches started to fail or pass, and
// sends the emails that are due.
func (h *Handler) ProcessJobFailureEmails(ctx context.Context) error {
	store, ok := h.Jobs.(jobFailureEmailStore)
	if !ok || h.JobFailureMail == nil || !h.JobPullRequests || !h.JobFailureMail.Enabled() {
		return nil
	}
	if _, err := store.RecordSandboxJobBranchHealth(ctx); err != nil {
		return fmt.Errorf("record sandbox job branch health: %w", err)
	}
	for ctx.Err() == nil {
		notice, err := store.ClaimSandboxJobBranchNotice(ctx)
		if errors.Is(err, agentstore.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim sandbox job failure email: %w", err)
		}
		err = h.sendJobFailureEmail(ctx, store, notice)
		if err != nil && !errors.Is(err, agentstore.ErrSandboxJobPullRequestRunLost) {
			return err // The claim ends on its own, and the next pass tries again.
		}
	}
	return ctx.Err()
}

func (h *Handler) sendJobFailureEmail(ctx context.Context, store jobFailureEmailStore, n agentstore.SandboxJobBranchNotice) error {
	if n.Skip {
		return store.FinishSandboxJobBranchNotice(ctx, n, agentstore.SandboxJobBranchNoticeSkipped, 0)
	}
	if n.Attempts > api.SandboxJobFailureEmailAttemptsMax {
		return store.FinishSandboxJobBranchNotice(ctx, n, agentstore.SandboxJobBranchNoticeFailed, 0)
	}
	if n.Body == "" {
		var failures []agentstore.SandboxJobBranchFailure
		if n.State == agentstore.SandboxJobBranchFailing && n.HeadSHA != "" {
			var err error
			if failures, err = store.SandboxJobBranchFailures(ctx, n); err != nil {
				return fmt.Errorf("read failed sandbox job runs: %w", err)
			}
		}
		n.Subject, n.Body = jobFailureEmail(n, failures, h.JobFailureMail.JobURL)
		if err := store.SaveSandboxJobBranchNotice(ctx, n); err != nil {
			return err
		}
	}
	key := strings.Join([]string{"sandbox_job_branch", n.AccountID, n.Definition, fmt.Sprint(n.RepositoryID), n.Event, n.Branch, n.State, fmt.Sprint(n.ChangedAt.UnixMicro())}, " ")
	sent, err := h.JobFailureMail.Send(ctx, n.AccountID, key, n.Subject, n.Body)
	switch {
	case err != nil:
		if h.Log != nil {
			h.Log.WarnContext(ctx, "send sandbox job failure email", "account_id", n.AccountID, "definition", n.Definition, "attempt", n.Attempts, "err", err)
		}
		outcome := agentstore.SandboxJobBranchNoticePending
		if n.Attempts >= api.SandboxJobFailureEmailAttemptsMax {
			outcome = agentstore.SandboxJobBranchNoticeFailed
			if sent > 0 { // One address that never takes the email does not undo the others.
				outcome = agentstore.SandboxJobBranchNoticeSent
			}
		}
		return store.FinishSandboxJobBranchNotice(ctx, n, outcome, api.SandboxJobFailureEmailRetrySeconds*time.Second)
	case sent == 0:
		return store.FinishSandboxJobBranchNotice(ctx, n, agentstore.SandboxJobBranchNoticeSkipped, 0)
	}
	return store.FinishSandboxJobBranchNotice(ctx, n, agentstore.SandboxJobBranchNoticeSent, 0)
}

// jobFailureReasons explains why a run ended without the job's own verdict.
var jobFailureReasons = map[string]string{
	agentstore.SandboxJobPullRequestDefinitionSecrets: "the saved definition uses secrets that its trigger does not allow",
	api.CodeSandboxJobSecretUnavailable:               "a secret of the saved definition does not exist or was revoked",
	agentstore.SandboxJobPullRequestRunLimit:          "too many runs were waiting to start",
	agentstore.SandboxJobPullRequestGitHubUnavailable: "Gregale could not read the branch from GitHub",
	agentstore.SandboxJobPullRequestNoCapacity:        "Gregale had no capacity to start the job",
	agentstore.SandboxJobPullRequestBranchDeleted:     "the branch does not exist",
	agentstore.SandboxJobScheduleMissed:               "Gregale missed the scheduled time",
	"job_unavailable":                                 "Gregale lost the job's record",
	"account_inactive":                                "the account cannot start jobs at the moment",
	"definition_invalid":                              "the saved definition is no longer valid",
	"quality_gate":                                    "the results do not meet the definition's gates",
	"output":                                          "the job did not write a valid output file",
	api.CodeSandboxJobQueueTimeout:                    "the job waited too long for its concurrency group",
	api.SandboxJobFailureTimeBudget:                   "the job used all of its time",
	api.SandboxJobFailureSessionExpired:               "the job's sandbox reached the end of its lifetime",
	api.SandboxJobFailureCommandExit:                  "a command failed",
	api.SandboxJobFailureCommandSignaled:              "a command was stopped by a signal",
}

func jobFailureReason(reason string) string {
	if text, ok := jobFailureReasons[reason]; ok {
		return text
	}
	if api.ValidSandboxJobFieldName(reason) {
		return "reason " + reason
	}
	return "the job failed"
}

// jobFailureEmail writes the plain-text email. It never carries a job's output
// or logs, only where to read them.
func jobFailureEmail(n agentstore.SandboxJobBranchNotice, failures []agentstore.SandboxJobBranchFailure, jobURL func(string) string) (string, string) {
	what, facts := "pushes to "+n.Branch, "Repository:  "+n.Repository+"\nBranch:      "+n.Branch+"\n"
	if n.Event == agentstore.SandboxJobEventSchedule {
		what = "its schedule on " + n.Branch
	}
	if n.HeadSHA != "" {
		facts += "Commit:      " + n.HeadSHA + "\n"
	}
	if n.State == agentstore.SandboxJobBranchPassing {
		return fmt.Sprintf("Sandbox job %s passes again on %s", n.Definition, n.Branch),
			fmt.Sprintf("The saved sandbox job %s passes again for %s.\n\n%s", n.Definition, what, facts)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The saved sandbox job %s started to fail for %s.\n\n%s", n.Definition, what, facts)
	if n.HeadSHA == "" {
		fmt.Fprintf(&b, "\nThe last scheduled run did not start: %s.\n", jobFailureReason(n.ScheduleError))
	}
	for _, f := range failures {
		name := n.Definition
		if f.Matrix != "" {
			name += " (" + strings.ReplaceAll(f.Matrix, ",", ", ") + ")"
		}
		fmt.Fprintf(&b, "\n%s: %s.\n", name, jobFailureReason(f.Reason))
		switch {
		case f.JobID != "":
			fmt.Fprintf(&b, "  %s\n  gregale sandbox job logs %s\n", jobURL(f.JobID), f.JobID)
		case f.WorkflowRunID != "":
			fmt.Fprintf(&b, "  gregale workflow status %s\n", f.WorkflowRunID)
		}
	}
	fmt.Fprintf(&b, "\nYou get one email when it passes again, and nothing for the failures in between.\nTo stop these emails, set the job's trigger again with --no-failure-email.\n")
	return fmt.Sprintf("Sandbox job %s fails on %s", n.Definition, n.Branch), b.String()
}
