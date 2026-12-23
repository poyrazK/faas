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
	schedule, err := api.NewAgentScheduleTrigger("triage", 1, "0 6 * * 1", "Europe/Istanbul", "", json.RawMessage(`{"note":"{{input}}"}`))
	if err != nil {
		t.Fatal(err)
	}
	pull, err := api.NewAgentPullRequestTrigger("triage", 2, "acme/shop", []string{"synchronize", "opened", "opened"}, false)
	if err != nil {
		t.Fatal(err)
	}
	webhook, err := api.NewAgentWebhookTrigger("triage", 1, "crm", nil)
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
	forks, err := api.NewAgentPullRequestTrigger("triage", 1, "acme/shop", []string{"opened"}, true)
	if err != nil || string(forks.Workflow.Trigger.Filter) != `{"data":{"repository":{"full_name":"acme/shop"}}}` {
		t.Errorf("forks %v %s", err, forks.Workflow.Trigger.Filter)
	}
}
