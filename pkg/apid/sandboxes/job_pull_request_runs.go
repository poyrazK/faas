package sandboxes

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// pullRequestRunStore is the durable side of jobs on pull requests
// (ADR-20261223224611 §3 and §5).
type pullRequestRunStore interface {
	SandboxJobTriggerSource(context.Context, string, string) (api.SandboxJobTrigger, int64, error)
	SandboxJobDefinition(context.Context, string, string, int) (api.SandboxJobDefinition, error)
	RecordSandboxJobPullRequest(context.Context, string, agentstore.SandboxJobPullRequestEvent) error
	RerunSandboxJobPullRequest(context.Context, string, agentstore.SandboxJobPullRequestRerun) (int, error)
	ClaimSandboxJobPullRequestRun(context.Context) (agentstore.SandboxJobPullRequestRun, error)
	DelaySandboxJobPullRequestRun(context.Context, agentstore.SandboxJobPullRequestRun, time.Duration, string) error
	StartSandboxJobPullRequestRun(context.Context, agentstore.SandboxJobPullRequestRun, agentstore.SandboxJob) error
	StopSandboxJobPullRequestRun(context.Context, agentstore.SandboxJobPullRequestRun, string) error
	ReplaceSandboxJobPullRequestRuns(context.Context, agentstore.SandboxJobPullRequestRun) (int, error)
	SandboxJobPushBaseline(context.Context, agentstore.SandboxJobPullRequestRun, int) (string, error)
	RetrySandboxJobPullRequestRun(context.Context, agentstore.SandboxJobPullRequestRun, time.Duration) error
	FinishSandboxJobPullRequestRun(context.Context, agentstore.SandboxJobPullRequestRun, string, string) error
}

var _ pullRequestRunStore = (*agentstore.Store)(nil)

const (
	pullRequestPollDelay = 2 * time.Second
	// GitHub can answer with the previous head for a moment after a push.
	pullRequestHeadGrace      = time.Minute
	pullRequestHeadGraceDelay = 10 * time.Second
	pullRequestRecheckDelay   = 30 * time.Second
)

// RecordPullRequest queues runs for a verified pull request event. The caller
// has checked the account's sandbox jobs capability.
func (h *Handler) RecordPullRequest(ctx context.Context, acct state.Account, event api.GitHubPullRequestEvent) error {
	store, ok := h.Jobs.(pullRequestRunStore)
	// An event from an older githubd has no repository ID to match on.
	if !ok || !h.JobPullRequests || event.Repository.ID <= 0 {
		return nil
	}
	pr := event.PullRequest
	return store.RecordSandboxJobPullRequest(ctx, acct.ID, agentstore.SandboxJobPullRequestEvent{
		Repository: event.Repository.FullName, RepositoryID: event.Repository.ID, InstallationID: event.InstallationID,
		Number: int64(pr.Number), HeadSHA: pr.Head.SHA, BaseBranch: pr.Base.Ref, Fork: pr.Fork,
		Start: event.Action != "closed" && pr.State == "open" && !pr.Draft,
	})
}

// RerunPullRequest starts a commit's ended runs over for GitHub's Re-run
// button. The worker still reads the pull request first, so an old commit, a
// closed pull request or a fork gets a new Check that says why it did not run.
func (h *Handler) RerunPullRequest(ctx context.Context, acct state.Account, event api.GitHubCheckRerunEvent) error {
	store, ok := h.Jobs.(pullRequestRunStore)
	if !ok || !h.JobPullRequests {
		return nil
	}
	runs, err := store.RerunSandboxJobPullRequest(ctx, acct.ID, agentstore.SandboxJobPullRequestRerun{
		Repository: event.Repository.FullName, RepositoryID: event.Repository.ID, InstallationID: event.InstallationID,
		HeadSHA: event.HeadSHA, RunID: event.RunID, CheckNumber: event.CheckNumber,
	})
	if err == nil && h.Log != nil {
		h.Log.InfoContext(ctx, "sandbox job pull request re-run", "account_id", acct.ID, "run_id", event.RunID, "runs", runs)
	}
	return err
}

