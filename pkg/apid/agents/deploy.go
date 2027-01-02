package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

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
	offers, prob := declaredOffers(m)
	if prob != nil {
		return nil, prob
	}
	declared := make([]agentstore.DeployedAgent, 0, len(m.Agents))
	for i := range m.Agents {
		agent, prob := h.deployedAgent(&m.Agents[i], acct.Plan)
		if prob == nil {
			prob = h.releaseProblem(acct, agent.Spec)
		}
		if prob != nil {
			prob.Detail = fmt.Sprintf("agents.%s: %s", m.Agents[i].Name, prob.Detail)
			return nil, prob
		}
		if agent.Spec.Offer, prob = h.deployedOffer(ctx, acct, m.Agents[i].Name, offers); prob != nil {
			prob.Detail = fmt.Sprintf("agents.%s.offer: %s", m.Agents[i].Name, prob.Detail)
			return nil, prob
		}
		declared = append(declared, agent)
	}
	target.AccountID, target.MaxOffers = acct.ID, api.AgentOffersPerAccount[acct.Plan.PlanIndex()]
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

// releaseProblem refuses a setting that is not released to the account.
func (h *Handler) releaseProblem(acct state.Account, spec agentstore.VersionSpec) *api.Problem {
	return firstProblem(
		h.fanoutProblem(acct, spec.Fanout),
		h.runWorkspaceProblem(acct, spec.KeepWorkspace, spec.Checkpoints),
		h.environmentProblem(acct, spec.Harness),
		h.memoryProblem(acct, spec.Memory != nil),
		h.scoringProblem(acct, spec.Scoring != nil),
		h.outcomeChecksProblem(acct, spec))
}

// declaredOffers is how each agent of the file is sold, nil for one that is
// not (ADR-20261222164500 amendment 9).
func declaredOffers(m *gregalemanifest.Manifest) (map[string]*api.AgentOfferRequest, *api.Problem) {
	offers := make(map[string]*api.AgentOfferRequest, len(m.Agents))
	for _, a := range m.Agents {
		offers[a.Name] = nil
		if a.Offer == nil {
			continue
		}
		in, err := a.Offer.Request()
		if err != nil {
			return nil, api.ErrValidation(fmt.Sprintf("agents.%s.offer: %s", a.Name, err))
		}
		offers[a.Name] = &in
	}
	return offers, nil
}

func (h *Handler) deployedOffer(ctx context.Context, acct state.Account, agent string, offers map[string]*api.AgentOfferRequest) (*agentstore.OfferSpec, *api.Problem) {
	if offers[agent] == nil {
		return nil, nil
	}
	if h.CheckOffer == nil {
		return nil, api.ErrValidation("agent offers are not available on this account yet; remove the block")
	}
	spec, prob := h.CheckOffer(ctx, acct, agent, offers)
	if prob != nil {
		return nil, prob
	}
	return &spec, nil
}

// deployedAgent validates one declared agent as the API validates a version.
// Integrations and buckets stay names; the store resolves them.
func (h *Handler) deployedAgent(a *gregalemanifest.AgentConfig, plan api.Plan) (agentstore.DeployedAgent, *api.Problem) {
	if a.Code != "" {
		return h.codeAgent(a, plan)
	}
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
		PauseDuringModelCalls: a.PauseDuringModelCalls, CapabilityPolicy: declaredPolicy(a),
		RecordContent: a.RecordContent, KeepWorkspace: a.KeepWorkspace, LoopLimit: a.LoopLimit, Checkpoints: a.Checkpoints}
	if m := a.Memory; m != nil {
		in.Memory = &api.AgentMemory{Provider: m.Provider, Model: m.Model}
	}
	if in.Scoring, err = a.AgentScoring(); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	if in.Fanout, err = a.AgentFanout(); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	if in.ResultSchema, err = a.ResultSchemaJSON(); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	inCode := a.Harness.Build == "" && a.Harness.BuildDigest != ""
	if a.Harness.Build != "" || inCode {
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
			if name == "" && !inCode {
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
	if err := namePolicy(spec.CapabilityPolicy, a); err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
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
	if spec.Rollout, err = a.RolloutSettings(); err != nil {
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
			fmt.Sprintf("%s.%s: inbound endpoint %q already starts workflow %q; unbind it, or name another endpoint", manifestSection(bound.Team), bound.Agent, bound.Endpoint, bound.Workflow))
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

// manifestSection is the gregale.yaml section that declares a trigger.
func manifestSection(team bool) string {
	if team {
		return "teams"
	}
	return "agents"
}

func referenceProblem(e *agentstore.ReferenceError) *api.Problem {
	if e.Name == "" {
		return unnamedIntegrationProblem(e)
	}
	detail := fmt.Sprintf("%s.%s: the account has no usable %s named %q", manifestSection(e.Team), e.Agent, e.Kind, e.Name)
	if e.Ambiguous {
		detail = fmt.Sprintf("agents.%s: more than one %s is named %q; rename one", e.Agent, e.Kind, e.Name)
	}
	if e.Kind == agentstore.ReferenceEndpoint {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentEndpointNotFound, "Inbound endpoint not found",
			fmt.Sprintf("%s.%s: the app has no inbound webhook endpoint named %q", manifestSection(e.Team), e.Agent, e.Name))
	}
	if e.Kind == agentstore.ReferenceSecret {
		group, _, _ := strings.Cut(e.Name, "/")
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentSecretNotLinked, "Secret not linked", fmt.Sprintf(
			"agents.%s: secret %s cannot be used: the group must hold the key and be linked to the agent's app; run `gregale secret-group link %s --app <app> --env <environment>`", e.Agent, e.Name, group))
	}
	if e.Kind == agentstore.ReferenceBucket {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentBucketNotFound, "Bucket not found", detail)
	}
	if e.Kind == agentstore.ReferenceIntegration {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Connection integration not usable", detail)
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Model integration not usable", detail)
}

// unnamedIntegrationProblem is an agent in code that relies on the account
// having one integration of its model's provider.
func unnamedIntegrationProblem(e *agentstore.ReferenceError) *api.Problem {
	detail := fmt.Sprintf("agents.%s: the account has no usable %s; add one", e.Agent, e.Kind)
	if e.Ambiguous {
		detail = fmt.Sprintf("agents.%s: the account has more than one %s; name the one to use in the model's integration setting", e.Agent, e.Kind)
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "Model integration not usable", detail)
}
