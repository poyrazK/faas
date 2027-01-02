package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Prompt fixes (ADR-20261227160000 §3): a prompt that an explanation
// suggested is tested on past runs, one at a time and under one spending cap.
// Only a prompt that helped goes on: as a draft pull request for an agent an
// app manages, else as a draft that the owner applies. Nothing goes live here.

// PromptFixStore is the store side; *agentstore.Store implements it.
type PromptFixStore interface {
	FailureExplanationStore
	DevRunStore
	CreatePromptFix(ctx context.Context, in agentstore.NewPromptFix) (agentstore.PromptFix, bool, error)
	AgentPromptFix(ctx context.Context, accountID, agent, id string) (agentstore.PromptFix, error)
	PromptFixes(ctx context.Context, accountID, agent string) ([]agentstore.PromptFix, error)
	ApplyPromptFix(ctx context.Context, accountID, agent, id string, maxVersions int) (agentstore.PromptFix, error)
	ClaimPromptFixes(ctx context.Context, lease time.Duration, limit int) ([]agentstore.PromptFix, error)
	StartPromptFixReplay(ctx context.Context, fix agentstore.PromptFix, position int, a agentstore.Admission, capped bool) error
	JudgePromptFixReplay(ctx context.Context, fixID string, position int, verdict string, changes int, detail string) error
	WaitPromptFix(ctx context.Context, id string, delay time.Duration, detail string) error
	OpenPromptFix(ctx context.Context, id string) error
	FinishPromptFix(ctx context.Context, id, state, detail string, number int64, url string) error
	RunResult(ctx context.Context, accountID, runID string) (json.RawMessage, error)
	FailureSamples(ctx context.Context, accountID string, runIDs []string) ([]agentstore.FailureSample, error)
	RetryPromptFix(ctx context.Context, id, prompt string, untrusted bool) error
}

var _ PromptFixStore = (*agentstore.Store)(nil)

// PromptChange is a prompt file to change in the repository of an app.
type PromptChange struct {
	AccountID, AppID, Agent string
	// Base is the prompt the agent runs, and Prompt the one to propose.
	Base, Prompt string
	// Branch and Marker name the fix, so a repeated request finds the pull
	// request the first one opened.
	Branch, Marker, Title, Body string
}

// PromptRepository opens the draft pull request of a change. A
// *PromptRefused is final; any other error may pass.
type PromptRepository interface {
	OpenPromptPullRequest(ctx context.Context, change PromptChange) (api.AgentPromptFixPullRequest, error)
}

// PromptRefused says what the owner has to know or change.
type PromptRefused struct{ Detail string }

func (e *PromptRefused) Error() string { return e.Detail }

const (
	opPromptFix = "agent.prompt_fix"
	// promptFixLease outlasts one step, and a step its opening of a pull
	// request, so no two workers do a step of one fix at once.
	promptFixLease      = 5 * time.Minute
	promptFixStep       = 4 * time.Minute
	promptFixRetryDelay = 30 * time.Second
	// promptFixOpenTimeout bounds one attempt to open the pull request.
	promptFixOpenTimeout = 3 * time.Minute
	promptFixBranch      = "gregale/agent/prompt-fix-"
)

func (h *Handler) promptFixes(w http.ResponseWriter) (PromptFixStore, bool) {
	store, ok := h.Store.(PromptFixStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("prompt fixes are unavailable on this control-plane host"))
	}
	return store, ok
}

// CreatePromptFix handles POST /v1/agents/{agent}/failures/{group}/fixes. An
// agent that is testing a fix answers 200 with that one.
func (h *Handler) CreatePromptFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, agent, groupID := r.Context(), r.PathValue("agent"), r.PathValue("group")
	store, ok := h.promptFixes(w)
	if !ok {
		return
	}
	var body api.CreateAgentPromptFixRequest
	if r.ContentLength != 0 && !httpkit.DecodeJSONLimit(w, r, &body, api.IssueExplanationRequestMaxBytes) {
		return
	}
	in, prob := h.newPromptFix(ctx, store, acct, agent, groupID, body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	fix, existing, err := store.CreatePromptFix(ctx, in)
	if err != nil {
		api.WriteProblem(w, h.promptFixProblem(acct, err))
		return
	}
	status := http.StatusOK
	if !existing {
		status = http.StatusAccepted
		h.Audit(ctx, "agent.prompt_fix_requested", acct.ID, map[string]any{"fix_id": fix.ID, "agent": agent, "group_id": groupID})
	}
	httpkit.WriteJSON(w, status, promptFixJSON(fix))
}

