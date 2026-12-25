package storedworkflowtemplates_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storedworkflowtemplates"
	"gopkg.in/yaml.v3"
)

func TestStartersSimulateCompletely(t *testing.T) {
	for _, name := range storedworkflowtemplates.Names {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), name)
			files, err := storedworkflowtemplates.Materialize(name, dir)
			expectedFiles := 6
			switch name {
			case "approval-flow", "alert-incident-io", "customer-health-slack", "customer-upgrade-slack":
				expectedFiles = 8
			case "issue-resolved-notify-customers":
				expectedFiles = 5
			}
			if err != nil || len(files) != expectedFiles {
				t.Fatalf("materialize: %v %v", files, err)
			}
			read := func(file string) []byte {
				data, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(filepath.Join(dir, file))
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0600 {
					t.Fatalf("unsafe file permissions: %v", info.Mode())
				}
				return data
			}
			request := api.SimulateStoredWorkflowRequest{Input: read("sample-input.json")}
			if err := yaml.Unmarshal(read("stored_workflow.yaml"), &request.Definition); err != nil {
				t.Fatal(err)
			}
			// A loop starter mocks its items instead of whole steps.
			mocks := map[string]any{"mock-outputs.json": &request.MockOutputs, "mock-attempts.json": &request.MockAttempts, "mock-item-outputs.json": &request.MockItemOutputs}
			for file, into := range mocks {
				if _, err := os.Stat(filepath.Join(dir, file)); os.IsNotExist(err) {
					continue
				}
				if err := json.Unmarshal(read(file), into); err != nil {
					t.Fatal(err)
				}
			}
			result, err := state.SimulateStoredWorkflow(context.Background(), request, api.PlanHobby)
			if err != nil || !result.DefinitionValid || !result.Complete || len(result.Issues) != 0 || len(result.Warnings) != 0 {
				t.Fatalf("starter simulation: %+v %v", result, err)
			}
			if name == "scheduled-report" && (request.Definition.Trigger.Enabled == nil || *request.Definition.Trigger.Enabled) {
				t.Fatal("schedule must start disabled")
			}
			if name == "approval-flow" {
				states := map[string]string{}
				for _, row := range result.Trace {
					states[row.StepName] = row.State
				}
				if states["approval"] != "timed_out" || states["fulfill"] != "skipped" || states["expire"] != "mocked" {
					t.Fatalf("timeout branch: %v", states)
				}
			}
			if _, err := storedworkflowtemplates.Materialize(name, dir); err == nil {
				t.Fatal("overwrote an existing starter")
			}
		})
	}
}

// ADR-20261207230000: the platform-event starters start from gregale.* events
// and reach the provider only through a managed integration, never a URL or a
// credential in the definition.
func TestPlatformEventStartersUseManagedIntegrations(t *testing.T) {
	cases := []struct{ name, trigger string }{
		{"deploy-failed-slack", "event gregale.deployments/deployment.failed"},
		{"deploy-failed-github-issue", "event gregale.deployments/deployment.failed"},
		{"alert-incident-io", "event gregale.alerts/alert.*"},
		{"budget-stop-incident-io", "event gregale.budgets/budget.stopped"},
		{"customer-lifecycle-slack", "event gregale.product/product.customer.*"},
		{"issue-resolved-notify-customers", "event gregale.issues/issue.resolved"},
		{"customer-health-slack", "event gregale.customers/customer.health_band_changed"},
		{"customer-upgrade-slack", "event gregale.customers/customer.upgrade_signal"},
		{"scheduled-report", "schedule 0 9 * * 1-5"},
		{"contact-sync", "manual"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			trigger, err := storedworkflowtemplates.Trigger(tc.name)
			if err != nil || trigger != tc.trigger {
				t.Fatalf("trigger = %q, %v; want %q", trigger, err, tc.trigger)
			}
			if !strings.HasPrefix(tc.trigger, "event gregale.") {
				return
			}
			bundle, err := storedworkflowtemplates.Load(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			// The README's route policy must be one the API accepts and must
			// admit every step's request.
			readme, err := os.ReadFile(filepath.Join(tc.name, "README.md"))
			if err != nil {
				t.Fatal(err)
			}
			match := regexp.MustCompile("path prefix `([^`]+)`").FindSubmatch(readme)
			if match == nil {
				t.Fatal("README names no integration path prefix")
			}
			policy := routepolicy.Policy{AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{string(match[1])}}
			if err := routepolicy.Validate(policy); err != nil {
				t.Fatalf("README path prefix %q: %v", match[1], err)
			}
			for _, step := range bundle.Definition.Steps {
				if step.ForEach != nil {
					// A loop's action is the call; it runs once per item.
					step = step.ForEach.Action.Step(step.Name)
				}
				if step.Outbound == nil || step.Path != "" || step.Run != "" {
					t.Fatalf("step %s must be a managed outbound call", step.Name)
				}
				if step.Outbound.IntegrationID != "00000000-0000-0000-0000-000000000001" {
					t.Fatalf("step %s must use the placeholder integration", step.Name)
				}
				if !policy.AllowsRequest(step.Outbound.Method, step.Outbound.Path) {
					t.Fatalf("README policy %q refuses step %s %s", match[1], step.Name, step.Outbound.Path)
				}
			}
		})
	}
	if _, err := storedworkflowtemplates.Trigger("../contact-sync"); err == nil {
		t.Fatal("accepted unknown template")
	}
}

