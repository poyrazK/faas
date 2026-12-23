package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// Workers process a run sequentially. Each call has an explicit output limit
// and is checked again against the live prices in the normal admission path.
type comparisonBudget struct {
	remaining, reserved int64
	stopped             string
}

func (b *comparisonBudget) reserve(integration Integration, plan *aiCallPlan) bool {
	if plan == nil || !plan.endpoint.generation || plan.unmetered || plan.facts.outputCeiling <= 0 {
		b.stopped = "unsupported_request"
		return false
	}
	if _, ok := aiPriceFor(integration, plan.facts.model); !ok {
		b.stopped = "unpriced_model"
		return false
	}
	b.reserved = plan.reserve.cost
	if b.reserved < 0 || b.reserved > b.remaining {
		b.stopped = "test_budget"
		return false
	}
	return true
}
func (h *Handler) comparisonAllowed(i Integration) bool {
	return h.AIGatewayFlags != nil && h.aiGatewayAdmitsAccount(i) &&
		h.AIGatewayFlags.Enabled(platformflags.AIGatewayModelComparisons, platformflags.Subject{AccountID: i.AccountID, Plan: string(i.AccountPlan)})
}

// Candidate errors are losses. Missing judge results are not ties. Missing
// evidence must never automatically advance a canary.
func comparisonVerdict(items []AIEvaluationItem, maxLoss int) (AIEvaluationVerdict, bool) {
	v := JudgeAIEvaluation(items, maxLoss)
	n := len(items) - v.JudgeErrors
	complete := n > 0 && 100*n >= api.AIComparisonCoverage*len(items)
	v.Pass = complete && (v.Losses+v.CandidateErrors)*100 <= maxLoss*n
	return v, complete
}

func (b *PostgresBackend) evaluationDecision(ctx context.Context, account string, items []AIEvaluationItem, threshold int, code string) (AIEvaluationVerdict, string) {
	if !b.comparisonEnabledFor(ctx, account) {
		return JudgeAIEvaluation(items, threshold), code
	}
	v, ok := comparisonVerdict(items, threshold)
	if !ok && (code == "" || code == "outbound_ai_evaluation_judge_failed") {
		code = "outbound_ai_evaluation_inconclusive"
	}
	return v, code
}

