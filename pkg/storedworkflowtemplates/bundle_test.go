// adr: 1285
package storedworkflowtemplates_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storedworkflowtemplates"
)

func TestConsoleBundlesUseCompleteStarterScenarios(t *testing.T) {
	for _, name := range storedworkflowtemplates.Names {
		t.Run(name, func(t *testing.T) {
			bundle, err := storedworkflowtemplates.Load(name)
			if err != nil {
				t.Fatal(err)
			}
			expected, _ := json.Marshal(bundle.Definition)
			if len(bundle.Scenarios) == 0 {
				t.Fatal("starter has no publishing checks")
			}
			for _, scenario := range bundle.Scenarios {
				actual, _ := json.Marshal(scenario.Simulation.Definition)
				if !bytes.Equal(expected, actual) {
					t.Fatal("scenario uses a different definition")
				}
				result, err := state.SimulateStoredWorkflow(t.Context(), scenario.Simulation, api.PlanPro)
				if err != nil || !result.DefinitionValid || !result.Complete || len(result.Issues) != 0 {
					t.Fatalf("scenario %s: %+v %v", scenario.Name, result, err)
				}
				trace := map[string]api.StoredWorkflowSimulationStep{}
				for _, step := range result.Trace {
					trace[step.StepName] = step
				}
				for _, expectation := range scenario.Expectations {
					name := expectation.Step
					if expectation.Loop != "" {
						name = api.WorkflowForEachItemName(expectation.Loop, *expectation.ItemIndex)
					}
					step, ok := trace[name]
					if !ok || step.State != expectation.State {
						t.Fatalf("%s/%s expected %s, got %s", scenario.Name, expectation.Step, expectation.State, step.State)
					}
					if expectation.WhenMatched != nil && (step.WhenMatched == nil || *step.WhenMatched != *expectation.WhenMatched) {
						t.Fatal("guard expectation differs from the CLI starter")
					}
				}
			}
		})
	}
	if _, err := storedworkflowtemplates.Load("../../secrets"); err == nil {
		t.Fatal("accepted a non-starter path")
	}
}
