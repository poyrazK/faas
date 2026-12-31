package outbound

// Replay evaluations of agent context versions (ADR-20261218233807 §7.1):
// apid records an evaluation of a candidate version against the live one;
// this worker claims it, takes turns that had the live version injected and
// were captured whole, swaps the injected block for the candidate's
// rendered pinned text, sends each to the same integration and model, and
// asks the judge which answer is better, in random order. Candidate and
// judge calls run in process under the "evaluation" caller, so the
// integrations' caps, guardrails and accounting apply. Only injected
// context can be replayed; what an agent pulled cannot.

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

// AgentContextEvaluationSample is one captured turn of a run that used the
// base version.
type AgentContextEvaluationSample struct {
	RunKey              string
	Turn                int
	IntegrationID       string
	Model               string
	RequestPath         string
	RequestBody         []byte
	ResponseBody        []byte
	ResponseContentType string
	CostMillicents      int64
}

// AgentContextEvaluationJob is one claimed evaluation with its samples, the
// newest first; more are read than needed, since a turn whose body does not
// hold the base version's block is skipped.
type AgentContextEvaluationJob struct {
	ID                 string
	AccountID          string
	Package            string
	BaseVersion        int
	CandidateVersion   int
	JudgeIntegrationID string
	JudgeModel         string
	SampleSize         int
	MaxLossRate        int
	Samples            []AgentContextEvaluationSample
}

// AgentContextEvaluationItem is one replayed turn's result.
type AgentContextEvaluationItem struct {
	RunKey                  string
	Turn                    int
	Verdict                 string
	CandidateStatus         int
	BaseCostMillicents      int64
	CandidateCostMillicents int64
}

// AgentContextEvaluationStore hands evaluations to the worker and keeps
// their results.
type AgentContextEvaluationStore interface {
	ClaimAgentContextEvaluation(ctx context.Context) (AgentContextEvaluationJob, bool, error)
	// FinishAgentContextEvaluation stores the items and totals: done with a
	// verdict, or failed with errorCode.
	FinishAgentContextEvaluation(ctx context.Context, job AgentContextEvaluationJob, items []AgentContextEvaluationItem,
		skipped int, errorCode string) error
}

// Evaluation error codes.
const (
	contextEvalErrVersionGone = "agent_context_evaluation_version_gone"
	contextEvalErrJudge       = "agent_context_evaluation_judge_unavailable"
	contextEvalErrNoTurns     = "agent_context_evaluation_no_turns"
	contextEvalErrJudgeFailed = "agent_context_evaluation_judge_failed"
)

// AgentContextEvaluationWorker runs claimed evaluations through Handler.
type AgentContextEvaluationWorker struct {
	Store    AgentContextEvaluationStore
	Handler  *Handler
	Interval time.Duration
	Log      *slog.Logger
	// CandidateFirst decides the judge's answer order; nil tosses a coin.
	CandidateFirst func() bool
}

