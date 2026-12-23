package outboundai

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentcheck"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

type RolloutStore interface {
	AgentPins(context.Context, string, string, aitasks.RolloutConfig) (agentcheck.Pins, error)
	LaunchVerified(context.Context, string, string, aitasks.RolloutConfig, string) (aitasks.Rollout, error)
	Plan(context.Context, string, string, aitasks.PlanRequest) (aitasks.Plan, error)
	Launch(context.Context, string, string, aitasks.RolloutConfig) (aitasks.Rollout, error)
	Rollouts(context.Context, string, string) ([]aitasks.Rollout, error)
	Review(context.Context, aitasks.Scope) (aitasks.Review, error)
	Decide(context.Context, aitasks.Scope, aitasks.Decision) (aitasks.Rollout, error)
}

func (s *Service) CanRollout(a state.Account) bool {
	return s.Rollouts != nil && s.RolloutsEnabled != nil && s.RolloutsEnabled(a)
}
func (s *Service) planning(a state.Account) bool {
	return s.PlanningEnabled != nil && s.PlanningEnabled(a)
}
func (s *Service) qualityCost(a state.Account) bool {
	return s.QualityCostEnabled != nil && s.QualityCostEnabled(a)
}
func (s *Service) agentChecks(a state.Account) bool {
	return s.AgentChecksEnabled != nil && s.AgentChecksEnabled(a)
}

func (s *Service) AgentPins(w http.ResponseWriter, r *http.Request, a state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.CanRollout(a) || !s.agentChecks(a) {
		httpkit.NotFound(w, "Not found")
		return
	}
	app, ok := s.Host.LoadApp(w, r, a, r.PathValue("slug"))
	if !ok {
		return
	}
	var c aitasks.RolloutConfig
	if httpkit.DecodeJSONSized(r, &c, 4096) != nil || !c.Valid() || c.CI != nil || (c.MaxPassLossPP != nil && !s.qualityCost(a)) {
		writeTask(w, 0, nil, aitasks.ErrInvalid)
		return
	}
	pins, err := s.Rollouts.AgentPins(r.Context(), a.ID, app.ID, c)
	writeTask(w, 200, pins, err)
}

func (s *Service) PlanRollout(w http.ResponseWriter, r *http.Request, a state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.CanRollout(a) || !s.planning(a) {
		httpkit.NotFound(w, "Not found")
		return
	}
	app, ok := s.Host.LoadApp(w, r, a, r.PathValue("slug"))
	if !ok {
		return
	}
	var request aitasks.PlanRequest
	if httpkit.DecodeJSONSized(r, &request, 4096) != nil || !request.Valid() || (request.Config.MaxPassLossPP != nil && !s.qualityCost(a)) {
		writeTask(w, 0, nil, aitasks.ErrInvalid)
		return
	}
	plan, err := s.Rollouts.Plan(r.Context(), a.ID, app.ID, request)
	writeTask(w, 200, plan, err)
}

func (s *Service) TaskRollout(w http.ResponseWriter, r *http.Request, a state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.CanRollout(a) {
		httpkit.NotFound(w, "Not found")
		return
	}
	app, ok := s.Host.LoadApp(w, r, a, r.PathValue("slug"))
	if !ok {
		return
	}
	showQuality := s.qualityCost(a)
	showFallback := r.Method == http.MethodGet && s.FallbackAnalysisEnabled != nil && s.FallbackAnalysisEnabled(a)
	k := aitasks.Scope{Account: a.ID, App: app.ID, ID: r.PathValue("rollout"), AgentChecks: s.agentChecks(a)}
	switch {
	case k.ID == "" && r.Method == http.MethodGet:
		items, err := s.Rollouts.Rollouts(r.Context(), a.ID, app.ID)
		response := map[string]any{"items": items}
		if showFallback {
			response["fallback_analysis_enabled"] = true
		}
		if s.trials(r, a) {
			response["agent_trials_enabled"] = true
		}
		if showQuality {
			response["quality_cost_enabled"] = true
		} else {
			for i := range items {
				items[i].Config.MaxPassLossPP = nil
			}
		}
		if s.planning(a) {
			response["planner_enabled"] = true
		}
		if k.AgentChecks {
			response["agent_checks_enabled"] = true
		} else {
			for i := range items {
				items[i].AgentRun = ""
			}
		}
		writeTask(w, 200, response, err)
	case k.ID == "" && r.Method == http.MethodPost:
		var c aitasks.RolloutConfig
		var token string
		if k.AgentChecks {
			var input struct {
				aitasks.RolloutConfig
				Receipt string `json:"agent_receipt"`
			}
			if httpkit.DecodeJSONSized(r, &input, 8192) != nil || !input.Valid() || input.Receipt == "" || input.CI != nil {
				writeTask(w, 0, nil, aitasks.ErrInvalid)
				return
			}
			c, token = input.RolloutConfig, input.Receipt
		} else if httpkit.DecodeJSONSized(r, &c, 4096) != nil || !c.Valid() {
			writeTask(w, 0, nil, aitasks.ErrInvalid)
			return
		}
		if c.MaxPassLossPP != nil && !showQuality {
			writeTask(w, 0, nil, aitasks.ErrInvalid)
			return
		}
		// Optional evidence still respects each source release's permissions.
		if (c.Comparison != "" && (!s.comparisonsEnabled(a) || !s.contentReadable(r))) ||
			(c.CI != nil && (s.DevelopmentEnabled == nil || !s.DevelopmentEnabled(a))) {
			httpkit.NotFound(w, "Not found")
			return
		}
		if k.AgentChecks {
			v, err := s.Rollouts.LaunchVerified(r.Context(), a.ID, app.ID, c, token)
			writeTask(w, 201, v, err)
			return
		}
		v, err := s.Rollouts.Launch(r.Context(), a.ID, app.ID, c)
		writeTask(w, 201, v, err)
	case k.ID != "" && r.Method == http.MethodGet:
		k.QualityCost = showQuality
		k.FallbackAnalysis = showFallback
		v, err := s.Rollouts.Review(r.Context(), k)
		if !showFallback {
			v.FallbackAnalysis = nil
		}
		if !showQuality {
			v.Rollout.Config.MaxPassLossPP = nil
			v.QualityCost = nil
		}
		if !k.AgentChecks {
			v.Rollout.AgentRun = ""
		}
		writeTask(w, 200, v, err)
	case k.ID != "" && r.Method == http.MethodPost:
		var d aitasks.Decision
		if httpkit.DecodeJSONSized(r, &d, 512) != nil {
			writeTask(w, 0, nil, aitasks.ErrInvalid)
			return
		}
		v, err := s.Rollouts.Decide(r.Context(), k, d)
		if !showQuality {
			v.Config.MaxPassLossPP = nil
		}
		if !k.AgentChecks {
			v.AgentRun = ""
		}
		writeTask(w, 200, v, err)
	default:
		httpkit.NotFound(w, "Not found")
	}
}
