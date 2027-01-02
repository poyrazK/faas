package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/retry"
)

// aiLostCall is what a billable call's lease keeps so the call can be settled
// when its gateway host dies before settling it (ADR-20261223121730
// amendment 2). The lease's own columns hold the reservation, end user, tags,
// trace and customer.
type aiLostCall struct {
	Caller string  `json:"caller"`
	Label  string  `json:"label"` // the integration's metric label
	Usage  AIUsage `json:"usage"`
	// Session is the lease of the realtime session a response belongs to:
	// renewing the session renews its responses.
	Session     string           `json:"session,omitempty"`
	Supplier    string           `json:"supplier,omitempty"`
	AgentRun    bool             `json:"agent_run,omitempty"`
	CustomerKey bool             `json:"customer_key,omitempty"`
	Rollout     *aiLostRollout   `json:"rollout,omitempty"`
	Task        *aiLostTaskStudy `json:"task,omitempty"`
}

// aiLostRollout is the canary call an attempt belongs to.
type aiLostRollout struct {
	Call     string `json:"call"`
	Position int    `json:"position"`
}

// aiLostTaskStudy is the task study call an attempt belongs to.
type aiLostTaskStudy struct {
	Trace         string    `json:"trace"`
	Route         string    `json:"route,omitempty"`
	Instance      string    `json:"instance,omitempty"`
	Prompt        string    `json:"prompt,omitempty"`
	PromptVersion int       `json:"prompt_version,omitempty"`
	Started       time.Time `json:"started"`
}

// aiUsageCaller is who a call's usage is recorded under.
func aiUsageCaller(ctx context.Context, appID string) string {
	if internal, ok := internalPrincipalFromContext(ctx); ok {
		return internal.caller
	}
	if _, ok := replayPrincipalFromContext(ctx); ok {
		return AIUsageCallerReplay
	}
	if appID == "" {
		return AIUsageCallerRuns
	}
	return appID
}

// newAILostCall describes a call or realtime session for its lease. Its
// usage is set by reserving, once the reservation is known.
func newAILostCall(ctx context.Context, integration Integration, appID, instanceID, taskTrace string) *aiLostCall {
	call := &aiLostCall{Caller: aiUsageCaller(ctx, appID), Label: integration.MetricLabel(), CustomerKey: isCustomerKeyCall(ctx)}
	_, call.AgentRun = relayAgentRunFromContext(ctx)
	if integration.Supplied != nil {
		call.Supplier = integration.Supplied.SupplierID
	}
	if rollout, ok := ctx.Value(rolloutKey{}).(*rolloutCall); ok {
		call.Rollout = &aiLostRollout{Call: rollout.dispatch.ID, Position: routeAttemptFromContext(ctx).position}
	}
	if taskTrace != "" && validUUID(call.Caller) {
		prompt := promptCallFromContext(ctx)
		call.Task = &aiLostTaskStudy{Trace: taskTrace, Route: routeIDFromContext(ctx), Instance: instanceID,
			Prompt: prompt.promptID, PromptVersion: prompt.version, Started: time.Now()}
	}
	return call
}

// reserving returns the call with the usage its reservation priced, or nil
// when nothing is reserved.
func (c *aiLostCall) reserving(reserve aiReservation, model string) *aiLostCall {
	if c == nil || (reserve.tokens <= 0 && reserve.cost <= 0) {
		return nil
	}
	call := *c
	call.Usage = reserve.estimate
	call.Usage.Known = false
	if call.Usage.Model = sanitizeAIModel(model); call.Usage.Model == "" {
		call.Usage.Model = "unknown"
	}
	return &call
}

// lowerLostReservation lowers what the lease of an agent run's call would
// settle at when the run's cap lowered the call's output ceiling after its
// admission. A failure leaves the higher reservation, an upper bound.
func (h *Handler) lowerLostReservation(ctx context.Context, call admittedAgentRunCall) {
	backend, ok := h.Backend.(*PostgresBackend)
	if !ok || call.lost == nil {
		return
	}
	reserve := call.plan.reserve
	if err := backend.lowerAIReservation(ctx, call.integration.ID, call.leaseID, reserve, call.lost.reserving(reserve, call.plan.facts.model)); err != nil {
		h.Metrics.ObserveAIUsageRecord(call.metricID, "agent_run_spend_error")
	}
}

