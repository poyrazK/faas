package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// noAgents pins no agent: the source declares none.
var noAgents = json.RawMessage(`{}`)

// ResolveDeployment returns the agent versions a deployment of m pins
// (ADR-20261223120000 §2), making a version for each agent whose content is
// new. The manifest must have passed validation and have its prompts loaded.
func (h *Handler) ResolveDeployment(ctx context.Context, acct state.Account, target agentstore.DeployTarget, m *gregalemanifest.Manifest) (json.RawMessage, *api.Problem) {
	if m == nil || len(m.Agents) == 0 {
		return noAgents, nil
	}
	if h == nil || h.Store == nil {
		return nil, api.ErrCapacity("the agent store is unavailable on this control-plane host")
	}
	declared := make([]agentstore.DeployedAgent, 0, len(m.Agents))
	for i := range m.Agents {
		agent, prob := h.deployedAgent(&m.Agents[i], acct.Plan)
		if prob == nil {
			prob = firstProblem(h.runWorkspaceProblem(acct, agent.Spec.KeepWorkspace), h.outcomeChecksProblem(acct, agent.Spec))
		}
		if prob != nil {
			prob.Detail = fmt.Sprintf("agents.%s: %s", m.Agents[i].Name, prob.Detail)
			return nil, prob
		}
		declared = append(declared, agent)
	}
	target.AccountID = acct.ID
	pins, err := h.Store.ResolveDeployment(ctx, target, declared, api.AgentsPerAccount[acct.Plan.PlanIndex()])
	if err != nil {
		return nil, h.problem(acct, "agent.deploy", err)
	}
	raw, err := json.Marshal(pins)
	if err != nil {
		return nil, h.problem(acct, "agent.deploy", err)
	}
	return raw, nil
}

// deployedAgent validates one declared agent as the API validates a version.
// Integrations and buckets stay names; the store resolves them.
func (h *Handler) deployedAgent(a *gregalemanifest.AgentConfig, plan api.Plan) (agentstore.DeployedAgent, *api.Problem) {
	timeout, err := a.TimeoutSeconds()
	if err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	budget, err := a.BudgetMillicents()
	if err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	in := api.AgentVersionSpec{Harness: api.AgentHarness{Preset: a.Harness.Preset, Run: a.Harness.Run, Models: a.Harness.Models},
		PromptTemplate: a.PromptText, RAMMB: a.RAMMB, TimeoutSec: timeout, AIBudgetMillicents: budget,
		PauseDuringModelCalls: a.PauseDuringModelCalls, CapabilityPolicy: declaredPolicy(a), KeepWorkspace: a.KeepWorkspace}
	if in.ResultSchema, err = a.ResultSchemaJSON(); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	if a.Harness.Build != "" {
		if !agentimage.ValidDigest(a.Harness.BuildDigest) {
			return agentstore.DeployedAgent{}, api.ErrValidation("harness.build: the content of the build folder is unknown")
		}
		in.Harness.Image = agentimage.Ref(a.Harness.BuildDigest)
	}
	// The API's checks want IDs: check with a placeholder, then restore the names.
	placeholder := uuid.Nil.String()
	if len(a.Models) > 0 {
		in.Integrations = make(map[string]string, len(a.Models))
		for provider, name := range a.Models {
			if name == "" {
				return agentstore.DeployedAgent{}, api.ErrValidation(fmt.Sprintf("models.%s must name an AI integration", provider))
			}
			in.Integrations[provider] = placeholder
		}
	}
	for i, d := range a.Deliver {
		delivery := api.AgentDelivery{Type: d.Type, Field: d.Field, Bucket: d.Bucket, Prefix: d.Prefix}
		if d.Type == api.AgentDeliveryBucket {
			if d.Bucket == "" {
				return agentstore.DeployedAgent{}, api.ErrValidation(fmt.Sprintf("deliver[%d].bucket must name one of the app's buckets", i))
			}
			delivery.Bucket = placeholder
		}
		in.Deliveries = append(in.Deliveries, delivery)
	}
	spec, prob := h.versionSpec(in, plan, false)
	if prob != nil {
		return agentstore.DeployedAgent{}, prob
	}
	for provider, name := range a.Models {
		spec.Integrations[provider] = name
	}
	if spec.Triggers, err = a.AgentTriggers(); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	if spec.Tests, err = a.AgentTests(); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	if spec.OutcomeChecks, err = a.AgentOutcomeChecks(); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	for i, d := range a.Deliver {
		spec.Deliveries[i].Bucket = d.Bucket
	}
	return agentstore.DeployedAgent{Name: a.Name, Description: a.Description, Spec: spec}, nil
}