// RecordPush queues runs for a verified push to a branch.
func (h *Handler) RecordPush(ctx context.Context, acct state.Account, event api.GitHubPushEvent) error {
	store, ok := h.Jobs.(pullRequestRunStore)
	if !ok || !h.JobPullRequests {
		return nil
	}
	return store.RecordSandboxJobPullRequest(ctx, acct.ID, agentstore.SandboxJobPullRequestEvent{
		Repository: event.Repository.FullName, RepositoryID: event.Repository.ID, InstallationID: event.InstallationID,
		HeadSHA: event.HeadSHA, PushBranch: event.Branch, Start: true,
	})
}

func (h *Handler) runPullRequestJobs(ctx context.Context, what string, process func(context.Context) error) {
	ticker := time.NewTicker(jobStepDelay)
	defer ticker.Stop()
	for ctx.Err() == nil {
		step, stop := context.WithTimeout(ctx, (api.SandboxJobPullRequestClaimSeconds-5)*time.Second)
		err := process(step)
		stop()
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrSandboxJobPullRequestRunLost) && ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, what, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessPullRequestRun moves one due run forward: it admits, stops, retries or
// settles the run's job. It keeps settling started jobs while the feature is
// switched off.
func (h *Handler) ProcessPullRequestRun(ctx context.Context) error {
	store, ok := h.Jobs.(pullRequestRunStore)
	if !ok || h.JobPullRequest == nil {
		return agentstore.ErrNotFound
	}
	run, err := store.ClaimSandboxJobPullRequestRun(ctx)
	if err != nil {
		return err
	}
	if run.Workflow != "" {
		return h.processPullRequestPipeline(ctx, store, run)
	}
	// The key finds a job whose admission committed before the run recorded it.
	job, err := h.Jobs.SandboxJobByKey(ctx, run.AccountID, run.Key())
	switch {
	case err == nil && run.State == agentstore.SandboxJobPullRequestWaiting:
		return store.StartSandboxJobPullRequestRun(ctx, run, job)
	case err == nil && job.View().Done():
		return settlePullRequestRun(ctx, store, run, job)
	case err == nil:
		return h.watchPullRequestRun(ctx, store, run, func() error {
			if job.CancelRequested {
				return nil
			}
			_, err := h.Jobs.CancelSandboxJob(ctx, run.AccountID, job.ID)
			return err
		})
	case !errors.Is(err, agentstore.ErrNotFound):
		return err
	case run.StopReason != "":
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestCancelled, run.StopReason)
	case run.State == agentstore.SandboxJobPullRequestRunning:
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestFailure, "job_unavailable")
	}
	return h.admitPullRequestRun(ctx, store, run)
}

func settlePullRequestRun(ctx context.Context, store pullRequestRunStore, run agentstore.SandboxJobPullRequestRun, job agentstore.SandboxJob) error {
	if run.StopReason != "" {
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestCancelled, run.StopReason)
	}
	view := job.View()
	if d := view.Diagnostic; d != nil && d.RetryEligible && run.InfrastructureRetry < api.SandboxJobPullRequestInfrastructureRetries {
		return store.RetrySandboxJobPullRequestRun(ctx, run, api.SandboxPipelineRetryBaseSeconds*time.Second)
	}
	result, reason := pullRequestVerdict(job)
	return store.FinishSandboxJobPullRequestRun(ctx, run, result, reason)
}

// pullRequestVerdict applies a pipeline stage's success rule, gates included.
func pullRequestVerdict(job agentstore.SandboxJob) (string, string) {
	result := workflowJobResult(job)
	reason := result.ErrorCode
	switch {
	case result.Success():
		return agentstore.SandboxJobPullRequestSuccess, ""
	case result.State == api.SandboxJobCancelled:
		return agentstore.SandboxJobPullRequestCancelled, "job_cancelled"
	case reason == "" && result.Diagnostic != nil:
		reason = result.Diagnostic.Category
	}
	return pullRequestFailure(reason), reason
}

// pullRequestFailure is the Check result of a failure reason.
func pullRequestFailure(reason string) string {
	switch reason {
	case api.CodeSandboxJobQueueTimeout, api.SandboxJobFailureTimeBudget, api.SandboxJobFailureSessionExpired:
		return agentstore.SandboxJobPullRequestTimedOut
	}
	return agentstore.SandboxJobPullRequestFailure
}

