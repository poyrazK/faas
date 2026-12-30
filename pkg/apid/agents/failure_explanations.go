package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// FailureExplanationStore is the state failure explanations need besides
// Store; *agentstore.Store implements it.
type FailureExplanationStore interface {
	ModelIntegrations(ctx context.Context, accountID string, limit int) ([]agentstore.ModelIntegration, error)
	FailureEvidence(ctx context.Context, accountID, agent string, group agentstore.RunFailureGroup) (agentstore.FailureEvidence, error)
	FailureExplanations(ctx context.Context, accountID, agent, groupID string) ([]agentstore.FailureExplanation, error)
}

const (
	failureExplainerPrefix = api.FailureExplainerAgentPrefix
	opFailureExplain       = "agent.failure_explain"
)

// ExplainFailure handles POST /v1/agents/{agent}/failures/{group}/explanations
// (ADR-20261224201600 §3): it admits a run without tools that reads the
// group's samples. An unfinished one answers 200 instead of starting another.
func (h *Handler) ExplainFailure(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, agent, groupID := r.Context(), r.PathValue("agent"), r.PathValue("group")
	store, ok := h.failureExplanations(w)
	if !ok {
		return
	}
	integrationID, ok := decodeFailureRequest(w, r)
	if !ok {
		return
	}
	group, prob := h.failureGroup(ctx, acct, agent, groupID)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	integration, prob := h.explainerIntegration(ctx, store, acct, integrationID)
	if prob != nil {
		if prob.Code == api.CodeIssueExplanationIntegration {
			prob.Code = api.CodeAgentFailureIntegration
		}
		api.WriteProblem(w, prob)
		return
	}
	evidence, err := store.FailureEvidence(ctx, acct.ID, agent, group)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opFailureExplain, err))
		return
	}
	run, existing, err := h.admitFailureExplanation(ctx, acct, group, integration, evidence)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opFailureExplain, err))
		return
	}
	status := http.StatusOK
	if !existing {
		status = http.StatusAccepted
		h.Audit(ctx, "agent.failure_explanation_requested", acct.ID, map[string]any{"run_id": run.ID, "agent": agent, "group_id": groupID})
	}
	explanations, err := store.FailureExplanations(ctx, acct.ID, agent, groupID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opFailureExplain, err))
		return
	}
	for _, e := range explanations {
		if e.RunID == run.ID {
			httpkit.WriteJSON(w, status, failureExplanationJSON(e))
			return
		}
	}
	api.WriteProblem(w, h.problem(acct, opFailureExplain, fmt.Errorf("explanation %s is not listed", run.ID)))
}

// ListFailureExplanations handles GET of the same path: the newest first.
func (h *Handler) ListFailureExplanations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.failureExplanations(w)
	if !ok {
		return
	}
	explanations, err := store.FailureExplanations(r.Context(), acct.ID, r.PathValue("agent"), r.PathValue("group"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, opFailureExplain, err))
		return
	}
	out := api.AgentFailureExplanationList{Items: make([]api.AgentFailureExplanation, 0, len(explanations))}
	for _, e := range explanations {
		out.Items = append(out.Items, failureExplanationJSON(e))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) failureExplanations(w http.ResponseWriter) (FailureExplanationStore, bool) {
	store, ok := h.Store.(FailureExplanationStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("failure explanations are unavailable on this control-plane host"))
	}
	return store, ok
}

func decodeFailureRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body api.ExplainAgentFailureRequest
	if r.ContentLength == 0 {
		return "", true
	}
	if !httpkit.DecodeJSONLimit(w, r, &body, api.IssueExplanationRequestMaxBytes) {
		return "", false
	}
	if body.IntegrationID == "" {
		return "", true
	}
	id, err := uuid.Parse(body.IntegrationID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("integration_id must be an AI gateway integration ID"))
		return "", false
	}
	return id.String(), true
}

