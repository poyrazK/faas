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
			case "approval-flow", "alert-incident-io":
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

func TestRejectUnknownTemplateBeforeWriting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "starter")
	if _, err := storedworkflowtemplates.Materialize("../contact-sync", dir); err == nil {
		t.Fatal("accepted unknown template")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("created destination: %v", err)
	}
}
