package agents_test

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const agentsYAML = `agents:
  - name: triage
    description: PR triage
    harness: { preset: codex }
    prompt: agents/triage.md
    timeout: 5m
    models: { openai: main }
    budget_usd: "0.50"
    tools: { web_fetch: approve, gregale_browse: allow }
    sensitive: [web_fetch]
    tool_calls: 40
    deliver:
      - { type: bucket, bucket: reports }
      - { type: github_comment, field: comment }
`

func manifestWithPrompt(t *testing.T, yaml string) *gregalemanifest.Manifest {
	t.Helper()
	m, err := gregalemanifest.ParseBytes([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ResolveAgents(func(string, int) ([]byte, error) { return []byte("Triage it"), nil }); err != nil {
		t.Fatal(err)
	}
	return m
}

// adr: 20261223120000 §2 — a declared agent resolves to the version the API
// would store, with an explicit policy and with names left to the store.
func TestResolveDeploymentBuildsTheVersion(t *testing.T) {
	store := &fakeStore{}
	h := newHandler(store)
	h.PresetDefaultTools = agents.PresetDefaultTools
	acct := state.Account{ID: "acct", Plan: api.PlanPro}
	pins, prob := h.ResolveDeployment(context.Background(), acct, agentstore.DeployTarget{AppID: "app", Scope: "default"}, manifestWithPrompt(t, agentsYAML))
	if prob != nil || string(pins) != `{"triage":1}` {
		t.Fatalf("pins %s, problem %+v", pins, prob)
	}
	if store.target != (agentstore.DeployTarget{AccountID: "acct", AppID: "app", Scope: "default", MaxOffers: api.AgentOffersPerAccount[api.PlanPro.PlanIndex()]}) || store.maxAgents != api.AgentsPerAccount[api.PlanPro.PlanIndex()] {
		t.Fatalf("target %+v, max %d", store.target, store.maxAgents)
	}
	got := store.declared[0]
	if got.Description != "PR triage" || got.Spec.PromptTemplate != "Triage it" || got.Spec.TimeoutSec != 300 || got.Spec.AIBudgetMillicents != 50_000 {
		t.Fatalf("declared %+v", got)
	}
	want := &api.AgentCapabilityPolicy{Sensitive: []string{"web_fetch"}, Budgets: &api.AgentCapabilityBudgets{ToolCalls: 40}}
	for _, tool := range api.AgentCapabilityTools {
		if mode := map[string]string{"web_fetch": "approve", "gregale_browse": "allow"}[tool]; mode != "" {
			want.Tools = append(want.Tools, api.AgentCapabilityTool{Name: tool, Mode: mode})
		}
	}
	if !reflect.DeepEqual(got.Spec.CapabilityPolicy, want) {
		t.Fatalf("policy %+v, want %+v", got.Spec.CapabilityPolicy, want)
	}
	if got.Spec.Integrations["openai"] != "main" || got.Spec.Deliveries[0].Bucket != "reports" || got.Spec.Deliveries[1].Bucket != "" {
		t.Fatalf("names %+v %+v", got.Spec.Integrations, got.Spec.Deliveries)
	}

	// An agent whose file names no tool gets none, not the presets' default.
	plain := "agents:\n  - { name: plain, harness: { preset: codex }, prompt: p.md }\n"
	if _, prob := h.ResolveDeployment(context.Background(), acct, agentstore.DeployTarget{AppID: "app"}, manifestWithPrompt(t, plain)); prob != nil {
		t.Fatal(prob)
	}
	if p := store.declared[0].Spec.CapabilityPolicy; p != nil {
		t.Fatalf("an agent without tools got %+v", p)
	}
}

func TestResolveDeploymentWithoutAgentsNeedsNoStore(t *testing.T) {
	var h *agents.Handler
	for _, m := range []*gregalemanifest.Manifest{nil, {}} {
		if pins, prob := h.ResolveDeployment(context.Background(), state.Account{}, agentstore.DeployTarget{}, m); prob != nil || string(pins) != "{}" {
			t.Fatalf("pins %s, problem %+v", pins, prob)
		}
	}
	if _, prob := h.ResolveDeployment(context.Background(), state.Account{}, agentstore.DeployTarget{}, manifestWithPrompt(t, agentsYAML)); prob == nil || prob.Status != http.StatusServiceUnavailable {
		t.Fatalf("agents without a store: %+v", prob)
	}
}

func TestResolveDeploymentProblems(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
		detail string
	}{
		{&agentstore.ManagedError{Agent: "triage", App: "shop"}, http.StatusConflict, api.CodeAgentManaged, `"shop"`},
		{&agentstore.UnmanagedError{Agent: "triage"}, http.StatusConflict, api.CodeAgentNameTaken, "through the API"},
		{&agentstore.ReferenceError{Agent: "triage", Kind: "openai AI integration", Name: "main"}, http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "no usable"},
		{&agentstore.ReferenceError{Agent: "triage", Kind: "openai AI integration", Name: "main", Ambiguous: true}, http.StatusUnprocessableEntity, api.CodeAgentIntegrationInvalid, "more than one"},
		{&agentstore.ReferenceError{Agent: "triage", Kind: agentstore.ReferenceBucket, Name: "reports"}, http.StatusUnprocessableEntity, api.CodeAgentBucketNotFound, "reports"},
	} {
		_, prob := newHandler(&fakeStore{err: tc.err}).ResolveDeployment(context.Background(), state.Account{Plan: api.PlanPro},
			agentstore.DeployTarget{AppID: "app"}, manifestWithPrompt(t, agentsYAML))
		if prob == nil || prob.Status != tc.status || prob.Code != tc.code || !strings.Contains(prob.Detail, tc.detail) {
			t.Errorf("%v: %+v", tc.err, prob)
		}
	}
}

// A file asks for kept workspaces as the API does: only once they are released.
func TestResolveDeploymentKeepsWorkspaces(t *testing.T) {
	store, on := &fakeStore{}, false
	h := newHandler(store)
	h.RunWorkspacesEnabled = func(state.Account) bool { return on }
	m := manifestWithPrompt(t, "agents:\n  - { name: plain, harness: { preset: codex }, prompt: p.md, keep_workspace: true }\n")
	acct := state.Account{ID: "acct", Plan: api.PlanPro}
	if _, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m); prob == nil || prob.Code != api.CodeAgentRunWorkspacesUnavailable || !strings.Contains(prob.Detail, "agents.plain") {
		t.Fatalf("kept before the release: %+v", prob)
	}
	on = true
	if _, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m); prob != nil || !store.declared[0].Spec.KeepWorkspace {
		t.Fatalf("problem %+v", prob)
	}

	h.RunCheckpointsEnabled = func(state.Account) bool { return on }
	on = false
	h.RunWorkspacesEnabled = func(state.Account) bool { return true }
	m.Agents[0].Checkpoints = true
	if _, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m); prob == nil || prob.Code != api.CodeAgentRunCheckpointsUnavailable || !strings.Contains(prob.Detail, "agents.plain") {
		t.Fatalf("checkpoints before the release: %+v", prob)
	}
	on = true
	if _, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m); prob != nil || !store.declared[0].Spec.Checkpoints {
		t.Fatalf("problem %+v", prob)
	}
}