// RunComparisons is idle while the operator switch is off. Never re-queue a
// partially executed run: the provider may already have charged for it.
func (b *PostgresBackend) RunComparisons(ctx context.Context, h *Handler) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if h.AIGatewayFlags == nil || !h.AIGatewayFlags.Snapshot().GloballyEnabled(platformflags.AIGatewayModelComparisons) {
				continue
			}
			if err := b.processComparison(ctx, h); err != nil && h.Log != nil {
				h.Log.Warn("AI comparison could not be processed", "err", err)
			}
		}
	}
}
func (b *PostgresBackend) processComparison(ctx context.Context, h *Handler) error {
	var id, account, route, plan string
	var data []byte
	err := b.pool.QueryRow(ctx, `UPDATE outbound_ai_comparisons SET state='running',updated_at=now()
 WHERE id=(SELECT id FROM outbound_ai_comparisons WHERE state='pending'
 AND created_at>now()-make_interval(mins=>$1::int) ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 RETURNING id::text,account_id::text,route_id::text,request,COALESCE((SELECT plan FROM accounts WHERE id=account_id),'')`,
		api.AIComparisonLifetimeMinutes-api.AIComparisonRunMinutes).Scan(&id, &account, &route, &data, &plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var job api.AIComparisonJob
	if err = json.Unmarshal(data, &job); err != nil {
		return err
	}
	result := job.Plan
	result.ID, result.State, result.Verdict = id, "failed", "inconclusive"
	if !b.comparisonEnabled(account, api.Plan(plan)) {
		result.Reason = "disabled"
	} else {
		// A target can be replaced between approval and the worker claiming the job.
		var matches bool
		err = b.pool.QueryRow(ctx, `SELECT count(*)=2 FROM outbound_ai_route_targets
			WHERE route_id=$1 AND (
			 (position=1 AND integration_id=$2 AND (model IS NULL OR model=$3)) OR
			 (position=$4 AND integration_id=$5 AND (model IS NULL OR model=$6)))`,
			route, result.Baseline.IntegrationID, result.Baseline.Model, result.Target,
			result.Candidate.IntegrationID, result.Candidate.Model).Scan(&matches)
		switch {
		case err != nil:
			result.Reason = "target_unavailable"
		case !matches:
			result.Reason = "route_changed"
		default:
			run, cancel := context.WithTimeout(ctx, api.AIComparisonRunMinutes*time.Minute)
			h.compareCases(run, account, job, &result)
			cancel()
		}
	}
	body, err := json.Marshal(result)
	if err != nil {
		return err
	}
	// Retain only the access-control reference after finishing. The run may
	// have spent money, so record it even when the worker is shutting down;
	// the claim above leaves a whole run inside the comparison's lifetime.
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, err = b.pool.Exec(write, `UPDATE outbound_ai_comparisons SET state=$2,result=$3,
 request=jsonb_build_object('Request',jsonb_build_object('app_id',$4::text)),updated_at=now()
 WHERE id=$1 AND state='running'`, id, result.State, body, job.Request.AppID)
	return err
}

func (h *Handler) compareCases(ctx context.Context, account string, job api.AIComparisonJob, out *api.AIComparison) {
	b := comparisonBudget{remaining: job.Request.Budget}
	defer func() { out.Spent = job.Request.Budget - b.remaining }()
	p := internalPrincipal{accountID: account, caller: AIUsageCallerEvaluation, comparison: &b}
	dest := make([]Integration, 3)
	for i, t := range []api.AIComparisonTarget{out.Baseline, out.Candidate, out.Judge} {
		integration, err := h.Resolver.Integration(ctx, t.IntegrationID)
		if err != nil || !internalAllowed(integration, p) || !integration.Enabled || integration.AIProvider != t.Provider || !h.comparisonAllowed(integration) {
			out.Reason = "target_unavailable"
			return
		}
		dest[i] = integration
	}
	call := func(i Integration, attempt replayAttempt) api.AIComparisonAnswer {
		if b.stopped != "" || ctx.Err() != nil || !h.comparisonAllowed(i) {
			if b.stopped == "" {
				b.stopped = "interrupted"
			}
			return api.AIComparisonAnswer{Error: true}
		}
		b.reserved = 0
		result := h.internalCall(ctx, p, i.ID, attempt, api.OutboundAIEvaluationCallTimeoutSeconds*time.Second)
		if b.stopped != "" {
			return api.AIComparisonAnswer{Error: true}
		}
		charge := b.reserved
		if result.outcome.settled {
			charge = max(0, result.outcome.cost)
		}
		b.remaining -= charge
		if b.remaining < 0 {
			b.stopped = "test_budget"
		}
		answer := api.AIComparisonAnswer{Cost: charge, TTFB: result.ttfbMS, Error: !result.succeeded()}
		if !answer.Error {
			answer.Text = redactedOutputText(result.body, result.contentType)
			answer.Error = answer.Text == ""
		}
		return answer
	}
	var items []AIEvaluationItem
	for _, sample := range job.Cases {
		pair := api.AIComparisonPair{ID: sample.ID}
		generate := func(i Integration, model string) api.AIComparisonAnswer {
			body, _ := json.Marshal(map[string]any{"model": model, "messages": sample.Messages, "max_tokens": api.AIComparisonOutputTokens})
			t, err := translateRouteRequest(i, "/v1/chat/completions", "", body, model)
			if err != nil {
				b.stopped = "unsupported_translation"
				return api.AIComparisonAnswer{Error: true}
			}
			return call(i, replayAttempt{path: t.path, rawQuery: t.rawQuery, body: t.body, translator: t.translator, model: model})
		}
		if sample.Recorded != nil {
			pair.Baseline = *sample.Recorded
		} else {
			pair.Baseline = generate(dest[0], out.Baseline.Model)
		}
		if pair.Baseline.Error {
			pair.Verdict = api.OutboundAIEvaluationItemJudgeError
		} else {
			pair.Candidate = generate(dest[1], out.Candidate.Model)
			pair.Baseline.Valid = comparisonValid(pair.Baseline.Text, job.Request)
			pair.Candidate.Valid = comparisonValid(pair.Candidate.Text, job.Request)
			switch {
			case pair.Candidate.Error:
				pair.Verdict = api.OutboundAIEvaluationItemCandidateError
			case pair.Candidate.Valid != nil && !*pair.Candidate.Valid:
				pair.Verdict = api.OutboundAIEvaluationItemLoss
			default:
				first, second := pair.Baseline.Text, pair.Candidate.Text
				candidateFirst := rand.IntN(2) == 0 //nolint:gosec // blind presentation order
				if candidateFirst {
					first, second = second, first
				}
				prompt, _ := json.Marshal(sample.Messages)
				attempt, err := buildJudgeAttempt(dest[2], out.Judge.Model, string(prompt), first, second)
				pair.Verdict = api.OutboundAIEvaluationItemJudgeError
				if err == nil {
					answer := call(dest[2], attempt)
					if winner, ok := judgeWinner(answer.Text); ok && !answer.Error {
						switch {
						case winner == "tie":
							pair.Verdict = api.OutboundAIEvaluationItemTie
						case (winner == "A") == candidateFirst:
							pair.Verdict = api.OutboundAIEvaluationItemWin
						default:
							pair.Verdict = api.OutboundAIEvaluationItemLoss
						}
					}
				}
			}
		}
		if b.stopped != "" {
			out.Reason = b.stopped
			return
		}
		items = append(items, AIEvaluationItem{Verdict: pair.Verdict})
		out.Pairs = append(out.Pairs, pair)
	}
	v, ok := comparisonVerdict(items, job.Request.MaxLossRate)
	out.Scored = len(items) - v.JudgeErrors
	out.Losses = v.Losses + v.CandidateErrors
	out.State = "done"
	switch {
	case !ok:
		out.Reason = "insufficient_coverage"
	case v.Pass:
		out.Verdict = "pass"
	default:
		out.Verdict = "fail"
	}
}

func (h *Handler) admitComparison(w http.ResponseWriter, p internalPrincipal, i Integration, plan *aiCallPlan) bool {
	if !h.comparisonAllowed(i) {
		p.comparison.stopped = "disabled"
	} else if p.comparison.reserve(i, plan) {
		return true
	}
	writeProblem(w, http.StatusTooManyRequests, CodeAIReservationExceedsBudget, titleAIReservationExceedsBudget, "")
	return false
}
