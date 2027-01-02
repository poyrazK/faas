// adr: 20261027090010 — signed webhooks and GitHub pull requests start automations
// whose agent step admits a run from the triggering event.
package sched_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// deployAgentWorkflow deploys one workflow for a new Pro account's app.
func deployAgentWorkflow(t *testing.T, store state.Store, workflow string) state.App {
	t.Helper()
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "agent-trigger-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc",
		Status: state.DeployPending, Workflows: json.RawMessage(`[` + workflow + `]`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, deployment.ID); err != nil {
		t.Fatal(err)
	}
	return app
}

// admitPublishedWorkflow routes the one published event to its one workflow
// recipient and returns the run.
func admitPublishedWorkflow(t *testing.T, store state.Store) string {
	t.Helper()
	ctx := context.Background()
	work, err := store.(state.PublishedEventWorkStore).ClaimDuePublishedEvent(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(work.RecipientSnapshot) != 1 {
		t.Fatalf("recipients %+v", work.RecipientSnapshot)
	}
	runID, err := store.(state.EventWorkflowStore).AdmitEventWorkflow(ctx, work.ID, work.ClaimToken, work.RecipientSnapshot[0].ID)
	if err != nil || runID == "" {
		t.Fatalf("admit %q %v", runID, err)
	}
	return runID
}

func runAgentStep(t *testing.T, store state.Store, runID string) *fakeAgents {
	t.Helper()
	return startAgentStep(t, store, runID, "review")
}

func startAgentStep(t *testing.T, store state.Store, runID, step string) *fakeAgents {
	t.Helper()
	ctx := context.Background()
	agents := &fakeAgents{}
	orchestrator := sched.NewWorkflowOrchestrator(store, &recordingExecutor{}, nil, nil, nil).WithAgents(agents)
	if err := orchestrator.DispatchTick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := orchestrator.AdvanceWorkflowRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if len(agents.admissions) != 1 {
		t.Fatalf("admissions %d", len(agents.admissions))
	}
	if got := stepStatus(t, store, runID, step); got != state.WorkflowStepStatusAwaitingEvent {
		t.Fatalf("%s %s", step, got)
	}
	return agents
}

func TestSignedWebhookStartsAgentStep(t *testing.T) {
	sched.GuardOrchestrationStores(t, func(t *testing.T, store state.Store) {
		ctx := context.Background()
		app := deployAgentWorkflow(t, store, `{"name":"review-order","steps":[{"name":"review","agent":"order-review",`+
			`"input":{"inputs":{"order":"{{input.data.order_id}}","event":"{{input.type}}"}}}]}`)
		endpoint, err := store.(state.InboundWebhookStore).CreateInboundWebhookEndpointIfUnderQuota(ctx, state.InboundWebhookEndpoint{
			AppID: app.ID, AccountID: app.AccountID, Name: "orders", Provider: state.InboundWebhookProviderGeneric, DeliveryPath: "/",
			TokenHash: bytes.Repeat([]byte{9}, 32), SigningSecretSealed: []byte("sealed"), Enabled: true}, api.MustLimitsFor(api.PlanPro))
		if err != nil {
			t.Fatal(err)
		}
		starts := store.(state.WebhookWorkflowStore)
		if _, err := starts.SaveWebhookWorkflowBinding(ctx, state.WebhookWorkflowBindingOptions{EndpointID: endpoint.ID,
			AppID: app.ID, AccountID: app.AccountID, WorkflowName: "review-order", EventType: "order.*"}); err != nil {
			t.Fatal(err)
		}
		receipt, handled, err := starts.AcceptVerifiedWebhookWorkflow(ctx, endpoint, "evt_order_1", "order.paid",
			json.RawMessage(`{"order_id":"ord_1"}`), true)
		if err != nil || !handled || receipt.Status != "accepted" {
			t.Fatalf("accept %+v %v %v", receipt, handled, err)
		}
		a := runAgentStep(t, store, admitPublishedWorkflow(t, store)).admissions[0]
		if a.Agent != "order-review" || string(a.Inputs) != `{"event":"order.paid","order":"ord_1"}` || a.AccountID != app.AccountID {
			t.Fatalf("admission %+v inputs %s", a, a.Inputs)
		}
	})
}

func TestGitHubPullRequestStartsAgentStep(t *testing.T) {
	sched.GuardOrchestrationStores(t, func(t *testing.T, store state.Store) {
		ctx := context.Background()
		app := deployAgentWorkflow(t, store, `{"name":"triage","trigger":{"type":"event","source":"gregale.github",`+
			`"event_type":"pull_request.*","filter":{"data":{"pull_request":{"fork":false}}}},"steps":[{"name":"review","agent":"pr-triage",`+
			`"input":{"inputs":{"title":"{{input.data.pull_request.title}}"},`+
			`"github":{"repository":"{{input.data.repository.full_name}}","number":"{{input.data.pull_request.number}}"},`+
			`"checkout":{"repository":"{{input.data.repository.full_name}}","commit":"{{input.data.pull_request.head.sha}}"}}}]}`)
		head := strings.Repeat("c", 40)
		data, err := json.Marshal(api.GitHubPullRequestEvent{Action: "opened", InstallationID: 7,
			Repository: api.GitHubEventRepository{FullName: "octo/api"},
			PullRequest: api.GitHubEventPullRequest{Number: 42, Title: "Fix the thing", State: "open",
				Head: api.GitHubEventRef{Ref: "fix", SHA: head, Repository: "octo/api"}, Base: api.GitHubEventRef{Ref: "main", SHA: strings.Repeat("d", 40)}}})
		if err != nil {
			t.Fatal(err)
		}
		envelope, err := (eventcontract.Envelope{ID: uuid.NewString(), Source: api.GitHubEventSource, Type: "pull_request.opened", Data: data}).
			Normalize(app.AccountID, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(envelope)
		if _, err := store.(state.GitHubEventStore).AcceptPublishedEvent(ctx, "githubd", app.AccountID, payload); err != nil {
			t.Fatal(err)
		}
		a := runAgentStep(t, store, admitPublishedWorkflow(t, store)).admissions[0]
		if a.Agent != "pr-triage" || string(a.Inputs) != `{"title":"Fix the thing"}` ||
			a.GitHub == nil || a.GitHub.Repository != "octo/api" || a.GitHub.Number != 42 ||
			a.Checkout == nil || a.Checkout.Repository != "octo/api" || a.Checkout.Commit != head {
			t.Fatalf("admission %+v github %+v checkout %+v", a, a.GitHub, a.Checkout)
		}
	})
}

// adr: 20261223120000 §4 — the workflows generated from an agent's triggers
// render to a run request that is marked as untrusted input.
func TestGeneratedAgentTriggersRender(t *testing.T) {
	head := strings.Repeat("c", 40)
	pull, err := api.NewAgentPullRequestTrigger("triage", 1, "octo/api", []string{"opened"}, api.AgentPullRequestFilter{})
	if err != nil {
		t.Fatal(err)
	}
	pullData, err := json.Marshal(api.GitHubPullRequestEvent{Action: "opened", InstallationID: 7, Repository: api.GitHubEventRepository{FullName: "octo/api"},
		PullRequest: api.GitHubEventPullRequest{Number: 42, State: "open", Head: api.GitHubEventRef{Ref: "fix", SHA: head},
			Base: api.GitHubEventRef{Ref: "main", SHA: strings.Repeat("d", 40)}}})
	if err != nil {
		t.Fatal(err)
	}
	comment, err := api.NewAgentCommentTrigger("triage", 1, "octo/api", api.AgentPullRequestFilter{})
	if err != nil {
		t.Fatal(err)
	}
	// A request that looks like a template reaches the agent as written.
	const request = "fix {{input.id}}\n\"quoted\""
	commentData, err := json.Marshal(api.GitHubPullRequestCommentEvent{InstallationID: 7, Repository: api.GitHubEventRepository{FullName: "octo/api"},
		PullRequest: api.GitHubEventPullRequest{Number: 42, State: "open", Head: api.GitHubEventRef{Ref: "fix", SHA: head},
			Base: api.GitHubEventRef{Ref: "main", SHA: strings.Repeat("d", 40)}}, Comment: api.GitHubEventComment{ID: 9, Author: "ada", Agent: "triage", Request: request}})
	if err != nil {
		t.Fatal(err)
	}
	webhook, err := api.NewAgentWebhookTrigger("triage", 1, "crm", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	main := &api.AgentCheckout{Repository: "octo/api", Branch: "main"}
	event, err := api.NewAgentEventTrigger("triage", 1, api.IssueEventSource, []string{"issue.created"}, nil, main)
	if err != nil {
		t.Fatal(err)
	}
	issues, err := api.NewAgentIssueTrigger("triage", 1, "octo/api", []string{"opened"}, api.AgentIssueFilter{})
	if err != nil {
		t.Fatal(err)
	}
	issueData, err := json.Marshal(api.GitHubIssueEvent{Action: "opened", InstallationID: 7, Repository: api.GitHubEventRepository{ID: 1, FullName: "octo/api", DefaultBranch: "main"},
		Issue: api.GitHubEventIssue{Number: 42, Title: "Broken", Body: request, State: "open", Author: "ada"}, ByMember: true})
	if err != nil {
		t.Fatal(err)
	}
	push, err := api.NewAgentPushTrigger("triage", 1, "octo/api", []string{"main"})
	if err != nil {
		t.Fatal(err)
	}
	pushData, err := json.Marshal(api.GitHubPushEvent{InstallationID: 7, Repository: api.GitHubEventRepository{ID: 1, FullName: "octo/api"}, Branch: "main", HeadSHA: head})
	if err != nil {
		t.Fatal(err)
	}
	// What looks like a template in the file's inputs reaches the agent as
	// written, with a checkout too.
	schedule, err := api.NewAgentScheduleTrigger("triage", 1, "0 6 * * *", "", "", json.RawMessage(`{"note":"{{input.id}}"}`), main)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		trigger      api.AgentTrigger
		source, kind string
		data         json.RawMessage
		inputs       map[string]any
	}{
		{pull, api.GitHubEventSource, "pull_request.opened", pullData, map[string]any{"action": "opened", "repository": "octo/api", "number": 42.0,
			"title": "", "draft": false, "head_ref": "fix", "head_sha": head, "base_ref": "main", "base_sha": strings.Repeat("d", 40)}},
		{comment, api.GitHubEventSource, api.GitHubPullRequestCommentEventType, commentData, map[string]any{"action": "commented", "repository": "octo/api", "number": 42.0,
			"title": "", "draft": false, "head_ref": "fix", "head_sha": head, "base_ref": "main", "base_sha": strings.Repeat("d", 40),
			"comment": map[string]any{"id": 9.0, "author": "ada", "request": request}}},
		{webhook, "gregale.inbound.generic.x", "deal.won", json.RawMessage(`{"deal":{"id":7}}`), map[string]any{"event_id": "evt-1", "event_type": "deal.won",
			"data": map[string]any{"deal": map[string]any{"id": 7.0}}}},
		{event, api.IssueEventSource, "issue.created", json.RawMessage(`{"issue_id":"i-1"}`), map[string]any{"event_id": "evt-1", "event_type": "issue.created",
			"event_source": api.IssueEventSource, "data": map[string]any{"issue_id": "i-1"}}},
		{issues, api.GitHubEventSource, "issues.opened", issueData, map[string]any{"action": "opened", "repository": "octo/api", "number": 42.0,
			"title": "Broken", "body": request, "author": "ada"}},
		{push, api.GitHubEventSource, api.GitHubPushAutomationEventType, pushData, map[string]any{"repository": "octo/api", "branch": "main", "head_sha": head}},
		{schedule, "", api.AgentTriggerSchedule, nil, map[string]any{"note": "{{input.id}}"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			store := state.NewMemStore()
			workflow, err := json.Marshal(tc.trigger.Workflow)
			if err != nil {
				t.Fatal(err)
			}
			app := deployAgentWorkflow(t, store, string(workflow))
			input, err := json.Marshal(map[string]any{"id": "evt-1", "source": tc.source, "type": tc.kind, "data": tc.data})
			if err != nil {
				t.Fatal(err)
			}
			if tc.trigger.Kind == api.AgentTriggerSchedule {
				input = tc.trigger.Workflow.Trigger.Input // as schedd admits it
			}
			run := &state.WorkflowRun{AppID: app.ID, WorkflowName: tc.trigger.Workflow.Name, Input: input, DefinitionSnapshot: workflow}
			if err := store.CreateWorkflowRun(context.Background(), run); err != nil {
				t.Fatal(err)
			}
			a := startAgentStep(t, store, run.ID, "agent").admissions[0]
			var inputs map[string]any
			if err := json.Unmarshal(a.Inputs, &inputs); err != nil || !reflect.DeepEqual(inputs, tc.inputs) {
				t.Fatalf("inputs %s %v", a.Inputs, err)
			}
			if a.Agent != "triage" || a.InputUntrusted != (tc.trigger.Kind != api.AgentTriggerSchedule) {
				t.Fatalf("admission %+v", a)
			}
			if asked := tc.kind == api.GitHubPullRequestCommentEventType; a.FollowUp != asked || asked && (a.Prompt == nil ||
				*a.Prompt != "@ada asked this in a comment on the pull request:\n\n"+request) {
				t.Fatalf("follow up %v, prompt %v", a.FollowUp, a.Prompt)
			}
			if tc.kind == api.GitHubPushAutomationEventType {
				if a.GitHub != nil || a.Checkout == nil || a.Checkout.Commit != head || a.Checkout.Branch != "main" {
					t.Fatalf("push: github %+v checkout %+v", a.GitHub, a.Checkout)
				}
				return
			}
			if tc.kind == "issues.opened" && (a.GitHub == nil || a.GitHub.Number != 42) {
				t.Fatalf("issue: github %+v", a.GitHub)
			}
			if fixed := tc.kind == "issues.opened" || tc.trigger.Kind == api.AgentTriggerSchedule || tc.trigger.Kind == api.AgentTriggerEvent; fixed && (a.Checkout == nil || a.Checkout.Branch != "main" || a.Checkout.Commit != "") {
				t.Fatalf("checkout %+v", a.Checkout)
			}
			if github := tc.trigger.Kind == api.AgentTriggerGitHub && tc.kind != "issues.opened"; tc.kind != "issues.opened" && (github != (a.GitHub != nil) || github && (a.GitHub.Number != 42 || a.Checkout.Commit != head)) {
				t.Fatalf("github %+v checkout %+v", a.GitHub, a.Checkout)
			}
		})
	}
}