// adr: 20261222164500 — amendment 9: a file sells its agent, and the block is
// checked before anything is stored.
func TestResolveDeploymentOffer(t *testing.T) {
	const sold = agentsYAML + "    offer: { title: Triage, price_usd: 0.50, trial_runs: 2 }\n"
	store, asked := &fakeStore{}, api.AgentOfferRequest{}
	h := newHandler(store)
	resolve := func(yaml string) *api.Problem {
		_, prob := h.ResolveDeployment(context.Background(), state.Account{ID: "acct", Plan: api.PlanPro}, agentstore.DeployTarget{AppID: "app"}, manifestWithPrompt(t, yaml))
		return prob
	}
	if prob := resolve(sold); prob == nil || !strings.Contains(prob.Detail, "agents.triage.offer") || store.declared != nil {
		t.Fatalf("an offer where none can be made: %+v", prob)
	}
	h.CheckOffer = func(_ context.Context, _ state.Account, agent string, deployed map[string]*api.AgentOfferRequest) (agentstore.OfferSpec, *api.Problem) {
		asked = *deployed[agent]
		return agentstore.OfferSpec{Title: agent + asked.Title}, nil
	}
	if prob := resolve(sold); prob != nil || *asked.Pricing.PriceMillicents != 50_000 || asked.TrialRuns != 2 || store.declared[0].Spec.Offer.Title != "triageTriage" {
		t.Fatalf("%+v, asked %+v", prob, asked)
	}
	if prob := resolve(agentsYAML); prob != nil || store.declared[0].Spec.Offer != nil {
		t.Fatalf("an agent that is not sold: %+v, %+v", prob, store.declared[0].Spec.Offer)
	}
	h.CheckOffer = func(context.Context, state.Account, string, map[string]*api.AgentOfferRequest) (agentstore.OfferSpec, *api.Problem) {
		return agentstore.OfferSpec{}, api.ErrValidation("no")
	}
	store.declared = nil
	if prob := resolve(sold); prob == nil || store.declared != nil {
		t.Fatalf("a refused offer was stored: %+v", prob)
	}
}

// adr: 20261231150500 §2 — a preset runs in the agent's own image, once every
// agent node supports it.
func TestResolveDeploymentPresetInOwnImage(t *testing.T) {
	store, on := &fakeStore{}, false
	h := newHandler(store)
	h.EnvironmentsEnabled = func(state.Account) bool { return on }
	m := manifestWithPrompt(t, "agents:\n  - { name: plain, harness: { build: agents/plain, preset: codex }, prompt: p.md }\n")
	digest := strings.Repeat("a", 64)
	if err := m.ResolveAgentBuilds(map[string]string{"agents/plain": digest}); err != nil {
		t.Fatal(err)
	}
	acct := state.Account{ID: "acct", Plan: api.PlanPro}
	if _, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m); prob == nil || prob.Code != api.CodeAgentEnvironmentsUnavailable || !strings.Contains(prob.Detail, "agents.plain") {
		t.Fatalf("before the release: %+v", prob)
	}
	on = true
	if _, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m); prob != nil {
		t.Fatalf("problem %+v", prob)
	}
	if got := store.declared[0].Spec.Harness; got.Preset != "codex" || !strings.Contains(got.Image, digest) || len(got.Run) == 0 || got.Models["openai"] == "" {
		t.Fatalf("harness %+v", got)
	}

	// An image with its own command needs no release.
	on = false
	m.Agents[0].Harness.Preset, m.Agents[0].Harness.Run = "", []string{"node", "agent.mjs"}
	if _, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m); prob != nil {
		t.Fatalf("an image without a preset: %+v", prob)
	}
}