// watchPullRequestRun follows a running job or pipeline, which cancel stops.
func (h *Handler) watchPullRequestRun(ctx context.Context, store pullRequestRunStore, run agentstore.SandboxJobPullRequestRun, cancel func() error) error {
	if run.StopReason != "" {
		if err := cancel(); err != nil {
			return err
		}
		return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestPollDelay, "")
	}
	if !run.Recheck || run.Branch != "" { // A newer push lets this one finish.
		run.Recheck = false
		return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestPollDelay, "")
	}
	pr, err := h.JobPullRequest(ctx, run.AccountID, run.InstallationID, run.Repository, run.Number)
	if err != nil {
		// Keep Recheck set. An unreadable pull request never stops a job.
		return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestRecheckDelay, "")
	}
	run.Recheck = false
	switch {
	case pr.State != "open":
		return store.StopSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestClosed)
	case pr.HeadSHA != run.HeadSHA:
		return store.StopSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestSuperseded)
	}
	return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestPollDelay, "")
}

func (h *Handler) admitPullRequestRun(ctx context.Context, store pullRequestRunStore, run agentstore.SandboxJobPullRequestRun) error {
	finish := func(result, reason string) error {
		return store.FinishSandboxJobPullRequestRun(ctx, run, result, reason)
	}
	if !h.JobPullRequests {
		return finish(agentstore.SandboxJobPullRequestCancelled, agentstore.SandboxJobPullRequestDisabled)
	}
	if run.Age > api.SandboxJobPullRequestWaitSeconds*time.Second {
		reason := run.Reason
		if reason == "" {
			reason = agentstore.SandboxJobPullRequestNoCapacity
		}
		return finish(agentstore.SandboxJobPullRequestFailure, reason)
	}
	trigger, repositoryID, err := store.SandboxJobTriggerSource(ctx, run.AccountID, run.Definition)
	if errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrSandboxJobTriggerNotFound) || err == nil && (repositoryID != run.RepositoryID || trigger.Workflow != run.Workflow || !slices.Contains(trigger.Matrix.Combinations(), run.Matrix)) {
		return finish(agentstore.SandboxJobPullRequestCancelled, agentstore.SandboxJobPullRequestTriggerRemoved)
	}
	if err != nil {
		return err
	}
	result, reason, err := h.checkRunSource(ctx, &run, trigger)
	if err != nil {
		return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestBackoff(run.Attempts), agentstore.SandboxJobPullRequestGitHubUnavailable)
	}
	if result != "" {
		if reason == agentstore.SandboxJobPullRequestSuperseded && run.Age < pullRequestHeadGrace {
			return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestHeadGraceDelay, "")
		}
		return finish(result, reason)
	}
	if trigger.MergeResult && run.Branch == "" && run.MergeSHA == "" {
		// GitHub tries the merge in the background after each push.
		return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestBackoff(run.Attempts), agentstore.SandboxJobPullRequestMergeUnknown)
	}
	// Only the current head gets this far, so it may stop the older runs. It
	// starts once their sandboxes are gone.
	live, err := store.ReplaceSandboxJobPullRequestRuns(ctx, run)
	if err != nil {
		return err
	}
	if live > 0 {
		return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestPollDelay, "")
	}
	if run.Workflow != "" {
		return h.startPullRequestPipeline(ctx, store, run)
	}
	unchanged, err := h.pathsUnchanged(ctx, store, run, trigger.Changes)
	if err != nil {
		return err
	}
	if unchanged {
		return finish(agentstore.SandboxJobPullRequestSuccess, agentstore.SandboxJobPullRequestPathsUnchanged)
	}
	return h.startPullRequestJob(ctx, store, run, h.runMayUseSecrets(run, trigger))
}

// runMayUseSecrets reports whether the run stands for a branch whose secrets the
// owner allowed. An older release that replaces a trigger keeps AllowSecrets and
// may turn pull requests on, so both are checked here again.
func (h *Handler) runMayUseSecrets(run agentstore.SandboxJobPullRequestRun, trigger api.SandboxJobTrigger) bool {
	return h.JobTriggerSecrets && trigger.AllowSecrets && trigger.SkipPullRequests && run.Branch != "" && run.Number == 0 && run.MergeSHA == ""
}

