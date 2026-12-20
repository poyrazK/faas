package sandboxes

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func protectedDefinition(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeSandboxJobDefinitionProtected, "Protected sandbox job definition", detail)
}

func (h *Handler) JobDefinitionProtection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := h.definitions(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	if prob := api.ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("protection applies to the entire definition and accepts no query parameters"))
		return
	}
	var policy *api.SandboxJobDefinitionProtection
	switch r.Method {
	case http.MethodGet:
		saved, err := store.SandboxJobDefinitionProtection(r.Context(), acct.ID, name)
		if err != nil {
			h.definitionError(w, acct, err)
			return
		}
		httpkit.WriteJSON(w, http.StatusOK, saved.Policy)
		return
	case http.MethodPut:
		policy = &api.SandboxJobDefinitionProtection{}
		if !httpkit.DecodeJSONLimit(w, r, policy, requestMaxBytes) {
			return
		}
		if prob := policy.Validate(name); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	case http.MethodDelete:
		// A nil policy is the only way to remove protection.
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := store.SetSandboxJobDefinitionProtection(r.Context(), acct.ID, name, policy); err != nil {
		h.definitionError(w, acct, err)
		return
	}
	if h.Audit != nil {
		event := "sandbox.job_definition.protection_removed"
		fields := map[string]any{"name": name}
		if policy != nil {
			event = "sandbox.job_definition.protection_set"
			fields["policy"] = *policy
		}
		h.Audit(r.Context(), event, acct.ID, fields)
	}
	if policy == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, policy)
}

// Omitted options inherit the protected settings. Reject weaker explicit
// values so a caller cannot mistake a different policy for the one run.
func promotionGate(name string, req api.SandboxJobDefinitionPromotion, p api.SandboxJobDefinitionProtection) (api.SandboxJobDefinitionGateRequest, *api.Problem) {
	g := req.GateRequest()
	if !req.RequirePassingGate {
		if p.RequirePassingGate {
			return g, protectedDefinition("This definition requires a passing gate. Set require_passing_gate to true.")
		}
		return g, nil
	}
	if !p.RequirePassingGate {
		return g, g.Validate(name)
	}
	if g.ComparisonMode == "" {
		g.ComparisonMode = p.ComparisonMode
	} else if g.ComparisonMode == api.SandboxJobComparisonMatched && p.ComparisonMode != api.SandboxJobComparisonMatched {
		return g, protectedDefinition("The saved policy requires strict comparison.")
	}
	minimum := api.SandboxJobRecommendationMinRuns
	if p.MinRuns != nil {
		minimum = *p.MinRuns
	}
	if g.MinRuns == nil {
		g.MinRuns = &minimum
	} else if *g.MinRuns < minimum {
		return g, protectedDefinition("min_runs is below the saved minimum.")
	}
	for _, limit := range []struct {
		field     string
		requested **int
		saved     *int
	}{
		{"max_runtime_growth_percent", &g.MaxRuntimeGrowthPercent, p.MaxRuntimeGrowthPercent},
		{"max_compute_growth_percent", &g.MaxComputeGrowthPercent, p.MaxComputeGrowthPercent},
		{"max_success_rate_drop_points", &g.MaxSuccessRateDropPoints, p.MaxSuccessRateDropPoints},
		{"max_retry_rate_growth_points", &g.MaxRetryRateGrowthPoints, p.MaxRetryRateGrowthPoints},
	} {
		if limit.saved == nil {
			continue
		}
		if *limit.requested == nil {
			*limit.requested = limit.saved
		} else if **limit.requested > *limit.saved {
			return g, protectedDefinition(limit.field + " exceeds the saved limit.")
		}
	}
	return g, g.Validate(name)
}
