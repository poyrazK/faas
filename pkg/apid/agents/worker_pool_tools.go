package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	toolCreatePool = "gregale_" + state.AgentPoolCreate
	toolGetPool    = "gregale_" + state.AgentPoolGet
	toolScalePool  = "gregale_" + state.AgentPoolScale
	toolPausePool  = "gregale_" + state.AgentPoolPause
	toolDeletePool = "gregale_" + state.AgentPoolDelete
)

type workerPoolStore interface {
	ManageAgentPool(context.Context, state.AgentPoolRequest) (state.AgentPoolResult, error)
	ClaimDueAgentPools(context.Context, int32) ([]state.AgentPoolTicket, error)
	FillAgentPool(context.Context, state.AgentPoolTicket, int32) (int32, error)
	ClaimAgentPoolDeliveries(context.Context, int32) ([]state.AgentPoolDelivery, error)
	AckAgentPoolDelivery(context.Context, string) error
	SweepAgentWorkerPools(context.Context, time.Time) error
}

var _ workerPoolStore = (*state.PgStore)(nil)

func (h *Handler) workerPools() workerPoolStore {
	s, _ := h.WorkQueues.(workerPoolStore)
	return s
}

func workerPoolTools() []rapTool {
	id := map[string]any{"type": "string", "format": "uuid"}
	ref := map[string]any{"pool_id": id}
	maxWorkers := map[string]any{"type": "integer", "minimum": 1, "maximum": api.AgentPoolMaxWorkers, "description": "Concurrent jobs, capped by queue max_concurrency. Idle pools have zero active workers."}
	create := map[string]any{
		"queue":              map[string]any{"type": "string", "description": "Enabled production pull queue on this app."},
		"worker":             map[string]any{"type": "string", "description": "Approved worker inbox slug on this app, starting with worker-."},
		"max_workers":        maxWorkers,
		"max_jobs":           map[string]any{"type": "integer", "minimum": 1, "maximum": api.AgentPoolMaxJobs, "description": "Lifetime dispatch budget including retries and lost leases. Independent of billing limits."},
		"ttl_seconds":        map[string]any{"type": "integer", "minimum": api.AgentPoolMinTTLSeconds, "maximum": api.AgentPoolMaxTTLSeconds, "default": api.AgentPoolDefaultTTLSeconds},
		"visibility_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": api.AgentPoolMaxVisibilitySeconds, "default": api.AgentPoolDefaultVisibilitySeconds},
	}
	return []rapTool{
		objectTool(toolCreatePool, "Start hosted worker threads as jobs arrive. Each thread receives one lease. Reuse this call ID on retries.", create, "queue", "worker", "max_workers", "max_jobs"),
		objectTool(toolGetPool, "Inspect this thread's pool, active threads, backlog, budget and attempt outcomes.", ref, "pool_id"),
		objectTool(toolScalePool, "Change the concurrency cap and resume a paused pool. Active jobs finish under their existing leases.", map[string]any{"pool_id": id, "max_workers": maxWorkers}, "pool_id", "max_workers"),
		objectTool(toolPausePool, "Pause new assignments. Active workers can finish. Use scale_worker_pool to resume.", ref, "pool_id"),
		objectTool(toolDeletePool, "Permanently stop new assignments and drain active workers. Pending jobs stay on the queue.", ref, "pool_id"),
	}
}

func parseWorkerPool(inv rapInvocation) (state.AgentPoolRequest, bool) {
	in := state.AgentPoolRequest{Owner: state.AgentQueueRequest{Operation: strings.TrimPrefix(inv.Operation, "gregale_"), CallID: inv.ID, ProviderCallID: inv.CallID}}
	var fields map[string]json.RawMessage
	if !eventArgs(inv.Arguments, &fields) {
		return in, false
	}
	take := func(k string, dst any) bool {
		v, ok := fields[k]
		delete(fields, k)
		return ok && string(v) != "null" && json.Unmarshal(v, dst) == nil
	}
	if inv.Operation == toolCreatePool {
		in.TTLSeconds = api.AgentPoolDefaultTTLSeconds
		in.Owner.Visibility = api.AgentPoolDefaultVisibilitySeconds
		if !take("queue", &in.Owner.Queue) || !take("worker", &in.Worker) || !take("max_jobs", &in.MaxJobs) ||
			fields["ttl_seconds"] != nil && !take("ttl_seconds", &in.TTLSeconds) ||
			fields["visibility_seconds"] != nil && !take("visibility_seconds", &in.Owner.Visibility) {
			return in, false
		}
	} else if !take("pool_id", &in.PoolID) || !eventUUID(in.PoolID) {
		return in, false
	}
	if (inv.Operation == toolCreatePool || inv.Operation == toolScalePool) && !take("max_workers", &in.MaxWorkers) {
		return in, false
	}
	return in, len(fields) == 0
}

func (h *Handler) workerPoolTool(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "App credential required", "Worker pools require the owning app credential.")
	}
	s := h.workerPools()
	if s == nil {
		return api.ErrCapacity("agent worker pools unavailable")
	}
	ids, _ := json.Marshal([]any{inv.ID, inv.CallID})
	if len(ids) > 512 || strings.ContainsRune(inv.ID, 0) {
		return api.ErrValidation("invalid worker pool call IDs")
	}
	in, ok := parseWorkerPool(inv)
	if !ok {
		return h.answerTool(ctx, g, inv, "Invalid worker pool arguments. Use only the fields listed for this tool.")
	}
	revoked, _, err := h.Revocations.CallbacksRevokedAt(ctx, g.EndpointID, g.ThreadID)
	if err != nil {
		return api.ErrCapacity("could not check worker pool owner")
	}
	if !g.IssuedAt.After(revoked) {
		return errCallbackGone
	}
	o := &in.Owner
	o.AccountID, o.EndpointID, o.ThreadID = g.AccountID, g.EndpointID, g.ThreadID
	o.IssuerOrg, o.IssuerAccount, o.IssuerRevision = g.IssuerOrgID, g.IssuerAccountID, g.IssuerOrgVersion
	o.IssuedAt, o.RevokedBefore = g.IssuedAt, revoked
	out, err := s.ManageAgentPool(ctx, in)
	if err != nil {
		switch {
		case errors.Is(err, state.ErrAgentWorkerPool), errors.Is(err, state.ErrAgentQueueCall):
			return h.answerTool(ctx, g, inv, err.Error())
		case errors.Is(err, state.ErrInvalidArgument):
			return h.answerTool(ctx, g, inv, "Invalid pool request. Check the worker inbox, attempt budget, concurrency and lease limits. Worker threads cannot manage pools.")
		case errors.Is(err, state.ErrQuotaExceeded):
			return h.answerTool(ctx, g, inv, "Worker pool or daily change limit reached.")
		case errors.Is(err, state.ErrConflict):
			return h.answerTool(ctx, g, inv, "This pool change is unavailable in its current state.")
		}
		return h.problem(caller.Account, inv.Operation, err)
	}
	// ISO time for people and an epoch for runtimes managing callback lifetime.
	body, err := json.Marshal(struct {
		state.AgentPoolResult
		ExpiresUnix int64 `json:"expires_unix"`
	}{out, out.ExpiresAt.Unix()})
	if err != nil {
		return api.ErrCapacity("could not encode worker pool")
	}
	return h.answerTool(ctx, g, inv, string(body))
}