// adr: 20261220191127 — §3: the health starter reads the band event as Gregale
// publishes it: one message per change, with the main reason when the customer
// is not healthy.
func TestCustomerHealthStarterReadsBandEvent(t *testing.T) {
	bundle, err := storedworkflowtemplates.Load("customer-health-slack")
	if err != nil {
		t.Fatal(err)
	}
	if trigger := bundle.Definition.Trigger; trigger.Source != api.CustomerEventSource || trigger.EventType != api.CustomerEventHealthBandChanged {
		t.Fatalf("trigger = %+v", trigger)
	}
	ok := json.RawMessage(`{"status":200,"body":{"ok":true}}`)
	for _, tc := range []struct {
		event      api.CustomerHealthBandChangedEvent
		step, text string
	}{
		{api.CustomerHealthBandChangedEvent{TenantID: "t1", Band: api.CustomerHealthCritical, PreviousBand: api.CustomerHealthHealthy, Score: 35,
			Reasons: []string{api.CustomerHealthReasonUsageDown, api.CustomerHealthReasonOverdue}}, "moved",
			`Customer t1 moved from healthy to critical, score 35. Main reason: usage_down.`},
		{api.CustomerHealthBandChangedEvent{TenantID: "t1", Band: api.CustomerHealthHealthy, PreviousBand: api.CustomerHealthAtRisk, Score: 100,
			Reasons: []string{}}, "recovered", "Customer t1 is healthy again, score 100 (was at_risk)."},
	} {
		input, err := json.Marshal(map[string]any{"id": "e1", "source": api.CustomerEventSource, "type": api.CustomerEventHealthBandChanged, "data": tc.event})
		if err != nil {
			t.Fatal(err)
		}
		result, err := state.SimulateStoredWorkflow(t.Context(), api.SimulateStoredWorkflowRequest{Definition: bundle.Definition, Input: input,
			MockOutputs: map[string]json.RawMessage{tc.step: ok}}, api.PlanHobby)
		if err != nil || !result.Complete {
			t.Fatalf("%s: %+v %v", tc.event.Band, result, err)
		}
		for _, step := range result.Trace {
			if step.StepName != tc.step {
				if step.State != "skipped" {
					t.Fatalf("%s: step %s = %s, want skipped", tc.event.Band, step.StepName, step.State)
				}
				continue
			}
			var message struct{ Text string }
			if err := json.Unmarshal(step.Input, &message); err != nil || message.Text != tc.text {
				t.Fatalf("%s: text = %q, %v; want %q", tc.event.Band, message.Text, err, tc.text)
			}
		}
	}
}