func (b *PostgresBackend) lowerAIReservation(ctx context.Context, integrationID, leaseID string, reserve aiReservation, call *aiLostCall) error {
	raw, err := json.Marshal(call)
	if err != nil {
		return err
	}
	_, err = b.pool.Exec(ctx, `
		UPDATE outbound_admission_leases SET ai_reserved_tokens = $3, ai_reserved_cost_millicents = $4, ai_call = $5
		 WHERE integration_id = $1 AND lease_id = $2`, integrationID, leaseID, reserve.tokens, reserve.cost, raw)
	return err
}

// releaseLease drops a finished call's lease. A lease that stays looks like
// a lost host's call, and would be charged, so a failed release is retried in
// the background until the sweep could take it.
func (h *Handler) releaseLease(ctx context.Context, integrationID, leaseID string, unsent bool) {
	release := func(ctx context.Context) error {
		attempt, cancel := context.WithTimeout(ctx, aiUsageRecordAttemptTimeout)
		defer cancel()
		if refund, ok := h.Backend.(UnsentReleaser); ok && unsent {
			return refund.ReleaseUnsent(attempt, integrationID, leaseID)
		}
		return h.Backend.Release(attempt, integrationID, leaseID)
	}
	ctx = context.WithoutCancel(ctx)
	if release(ctx) == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, api.OutboundAILostCallGraceSeconds*time.Second)
		defer cancel()
		for attempt := 1; retry.Wait(ctx, aiUsageRecordRetryBackoff, 5*time.Second, attempt) == nil; attempt++ {
			if release(ctx) == nil {
				return
			}
		}
	}()
}

// aiLostLease is an expired lease whose call nobody settled.
type aiLostLease struct {
	record AIUsageRecord
	label  string
	// stale reports that settling it has failed for so long that its
	// reservation should stop counting.
	stale bool
}

// aiLostCallGrace is a variable so tests need not wait for it.
var aiLostCallGrace = api.OutboundAILostCallGraceSeconds * time.Second

