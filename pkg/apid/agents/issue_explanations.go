// adr: 20261223090000
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// IssueRunStore is the state issue explanations need besides Store;
// *agentstore.Store implements it.
type IssueRunStore interface {
	ModelIntegrations(ctx context.Context, accountID string, limit int) ([]agentstore.ModelIntegration, error)
	IssueRuns(ctx context.Context, accountID, appID string, issueIDs []string, runID string, limit int) ([]agentstore.IssueRun, error)
}

// IssueToExplain is an authorized issue with its bounded evidence.
type IssueToExplain struct {
	AppID string
	Input issues.ExplanationInput
	// Repository and Commit are the failing release's source; empty when the
	// app has no connected repository.
	Repository     string
	InstallationID int64
	Commit         string
}

// explainerPresets is the harness for each provider. claude-code is left out:
// its terms need each end user's own credential (ADR-20261027090010 §7).
var explainerPresets = map[string]string{api.AgentModelOpenAI: "codex", api.AgentModelAnthropic: "opencode"}

const explainerAgentPrefix = api.IssueExplainerAgentPrefix

// DecodeExplanationRequest reads the optional request body.
func DecodeExplanationRequest(w http.ResponseWriter, r *http.Request) (api.CreateIssueExplanationRequest, bool) {
	var body api.CreateIssueExplanationRequest
	if r.ContentLength == 0 {
		return body, true
	}
	if !httpkit.DecodeJSONLimit(w, r, &body, api.IssueExplanationRequestMaxBytes) {
		return body, false
	}
	if body.IntegrationID != "" {
		id, err := uuid.Parse(body.IntegrationID)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("integration_id must be an AI gateway integration ID"))
			return body, false
		}
		body.IntegrationID = id.String()
	}
	return body, true
}

// ExplainIssue admits the run that explains an issue. An unfinished
// explanation of the same issue answers 200 instead of starting another.
func (h *Handler) ExplainIssue(w http.ResponseWriter, r *http.Request, acct state.Account, body api.CreateIssueExplanationRequest, issue IssueToExplain) {
	ctx := r.Context()
	store, ok := h.issueRuns(w)
	if !ok {
		return
	}
	integration, prob := h.explainerIntegration(ctx, store, acct, body.IntegrationID)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	name, version, err := h.ensureExplainer(ctx, acct, explainerAgentPrefix+integration.ID[:8], "Explains Gregale Issues on request. Managed by Gregale.",
		explainerSpec(integration, issues.ExplanationPrompt, api.IssueExplanationTimeoutSec, api.IssueExplanationAIBudgetMillicents))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.explain_issue", err))
		return
	}
	admission, err := explanationAdmission(acct, issue, body.Source == nil || *body.Source)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.explain_issue", err))
		return
	}
	admission.Agent, admission.Version = name, version
	run, existing, err := h.Store.AdmitRun(ctx, admission)
	if errors.Is(err, agentstore.ErrCheckoutUnavailable) {
		// The repository's installation is gone: explain from the evidence.
		issue.Commit = ""
		if admission, err = explanationAdmission(acct, issue, false); err == nil {
			admission.Agent, admission.Version = name, version
			run, existing, err = h.Store.AdmitRun(ctx, admission)
		}
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.explain_issue", err))
		return
	}
	status := http.StatusOK
	if !existing {
		status = http.StatusAccepted
		h.Audit(ctx, "issue.explanation_requested", acct.ID, map[string]any{"run_id": run.ID, "app_id": issue.AppID,
			"issue_id": issue.Input.ID, "source": admission.Checkout != nil})
	}
	h.writeExplanation(w, r, acct, store, issue.AppID, []string{issue.Input.ID}, run.ID, status)
}

// ListIssueExplanations answers the newest explanations of issueIDs.
func (h *Handler) ListIssueExplanations(w http.ResponseWriter, r *http.Request, acct state.Account, appID string, issueIDs []string) {
	store, ok := h.issueRuns(w)
	if !ok {
		return
	}
	runs, err := store.IssueRuns(r.Context(), acct.ID, appID, issueIDs, "", api.IssueExplanationListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.explain_issue", err))
		return
	}
	out := api.IssueExplanationList{Items: make([]api.IssueExplanation, 0, len(runs))}
	for _, run := range runs {
		out.Items = append(out.Items, explanationJSON(run))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetIssueExplanation answers one explanation of issueIDs.
func (h *Handler) GetIssueExplanation(w http.ResponseWriter, r *http.Request, acct state.Account, appID string, issueIDs []string, id string) {
	store, ok := h.issueRuns(w)
	if !ok {
		return
	}
	h.writeExplanation(w, r, acct, store, appID, issueIDs, strings.ToLower(id), http.StatusOK)
}

func (h *Handler) writeExplanation(w http.ResponseWriter, r *http.Request, acct state.Account, store IssueRunStore, appID string, issueIDs []string, id string, status int) {
	runs, err := store.IssueRuns(r.Context(), acct.ID, appID, issueIDs, id, 1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.explain_issue", err))
		return
	}
	if len(runs) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeIssueExplanationNotFound, "Explanation not found",
			"the issue has no such explanation, or it was erased"))
		return
	}
	httpkit.WriteJSON(w, status, explanationJSON(runs[0]))
}