// adr: 20261220191127 — §3: the README's variants work as printed, with the
// real event payloads.
func TestCustomerHealthStarterReadmeVariants(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("customer-health-slack", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllSubmatch(readme, -1)
	if len(blocks) != 2 {
		t.Fatalf("README has %d YAML variants, want 2", len(blocks))
	}
	critical, err := storedworkflowtemplates.Load("customer-health-slack")
	if err != nil {
		t.Fatal(err)
	}
	critical.Definition.Steps = nil
	var drop api.WorkflowSpec
	for i, into := range []*api.WorkflowSpec{&critical.Definition, &drop} {
		if err := yaml.Unmarshal(blocks[i][1], into); err != nil {
			t.Fatal(err)
		}
	}
	if drop.Trigger.Source != api.CustomerEventSource || drop.Trigger.EventType != api.CustomerEventHealthDropped {
		t.Fatalf("drop trigger = %+v", drop.Trigger)
	}
	reasons := []string{api.CustomerHealthReasonUsageDown}
	band := func(to string) any {
		return api.CustomerHealthBandChangedEvent{TenantID: "t1", Band: to, PreviousBand: api.CustomerHealthHealthy, Score: 35, Reasons: reasons}
	}
	for _, tc := range []struct {
		name  string
		def   api.WorkflowSpec
		data  any
		state string
		text  string
	}{
		{"critical", critical.Definition, band(api.CustomerHealthCritical), "mocked", "Customer t1 moved from healthy to critical, score 35. Main reason: usage_down."},
		{"at risk is quiet", critical.Definition, band(api.CustomerHealthAtRisk), "skipped", ""},
		{"drop", drop, api.CustomerHealthDroppedEvent{TenantID: "t1", Score: 75, FromScore: 100, Reasons: reasons}, "mocked", "Customer t1 fell from 100 to 75. Main reason: usage_down."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := json.Marshal(map[string]any{"id": "e1", "source": api.CustomerEventSource, "data": tc.data})
			if err != nil {
				t.Fatal(err)
			}
			result, err := state.SimulateStoredWorkflow(t.Context(), api.SimulateStoredWorkflowRequest{Definition: tc.def, Input: input,
				MockOutputs: map[string]json.RawMessage{"moved": json.RawMessage(`{"status":200,"body":{"ok":true}}`)}}, api.PlanHobby)
			if err != nil || !result.DefinitionValid || !result.Complete || len(result.Trace) != 1 || result.Trace[0].State != tc.state {
				t.Fatalf("simulation: %+v %v", result, err)
			}
			if tc.text == "" {
				return
			}
			var message struct{ Text string }
			if err := json.Unmarshal(result.Trace[0].Input, &message); err != nil || message.Text != tc.text {
				t.Fatalf("text = %q, %v; want %q", message.Text, err, tc.text)
			}
		})
	}
}

func TestRejectUnknownTemplateBeforeWriting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "starter")
	if _, err := storedworkflowtemplates.Materialize("../contact-sync", dir); err == nil {
		t.Fatal("accepted unknown template")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("created destination: %v", err)
	}
}

// adr: 20261223121500 — §5: the upgrade starter reads the signal as Gregale
// publishes it, with and without a plan that would help.
func TestCustomerUpgradeStarterReadsSignal(t *testing.T) {
	bundle, err := storedworkflowtemplates.Load("customer-upgrade-slack")
	if err != nil {
		t.Fatal(err)
	}
	if trigger := bundle.Definition.Trigger; trigger.Source != api.CustomerEventSource || trigger.EventType != api.CustomerEventUpgradeSignal {
		t.Fatalf("trigger = %+v", trigger)
	}
	const start = "Customer t1 wants more than its plan: refused 25 times on 2 of the last 7 days. Main limit: requests_day. "
	for plan, want := range map[string]struct{ step, text string }{
		"p2": {"plan_helps", start + "Plan p2 would allow it."},
		"":   {"no_plan_helps", start + "No self-serve plan would allow it."},
	} {
		input, err := json.Marshal(map[string]any{"id": "e1", "source": api.CustomerEventSource, "type": api.CustomerEventUpgradeSignal,
			"data": api.CustomerUpgradeSignalEvent{TenantID: "t1", Refusals: 25, Days: 2, Kinds: []string{api.CustomerUpgradeRequestsDay},
				Features: []string{}, SuggestedPlanID: plan}})
		if err != nil {
			t.Fatal(err)
		}
		result, err := state.SimulateStoredWorkflow(t.Context(), api.SimulateStoredWorkflowRequest{Definition: bundle.Definition, Input: input,
			MockOutputs: map[string]json.RawMessage{want.step: json.RawMessage(`{"status":200,"body":{"ok":true}}`)}}, api.PlanHobby)
		if err != nil || !result.Complete {
			t.Fatalf("plan %q: %+v %v", plan, result, err)
		}
		for _, step := range result.Trace {
			if step.StepName != want.step {
				if step.State != "skipped" {
					t.Fatalf("plan %q: step %s = %s, want skipped", plan, step.StepName, step.State)
				}
				continue
			}
			var message struct{ Text string }
			if err := json.Unmarshal(step.Input, &message); err != nil || message.Text != want.text {
				t.Fatalf("plan %q: text = %q, %v; want %q", plan, message.Text, err, want.text)
			}
		}
	}
}
