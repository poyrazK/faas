// adr: 20261223120000
package api_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// Every generated workflow is one the workflow engine accepts, and one a
// customer could not have written.
func TestAgentTriggerWorkflows(t *testing.T) {
	schedule, err := api.NewAgentScheduleTrigger("triage", 1, "0 6 * * 1", "Europe/Istanbul", "", json.RawMessage(`{"note":"{{input}}"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	pull, err := api.NewAgentPullRequestTrigger("triage", 2, "acme/shop", []string{"synchronize", "opened", "opened"}, api.AgentPullRequestFilter{})
	if err != nil {
		t.Fatal(err)
	}
	webhook, err := api.NewAgentWebhookTrigger("triage", 1, "crm", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for want, trigger := range map[string]api.AgentTrigger{
		"gregale.agent.triage.schedule": schedule, "gregale.agent.triage.github-2": pull, "gregale.agent.triage.webhook": webhook,
	} {
		w := trigger.Workflow
		if w.Name != want || api.AgentTriggerAgent(w.Name) != "triage" || w.Steps[0].Agent != "triage" {
			t.Errorf("workflow %q of %q, want %q", w.Name, w.Steps[0].Agent, want)
		}
		if _, err := api.ValidateWorkflowDAG(w, api.PlanHobby); err != nil {
			t.Errorf("%s: %v", want, err)
		}
		if err := api.ValidateWorkflowAuthoredPaths(w); !errors.Is(err, api.ErrWorkflowNameReserved) {
			t.Errorf("%s written by a customer: %v", want, err)
		}
	}
	// Inputs from the file reach the agent as they are, never as a template.
	if string(schedule.Workflow.Trigger.Input) != `{"note":"{{input}}"}` || len(schedule.Workflow.Steps[0].Input) != 0 || schedule.Workflow.Trigger.Overlap != "skip" {
		t.Errorf("schedule %+v", schedule.Workflow)
	}
	if !slices.Equal(pull.EventTypes, []string{"pull_request.opened", "pull_request.synchronize"}) ||
		string(pull.Workflow.Trigger.Filter) != `{"data":{"pull_request":{"fork":false},"repository":{"full_name":"acme/shop"}}}` {
		t.Errorf("pull request %v %s", pull.EventTypes, pull.Workflow.Trigger.Filter)
	}
	forks, err := api.NewAgentPullRequestTrigger("triage", 1, "acme/shop", []string{"opened"}, api.AgentPullRequestFilter{Forks: true})
	if err != nil || string(forks.Workflow.Trigger.Filter) != `{"data":{"repository":{"full_name":"acme/shop"}}}` {
		t.Errorf("forks %v %s", err, forks.Workflow.Trigger.Filter)
	}
}

// adr: 20261231160000 — filters on a pull request become one event filter.
func TestAgentPullRequestFilter(t *testing.T) {
	only := api.AgentPullRequestFilter{Branches: []string{"main", "release/*"}, Labels: []string{"security"}, Authors: []string{"dependabot[bot]"}, SkipDrafts: true}
	pull, err := api.NewAgentPullRequestTrigger("triage", 1, "acme/shop", []string{"opened"}, only)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(pull.Workflow.Trigger.Filter); got != `{"data":{"pull_request":{"author":{"$or":["dependabot[bot]"]},`+
		`"base":{"ref":{"$or":["main",{"$prefix":"release/"}]}},"draft":false,"fork":false,"labels":{"$has":{"$or":["security"]}}},"repository":{"full_name":"acme/shop"}}}` {
		t.Errorf("filter %s", got)
	}
	comment, err := api.NewAgentCommentTrigger("triage", 1, "acme/shop", api.AgentPullRequestFilter{Labels: []string{"ai"}})
	if err != nil || string(comment.Workflow.Trigger.Filter) != `{"data":{"comment":{"agent":"triage"},"pull_request":{"fork":false,"labels":{"$has":{"$or":["ai"]}}},"repository":{"full_name":"acme/shop"}}}` {
		t.Errorf("comment %v %s", err, comment.Workflow.Trigger.Filter)
	}
	for name, bad := range map[string]api.AgentPullRequestFilter{
		"empty list": {Branches: []string{}}, "bare star": {Branches: []string{"*"}}, "inner star": {Branches: []string{"a*b"}},
		"blank label": {Labels: []string{" "}}, "too many": {Authors: make([]string, api.AgentTriggerFilterValuesMax+1)},
	} {
		if _, err := api.NewAgentPullRequestTrigger("triage", 1, "acme/shop", []string{"opened"}, bad); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

// adr: 20261231160000 — an event of the account's bus starts the agent.
func TestAgentEventTrigger(t *testing.T) {
	checkout := &api.AgentCheckout{Repository: "acme/shop", Branch: "main"}
	filter := json.RawMessage(`{"data":{"level":"error"}}`)
	trigger, err := api.NewAgentEventTrigger("fixer", 2, api.IssueEventSource, []string{"issue.created", "issue.regressed"}, filter, checkout)
	if err != nil {
		t.Fatal(err)
	}
	w := trigger.Workflow
	if w.Name != "gregale.agent.fixer.event-2" || w.Trigger.Source != api.IssueEventSource || string(w.Trigger.Filter) != string(filter) ||
		!slices.Equal(trigger.EventTypes, []string{"issue.created", "issue.regressed"}) {
		t.Errorf("trigger %+v of %+v", trigger, w.Trigger)
	}
	if got := string(w.Steps[0].Input); got != `{"checkout":{"branch":"main","repository":"acme/shop"},"input_untrusted":true,`+
		`"inputs":{"data":"{{input.data}}","event_id":"{{input.id}}","event_source":"{{input.source}}","event_type":"{{input.type}}"}}` {
		t.Errorf("input %s", got)
	}
	if _, err := api.ValidateWorkflowDAG(w, api.PlanHobby); err != nil {
		t.Error(err)
	}
	if _, err := api.NewAgentEventTrigger("fixer", 1, "shop.orders", nil, nil, nil); err != nil {
		t.Errorf("the customer's own source: %v", err)
	}
	for _, source := range []string{"", "*", "gregale.*", "shop.*", api.GitHubEventSource, "gregale.inbound.crm", "gregale.nothing"} {
		if _, err := api.NewAgentEventTrigger("fixer", 1, source, nil, nil, nil); err == nil {
			t.Errorf("source %q is accepted", source)
		}
	}
	if _, err := api.NewAgentEventTrigger("fixer", 1, api.IssueEventSource, nil, json.RawMessage(`{"data":{"$regex":"x"}}`), nil); err == nil {
		t.Error("an unknown filter operator is accepted")
	}
}

// adr: 20261231160000 §5 — issues start an agent for people with a role in the
// repository, unless the trigger lets others in, and pushes for named branches.
func TestAgentIssueAndPushTriggers(t *testing.T) {
	members, err := api.NewAgentIssueTrigger("solver", 1, "acme/shop", []string{"reopened", "labeled"}, api.AgentIssueFilter{Labels: []string{"agent"}})
	if err != nil {
		t.Fatal(err)
	}
	anyone, err := api.NewAgentIssueTrigger("solver", 2, "acme/shop", []string{"opened"}, api.AgentIssueFilter{Outsiders: true, Authors: []string{"ada"}})
	if err != nil {
		t.Fatal(err)
	}
	push, err := api.NewAgentPushTrigger("solver", 3, "acme/shop", []string{"main", "release/*"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		trigger api.AgentTrigger
		filter  string
		types   []string
	}{
		{members, `{"data":{"by_member":true,"new_labels":{"$has":{"$or":["agent"]}},"repository":{"full_name":"acme/shop"}}}`, []string{"issues.labeled", "issues.reopened"}},
		{anyone, `{"data":{"issue":{"author":{"$or":["ada"]}},"repository":{"full_name":"acme/shop"}}}`, []string{"issues.opened"}},
		{push, `{"data":{"branch":{"$or":["main",{"$prefix":"release/"}]},"repository":{"full_name":"acme/shop"}}}`, []string{"push.created"}},
	} {
		w := tc.trigger.Workflow
		if string(w.Trigger.Filter) != tc.filter || !slices.Equal(tc.trigger.EventTypes, tc.types) {
			t.Errorf("%s: %v %s", w.Name, tc.trigger.EventTypes, w.Trigger.Filter)
		}
		if _, err := api.ValidateWorkflowDAG(w, api.PlanHobby); err != nil {
			t.Errorf("%s: %v", w.Name, err)
		}
	}
}

func TestParseAgentCheckoutBranch(t *testing.T) {
	if got, err := api.ParseAgentCheckoutBranch("acme/shop@release/2.1"); err != nil || got.Repository != "acme/shop" || got.Branch != "release/2.1" {
		t.Errorf("checkout %+v %v", got, err)
	}
	for _, bad := range []string{"", "acme/shop", "acme/shop@", "acme@main", "acme/shop@a..b", "acme/shop@-x", "acme/shop@{{input}}", "acme/shop@a b", "acme/..@main", "acme/shop@x.lock"} {
		if _, err := api.ParseAgentCheckoutBranch(bad); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
}

// adr: 20261229103500 §4 — only Gregale writes a step that starts a team.
func TestAgentTeamTrigger(t *testing.T) {
	base, err := api.NewAgentWebhookTrigger("notes", 2, "crm", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	trigger, err := api.NewAgentTeamTrigger("notes", 2, base, "")
	if err != nil {
		t.Fatal(err)
	}
	wf := trigger.Workflow
	if wf.Name != "gregale.team.notes.webhook-2" || wf.Steps[0].Team == nil || wf.Steps[0].Team.Overlap != api.AgentTeamOverlapAllow {
		t.Fatalf("workflow %+v", wf)
	}
	if !api.IsAgentTriggerWorkflow(wf.Name) || api.AgentTriggerAgent(wf.Name) != "" || api.AgentTeamTriggerKind(wf.Name) != api.AgentTriggerWebhook || api.AgentTeamTriggerKind("gregale.agent.notes.webhook") != "" {
		t.Fatalf("name %q is not a team trigger's", wf.Name)
	}
	if !api.WorkflowUsesAgentSteps(wf) {
		t.Error("a team step must count as an agent step")
	}
	if err := api.ValidateWorkflowAuthoredPaths(api.WorkflowSpec{Name: "mine", Steps: wf.Steps}); err == nil {
		t.Error("a customer's workflow may not start a team")
	}
	// A release stores the workflow as JSON, and schedd reads it back.
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	var back api.WorkflowSpec
	if err := json.Unmarshal(raw, &back); err != nil || back.Steps[0].Team == nil || *back.Steps[0].Team != *wf.Steps[0].Team {
		t.Fatalf("stored as %s, read as %+v: %v", raw, back, err)
	}
}
