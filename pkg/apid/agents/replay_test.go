package agents_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const pastRunID = "7f9c2ba4-0000-4000-8000-000000000000"

func pastRun() *agentstore.Run {
	prompt := "Do it"
	return &agentstore.Run{ID: pastRunID, AgentName: "triage", Trigger: "api", Prompt: &prompt, Inputs: json.RawMessage(`{"n":1}`),
		Checkout: &agentstore.Checkout{Repository: "acme/shop", Commit: strings.Repeat("1", 40), InstallationID: 5},
		GitHub:   &agentstore.GitHubTarget{Repository: "acme/shop", Number: 7, InstallationID: 5}}
}

// adr: 20261223120000 §10 — a replay starts from what the past run started
// from, and may act no more than a test run.
func TestReplayRun(t *testing.T) {
	manifest := agentsYAML + "    keep_workspace: true\n    checkpoints: true\n"
	f := &fakeDevStore{fakeStore: fakeStore{run: pastRun()}, untrusted: true}
	w := postDevRun(t, f, "triage", api.CreateAgentDevRunRequest{Manifest: manifest, Prompt: "New", ReplayOf: pastRunID})
	if w.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	a := f.admission
	if a.Prompt == nil || *a.Prompt != "Do it" || string(a.Inputs) != `{"n":1}` || a.Checkout == nil || a.Checkout.Repository != "acme/shop" || !a.InputUntrusted || a.TenantID != "" {
		t.Fatalf("admission %+v", a)
	}
	if a.GitHub == nil || *a.GitHub != (agentstore.GitHubTarget{Repository: "acme/shop", Number: 7}) || a.Checkout.InstallationID != 0 {
		t.Fatalf("the replay wants its pull request and today's installation: %+v, %+v", a.GitHub, a.Checkout)
	}
	got := f.declared[0].Spec
	if got.KeepWorkspace || got.Checkpoints {
		t.Error("a hidden run keeps a workspace that nothing can continue")
	}
	if got.PromptTemplate != "New" || len(got.Deliveries) != 0 || got.CapabilityPolicy.Mode("web_fetch") != api.AgentCapabilityDeny {
		t.Fatalf("spec %+v, policy %+v", got, got.CapabilityPolicy)
	}
}

func TestReplayRefusals(t *testing.T) {
	good := api.CreateAgentDevRunRequest{Manifest: agentsYAML, Prompt: "New", ReplayOf: pastRunID}
	for name, tc := range map[string]struct {
		request func(*api.CreateAgentDevRunRequest)
		run     func(*agentstore.Run)
		want    string
	}{
		"not a run ID":  {request: func(r *api.CreateAgentDevRunRequest) { r.ReplayOf = "x" }, want: "must be a run ID"},
		"own inputs":    {request: func(r *api.CreateAgentDevRunRequest) { r.Inputs = json.RawMessage(`{}`) }, want: "replay_of"},
		"deliveries":    {request: func(r *api.CreateAgentDevRunRequest) { r.Deliver = true }, want: "no deliveries"},
		"another agent": {run: func(r *agentstore.Run) { r.AgentName = "other" }, want: "not \\\"triage"},
		"continued":     {run: func(r *agentstore.Run) { r.ContinuedFrom = pastRunID }, want: "continued"},
		"dev run":       {run: func(r *agentstore.Run) { r.Trigger = api.AgentRunTriggerDev }, want: "dev run"},
	} {
		t.Run(name, func(t *testing.T) {
			body, run := good, pastRun()
			if tc.request != nil {
				tc.request(&body)
			}
			if tc.run != nil {
				tc.run(run)
			}
			f := &fakeDevStore{fakeStore: fakeStore{run: run}}
			w := postDevRun(t, f, "triage", body)
			if w.Code/100 != 4 || f.admitted != 0 || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("status %d, admitted %d: %s", w.Code, f.admitted, w.Body)
			}
		})
	}
}

func TestGetRunInputs(t *testing.T) {
	store := &fakeStore{run: pastRun()}
	w := serve(newHandler(store).GetRunInputs, api.PlanPro, http.MethodGet, "/v1/agent-runs/"+pastRunID+"/inputs", "", map[string]string{"id": pastRunID})
	var got api.AgentRunInputs
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.Prompt == nil || *got.Prompt != "Do it" || string(got.Inputs) != `{"n":1}` {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}