// Run processes evaluations until ctx ends, polling when none is pending.
func (w *AgentContextEvaluationWorker) Run(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for {
		processed, err := w.ProcessOne(ctx)
		if err != nil && ctx.Err() == nil && w.Log != nil {
			w.Log.Warn("outboundd: agent context evaluation", "err", err)
		}
		if processed && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// ProcessOne runs at most one evaluation and reports whether it claimed
// one. One cut short by ctx stays running and fails as interrupted later.
func (w *AgentContextEvaluationWorker) ProcessOne(ctx context.Context) (bool, error) {
	job, ok, err := w.Store.ClaimAgentContextEvaluation(ctx)
	if err != nil || !ok {
		return false, err
	}
	items, skipped, errorCode := w.evaluate(ctx, job)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	return true, w.Store.FinishAgentContextEvaluation(ctx, job, items, skipped, errorCode)
}

// contextReplay is a sample ready to send: the body with the candidate's
// text, and the integration it goes to.
type contextReplay struct {
	sample      AgentContextEvaluationSample
	integration Integration
	attempt     replayAttempt
}

// evaluate prepares up to SampleSize replays, judges them a few at a time,
// and returns the items, how many turns were skipped, or the code the
// evaluation fails with.
func (w *AgentContextEvaluationWorker) evaluate(ctx context.Context, job AgentContextEvaluationJob) ([]AgentContextEvaluationItem, int, string) {
	if w.Handler.AgentContextPins == nil {
		return nil, 0, contextEvalErrVersionGone
	}
	base, err := w.Handler.renderVersion(ctx, job.AccountID, job.Package, job.BaseVersion)
	if err != nil {
		return nil, 0, contextEvalErrVersionGone
	}
	candidate, err := w.Handler.renderVersion(ctx, job.AccountID, job.Package, job.CandidateVersion)
	if err != nil {
		return nil, 0, contextEvalErrVersionGone
	}
	principal := internalPrincipal{accountID: job.AccountID}
	judge, err := w.Handler.Resolver.Integration(ctx, job.JudgeIntegrationID)
	if err != nil || !internalAllowed(judge, principal) {
		return nil, 0, contextEvalErrJudge
	}
	replays, skipped := w.prepare(ctx, job, base.text, candidate.text)
	if len(replays) == 0 {
		return nil, skipped, contextEvalErrNoTurns
	}
	items := make([]AgentContextEvaluationItem, len(replays))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(api.OutboundAIEvaluationParallelCalls, len(replays)) {
		wg.Go(func() {
			for index := range next {
				items[index] = w.evaluateReplay(ctx, job, judge, replays[index])
			}
		})
	}
	for index := range replays {
		if ctx.Err() != nil {
			break
		}
		next <- index
	}
	close(next)
	wg.Wait()
	judgeErrors := 0
	for _, item := range items {
		if item.Verdict == api.OutboundAIEvaluationItemJudgeError {
			judgeErrors++
		}
	}
	if judgeErrors*100 > api.OutboundAIEvaluationJudgeErrorMaxPercent*len(items) {
		return items, skipped, contextEvalErrJudgeFailed
	}
	return items, skipped, ""
}

// prepare swaps the candidate's text into the newest samples until it has
// SampleSize replays. A turn is skipped when its body does not hold the
// base version's block (it was not injected with it) or its integration
// can no longer take internal calls.
func (w *AgentContextEvaluationWorker) prepare(ctx context.Context, job AgentContextEvaluationJob, base, candidate agentcontext.Rendered) ([]contextReplay, int) {
	var replays []contextReplay
	skipped := 0
	integrations := map[string]*Integration{}
	principal := internalPrincipal{accountID: job.AccountID}
	for _, sample := range job.Samples {
		if len(replays) >= job.SampleSize {
			break
		}
		integration, seen := integrations[sample.IntegrationID]
		if !seen {
			if found, err := w.Handler.Resolver.Integration(ctx, sample.IntegrationID); err == nil && internalAllowed(found, principal) {
				integration = &found
			}
			integrations[sample.IntegrationID] = integration
		}
		format := agentcontext.FormatUnknown
		if integration != nil {
			format, _ = contextRunFormat(&aiCallPlan{endpoint: classifyAIEndpoint(integration.AIProvider, sample.RequestPath)})
		}
		body, err := agentcontext.ReplaceVersion(format, sample.RequestBody, base, candidate)
		if integration == nil || err != nil {
			if err != nil && !errors.Is(err, agentcontext.ErrInjectedBlockNotFound) && w.Log != nil {
				w.Log.Warn("outboundd: agent context evaluation replace", "evaluation_id", job.ID, "err", err)
			}
			skipped++
			continue
		}
		path, body := nonStreamingNative(sample.RequestPath, body)
		replays = append(replays, contextReplay{sample: sample, integration: *integration,
			attempt: replayAttempt{path: path, body: body, model: sample.Model}})
	}
	return replays, skipped
}

// evaluateReplay sends one turn with the candidate's text and judges the
// two answers.
func (w *AgentContextEvaluationWorker) evaluateReplay(ctx context.Context, job AgentContextEvaluationJob, judge Integration,
	replay contextReplay) AgentContextEvaluationItem {
	sample := replay.sample
	item := AgentContextEvaluationItem{RunKey: sample.RunKey, Turn: sample.Turn, BaseCostMillicents: sample.CostMillicents}
	call := w.Handler.internalCall(ctx, internalPrincipal{accountID: job.AccountID, caller: AIUsageCallerEvaluation},
		replay.integration.ID, replay.attempt, api.OutboundAIEvaluationCallTimeoutSeconds*time.Second)
	item.CandidateStatus = call.status
	if call.outcome.settled {
		item.CandidateCostMillicents = call.outcome.cost
	}
	if !call.succeeded() {
		item.Verdict = api.OutboundAIEvaluationItemCandidateError
		return item
	}
	baseText := redactedOutputText(sample.ResponseBody, sample.ResponseContentType)
	candidateText := redactedOutputText(call.body, call.contentType)
	item.Verdict = judgeAnswers(ctx, w.Handler, job.AccountID, judge, job.JudgeModel, moderationText(sample.RequestBody),
		baseText, candidateText, w.CandidateFirst)
	return item
}