func (h *Handler) issueRuns(w http.ResponseWriter) (IssueRunStore, bool) {
	store, ok := h.Store.(IssueRunStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issue explanations are unavailable on this control-plane host"))
	}
	return store, ok
}

// explainerIntegration is the named integration, or the account's only one.
func (h *Handler) explainerIntegration(ctx context.Context, store interface {
	ModelIntegrations(ctx context.Context, accountID string, limit int) ([]agentstore.ModelIntegration, error)
}, acct state.Account, id string) (agentstore.ModelIntegration, *api.Problem) {
	list, err := store.ModelIntegrations(ctx, acct.ID, api.IssueExplanationIntegrationsMax)
	if err != nil {
		return agentstore.ModelIntegration{}, h.problem(acct, "agent_run.explain_issue", err)
	}
	if id == "" && len(list) == 1 {
		return list[0], nil
	}
	var names []string
	for _, i := range list {
		if i.ID == id {
			return i, nil
		}
		names = append(names, fmt.Sprintf("%s (%s)", i.Name, i.ID))
	}
	detail := "integration_id is not one of the account's enabled OpenAI or Anthropic AI integrations"
	switch {
	case len(list) == 0:
		detail = "add an OpenAI or Anthropic AI integration with your own key first; its provider bills the model calls"
	case id == "":
		detail = "the account has several AI integrations; name one in integration_id: " + strings.Join(names[:min(len(names), 10)], ", ")
	}
	return agentstore.ModelIntegration{}, api.NewProblem(http.StatusUnprocessableEntity, api.CodeIssueExplanationIntegration,
		"Model integration needed", detail)
}

// ensureExplainer returns the explainer agent of that name at a version that
// matches want exactly. An agent whose latest version was edited gets
// a new version, so an edit never gives an explanation run a tool.
func (h *Handler) ensureExplainer(ctx context.Context, acct state.Account, name, description string, want agentstore.VersionSpec) (string, int, error) {
	_, latest, err := h.Store.Agent(ctx, acct.ID, name)
	if errors.Is(err, agentstore.ErrNotFound) {
		maxAgents := api.AgentsPerAccount[acct.Plan.PlanIndex()]
		_, created, createErr := h.Store.CreateAgent(ctx, acct.ID, name, description, want, maxAgents)
		if !errors.Is(createErr, agentstore.ErrNameTaken) {
			return name, created.Version, createErr
		}
		_, latest, err = h.Store.Agent(ctx, acct.ID, name) // Another request created it.
	}
	if err != nil {
		return "", 0, err
	}
	if sameExplainer(latest.VersionSpec, want) {
		return name, latest.Version, nil
	}
	_, added, err := h.Store.AddVersion(ctx, acct.ID, name, want, api.AgentVersionsPerAgent[acct.Plan.PlanIndex()])
	return name, added.Version, err
}

func explainerSpec(integration agentstore.ModelIntegration, prompt string, timeoutSec int, budgetMillicents int64) agentstore.VersionSpec {
	return agentstore.VersionSpec{
		Harness:            withPresetDefaults(agentstore.Harness{Preset: explainerPresets[integration.Provider]}),
		PromptTemplate:     prompt,
		RAMMB:              explainerRAMMB(integration.Provider),
		TimeoutSec:         timeoutSec,
		Integrations:       map[string]string{integration.Provider: integration.ID},
		AIBudgetMillicents: budgetMillicents,
	}
}

func explainerRAMMB(provider string) int {
	preset, _ := agentpresets.Lookup(explainerPresets[provider])
	return preset.DefaultRAMMB
}