func (h *Handler) newPromptFix(ctx context.Context, store PromptFixStore, acct state.Account, agent, groupID string, body api.CreateAgentPromptFixRequest) (agentstore.NewPromptFix, *api.Problem) {
	var none agentstore.NewPromptFix
	budget := cmp.Or(body.BudgetMillicents, api.AgentPromptFixBudgetDefaultMillicents)
	if budget < 1 || budget > api.AgentPromptFixBudgetMaxMillicents {
		return none, api.ErrValidation(fmt.Sprintf("budget_millicents must be 1 to %d, or omitted for %d", api.AgentPromptFixBudgetMaxMillicents, api.AgentPromptFixBudgetDefaultMillicents))
	}
	if _, err := uuid.Parse(body.ExplanationID); body.ExplanationID != "" && err != nil {
		return none, api.ErrValidation("explanation_id must be an explanation's ID")
	}
	group, prob := h.failureGroup(ctx, acct, agent, groupID)
	if prob != nil {
		return none, prob
	}
	explanations, err := store.FailureExplanations(ctx, acct.ID, agent, groupID)
	if err != nil {
		return none, h.problem(acct, opPromptFix, err)
	}
	for _, e := range explanations {
		if body.ExplanationID != "" && e.RunID != body.ExplanationID || e.State != agentstore.StateSucceeded {
			continue
		}
		answer, err := parseFailureAnswer(e.Result, e.PromptTemplate)
		if err != nil || answer.SuggestedPrompt == "" {
			continue
		}
		if prob := usableSuggestion(answer.SuggestedPrompt, e.PromptTemplate); prob != nil {
			return none, prob
		}
		current, latest, err := h.Store.Agent(ctx, acct.ID, agent)
		if err != nil {
			return none, h.problem(acct, opPromptFix, err)
		}
		// Such a fix could not be applied, so it is not tested either. A pull
		// request only needs the prompt to be the same.
		if current.LatestVersion != e.Version && (current.AppID == "" || latest.PromptTemplate != e.PromptTemplate) {
			return none, h.promptFixProblem(acct, agentstore.ErrFixOutdated)
		}
		return agentstore.NewPromptFix{AccountID: acct.ID, AgentID: current.ID, ExplanationRunID: e.RunID, GroupID: groupID, BaseVersion: e.Version,
			Prompt: matchEnding(answer.SuggestedPrompt, e.PromptTemplate), Untrusted: e.Untrusted, BudgetMillicents: budget,
			FailedRuns: group.RunIDs, PerDay: api.AgentPromptFixesPerDay[acct.Plan.PlanIndex()]}, nil
	}
	return none, api.NewProblem(http.StatusConflict, api.CodeAgentPromptFixUnavailable, "No suggested prompt",
		"no finished explanation of this failure suggests a prompt; explain the failure first, and note that not every failure can be fixed in the prompt")
}

var promptVariable = regexp.MustCompile(`\{\{[^{}]*\}\}`)

// usableSuggestion refuses a prompt that changes nothing, or that does not
// use exactly the values the agent's prompt uses.
func usableSuggestion(suggested, template string) *api.Problem {
	values := func(s string) []string {
		found := promptVariable.FindAllString(s, -1)
		slices.Sort(found)
		return slices.Compact(found)
	}
	detail := ""
	switch {
	case strings.TrimSpace(suggested) == strings.TrimSpace(template):
		detail = "the suggested prompt is the one the agent already has"
	case !slices.Equal(values(suggested), values(template)):
		detail = "the suggested prompt does not use the same {{...}} values as the agent's prompt; explain the failure again"
	default:
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeAgentPromptFixUnavailable, "Suggested prompt not usable", detail)
}

// matchEnding ends the prompt as the template does, so the change shows only
// what is new.
func matchEnding(prompt, template string) string {
	return strings.TrimRight(prompt, "\n") + template[len(strings.TrimRight(template, "\n")):]
}

