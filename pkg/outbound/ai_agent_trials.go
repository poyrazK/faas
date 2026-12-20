package outbound

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/agenttrial"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// Price a full-size turn conservatively. Only text and client functions are
// supported. Reject unpriced inputs and outputs and reserve for cache reads
// even if a custom tariff makes them more expensive than uncached input.
func priceTrial(t *agenttrial.Target, i Integration) error {
	price, ok := aiPriceFor(i, t.Model)
	if !ok || price.Input <= 0 || price.Output <= 0 {
		return aitasks.ErrInvalid
	}
	t.Rate = agenttrial.Digest(price)
	price.Input = max(price.Input, price.CachedInput)
	t.Reserve = priceCostMillicents(price, AIUsage{Model: t.Model, Known: true, InputTokens: agenttrial.MaxInput, OutputTokens: agenttrial.OutputTokens})
	if t.Reserve <= 0 || t.Reserve > api.AIComparisonMaxCost {
		return aitasks.ErrInvalid
	}
	return nil
}

func QuoteAgentTrial(t *agenttrial.Target, prices []api.OutboundAIPriceEntry) error {
	return priceTrial(t, Integration{AIProvider: api.OutboundAIProviderOpenAI, AIPrices: ResolveAIPrices(prices)})
}

type trialCall struct {
	app            string
	target         agenttrial.Target
	input          []byte
	stop           string
	sent, recorded bool
}

func (h *Handler) trialEnabled(i Integration) bool {
	if h.AIGatewayFlags == nil || !h.aiGatewayAdmitsAccount(i) {
		return false
	}
	subject := platformflags.Subject{AccountID: i.AccountID, Plan: string(i.AccountPlan)}
	flags := h.AIGatewayFlags.Snapshot()
	return flags.Enabled(platformflags.AIGatewayTaskCanaries, subject) && flags.Enabled(platformflags.AIGatewaySimulatedToolTrials, subject)
}

func (h *Handler) trialTarget(c *trialCall, i Integration) string {
	if !h.trialEnabled(i) {
		return "disabled"
	}
	_, bound := i.BindingAppIDs[c.app]
	if !bound || !i.Enabled || i.ID != c.target.Integration || i.AIProvider != api.OutboundAIProviderOpenAI ||
		!i.AllowsAppRequest(c.app, http.MethodPost, "/v1/chat/completions") {
		return "target_unavailable"
	}
	policy := i.AIContentPolicy.Normalized()
	if policy.Moderation.Action != api.OutboundAIModerationOff || policy.Response.Moderation != api.OutboundAIModerationOff {
		return "unsupported_policy"
	}
	current := c.target
	if priceTrial(&current, i) != nil || current != c.target {
		return "price_changed"
	}
	return ""
}

func (h *Handler) admitTrial(c *trialCall, i Integration, plan *aiCallPlan, req *aiRequest) bool {
	c.stop = h.trialTarget(c, i)
	if c.stop != "" {
		return false
	}
	if req == nil || !bytes.Equal(req.body, c.input) || len(req.body) > agenttrial.MaxBody ||
		plan == nil || !plan.endpoint.generation || plan.unmetered || plan.path != "/v1/chat/completions" ||
		plan.facts.model != c.target.Model || plan.facts.outputCeiling != agenttrial.OutputTokens ||
		plan.reserve.cost > c.target.Reserve || plan.reserve.cost < 0 {
		c.stop = "unsupported_request"
		return false
	}
	plan.reserve.cost = c.target.Reserve
	return true
}

