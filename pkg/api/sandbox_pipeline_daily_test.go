package api_test

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"gopkg.in/yaml.v3"
)

func TestSandboxPipelineDailyPolicy(t *testing.T) {
	var spec api.WorkflowSpec
	if err := yaml.Unmarshal([]byte(`name: ci
usage_policy:
  daily_compute_mb_seconds: 10000000
  daily_runs: 100
  on_exceeded: reject
steps:
  - name: test
    sandbox: {definition: ci}
`), &spec); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var saved api.WorkflowSpec
	if err = json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if _, err = api.ValidateWorkflowDAG(saved, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	p := saved.UsagePolicy
	if p == nil || p.OnExceeded != "reject" || p.DailyRuns != 100 || p.DailyComputeMBSeconds != 10000000 {
		t.Fatalf("lost policy %s", raw)
	}
	if api.ValidateSandboxPipeline(api.WorkflowSpec{UsagePolicy: p}) == nil {
		t.Fatal("accepted a policy outside a sandbox workflow")
	}
	for _, invalid := range []string{
		`{"daily_runs":1}`, `{"daily_runs":1,"on_exceeded":"skip"}`, `{"on_exceeded":"reject"}`,
		`{"daily_compute_mb_seconds":1,"daily_runs":-1,"on_exceeded":"reject"}`,
		`{"daily_compute_mb_seconds":9223372036854776,"on_exceeded":"warn"}`,
		`{"daily_runs":3,"on_exceeded":"warn","daily_mb":6}`,
	} {
		var bad api.SandboxPipelineUsagePolicy
		if json.Unmarshal([]byte(invalid), &bad) == nil && bad.Validate() == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	d := api.SandboxPipelineDailyUsage{App: api.SandboxPipelineDailyBalance{Policy: p, Runs: 99, UsedComputeMBMillis: 100, ReservedComputeMBMillis: 200}}
	left := p.DailyComputeMBSeconds*1000 - 300
	if len(d.Violations(true, left)) != 0 {
		t.Fatal("equality must pass")
	}
	d.App.Runs++
	if len(d.Violations(false, left)) != 0 || len(d.Violations(true, left+1)) != 2 {
		t.Fatal("run and compute dimensions not independent")
	}
}
