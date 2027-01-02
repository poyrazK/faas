package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

const taskRolloutPrefix = "/ai-rollouts/"

type rolloutKey struct{}
type rolloutCall struct {
	dispatch aitasks.Dispatch
	// charges is how many of the call's attempts must have settled when it
	// finishes: those a provider or the cache may have served.
	charges int
}
type rolloutCharge struct {
	call               string
	position, attempts int
	model              string
	uncertain          bool
}

// This endpoint is internal to the verified workload relay. No token from
// the management API, study ID alone, or caller-supplied app header works.
func (h *Handler) serveTaskRollout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	store, k, path, fail := h.taskRolloutScope(r)
	if fail != nil {
		fail(w)
		return
	}
	ctx, task := r.Context(), path[2]
	switch {
	case len(path) == 3 && r.Method == http.MethodGet:
		receipt, err := store.Receipt(ctx, k, task)
		writeRolloutJSON(w, receipt, err)
	case len(path) == 3 && r.Method == http.MethodPut:
		a, err := store.Enroll(ctx, k, task)
		writeRolloutJSON(w, a, err)
	case len(path) == 4 && path[3] == "outcome" && r.Method == http.MethodPut:
		serveRolloutOutcome(w, r, store, k, task)
	case len(path) == 4 && path[3] == "call" && r.Method == http.MethodPost:
		h.serveRolloutCall(w, r, store, k, task)
	default:
		hiddenTaskRollout(w)
	}
}

func hiddenTaskRollout(w http.ResponseWriter) {
	writeProblem(w, 404, "outbound_integration_not_found", "Outbound integration not found", "")
}

// taskRolloutScope admits a production app's call to one of its rollouts:
// the release gates are on, the path names a rollout and a task, and the
// account's plan and flags allow task canaries. Anything else is hidden;
// a failed plan lookup is reported as such. fail is nil when admitted.
func (h *Handler) taskRolloutScope(r *http.Request) (*aitasks.Store, aitasks.Scope, []string, func(http.ResponseWriter)) {
	var k aitasks.Scope
	identity, ok := relayIdentityFromContext(r.Context())
	b, pg := h.Backend.(*PostgresBackend)
	if !ok || !productionWorkloadEnvironment(identity.Environment) || !pg || h.AIGatewayFlags == nil || !h.aiGatewayOn() {
		return nil, k, nil, hiddenTaskRollout
	}
	flags := h.AIGatewayFlags.Snapshot()
	if !flags.GloballyEnabled(platformflags.AIGatewayTaskCanaries) {
		return nil, k, nil, hiddenTaskRollout
	}
	path := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), taskRolloutPrefix), "/")
	if (len(path) != 3 && len(path) != 4) || path[1] != "tasks" || !aitasks.ValidID(path[0]) || !aitasks.ValidID(path[2]) {
		return nil, k, nil, hiddenTaskRollout
	}
	k = aitasks.Scope{Account: identity.AccountID, App: identity.AppID, ID: path[0], Instance: identity.InstanceID}
	store := aitasks.New(b.pool)
	plan, err := store.RuntimePlan(r.Context(), k)
	if err != nil && !errors.Is(err, aitasks.ErrNotFound) {
		return nil, k, nil, func(w http.ResponseWriter) { writeRolloutError(w, err) }
	}
	sub := platformflags.Subject{AccountID: k.Account, Plan: plan}
	if err != nil || !AIGatewayEntitled(api.Plan(plan)) || !flags.Enabled(platformflags.AIGateway, sub) || !flags.Enabled(platformflags.AIGatewayTaskCanaries, sub) {
		return nil, k, nil, hiddenTaskRollout
	}
	return store, k, path, nil
}

