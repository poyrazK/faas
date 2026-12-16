package agentconnections

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentguard"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261213183141 §5: an agent connection's runaway guardrails.

// Limits is GET /v1/agent-connections/{id}/limits: the caps in force for
// one of the caller's agents, the plan's defaults and ceilings, its own
// settings and any pause. An agent key reads only its own.
func Limits(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		k, ok := d.budgetConnection(w, r, acct)
		if !ok {
			return
		}
		writeLimits(w, r, d.Store, acct.Plan, k)
	}
}

// SelfLimits is GET /v1/agent-connections/self/limits: an agent reads its
// own caps, so it can pace itself.
func SelfLimits(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		key, isAgent := agentKey(r)
		if !isAgent {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Agent key required", "only an agent's own key can read its limits here; people use /v1/agent-connections/{id}/limits"))
			return
		}
		writeLimits(w, r, d.Store, acct.Plan, *key)
	}
}

// SetLimits is PUT /v1/agent-connections/{id}/limits: the person who
// connected the agent sets its caps within the plan's ceilings, returns
// them to the defaults, or ends a pause.
func SetLimits(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if _, isAgent := agentKey(r); isAgent {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Agent key cannot change its limits", "a person sets an agent's limits"))
			return
		}
		k, ok := d.budgetConnection(w, r, acct)
		if !ok {
			return
		}
		store, ok := d.Store.(state.AgentGuardrailStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("agent limits are unavailable"))
			return
		}
		own, _, err := store.AgentConnectionLimits(r.Context(), k.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load the agent's limits"))
			return
		}
		next, resume, prob := limitsFromRequest(r, acct.Plan, own)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		next.KeyID, next.AccountID = k.ID, k.AccountID
		if prob := d.saveLimits(r, store, acct, next, resume); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		writeLimits(w, r, d.Store, acct.Plan, k)
	}
}

func (d Deps) saveLimits(r *http.Request, store state.AgentGuardrailStore, acct state.Account, next state.AgentConnectionLimits, resume bool) *api.Problem {
	ctx := r.Context()
	if err := store.SetAgentConnectionLimits(ctx, next); err != nil {
		return api.ErrCapacity("could not save the agent's limits")
	}
	resumed := false
	if resume {
		var err error
		if resumed, err = store.EndAgentConnectionPause(ctx, next.KeyID); err != nil {
			return api.ErrCapacity("could not resume the agent")
		}
	}
	if d.ForgetGuard != nil {
		d.ForgetGuard(next.KeyID)
	}
	if d.Audit != nil {
		d.Audit(ctx, "agent.limits_set", acct.ID, map[string]any{"key_id": next.KeyID, "sandboxes": next.Sandboxes,
			"run_sandboxes": next.RunSandboxes, "writes_per_minute": next.WritesPerMinute, "resumed": resumed})
	}
	return nil
}

// limitsFromRequest applies a PUT body to the connection's settings: a
// field left out keeps its setting and null returns it to the default.
func limitsFromRequest(r *http.Request, plan api.Plan, own state.AgentConnectionLimits) (state.AgentConnectionLimits, bool, *api.Problem) {
	var body map[string]json.RawMessage
	if err := httpkit.DecodeJSON(r, &body); err != nil {
		return own, false, api.ErrValidation("invalid limits request")
	}
	var flags struct{ Default, Resume bool }
	for name, raw := range body {
		var err error
		switch name {
		case "default":
			err = json.Unmarshal(raw, &flags.Default)
		case "resume":
			err = json.Unmarshal(raw, &flags.Resume)
		case "sandboxes", "run_sandboxes", "writes_per_minute":
		default:
			return own, false, api.ErrValidation(fmt.Sprintf("unknown field %q", name))
		}
		if err != nil {
			return own, false, api.ErrValidation(name + " must be true or false")
		}
	}
	if flags.Default {
		if len(body) > 1+boolKey(body, "resume") {
			return own, false, api.ErrValidation("default resets every limit; send it without sandboxes, run_sandboxes or writes_per_minute")
		}
		return state.AgentConnectionLimits{}, flags.Resume, nil
	}
	resolved := agentguard.Resolve(plan, own)
	fields := []struct {
		name     string
		dst      **int
		min, max int
	}{
		{"sandboxes", &own.Sandboxes, 0, resolved.MaxSandboxes},
		{"run_sandboxes", &own.RunSandboxes, 0, resolved.MaxSandboxes},
		{"writes_per_minute", &own.WritesPerMinute, 1, resolved.MaxWritesPerMinute},
	}
	for _, f := range fields {
		raw, ok := body[f.name]
		if !ok {
			continue
		}
		v, prob := limitValue(f.name, raw, f.min, f.max)
		if prob != nil {
			return own, false, prob
		}
		*f.dst = v
	}
	return own, flags.Resume, nil
}

func boolKey(body map[string]json.RawMessage, name string) int {
	if _, ok := body[name]; ok {
		return 1
	}
	return 0
}

// limitValue reads one cap: null is the default, else an integer within
// [lo, hi].
func limitValue(name string, raw json.RawMessage, lo, hi int) (*int, *api.Problem) {
	if string(raw) == "null" {
		return nil, nil
	}
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, api.ErrValidation(name + " must be an integer or null")
	}
	if v < lo || v > hi {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid agent limit",
			fmt.Sprintf("%s must be between %d and %d on this plan", name, lo, hi)).
			WithLimit(int64(hi), int64(v)).WithDocs(api.AgentGuardrailsDocsURL)
	}
	return &v, nil
}

// writeLimits answers the caps that apply to the key.
func writeLimits(w http.ResponseWriter, r *http.Request, store state.Store, plan api.Plan, k state.APIKey) {
	guard, ok := store.(state.AgentGuardrailStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent limits are unavailable"))
		return
	}
	own, _, err := guard.AgentConnectionLimits(r.Context(), k.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load the agent's limits"))
		return
	}
	pause, paused, err := guard.AgentConnectionPause(r.Context(), k.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load the agent's pause"))
		return
	}
	l := agentguard.Resolve(plan, own)
	out := api.AgentConnectionLimitsResponse{
		KeyID:            k.ID,
		Sandboxes:        api.AgentLimitValue{Value: l.Sandboxes, Default: l.DefaultSandboxes, Max: l.MaxSandboxes, Own: own.Sandboxes},
		RunSandboxes:     api.AgentLimitValue{Value: l.RunSandboxes, Default: l.DefaultRunSandboxes, Max: l.MaxSandboxes, Own: own.RunSandboxes},
		WritesPerMinute:  api.AgentLimitValue{Value: l.WritesPerMinute, Default: l.DefaultWritesPerMinute, Max: l.MaxWritesPerMinute, Own: own.WritesPerMinute},
		FailureThreshold: api.AgentFailureBreakerThreshold,
		PauseSeconds:     int(api.AgentFailureBreakerCooldown / time.Second),
	}
	if paused {
		out.Pause = &api.AgentConnectionPauseView{
			PausedAt: pause.PausedAt.UTC().Format(time.RFC3339), PausedUntil: pause.PausedUntil.UTC().Format(time.RFC3339),
			Failures: pause.Failures, LastMethod: pause.LastMethod, LastPath: pause.LastPath, LastStatus: pause.LastStatus,
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