// outcomeChecksProblem refuses outcome checks from an account they are not
// released to, as an unknown key (ADR-20261225110748).
func (h *Handler) outcomeChecksProblem(acct state.Account, spec agentstore.VersionSpec) *api.Problem {
	if len(spec.OutcomeChecks) == 0 || h.OutcomeChecksAllowed != nil && h.OutcomeChecksAllowed(acct) {
		return nil
	}
	return api.ErrValidation(`unknown key "outcome_checks"`)
}

// declaredPolicy is the capability policy of the file. It is always
// explicit, so an agent never gains a tool its file does not name.
func declaredPolicy(a *gregalemanifest.AgentConfig) *api.AgentCapabilityPolicy {
	policy := &api.AgentCapabilityPolicy{Sensitive: slices.Sorted(slices.Values(a.Sensitive))}
	// The catalog's order keeps the version's content independent of the
	// file's key order.
	for _, tool := range api.AgentCapabilityTools {
		if mode, ok := a.Tools[tool]; ok {
			policy.Tools = append(policy.Tools, api.AgentCapabilityTool{Name: tool, Mode: mode})
		}
	}
	if a.ToolCalls != 0 {
		policy.Budgets = &api.AgentCapabilityBudgets{ToolCalls: a.ToolCalls}
	}
	return policy
}

// deployProblem maps the errors of agents managed by an app; nil for any
// other error.
func deployProblem(err error) *api.Problem {
	var managed *agentstore.ManagedError
	var unmanaged *agentstore.UnmanagedError
	var reference *agentstore.ReferenceError
	var bound *agentstore.EndpointBoundError
	switch {
	case errors.As(err, &bound):
		return api.NewProblem(http.StatusConflict, api.CodeWebhookWorkflowConflict, "Webhook workflow conflict",
			fmt.Sprintf("agents.%s: inbound endpoint %q already starts workflow %q; unbind it, or name another endpoint", bound.Agent, bound.Endpoint, bound.Workflow))
	case errors.As(err, &managed):
		return api.NewProblem(http.StatusConflict, api.CodeAgentManaged, "Agent managed by an app",
			fmt.Sprintf("agent %q is managed by the gregale.yaml of app %q; change it there and deploy that app", managed.Agent, managed.App))
	case errors.As(err, &unmanaged):
		return api.NewProblem(http.StatusConflict, api.CodeAgentNameTaken, "Agent name taken",
			fmt.Sprintf("agent %q was made through the API; run `gregale agent adopt %s --app <app>` to let this app manage it, or use another name in gregale.yaml", unmanaged.Agent, unmanaged.Agent))
	case errors.As(err, &reference):
		return referenceProblem(reference)
	case errors.Is(err, agentstore.ErrDevSourceMissing):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentDevSourceMissing, "Working files missing",
			"the working files are not uploaded, or were removed; upload them and start the run again")
	case errors.Is(err, agentstore.ErrNotReleased):
		return api.NewProblem(http.StatusConflict, api.CodeAgentNotReleased, "Agent not released",
			"no live release of the agent's app includes it; deploy the app, or name a version to run")
	case errors.Is(err, agentstore.ErrReleased):
		return api.NewProblem(http.StatusConflict, api.CodeAgentManaged, "Agent managed by an app",
			"the agent is in its app's live release; remove it from gregale.yaml and deploy before deleting it")
	}
	return nil
}

func referenceProblem(e *agentstore.ReferenceError) *api.Problem {
	detail := fmt.Sprintf("agents.%s: the account has no usable %s named %q", e.Agent, e.Kind, e.Name)
	if e.Ambiguous {
		detail = fmt.Sprintf("agents.%s: more than one %s is named %q; rename one", e.Agent, e.Kind, e.Name)
	}
	if e.Kind == agentstore.ReferenceEndpoint {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentEndpointNotFound, "Inbound endpoint not found",
			fmt.Sprintf("agents.%s: the app has no inbound webhook endpoint named %q", e.Agent, e.Name))
	}
	if e.Kind == agentstore.ReferenceBucket {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentBucketNotFound, "Bucket not found", detail)
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Model integration not usable", detail)
}