func writeRolloutJSON(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeRolloutError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func serveRolloutOutcome(w http.ResponseWriter, r *http.Request, store *aitasks.Store, k aitasks.Scope, task string) {
	var o aitasks.Outcome
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.AITaskOutcomeMaxBytes))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&o) != nil || decoder.Decode(new(any)) != io.EOF || !o.Valid() {
		writeRolloutError(w, aitasks.ErrInvalid)
		return
	}
	if err := store.Outcome(r.Context(), k, task, o); err != nil {
		writeRolloutError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// serveRolloutCall serves one logical call of a task through the rollout's
// prompt on the task's route and records how it finished.
func (h *Handler) serveRolloutCall(w http.ResponseWriter, r *http.Request, store *aitasks.Store, k aitasks.Scope, task string) {
	ctx := r.Context()
	d, err := store.BeginCall(ctx, k, task)
	if err != nil {
		writeRolloutError(w, err)
		return
	}
	call := &rolloutCall{dispatch: d}
	result := &rolloutWriter{ResponseWriter: w}
	defer func() {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := store.FinishCall(finish, k, d, result.status, call.charges); err != nil && h.Log != nil {
			h.Log.Warn("outbound: rollout call left unsettled", "call", d.ID, "err", err)
		}
	}()
	req := r.Clone(context.WithValue(ctx, rolloutKey{}, call))
	req.URL.Path, req.URL.RawPath, req.URL.RawQuery = api.OutboundAIPromptPrefix+d.Rollout.Prompt, "", ""
	req.Header.Set(api.OutboundAITraceHeader, d.Trace)
	h.servePrompt(result, req)
}
func writeRolloutError(w http.ResponseWriter, err error) {
	status := 503
	switch {
	case errors.Is(err, aitasks.ErrInvalid):
		status = 400
	case errors.Is(err, aitasks.ErrConflict):
		status = 409
	case errors.Is(err, aitasks.ErrNotFound):
		status = 404
	}
	writeProblem(w, status, "outbound_ai_rollout_unavailable", "Task, pinned revision or outcome unavailable", "")
}

type rolloutWriter struct {
	http.ResponseWriter
	status int
}

func (w *rolloutWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *rolloutWriter) WriteHeader(code int) {
	if w.status != 0 {
		return
	}
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}
func (w *rolloutWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	return w.ResponseWriter.Write(p)
}
func (w *rolloutWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Reuse managed rendering and provider translation, but never take a
// second traffic draw inside this task. Reject concurrent configuration drift.
func (h *Handler) pinnedRoute(w http.ResponseWriter, r *http.Request, call *preparedPromptCall, d aitasks.Dispatch) bool {
	cfg := d.Rollout.Config
	if call.prompt.ID != cfg.PromptID || call.version.Version != cfg.Version || call.prompt.CanaryVersion != 0 || call.route.ID != cfg.Control || call.route.Canary != nil {
		writeRolloutError(w, aitasks.ErrConflict)
		return false
	}
	if d.Route != cfg.Control {
		target := api.OutboundAIPromptTarget{RouteID: d.Route}
		route, ok := h.promptRoute(r.Context(), w, call.prompt.AccountID, target)
		if !ok {
			return false
		}
		call.route = route
	}
	if call.route.Canary != nil || call.route.Strategy != api.OutboundAIRouteStrategyOrdered {
		writeRolloutError(w, aitasks.ErrConflict)
		return false
	}
	id, _ := relayIdentityFromContext(r.Context())
	b := h.Backend.(*PostgresBackend)
	if err := aitasks.New(b.pool).VerifyPins(r.Context(), id.AccountID, id.AppID, d.Rollout); err != nil {
		writeRolloutError(w, err)
		return false
	}
	return true
}

// expectRolloutCharge adds n to the charges of the canary call in ctx, if any.
func expectRolloutCharge(ctx context.Context, n int) {
	if call, ok := ctx.Value(rolloutKey{}).(*rolloutCall); ok {
		call.charges += n
	}
}

func rolloutSettlement(ctx context.Context, i Integration, s aiSettlement, r AIUsageRecord) *rolloutCharge {
	call, ok := ctx.Value(rolloutKey{}).(*rolloutCall)
	if !ok || r.LeaseID == "" {
		return nil
	}
	c := &rolloutCharge{call: call.dispatch.ID, position: routeAttemptFromContext(ctx).position,
		model: s.requestModel, attempts: max(1, s.attempts), uncertain: r.Outcome == AIUsageOutcomeUnknown}
	if c.model == "" {
		c.model = r.Usage.Model
	}
	if r.Cached {
		c.attempts = 0
	} else if r.Outcome == AIUsageOutcomeKnown {
		_, priced := aiSettledCost(i, r.Usage, s.requestModel)
		c.uncertain = !priced && !r.Free
	}
	return c
}

// Run inside the same lease-keyed transaction as the final cost carry.
// The in-process call identity never comes from an HTTP trace header.
func queueRolloutCharge(batch *pgx.Batch, r AIUsageRecord) {
	c := r.rollout
	// The charge runs in the customer's settlement transaction, so it must
	// never fail it: a call row deleted under the settlement (rollout purge,
	// app deletion) writes nothing. FOR KEY SHARE holds the row against a
	// concurrent delete, and a row already deleted is not selected, so the
	// foreign key cannot be violated.
	batch.Queue(`INSERT INTO outbound_ai_rollout_charges(lease_id,call_id,target_position,integration_id,model,cost_millicents,attempts,failed,uncertain)
 SELECT $1,c.id,$3,$4,$5,coalesce(nullif(current_setting('faas.ai_call_cost_millicents',true),'')::bigint,$6::bigint),$7,$8,$9
 FROM outbound_ai_rollout_calls c WHERE c.id=$2 FOR KEY SHARE
 ON CONFLICT(lease_id) DO NOTHING`, r.LeaseID, c.call, c.position, r.IntegrationID, c.model, r.CostMillicents, c.attempts, r.Outcome == AIUsageOutcomeError, c.uncertain)
}
