package api_test

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"gopkg.in/yaml.v3"
)

func TestSandboxPipelineGatePolicy(t *testing.T) {
	var spec api.WorkflowSpec
	if err := yaml.Unmarshal([]byte(`name: ci
regression_gate:
  mode: warn
  max_duration_growth_percent: 20
  max_memory_growth_percent: 0
  max_artifact_growth_percent: 50
steps:
  - name: test
    sandbox: {definition: test}
`), &spec); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var restored api.WorkflowSpec
	if err = json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	g := restored.RegressionGate
	if g == nil || g.Mode != "warn" || *g.MaxMemoryGrowthPercent != 0 || *g.MaxDurationGrowthPercent != 20 || *g.MaxArtifactGrowthPercent != 50 {
		t.Fatalf("bad round trip %s", raw)
	}
	if _, err = api.ValidateWorkflowDAG(restored, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{
		`{"mode":"fail"}`, `{"mode":"skip","max_memory_growth_percent":15}`,
		`{"mode":"warn","max_artifact_growth_percent":-1}`, `{"mode":"fail","max_duration_growth_percent":10001}`,
		`{"mode":"warn","max_duration_growth_percent":30,"unrecognized":true}`,
	} {
		var gate api.SandboxPipelineRegressionGate
		if err := json.Unmarshal([]byte(policy), &gate); err != nil {
			continue
		}
		spec.RegressionGate = &gate
		if api.ValidateSandboxPipeline(spec) == nil {
			t.Fatalf("accepted %s", policy)
		}
	}
	if api.ValidateSandboxPipeline(api.WorkflowSpec{RegressionGate: g}) == nil {
		t.Fatal("accepted policy on non-sandbox workflow")
	}
}