func (b *PostgresBackend) lostAICalls(ctx context.Context) ([]aiLostLease, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT lease.lease_id::text, lease.integration_id::text, lease.ai_reserved_cost_millicents, COALESCE(lease.ai_end_user, ''),
		       lease.ai_tags, COALESCE(lease.ai_trace_id, ''), COALESCE(lease.ai_platform_tenant_id::text, ''), lease.ai_call,
		       lease.expires_at <= now() - make_interval(secs => $2)
		  FROM outbound_admission_leases lease
		 WHERE lease.ai_call IS NOT NULL AND lease.expires_at <= now() - make_interval(secs => $1)
		 ORDER BY lease.expires_at, lease.lease_id
		 LIMIT $3`, aiLostCallGrace.Seconds(), float64(api.OutboundAILostCallGiveUpSeconds), api.OutboundAILostCallBatch)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanLostAICall)
}

func scanLostAICall(row pgx.CollectableRow) (aiLostLease, error) {
	record := AIUsageRecord{Outcome: AIUsageOutcomeUnknown, Estimate: api.OutboundAIEstimateReservedMaximum, lost: true}
	var lost aiLostLease
	var raw []byte
	if err := row.Scan(&record.LeaseID, &record.IntegrationID, &record.CostMillicents, &record.EndUser, &record.Tags,
		&record.TraceID, &record.PlatformTenantID, &raw, &lost.stale); err != nil {
		return lost, err
	}
	var call aiLostCall
	if err := json.Unmarshal(raw, &call); err != nil {
		// Settling it fails validation, so it is given up when stale.
		lost.record = record
		return lost, nil //nolint:nilerr // one unreadable lease must not stop the others.
	}
	record.Caller, record.Usage, record.AgentRun, record.SupplierID = call.Caller, call.Usage, call.AgentRun, call.Supplier
	if call.CustomerKey {
		record.CostMillicents = 0
	}
	if call.Rollout != nil {
		record.rollout = &rolloutCharge{call: call.Rollout.Call, position: call.Rollout.Position, attempts: 1,
			model: call.Usage.Model, uncertain: true}
	}
	if call.Task != nil {
		record.task = &taskCall{trace: call.Task.Trace, route: call.Task.Route, instance: call.Task.Instance, model: call.Usage.Model,
			prompt:  promptCall{promptID: call.Task.Prompt, version: call.Task.PromptVersion},
			started: call.Task.Started, attempts: 1, uncertain: true}
	}
	lost.record, lost.label = record, call.Label
	return lost, nil
}

// queueLostAICallClaim takes a lost call's settlement key only while its
// lease is still there and expired: a host that came back renewed it, and
// one that settled or released the call deleted it.
func queueLostAICallClaim(batch *pgx.Batch, integrationID, leaseID uuid.UUID) {
	batch.Queue(`
		INSERT INTO outbound_ai_settlements (lease_id, integration_id)
		SELECT lease_id, integration_id FROM outbound_admission_leases
		 WHERE lease_id = $1 AND integration_id = $2 AND expires_at <= now() - make_interval(secs => $3)
		ON CONFLICT (lease_id) DO NOTHING
		RETURNING lease_id`, leaseID, integrationID, aiLostCallGrace.Seconds())
}

// queueLostAgentRunSpend turns a lost agent run call's reservation into
// spend. A call the run already settled has no reservation left.
func queueLostAgentRunSpend(batch *pgx.Batch, leaseID uuid.UUID) {
	batch.Queue(`
		WITH held AS (DELETE FROM agent_run_ai_reservations WHERE lease_id = $1 RETURNING run_id, reserved_millicents)
		UPDATE agent_run_ai_spend spend
		   SET spent_millicents = spend.spent_millicents + held.reserved_millicents, calls = spend.calls + 1, updated_at = now()
		  FROM held WHERE spend.run_id = held.run_id`, leaseID.String())
}

// AILostCallWorker settles the AI calls a dead gateway host left behind at
// their reservations, as a planned stop does (ADR-996), and closes their
// canary calls. Each lease settles once, so every replica may run it.
type AILostCallWorker struct {
	Backend *PostgresBackend
	Metrics *Metrics
	Log     *slog.Logger
}

// Run sweeps at startup and then every OutboundAILostCallSweepSeconds.
func (w *AILostCallWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(api.OutboundAILostCallSweepSeconds * time.Second)
	defer ticker.Stop()
	for {
		sweepCtx, cancel := context.WithTimeout(ctx, api.OutboundAILostCallSweepSeconds*time.Second)
		settled, closed, err := w.Sweep(sweepCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			w.Log.Warn("outbound: settle AI calls of a lost gateway host", "err", err)
		}
		if settled+closed > 0 {
			w.Log.Warn("outbound: settled AI calls of a lost gateway host", "calls", settled, "canary_calls_closed", closed)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Sweep settles one batch of lost calls, then closes the canary calls no
// lease belongs to. One call that cannot be settled does not stop the rest.
func (w *AILostCallWorker) Sweep(ctx context.Context) (settled, closed int64, err error) {
	lost, err := w.Backend.lostAICalls(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("read lost AI calls: %w", err)
	}
	var failed []error
	for _, call := range lost {
		alerts, err := w.Backend.RecordAIUsageAlerts(ctx, call.record)
		if err != nil {
			failed = append(failed, fmt.Errorf("settle lost AI call %s: %w", call.record.LeaseID, err))
			if call.stale && ctx.Err() == nil {
				w.Metrics.ObserveAIUsageRecord(call.label, "lost_dropped")
				failed = append(failed, w.Backend.Release(ctx, call.record.IntegrationID, call.record.LeaseID))
			}
			continue
		}
		settled++
		w.Metrics.ObserveAIUsageRecord(call.label, "lost")
		for _, alert := range alerts {
			w.Metrics.ObserveAIBudgetAlert(alert.Budget, alert.ThresholdPercent)
		}
	}
	closed, err = aitasks.New(w.Backend.pool).CloseLostCalls(ctx, aiLostCallGrace)
	if err != nil {
		failed = append(failed, fmt.Errorf("close lost canary calls: %w", err))
	}
	return settled, closed, errors.Join(failed...)
}
