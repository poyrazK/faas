package sandboxes

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// jobScheduleStore holds the slots of scheduled jobs (ADR-20261223224611
// amendment 3).
type jobScheduleStore interface {
	ClaimSandboxJobSchedule(context.Context) (agentstore.SandboxJobDueSchedule, error)
	StartSandboxJobSchedule(context.Context, agentstore.SandboxJobDueSchedule, string, time.Time) error
	SkipSandboxJobSchedule(context.Context, agentstore.SandboxJobDueSchedule, time.Time, string) error
	DelaySandboxJobSchedule(context.Context, agentstore.SandboxJobDueSchedule, time.Duration, string) error
}

var _ jobScheduleStore = (*agentstore.Store)(nil)

// ProcessJobSchedule records the run of one due slot, for the commit that is
// at the head of the schedule's branch now. The run then goes through the same
// worker as a push. While the feature is switched off no slot is claimed, and
// those that passed count as missed.
func (h *Handler) ProcessJobSchedule(ctx context.Context) error {
	store, ok := h.Jobs.(jobScheduleStore)
	if !ok || !h.JobPullRequests || h.PipelineHead == nil || h.JobAccount == nil {
		return agentstore.ErrNotFound
	}
	due, err := store.ClaimSandboxJobSchedule(ctx)
	if err != nil {
		return err
	}
	schedule, err := due.Schedule.After(h.now())
	if err != nil {
		return err
	}
	next := *schedule.NextRunAt
	if due.Late > api.SandboxJobScheduleLateSeconds*time.Second {
		reason := due.Schedule.LastError
		if reason == "" {
			reason = agentstore.SandboxJobScheduleMissed
		}
		return store.SkipSandboxJobSchedule(ctx, due, next, reason)
	}
	acct, err := h.JobAccount(ctx, due.AccountID)
	if err != nil {
		return err
	}
	if !acct.MayDeploy() || api.SandboxJobTriggersMax[acct.Plan.PlanIndex()] == 0 || h.JobSchedulesAllowed != nil && !h.JobSchedulesAllowed(acct) {
		return store.SkipSandboxJobSchedule(ctx, due, next, "account_inactive")
	}
	retry := func(reason string) error {
		return store.DelaySandboxJobSchedule(ctx, due, api.SandboxJobScheduleRetrySeconds*time.Second, reason)
	}
	repo := pipelineRepo(due.AccountID, api.SandboxCheckoutRequest{Repository: due.Repository, InstallationID: due.InstallationID})
	head, found, err := h.PipelineHead(ctx, repo, due.Schedule.Branch)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return retry(agentstore.SandboxJobPullRequestGitHubUnavailable)
	case !found || !canonicalSandboxSHA(head):
		return store.SkipSandboxJobSchedule(ctx, due, next, agentstore.SandboxJobPullRequestBranchDeleted)
	}
	err = store.StartSandboxJobSchedule(ctx, due, head, next)
	var limit *agentstore.LimitError
	if errors.As(err, &limit) {
		return retry(limit.Limit)
	}
	return err
}