// sameExplainer compares every field that decides what a run may do. A
// stored policy with no tools is the same as none.
func sameExplainer(have, want agentstore.VersionSpec) bool {
	if p := have.CapabilityPolicy; p != nil && !reflect.DeepEqual(*p, api.AgentCapabilityPolicy{}) {
		return false
	}
	return len(have.Deliveries) == 0 && have.Harness.Preset == want.Harness.Preset && have.Harness.Image == "" &&
		reflect.DeepEqual(have.Harness.Run, want.Harness.Run) && reflect.DeepEqual(have.Harness.Models, want.Harness.Models) &&
		have.PromptTemplate == want.PromptTemplate && have.RAMMB == want.RAMMB && have.TimeoutSec == want.TimeoutSec &&
		reflect.DeepEqual(have.Integrations, want.Integrations) && have.AIBudgetMillicents == want.AIBudgetMillicents &&
		have.NoModelWaitPause == want.NoModelWaitPause &&
		reflect.DeepEqual(have.Fanout, want.Fanout) &&
		// Any of these would keep what an explanation read after its run.
		!have.RecordContent && !have.KeepWorkspace && have.Memory == nil && have.Scoring == nil && len(have.ResultSchema) == 0
}

func explanationAdmission(acct state.Account, issue IssueToExplain, source bool) (agentstore.Admission, error) {
	input := issue.Input
	a := agentstore.Admission{AccountID: acct.ID, Trigger: "api", InputUntrusted: true, Limits: agentstore.PlanLimits(acct.Plan),
		// The day's limit and the answer are those of one run.
		Fanout: &api.AgentFanout{Count: 1},
		Issue:  &agentstore.IssueLink{AppID: issue.AppID, IssueID: input.ID, PerDay: api.IssueExplanationsPerDay[acct.Plan.PlanIndex()]}}
	if input.Latest != nil {
		a.Issue.DeploymentID = input.Latest.DeploymentID
	}
	if source && issue.Repository != "" && issue.Commit != "" {
		checkout, prob := validCheckout(api.AgentCheckout{Repository: issue.Repository, Commit: issue.Commit, InstallationID: issue.InstallationID})
		if prob == nil {
			a.Checkout, input.SourceCommit = &checkout, checkout.Commit
		}
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return a, fmt.Errorf("encode issue evidence: %w", err)
	}
	if len(raw) > api.AgentRunInputsMaxBytes {
		return a, fmt.Errorf("issue evidence is %d bytes", len(raw))
	}
	a.Inputs = raw
	return a, nil
}

func explanationJSON(run agentstore.IssueRun) api.IssueExplanation {
	out := api.IssueExplanation{ID: run.RunID, IssueID: run.IssueID, RequestedAt: run.QueuedAt, StartedAt: run.RunningAt,
		FinishedAt: run.FinishedAt, DeploymentID: run.DeploymentID, SourceCommit: run.CheckoutCommit, ModelSpendMillicents: run.ModelSpendMillicents}
	var input struct {
		Omitted []string `json:"omitted"`
	}
	_ = json.Unmarshal(run.Inputs, &input)
	out.Omitted = input.Omitted
	switch out.State = explanationState(run.State); out.State {
	case api.IssueExplanationSucceeded:
		answer, err := issues.ParseExplanation(run.Result, run.Inputs)
		if err != nil {
			out.State, out.Failure = api.IssueExplanationFailed, unusableAnswer()
			return out
		}
		out.Answer = &answer
	case api.IssueExplanationFailed:
		out.Failure = explanationFailure(run.State, run.OutcomeCode, run.OutcomeMessage, run.ModelFailed)
	}
	return out
}

// explanationState is the reader's state of an explanation's run.
func explanationState(runState string) string {
	switch runState {
	case agentstore.StateQueued:
		return api.IssueExplanationQueued
	case agentstore.StateStarting, agentstore.StateRunning, agentstore.StateVerifying, agentstore.StateDelivering:
		return api.IssueExplanationRunning
	case agentstore.StateCancelled:
		return api.IssueExplanationCancelled
	case agentstore.StateSucceeded:
		return api.IssueExplanationSucceeded
	}
	return api.IssueExplanationFailed
}

// explanationFailure says why an explanation has no answer. modelFailed: no
// call to the owner's model integration worked. The message then says why the
// last one failed, when the gateway could tell (ADR-20261224190100 amendment 1).
func explanationFailure(runState, code, message string, modelFailed bool) *api.AgentRunOutcome {
	if modelFailed && (code == "" || code == api.AgentOutcomeModelRefused || code == api.AgentOutcomeModelCallFailed) {
		said := "Every call to the model provider failed. Check that the model integration's key is valid and has credit. The run's log has the provider's error."
		if message != "" {
			said += " In the gateway's words: " + message
		}
		return &api.AgentRunOutcome{Code: "model_unavailable", Message: said}
	}
	if code == "" {
		code = runState
	}
	return &api.AgentRunOutcome{Code: code, Message: message}
}

func unusableAnswer() *api.AgentRunOutcome {
	return &api.AgentRunOutcome{Code: "answer_unusable", Message: "The run finished without a usable answer. Its log is in the agent run's outputs."}
}