// ListPromptFixes handles GET /v1/agents/{agent}/fixes, newest first.
func (h *Handler) ListPromptFixes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.promptFixes(w)
	if !ok {
		return
	}
	fixes, err := store.PromptFixes(r.Context(), acct.ID, r.PathValue("agent"))
	if err != nil {
		api.WriteProblem(w, h.promptFixProblem(acct, err))
		return
	}
	out := api.AgentPromptFixList{Items: make([]api.AgentPromptFix, 0, len(fixes))}
	for _, f := range fixes {
		out.Items = append(out.Items, promptFixJSON(f))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetPromptFix handles GET /v1/agents/{agent}/fixes/{id}.
func (h *Handler) GetPromptFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.promptFixes(w)
	if !ok {
		return
	}
	fix, err := store.AgentPromptFix(r.Context(), acct.ID, r.PathValue("agent"), r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.promptFixProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, promptFixJSON(fix))
}

// ApplyPromptFix handles POST /v1/agents/{agent}/fixes/{id}/apply: a ready
// draft becomes the agent's next version.
func (h *Handler) ApplyPromptFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.promptFixes(w)
	if !ok {
		return
	}
	agent := r.PathValue("agent")
	fix, err := store.ApplyPromptFix(r.Context(), acct.ID, agent, r.PathValue("id"), api.AgentVersionsPerAgent[acct.Plan.PlanIndex()])
	if err != nil {
		api.WriteProblem(w, h.promptFixProblem(acct, err))
		return
	}
	h.Audit(r.Context(), "agent.prompt_fix_applied", acct.ID, map[string]any{"fix_id": fix.ID, "agent": agent, "version": fix.AppliedVersion})
	httpkit.WriteJSON(w, http.StatusOK, promptFixJSON(fix))
}

func (h *Handler) promptFixProblem(acct state.Account, err error) *api.Problem {
	conflict := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusConflict, api.CodeAgentPromptFixUnavailable, "Prompt fix unavailable", detail)
	}
	switch {
	case errors.Is(err, agentstore.ErrNoReplayableRuns):
		return conflict("none of the failed runs can be replayed: they continued another run, are too old, or failed for a reason that a prompt cannot change, such as a delivery")
	case errors.Is(err, agentstore.ErrFixNotReady):
		return conflict("only a fix in state ready without a pull request can be applied; merge the pull request instead when it has one")
	case errors.Is(err, agentstore.ErrFixOutdated):
		return conflict("the agent has a newer version than the one this prompt was suggested for; explain the failure again if it still happens")
	}
	return h.problem(acct, opPromptFix, err)
}

func promptFixJSON(f agentstore.PromptFix) api.AgentPromptFix {
	out := api.AgentPromptFix{ID: f.ID, Agent: f.Agent, GroupID: f.GroupID, ExplanationID: f.ExplanationRunID, BaseVersion: f.BaseVersion, State: f.State,
		Detail: f.Detail, Prompt: f.Prompt, Attempt: f.Attempt(), FirstPrompt: f.FirstPrompt, RetryExplanationID: f.RetryRunID, UntrustedSamples: f.Untrusted, BudgetMillicents: f.BudgetMillicents, ModelSpendMillicents: f.SpendMillicents(),
		Replays: make([]api.AgentPromptFixReplay, 0, len(f.Replays)), AppliedVersion: f.AppliedVersion, CreatedAt: f.CreatedAt, FinishedAt: f.FinishedAt}
	for _, r := range f.Replays {
		out.Replays = append(out.Replays, api.AgentPromptFixReplay{RunID: r.PastRunID, State: r.PastState, ReplayRunID: r.ReplayRunID,
			Attempt: r.Attempt, Verdict: r.Verdict, Changes: r.Changes, Detail: r.Detail})
	}
	if f.PullRequestNumber > 0 {
		out.PullRequest = &api.AgentPromptFixPullRequest{Number: f.PullRequestNumber, URL: f.PullRequestURL}
	}
	return out
}