func (h *Handler) trialTurn(ctx context.Context, account, app string, t agenttrial.Target, body []byte) agenttrial.Reply {
	call := &trialCall{app: app, target: t, input: bytes.Clone(body)}
	p := internalPrincipal{accountID: account, caller: AIUsageCallerEvaluation, trial: call}
	res := h.internalCall(ctx, p, t.Integration, replayAttempt{path: "/v1/chat/completions", model: t.Model, body: body}, api.OutboundAIEvaluationCallTimeoutSeconds*time.Second)
	reply := agenttrial.Reply{Sent: call.sent, Stop: call.stop}
	if !call.sent {
		if reply.Stop == "" {
			reply.Stop = "not_admitted"
		}
		return reply
	}
	// A failed/ambiguous attempt may have been billed. Keep the reservation
	// and terminate the run. Never retry an uncertain provider operation.
	reply.Charge = t.Reserve
	switch {
	case !res.succeeded():
		reply.Stop = "provider_error"
	case !call.recorded || !res.outcome.settled || res.outcome.outcome != AIUsageOutcomeKnown ||
		res.outcome.cost < 0 || res.outcome.usage.BudgetTokens() <= 0:
		reply.Stop = "unknown_charge"
	case res.outcome.cost > t.Reserve:
		reply.Charge = res.outcome.cost
		reply.Stop = "reservation_exceeded"
	case ctx.Err() != nil:
		reply.Stop = "interrupted"
	default:
		reply.Body = res.body
		reply.Charge = res.outcome.cost
	}
	return reply
}

func (h *Handler) runTrials(ctx context.Context, store agenttrial.Store, p agenttrial.Plan) agenttrial.Report {
	r := p.Request
	stopped := agenttrial.Report{Source: "model_simulation", Action: "inconclusive", Stop: "configuration_changed"}
	if !r.Valid() || p.Estimate > r.Budget || p.Estimate < 1 || p.MaxCalls != agenttrial.Calls(r.Repeats) {
		return stopped
	}
	current, prompt, err := store.Resolve(ctx, p.Pins.Account, p.Pins.App, r)
	if err != nil || !p.Current(current) {
		return stopped
	}
	for _, t := range []agenttrial.Target{p.Control, p.Candidate} {
		i, err := h.Resolver.Integration(ctx, t.Integration)
		if err != nil || !internalAllowed(i, internalPrincipal{accountID: p.Pins.Account}) {
			return stopped
		}
		if reason := h.trialTarget(&trialCall{target: t, app: p.Pins.App}, i); reason != "" {
			stopped.Stop = reason
			return stopped
		}
	}
	remaining, attempts := r.Budget, p.MaxCalls
	return agenttrial.Compare(ctx, r.Suite, prompt, [2]string{p.Control.Model, p.Candidate.Model}, r.Repeats,
		func(ctx context.Context, candidate bool, body []byte) agenttrial.Reply {
			target := p.Control
			if candidate {
				target = p.Candidate
			}
			if target.Reserve <= 0 || target.Reserve > remaining || attempts <= 0 {
				return agenttrial.Reply{Stop: "budget_limit"}
			}
			now, _, err := store.Resolve(ctx, p.Pins.Account, p.Pins.App, r)
			if err != nil || !p.Current(now) {
				return agenttrial.Reply{Stop: "configuration_changed"}
			}
			if ctx.Err() != nil {
				return agenttrial.Reply{Stop: "interrupted"}
			}
			remaining -= target.Reserve
			attempts--
			reply := h.trialTurn(ctx, p.Pins.Account, p.Pins.App, target, body)
			remaining += target.Reserve - reply.Charge
			return reply
		})
}

// RunAgentTrials only claims work with both gates open. A worker crash
// leaves an interrupted run. Claim never replays a partially paid trial.
func (b *PostgresBackend) RunAgentTrials(ctx context.Context, h *Handler) {
	store := agenttrial.Store{Pool: b.pool}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if h.AIGatewayFlags == nil || !h.aiGatewayOn() {
				continue
			}
			flags := h.AIGatewayFlags.Snapshot()
			if !flags.GloballyEnabled(platformflags.AIGatewaySimulatedToolTrials) || !flags.GloballyEnabled(platformflags.AIGatewayTaskCanaries) {
				continue
			}
			if err := h.processTrials(ctx, store); err != nil && h.Log != nil {
				h.Log.Warn("Agent trial unavailable", "err", err)
			}
		}
	}
}

func (h *Handler) processTrials(ctx context.Context, store agenttrial.Store) error {
	p, started, err := store.Claim(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	run, cancel := context.WithDeadline(ctx, started.Add(time.Duration(p.Request.Seconds)*time.Second))
	report := h.runTrials(run, store, p)
	cancel()
	// The run may have spent money: record its report even while the worker
	// is shutting down, as the comparison worker does.
	write, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	return store.Finish(write, p, report)
}