// checkRunSource reads the run's pull request or branch from GitHub. It returns
// the verdict that keeps the run from starting, or two empty strings.
func (h *Handler) checkRunSource(ctx context.Context, run *agentstore.SandboxJobPullRequestRun, trigger api.SandboxJobTrigger) (string, string, error) {
	if run.Event == agentstore.SandboxJobEventSchedule {
		// A push after the run was recorded does not replace it: nothing else
		// would test the branch before the next slot.
		if trigger.Schedule == nil || trigger.Schedule.Branch != run.Branch {
			return agentstore.SandboxJobPullRequestCancelled, agentstore.SandboxJobPullRequestTriggerRemoved, nil
		}
		if trigger.AllowSecrets { // A commit removed from the branch must not get them.
			return h.checkBranchHead(ctx, *run)
		}
		return "", "", nil
	}
	if run.Branch != "" {
		return h.checkPushedBranch(ctx, *run, trigger)
	}
	pr, err := h.JobPullRequest(ctx, run.AccountID, run.InstallationID, run.Repository, run.Number)
	if err != nil {
		return "", "", err
	}
	run.BaseBranch = pr.BaseBranch
	if trigger.MergeResult {
		run.MergeSHA = pr.TestMergeSHA
	}
	result, reason := checkPullRequest(*run, trigger, pr)
	return result, reason, nil
}

func (h *Handler) checkPushedBranch(ctx context.Context, run agentstore.SandboxJobPullRequestRun, trigger api.SandboxJobTrigger) (string, string, error) {
	if !slices.Contains(trigger.PushBranches, run.Branch) {
		return agentstore.SandboxJobPullRequestCancelled, agentstore.SandboxJobPullRequestTriggerRemoved, nil
	}
	return h.checkBranchHead(ctx, run)
}

func (h *Handler) checkBranchHead(ctx context.Context, run agentstore.SandboxJobPullRequestRun) (string, string, error) {
	cancelled := agentstore.SandboxJobPullRequestCancelled
	if h.PipelineHead == nil {
		return "", "", ci.ErrGitHubUnavailable
	}
	head, found, err := h.PipelineHead(ctx, pipelineRepo(run.AccountID, api.SandboxCheckoutRequest{Repository: run.Repository, InstallationID: run.InstallationID}), run.Branch)
	switch {
	case err != nil:
		return "", "", err
	case !found:
		return cancelled, agentstore.SandboxJobPullRequestBranchDeleted, nil
	case head != run.HeadSHA:
		return cancelled, agentstore.SandboxJobPullRequestSuperseded, nil
	}
	return "", "", nil
}

// checkPullRequest returns the verdict that keeps a pull request from
// running, or two empty strings.
func checkPullRequest(run agentstore.SandboxJobPullRequestRun, trigger api.SandboxJobTrigger, pr ci.PullRequestState) (string, string) {
	cancelled := agentstore.SandboxJobPullRequestCancelled
	switch {
	case pr.BaseRepositoryID != run.RepositoryID || pr.HeadRepositoryID != run.RepositoryID:
		return agentstore.SandboxJobPullRequestActionRequired, agentstore.SandboxJobPullRequestFork
	case pr.State != "open":
		return cancelled, agentstore.SandboxJobPullRequestClosed
	case pr.HeadSHA != run.HeadSHA:
		return cancelled, agentstore.SandboxJobPullRequestSuperseded
	case pr.Draft:
		return cancelled, agentstore.SandboxJobPullRequestDraft
	case !trigger.MatchesBase(pr.BaseBranch):
		return cancelled, agentstore.SandboxJobPullRequestBaseBranch
	case trigger.MergeResult && pr.Conflict:
		return agentstore.SandboxJobPullRequestFailure, agentstore.SandboxJobPullRequestMergeConflict
	}
	return "", ""
}

