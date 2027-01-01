// adr: 20261228150000
package agenttraces

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Scores of outside traces, given with a key or by a model (amendment 1).

// scored is enabled for the score routes.
func (h *Handler) scored(w http.ResponseWriter, acct state.Account) bool {
	if !h.enabled(w, acct) {
		return false
	}
	if h.ScoresEnabled == nil || !h.ScoresEnabled(acct) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "scores are not available for this account yet"))
		return false
	}
	return true
}

func (h *Handler) storeFailed(w http.ResponseWriter, r *http.Request, acct state.Account, operation string, err error) {
	var limit *agentstore.LimitError
	if errors.As(err, &limit) {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, limit.Limit, limit.Max, limit.Observed))
		return
	}
	h.failed(w, r, operation, err)
}

// PutScore handles PUT /v1/agent-traces/{trace}/scores/{name}.
func (h *Handler) PutScore(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.scored(w, acct) {
		return
	}
	id, ok := trace(w, r)
	if !ok {
		return
	}
	var body api.PutAgentRunScoreRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	in, prob := agents.ScoreRequest(r.PathValue("name"), body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	in.Source = api.AgentRunScoreSourceAPI
	score, err := h.Store.PutExternalScore(r.Context(), acct.ID, id, in)
	if err != nil {
		h.storeFailed(w, r, acct, "score trace", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, agents.ScoreJSON(score))
}

// ListScores handles GET /v1/agent-traces/{trace}/scores.
func (h *Handler) ListScores(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.scored(w, acct) {
		return
	}
	id, ok := trace(w, r)
	if !ok {
		return
	}
	scores, err := h.Store.ExternalScores(r.Context(), acct.ID, id)
	if err != nil {
		h.failed(w, r, "list trace scores", err)
		return
	}
	out := api.AgentRunScoreList{Items: make([]api.AgentRunScore, 0, len(scores))}
	for _, s := range scores {
		out.Items = append(out.Items, agents.ScoreJSON(s))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteScore handles DELETE /v1/agent-traces/{trace}/scores/{name}.
func (h *Handler) DeleteScore(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.scored(w, acct) {
		return
	}
	id, ok := trace(w, r)
	if !ok {
		return
	}
	var rater *string
	if q := r.URL.Query(); q.Has("rater") {
		value := q.Get("rater")
		rater = &value
	}
	err := h.Store.DeleteExternalScore(r.Context(), acct.ID, id, r.PathValue("name"), rater)
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Score not found", "the trace has no such score"))
		return
	}
	if err != nil {
		h.failed(w, r, "delete trace score", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetScoring handles GET /v1/agent-trace-scoring. It answers while grading is
// off for the account too, so what was spent can always be read.
func (h *Handler) GetScoring(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h.enabled(w, acct) {
		h.scorings(w, r, acct)
	}
}

func (h *Handler) scorings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	list, graded, err := h.Store.ExternalScorings(r.Context(), acct.ID)
	if err != nil {
		h.failed(w, r, "list trace scoring", err)
		return
	}
	out := api.AgentTraceScoringList{Items: make([]api.AgentTraceScoring, 0, len(list)), GradedToday: graded, DailyLimit: api.AgentScoringRunsPerDay[acct.Plan.PlanIndex()]}
	for _, s := range list {
		out.Items = append(out.Items, api.AgentTraceScoring{Agent: s.Agent, IntegrationID: s.IntegrationID, Integration: s.Integration, Scoring: s.Settings,
			UpdatedAt: s.UpdatedAt, SpentMillicents: s.SpentMillicents, Traces: slices.Concat([]api.AgentGradingCount{}, s.Traces),
			AgentGradeCheck: s.Check})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutScoring handles PUT /v1/agent-trace-scoring.
func (h *Handler) PutScoring(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	var in api.PutAgentTraceScoringRequest
	if !httpkit.DecodeJSONLimit(w, r, &in, api.AgentRequestMaxBytes) {
		return
	}
	if prob := h.scoringProblem(r, acct, in); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	id, err := h.Store.GradingIntegration(r.Context(), acct.ID, in.Integration)
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Model integration not usable",
			"integration must be the ID or name of an enabled AI integration of this account; see gregale integration list"))
		return
	}
	if err != nil {
		h.failed(w, r, "find grading integration", err)
		return
	}
	in.Scoring.Provider = ""
	if in.Scoring.Sample == 0 {
		in.Scoring.Sample = api.AgentScoringSampleDefault
	}
	if err := h.Store.PutExternalScoring(r.Context(), acct.ID, agentstore.ExternalScoring{Agent: in.Agent, IntegrationID: id, Settings: in.Scoring}); err != nil {
		h.storeFailed(w, r, acct, "set trace scoring", err)
		return
	}
	h.Audit(r.Context(), "agent_trace.scoring_updated", acct.ID, map[string]any{"agent": in.Agent, "integration_id": id, "model": in.Scoring.Model, "sample": in.Scoring.Sample})
	h.scorings(w, r, acct)
}

// scoringProblem checks the settings and that there will be text to grade:
// grading sends recorded text to the account's model, so both must be on.
func (h *Handler) scoringProblem(r *http.Request, acct state.Account, in api.PutAgentTraceScoringRequest) *api.Problem {
	if h.ScoringEnabled == nil || !h.ScoringEnabled(acct) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentScoringUnavailable, "Automatic scoring is not available yet",
			"a model cannot grade traces until automatic scoring is available to this account")
	}
	if limit := api.AgentScoringRunsPerDay[acct.Plan.PlanIndex()]; limit == 0 {
		return api.ErrAgentLimit(acct.Plan, "AgentScoringRunsPerDay", limit, 1)
	}
	if !api.ValidAlertAgentName(api.AlertMetricAgentTraceScore, in.Agent) {
		return api.ErrValidation(fmt.Sprintf("agent must be the agent's name as its traces have it, at most %d bytes", api.AgentTraceNameMaxBytes))
	}
	if err := api.ValidateAgentScoring(in.Scoring); err != nil {
		return api.ErrValidation(err.Error())
	}
	account, err := h.Store.ExternalTraceAccount(r.Context(), acct.ID)
	if err != nil {
		return h.Failed(r.Context(), "read trace account", err)
	}
	if !account.RecordContent {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Nothing to grade",
			"a model grades what a trace's steps read and wrote, which is not recorded; turn that on first with gregale agent trace settings --record-content on")
	}
	return nil
}

// DeleteScoring handles DELETE /v1/agent-trace-scoring.
func (h *Handler) DeleteScoring(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	agent := r.URL.Query().Get("agent")
	err := h.Store.DeleteExternalScoring(r.Context(), acct.ID, agent)
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "the traces of this agent are not graded"))
		return
	}
	if err != nil {
		h.failed(w, r, "delete trace scoring", err)
		return
	}
	h.Audit(r.Context(), "agent_trace.scoring_deleted", acct.ID, map[string]any{"agent": agent})
	w.WriteHeader(http.StatusNoContent)
}