// failureGroup finds the group in the longest window the list shows.
func (h *Handler) failureGroup(ctx context.Context, acct state.Account, agent, id string) (agentstore.RunFailureGroup, *api.Problem) {
	found, err := h.Store.RunFailures(ctx, acct.ID, agent, api.AgentInsightDaysMax)
	if err != nil {
		return agentstore.RunFailureGroup{}, h.problem(acct, opFailureExplain, err)
	}
	for _, g := range found.Groups {
		if g.ID == id {
			return g, nil
		}
	}
	return agentstore.RunFailureGroup{}, api.NewProblem(http.StatusNotFound, api.CodeAgentFailureGroupNotFound, "Failure group not found",
		fmt.Sprintf("the agent has no such failure group in the last %d days", api.AgentInsightDaysMax))
}

func (h *Handler) admitFailureExplanation(ctx context.Context, acct state.Account, group agentstore.RunFailureGroup, integration agentstore.ModelIntegration,
	evidence agentstore.FailureEvidence) (agentstore.Run, bool, error) {
	link := &agentstore.FailureLink{AgentID: evidence.AgentID, GroupID: group.ID, Version: evidence.Version, PerDay: api.AgentInsightExplanationsPerDay[acct.Plan.PlanIndex()]}
	inputs, err := failureInputs(group, evidence, link)
	if err != nil {
		return agentstore.Run{}, false, err
	}
	name, version, err := h.ensureExplainer(ctx, acct, failureExplainerPrefix+integration.ID[:8],
		"Explains failed agent runs on request. Managed by Gregale.",
		explainerSpec(integration, failurePrompt, api.AgentInsightTimeoutSec, api.AgentInsightAIBudgetMillicents))
	if err != nil {
		return agentstore.Run{}, false, err
	}
	return h.Store.AdmitRun(ctx, agentstore.Admission{AccountID: acct.ID, Agent: name, Version: version, Trigger: "api", Inputs: inputs,
		InputUntrusted: true, Failure: link, Limits: agentstore.PlanLimits(acct.Plan)})
}

// failureInputs is the run's event. Samples are dropped, oldest first, until
// it fits. The link then says what the samples that are left were like.
func failureInputs(group agentstore.RunFailureGroup, evidence agentstore.FailureEvidence, link *agentstore.FailureLink) (json.RawMessage, error) {
	for samples := evidence.Samples; ; samples = samples[:len(samples)-1] {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(failureInput{Group: failureGroupJSON(group), Version: evidence.Version, PromptTemplate: evidence.PromptTemplate, Samples: samples}); err != nil {
			return nil, fmt.Errorf("encode failed runs: %w", err)
		}
		if b.Len() > api.AgentRunInputsMaxBytes && len(samples) > 0 {
			continue
		}
		link.Untrusted, link.HadContent = false, false
		for _, s := range samples {
			link.Untrusted = link.Untrusted || s.Untrusted
			for _, e := range s.Events {
				link.HadContent = link.HadContent || e.Input != "" || e.Output != ""
			}
		}
		return b.Bytes(), nil
	}
}

func failureExplanationJSON(e agentstore.FailureExplanation) api.AgentFailureExplanation {
	out := api.AgentFailureExplanation{ID: e.RunID, GroupID: e.GroupID, State: explanationState(e.State), RequestedAt: e.QueuedAt, StartedAt: e.RunningAt,
		FinishedAt: e.FinishedAt, UntrustedSamples: e.Untrusted, MetadataOnly: !e.HadContent, ModelSpendMillicents: e.ModelSpendMillicents}
	switch out.State {
	case api.IssueExplanationSucceeded:
		answer, err := parseFailureAnswer(e.Result, e.PromptTemplate)
		if err != nil {
			out.State, out.Failure = api.IssueExplanationFailed, unusableAnswer()
			return out
		}
		out.Answer = &answer
	case api.IssueExplanationFailed:
		out.Failure = explanationFailure(e.State, e.OutcomeCode, e.OutcomeMessage, e.ModelFailed)
	}
	return out
}