func (h *Handler) startPullRequestJob(ctx context.Context, store pullRequestRunStore, run agentstore.SandboxJobPullRequestRun, secrets bool) error {
	fail := func(reason string) error {
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestFailure, reason)
	}
	acct, err := h.JobAccount(ctx, run.AccountID)
	if err != nil {
		return err
	}
	if !acct.MayDeploy() {
		return fail("account_inactive")
	}
	def, err := store.SandboxJobDefinition(ctx, run.AccountID, run.Definition, 0)
	if err != nil {
		return err
	}
	if def.Spec.ValidateTrigger(secrets) != nil {
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestActionRequired, agentstore.SandboxJobPullRequestDefinitionSecrets)
	}
	source := api.SandboxJobDefinitionRun{SandboxCheckoutRequest: api.SandboxCheckoutRequest{
		Repository: run.Repository, InstallationID: run.InstallationID, Ref: cmp.Or(run.MergeSHA, run.HeadSHA)}}
	req, prob := source.Resolve(def.Spec)
	if prob != nil {
		return fail("definition_invalid")
	}
	req.Concurrency = pullRequestConcurrency(req.Concurrency, run)
	admission := ctx
	if secrets {
		admission = allowTriggerSecrets(ctx)
	}
	r, err := http.NewRequestWithContext(admission, http.MethodPost, "/v1/sandbox-jobs", nil)
	if err != nil {
		return err
	}
	job, err := h.admitJob(r, acct, run.Key(), agentstore.SandboxJobInput{
		CreateSandboxJobRequest: req, Definition: &def.SandboxJobDefinitionRef, PullRequest: &run.SandboxJobPullRequestLink, Matrix: run.Matrix,
		GitHubEvent: runGitHubEvent(run),
	})
	if err == nil {
		return store.StartSandboxJobPullRequestRun(ctx, run, job)
	}
	if ctx.Err() != nil {
		return ctx.Err() // The next claim finds the job if its admission committed.
	}
	reason, retry := pullRequestAdmissionFailure(err)
	if !retry {
		return fail(reason)
	}
	if h.Log != nil {
		h.Log.InfoContext(ctx, "sandbox job pull request run waits", "account_id", run.AccountID, "run_id", run.RunID, "reason", reason, "err", err)
	}
	return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestBackoff(run.Attempts), reason)
}

// pullRequestConcurrency separates pull requests, pushed branches and schedules
// in every group but a queue, and the combinations of a matrix from each other. A queue protects a shared resource. The space keeps the group apart from any a
// customer can name.
func pullRequestConcurrency(c *api.SandboxJobConcurrency, run agentstore.SandboxJobPullRequestRun) *api.SandboxJobConcurrency {
	if c == nil || c.Policy == api.SandboxJobQueueFIFO {
		return c
	}
	scoped := *c
	if run.Branch != "" {
		sum := sha256.Sum256([]byte(run.Branch)) // A branch name can be long.
		scoped.Group += " " + run.Event + "/" + hex.EncodeToString(sum[:8])
	} else {
		scoped.Group += " pull/" + strconv.FormatInt(run.Number, 10)
	}
	if run.Matrix != "" {
		scoped.Group += " " + run.Matrix
	}
	return &scoped
}

// pullRequestAdmissionFailure names a refused admission and reports whether
// waiting can help. A request the plan or the definition rules out cannot.
func pullRequestAdmissionFailure(err error) (string, bool) {
	var limit *agentstore.LimitError
	if errors.As(err, &limit) {
		return limit.Limit, true
	}
	if errors.Is(err, agentstore.ErrSandboxJobGroupBusy) {
		return api.CodeSandboxJobGroupBusy, true
	}
	if prob := api.AsProblem(err); prob != nil {
		if prob.Code == api.CodeSandboxJobSecretUnavailable {
			return prob.Code, false // Waiting does not bring back a revoked secret.
		}
		return prob.Code, prob.Status >= http.StatusInternalServerError || prob.Status == http.StatusConflict || prob.Status == http.StatusTooManyRequests
	}
	return agentstore.SandboxJobPullRequestNoCapacity, true
}

func pullRequestBackoff(attempts int) time.Duration {
	return min(5*time.Second<<min(attempts, 4), time.Minute)
}