// RunPromptFixes tests queued fixes until ctx ends. Replicas share the work.
func (h *Handler) RunPromptFixes(ctx context.Context) {
	store, ok := h.Store.(PromptFixStore)
	if !ok || h.Account == nil {
		return
	}
	ticker := time.NewTicker(api.AgentTestPoll)
	defer ticker.Stop()
	for {
		for range api.AgentPromptFixBatch {
			if !h.runPromptFixOnce(ctx, store) {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// runPromptFixOnce does the next step of one due fix, and reports whether
// there was one. It claims them one by one: a batch's leases would run out
// while its first pull requests open.
func (h *Handler) runPromptFixOnce(ctx context.Context, store PromptFixStore) bool {
	due, err := store.ClaimPromptFixes(ctx, promptFixLease, 1)
	if err != nil {
		if ctx.Err() == nil {
			h.Log.Warn("agents: claim prompt fixes", slog.Any("err", err))
		}
		return false
	}
	for _, f := range due {
		sctx, cancel := context.WithTimeout(ctx, promptFixStep)
		err := h.advancePromptFix(sctx, store, f)
		cancel()
		if err != nil && ctx.Err() == nil {
			h.Log.Warn("agents: prompt fix", slog.String("fix_id", f.ID), slog.Any("err", err))
			_ = store.WaitPromptFix(ctx, f.ID, promptFixRetryDelay, "")
		}
	}
	return len(due) > 0
}

// advancePromptFix does the next step of one fix.
func (h *Handler) advancePromptFix(ctx context.Context, store PromptFixStore, f agentstore.PromptFix) error {
	if f.State == api.AgentPromptFixOpening {
		return h.openPromptFix(ctx, store, f, f.OpeningAt != nil && h.now().Sub(*f.OpeningAt) > api.AgentPromptFixOpenMaxSec*time.Second)
	}
	expired := h.promptFixExpired(f)
	if f.RetryRunID != "" && f.Attempt() == 1 {
		return h.followPromptFixRetry(ctx, store, f, expired)
	}
	for _, r := range f.Replays {
		if r.Attempt < f.Attempt() || r.Verdict != "" {
			continue
		}
		if r.ReplayRunID != "" {
			return h.followReplay(ctx, store, f, r, expired)
		}
		left := f.BudgetMillicents - f.SpendMillicents()
		if left <= 0 || expired {
			break
		}
		return h.startReplay(ctx, store, f, r, left)
	}
	return h.concludePromptFix(ctx, store, f)
}

// followReplay waits for a replay, and judges it once it ended.
func (h *Handler) followReplay(ctx context.Context, store PromptFixStore, f agentstore.PromptFix, r agentstore.PromptFixReplay, expired bool) error {
	run, err := h.Store.Run(ctx, f.AccountID, r.ReplayRunID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return h.judged(ctx, store, f, r, api.AgentPromptFixNotJudged, 0, "the replay was removed")
	}
	if err != nil {
		return err
	}
	if run.FinishedAt == nil {
		if expired && run.CancelRequestedAt == nil {
			if err := h.cancelTestRun(ctx, f.AccountID, run.ID); err != nil {
				return err
			}
		}
		return store.WaitPromptFix(ctx, f.ID, api.AgentTestPoll, "")
	}
	switch {
	case run.State == agentstore.StateSucceeded && r.PastState != agentstore.StateSucceeded:
		return h.judged(ctx, store, f, r, api.AgentPromptFixFixed, 0, "")
	case run.State == agentstore.StateSucceeded:
		return h.judgeResults(ctx, store, f, r, run.ID)
	case run.State == agentstore.StateCancelled,
		r.Capped && run.OutcomeCode == api.AgentOutcomeBudgetExhausted,
		run.State == agentstore.StateFailed && !api.AgentRunJudgesAgent(run.OutcomeCode, run.ExitCode != nil):
		return h.judged(ctx, store, f, r, api.AgentPromptFixNotJudged, 0, runEnd(run))
	case r.PastState == agentstore.StateSucceeded:
		return h.judged(ctx, store, f, r, api.AgentPromptFixWorse, 0, runEnd(run))
	}
	return h.judged(ctx, store, f, r, api.AgentPromptFixStillFails, 0, runEnd(run))
}

// judgeResults compares what a successful run and its successful replay wrote.
func (h *Handler) judgeResults(ctx context.Context, store PromptFixStore, f agentstore.PromptFix, r agentstore.PromptFixReplay, replay string) error {
	before, err := store.RunResult(ctx, f.AccountID, r.PastRunID)
	if err != nil {
		return err
	}
	after, err := store.RunResult(ctx, f.AccountID, replay)
	if err != nil {
		return err
	}
	if changes := agenttests.Compare(before, after); len(changes) > 0 {
		return h.judged(ctx, store, f, r, api.AgentPromptFixChanged, len(changes), "")
	}
	return h.judged(ctx, store, f, r, api.AgentPromptFixSame, 0, "")
}

// judged records a verdict and goes on with the fix at once.
func (h *Handler) judged(ctx context.Context, store PromptFixStore, f agentstore.PromptFix, r agentstore.PromptFixReplay, verdict string, changes int, detail string) error {
	if err := store.JudgePromptFixReplay(ctx, f.ID, r.Position, verdict, changes, detail); err != nil {
		return err
	}
	return store.WaitPromptFix(ctx, f.ID, 0, "")
}

// startReplay admits the replay of a past run. left caps its model spend when
// that is less than the run's own cap.
func (h *Handler) startReplay(ctx context.Context, store PromptFixStore, f agentstore.PromptFix, r agentstore.PromptFixReplay, left int64) error {
	acct, err := h.Account(ctx, f.AccountID)
	if err != nil {
		return fmt.Errorf("read account: %w", err)
	}
	version, err := h.Store.Version(ctx, f.AccountID, f.Agent, f.BaseVersion)
	if errors.Is(err, agentstore.ErrNotFound) {
		return store.FinishPromptFix(ctx, f.ID, api.AgentPromptFixFailed, "the version the fix changes no longer exists", 0, "")
	}
	if err != nil {
		return err
	}
	a := agentstore.Admission{AccountID: f.AccountID, Agent: f.Agent, Trigger: api.AgentRunTriggerTest, Limits: agentstore.PlanLimits(acct.Plan)}
	if prob := h.replayAdmission(ctx, store, acct, f.Agent, r.PastRunID, &a); prob != nil {
		return h.replayRefused(ctx, store, f, r, prob)
	}
	own := cmp.Or(version.AIBudgetMillicents, api.AgentRunAIBudgetDefaultMillicents[acct.Plan.PlanIndex()])
	capped := left < own
	if capped {
		a.AIBudgetMillicents = left
	}
	err = store.StartPromptFixReplay(ctx, f, r.Position, a, capped)
	if err == nil {
		return store.WaitPromptFix(ctx, f.ID, api.AgentTestPoll, "")
	}
	var limit *agentstore.LimitError
	if errors.As(err, &limit) {
		// A full queue drains, so the replay waits for its turn.
		return store.WaitPromptFix(ctx, f.ID, promptFixRetryDelay, h.problem(acct, opPromptFix, err).Detail)
	}
	return h.replayRefused(ctx, store, f, r, h.problem(acct, opPromptFix, err))
}

// replayRefused leaves out a run that cannot be replayed, and tries again
// when the platform could not do it.
func (h *Handler) replayRefused(ctx context.Context, store PromptFixStore, f agentstore.PromptFix, r agentstore.PromptFixReplay, prob *api.Problem) error {
	if prob.Status < http.StatusInternalServerError {
		return h.judged(ctx, store, f, r, api.AgentPromptFixNotJudged, 0, prob.Detail)
	}
	return store.WaitPromptFix(ctx, f.ID, promptFixRetryDelay, prob.Detail)
}

// concludePromptFix sends on a prompt that fixed more runs than it broke.
func (h *Handler) concludePromptFix(ctx context.Context, store PromptFixStore, f agentstore.PromptFix) error {
	reason := promptFixRejection(f)
	switch {
	case f.Count(api.AgentPromptFixFixed)+f.Count(api.AgentPromptFixStillFails) > 0 && reason != "":
		return h.rejectOrRetry(ctx, store, f, reason)
	case reason != "" && f.Attempt() > 1:
		return store.FinishPromptFix(ctx, f.ID, api.AgentPromptFixRejected, "the first prompt did not help; of the second try, "+untested(f), 0, "")
	case reason != "":
		return store.FinishPromptFix(ctx, f.ID, api.AgentPromptFixFailed, untested(f), 0, "")
	case f.AppID == "":
		return store.FinishPromptFix(ctx, f.ID, api.AgentPromptFixReady, "", 0, "")
	}
	return store.OpenPromptFix(ctx, f.ID)
}

// untested says why no failed run showed anything about the prompt.
func untested(f agentstore.PromptFix) string {
	reason := f.Detail
	for _, r := range f.Current() {
		if r.PastState != agentstore.StateSucceeded && r.Detail != "" {
			reason = r.Detail
		}
	}
	const detail = "the prompt was not tested, because no failed run could be replayed to its end"
	if reason == "" {
		return detail
	}
	return detail + ": " + reason
}

func (h *Handler) openPromptFix(ctx context.Context, store PromptFixStore, f agentstore.PromptFix, expired bool) error {
	failed := func(detail string) error {
		return store.FinishPromptFix(ctx, f.ID, api.AgentPromptFixFailed, detail, 0, "")
	}
	if h.Prompts == nil {
		return failed("pull requests are unavailable on this platform; change the prompt file yourself")
	}
	version, err := h.Store.Version(ctx, f.AccountID, f.Agent, f.BaseVersion)
	if errors.Is(err, agentstore.ErrNotFound) {
		return failed("the version the fix changes no longer exists")
	}
	if err != nil {
		return err
	}
	title, body := promptFixPullRequest(f)
	octx, cancel := context.WithTimeout(ctx, promptFixOpenTimeout)
	defer cancel()
	pr, err := h.Prompts.OpenPromptPullRequest(octx, PromptChange{AccountID: f.AccountID, AppID: f.AppID, Agent: f.Agent,
		Base: version.PromptTemplate, Prompt: f.Prompt, Branch: promptFixBranch + f.ID, Marker: "agent-prompt-fix-" + f.ID, Title: title, Body: body})
	var refused *PromptRefused
	switch {
	case errors.As(err, &refused):
		return failed(refused.Detail)
	case err != nil && expired:
		h.Log.Warn("agents: open prompt fix pull request", slog.String("fix_id", f.ID), slog.Any("err", err))
		return failed("GitHub could not be reached; change the prompt file yourself, or test the fix again")
	case err != nil:
		return err
	}
	return store.FinishPromptFix(ctx, f.ID, api.AgentPromptFixReady, "", pr.Number, pr.URL)
}

// promptFixPullRequest words the pull request. The explanation is not in it:
// it can quote what runs read, and more people may read the repository.
func promptFixPullRequest(f agentstore.PromptFix) (title, body string) {
	failed, succeeded, tests := 0, 0, f.Current()
	for _, r := range tests {
		if r.PastState == agentstore.StateSucceeded {
			succeeded++
		} else {
			failed++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "A model suggested this prompt for the agent `%s` after its runs kept failing the same way. Gregale replayed past runs with it. Review the change before you merge: nothing uses it until you do.\n\n", f.Agent)
	if f.Attempt() > 1 {
		b.WriteString("This is the second prompt. The first one did not help, and the model saw how its tests went. The results below are those of the second.\n\n")
	}
	if f.Untrusted {
		b.WriteString("**Read the change with care.** Some of the runs it was made from had read content that an outsider may have written, and that can have shaped the new prompt.\n\n")
	}
	fmt.Fprintf(&b, "Why the runs fail: `gregale agent failure explanation list %s %s`\n\n", f.Agent, f.GroupID)
	fmt.Fprintf(&b, "### Test results\n\n| Past runs of version %d | With the new prompt |\n|---|---|\n", f.BaseVersion)
	fmt.Fprintf(&b, "| %d failed | %d succeeded, %d still fail |\n", failed, f.Count(api.AgentPromptFixFixed), f.Count(api.AgentPromptFixStillFails))
	fmt.Fprintf(&b, "| %d succeeded | %d with the same result, %d with another result, %d now fail |\n", succeeded, f.Count(api.AgentPromptFixSame),
		f.Count(api.AgentPromptFixChanged), f.Count(api.AgentPromptFixWorse))
	if n := f.Count("") + f.Count(api.AgentPromptFixNotJudged); n > 0 {
		fmt.Fprintf(&b, "\n%d of the %d runs could not be tested, or were left out by the spending cap.\n", n, len(tests))
	}
	fmt.Fprintf(&b, "\nThe replays could not use tools that act, and delivered nothing. The model spend of all tests was $%d.%02d.\n", f.SpendMillicents()/100_000, f.SpendMillicents()%100_000/1000)
	b.WriteString("\n<details><summary>Runs</summary>\n\n| Past run | Replay | Verdict |\n|---|---|---|\n")
	for _, r := range tests {
		fmt.Fprintf(&b, "| `%s` | `%s` | %s |\n", r.PastRunID, cmp.Or(r.ReplayRunID, "-"), strings.ReplaceAll(cmp.Or(r.Verdict, "not_tested"), "_", " "))
	}
	b.WriteString("\n</details>\n")
	return "Change the prompt of agent " + f.Agent, b.String()
}
