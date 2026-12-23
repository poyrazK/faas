package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"gopkg.in/yaml.v3"
)

func TestSandboxDispatchPolicy(t *testing.T) {
	var spec api.WorkflowSpec
	err := yaml.Unmarshal([]byte(`name: ci
supersession:
  policy: latest_only
  scope: branch
  debounce_seconds: 15
  cancel_in_progress: true
steps:
  - name: test
    sandbox: {definition: test, infrastructure_retries: 2}
`), &spec)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var decoded api.WorkflowSpec
	if err = json.Unmarshal(raw, &decoded); err != nil || decoded.Supersession == nil || !decoded.Supersession.CancelInProgress || decoded.Steps[0].Sandbox.InfrastructureRetries != 2 {
		t.Fatalf("%s: %v", raw, err)
	}
	if _, err := api.ValidateWorkflowDAG(decoded, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal([]byte(`{"supersession":{"cancel_all":true}}`), &api.WorkflowSpec{}) == nil {
		t.Fatal("ignored unknown field")
	}
	for _, mutate := range []func(*api.WorkflowSpec){
		func(s *api.WorkflowSpec) { s.Supersession.Policy = "all" },
		func(s *api.WorkflowSpec) { s.Supersession.Scope = "account" },
		func(s *api.WorkflowSpec) { s.Supersession.DebounceSeconds = -1 },
		func(s *api.WorkflowSpec) { s.Supersession.DebounceSeconds = 301 },
		func(s *api.WorkflowSpec) { s.Steps[0].Sandbox.InfrastructureRetries = 3 },
		func(s *api.WorkflowSpec) { s.Steps[0].Sandbox = nil },
	} {
		var invalid api.WorkflowSpec
		if err := json.Unmarshal(raw, &invalid); err != nil {
			t.Fatal(err)
		}
		mutate(&invalid)
		if api.ValidateSandboxPipeline(invalid) == nil {
			t.Fatal("accepted invalid policy")
		}
	}
}

func TestSandboxPipelineReuseSpec(t *testing.T) {
	var spec api.WorkflowSpec
	if err := yaml.Unmarshal([]byte(`name: ci
steps:
  - name: test
    sandbox: {definition: run-tests}
    reuse: {enabled: true, ttl: 24h}
`), &spec); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var decoded api.WorkflowSpec
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, err := api.ValidateWorkflowDAG(decoded, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	p := decoded.Steps[0].Reuse
	if n, err := p.Seconds(); err != nil || n != 86400 {
		t.Fatalf("round trip %s %v", raw, err)
	}
	if err := json.Unmarshal([]byte(`{"reuse":{"enable":true}}`), &api.WorkflowStepSpec{}); err == nil {
		t.Fatal("accepted unknown setting")
	}
	for _, ttl := range []string{"-1h", "0s", "100ms", "25h", "forever"} {
		p.TTL = ttl
		if api.ValidateSandboxPipeline(decoded) == nil {
			t.Fatalf("accepted %s", ttl)
		}
	}
	p.TTL = ""
	if n, err := p.Seconds(); err != nil || n != 3600 {
		t.Fatal("missing default")
	}
	decoded.Steps[0].Sandbox = nil
	if api.ValidateSandboxPipeline(decoded) == nil {
		t.Fatal("accepted reuse on non-sandbox step")
	}
}

func TestSandboxPipelineBudgetSpec(t *testing.T) {
	var spec api.WorkflowSpec
	if err := yaml.Unmarshal([]byte(`name: ci
budget:
  max_ram_mb: 2048
  max_duration_seconds: 600
  max_compute_mb_seconds: 614400
  max_artifact_mb: 256
steps:
  - name: test
    sandbox: {definition: run-tests}
`), &spec); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var copy api.WorkflowSpec
	if err := json.Unmarshal(raw, &copy); err != nil || copy.Budget == nil || *copy.Budget != *spec.Budget || copy.Budget.MaxArtifactMB != 256 || copy.Budget.MaxComputeMBSeconds != 614400 {
		t.Fatalf("round trip %s %v", raw, err)
	}
	if _, err = api.ValidateWorkflowDAG(copy, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal([]byte(`{"budget":{"max_time":10}}`), &copy); err == nil {
		t.Fatal("unknown field accepted")
	}
	for _, b := range []api.SandboxPipelineBudget{{}, {MaxArtifactMB: -1}, {MaxRAMMB: -5}, {MaxComputeMBSeconds: 1 << 62}, {MaxDurationSeconds: 1 << 62}, {MaxArtifactMB: 1 << 62}} {
		spec.Budget = &b
		if err := api.ValidateSandboxPipeline(spec); err == nil {
			t.Fatalf("accepted invalid budget %+v", b)
		}
	}
	spec.Steps[0].Sandbox = nil
	spec.Budget = &api.SandboxPipelineBudget{MaxRAMMB: 1024}
	if err := api.ValidateSandboxPipeline(spec); err == nil {
		t.Fatal("accepted sandbox budget on non-sandbox workflow")
	}
}

func TestSandboxJobPipelineSpec(t *testing.T) {
	var spec api.WorkflowSpec
	if err := yaml.Unmarshal([]byte(`name: ci
steps:
  - name: test
    sandbox: {definition: run-tests, revision: 3}
    changes:
      include: [backend/**, go.mod]
      exclude: [backend/docs/**]
  - name: build
    depends_on: [test]
    sandbox: {definition: production-build}
`), &spec); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var copy api.WorkflowSpec
	if err = json.Unmarshal(raw, &copy); err != nil {
		t.Fatal(err)
	}
	if _, err = api.ValidateWorkflowDAG(copy, api.PlanPro); err != nil || copy.Steps[0].Sandbox.Revision != 3 || copy.Steps[0].Changes == nil || len(copy.Steps[0].Changes.Include) != 2 || len(copy.Steps[0].Changes.Exclude) != 1 {
		t.Fatalf("invalid pipeline %s %v", raw, err)
	}
	if err = json.Unmarshal([]byte(`{"name":"test","sandbox":{"definition":"test","command":["extra"]}}`), &api.WorkflowStepSpec{}); err == nil {
		t.Fatal("allowed an inline command override")
	}
	for _, change := range []func(*api.WorkflowStepSpec){
		func(s *api.WorkflowStepSpec) { s.DependsOn = nil },
		func(s *api.WorkflowStepSpec) { s.Changes = &api.SandboxChanges{} },
		func(s *api.WorkflowStepSpec) { s.Changes = &api.SandboxChanges{Include: []string{"../backend"}} },
		func(s *api.WorkflowStepSpec) { s.Changes = &api.SandboxChanges{Exclude: []string{"src/**x"}} },
		func(s *api.WorkflowStepSpec) { s.Changes = &api.SandboxChanges{Include: []string{"src", "src"}} },
		func(s *api.WorkflowStepSpec) { s.Sandbox.Revision = -1 },
		func(s *api.WorkflowStepSpec) { s.Path = "/build" },
		func(s *api.WorkflowStepSpec) { s.Sandbox = nil; s.Path = "/build" },
	} {
		var bad api.WorkflowSpec
		if err = json.Unmarshal(raw, &bad); err != nil {
			t.Fatal(err)
		}
		change(&bad.Steps[1])
		if _, err = api.ValidateWorkflowDAG(bad, api.PlanPro); err == nil {
			t.Fatalf("accepted invalid stage %+v", bad.Steps[1])
		}
	}
	event := api.WorkflowSandboxEventName("run", "test", 0)
	if !api.IsWorkflowReservedEventName(event) || event == api.WorkflowSandboxEventName("run", "test", 1) {
		t.Fatal("stage event must be reserved and scoped to a resume")
	}
	binding := &api.SandboxJobWorkflowBinding{AppID: "d130714c-5a4b-491b-9efc-1261d832ae71", SnapshotID: "82770ba8-d323-4a2c-bc6b-490e2e54c07f"}
	request := api.CreateSandboxJobRequest{Command: []string{"test"}, RAMMB: 1024, Workflow: binding}
	if p := request.ValidateDefinition(); p != nil {
		t.Fatal(p)
	}
	resolved, p := binding.Source().Resolve(request)
	if p != nil || resolved.Workflow != nil || resolved.SnapshotID != binding.SnapshotID || request.Validate() == nil {
		t.Fatal("invalid workflow source resolution")
	}
	binding.Artifact = "dist"
	if request.ValidateDefinition() == nil {
		t.Fatal("accepted multiple sources")
	}
	binding.SnapshotID = ""
	if p := request.ValidateDefinition(); p != nil {
		t.Fatal(p)
	}
	request.RAMMB = 513
	if request.ValidateDefinition() == nil {
		t.Fatal("invalid RAM increment")
	}
}

func TestSandboxJobQueuePolicies(t *testing.T) {
	for _, c := range []api.SandboxJobConcurrency{
		{Group: "ci"}, {Group: "ci", CancelInProgress: true}, {Group: "ci", Policy: "reject"}, {Group: "ci", Policy: "cancel_in_progress"},
		{Group: "ci", Policy: "queue", QueueTimeoutSeconds: 1}, {Group: "ci", Policy: "latest_only", QueueTimeoutSeconds: api.SandboxJobQueueTimeoutMaxSec},
	} {
		if p := (api.CreateSandboxJobRequest{Command: []string{"test"}, Concurrency: &c}).ValidateCommand(); p != nil {
			t.Errorf("%+v: %v", c, p)
		}
	}
	for _, c := range []api.SandboxJobConcurrency{
		{Group: "ci", Policy: "unknown"}, {Group: "ci", Policy: "queue", CancelInProgress: true}, {Group: "ci", QueueTimeoutSeconds: 1},
		{Group: "ci", Policy: "latest_only", QueueTimeoutSeconds: -1}, {Group: "ci", Policy: "queue", QueueTimeoutSeconds: api.SandboxJobQueueTimeoutMaxSec + 1},
	} {
		if p := (api.CreateSandboxJobRequest{Command: []string{"test"}, Concurrency: &c}).ValidateCommand(); p == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestSandboxJobQualityAssertions(t *testing.T) {
	for _, tc := range []struct{ operator, value, actual, reason string }{
		{"gt", "9007199254740992", "9007199254740993", ""}, {"lt", "2", "1.99", ""}, {"gte", "80", "8e1", ""}, {"lte", "1.1", "1.1", ""},
		{"ne", "false", "true", ""}, {"eq", `"ok"`, `"ok"`, ""}, {"ne", "0", `"0"`, "type_mismatch"},
		{"gt", "1", "1", "condition_failed"}, {"eq", "false", "", "missing"},
	} {
		checks := []api.SandboxJobAssertion{{Field: "score", Operator: tc.operator, Value: []byte(tc.value)}}
		req := api.CreateSandboxJobRequest{Command: []string{"true"}, Assertions: checks, OutputFile: "result.json"}
		if prob := req.ValidateCommand(); prob != nil {
			t.Fatal(prob)
		}
		q := api.EvaluateSandboxJobAssertions(checks, api.SandboxJobOutputs{"score": []byte(tc.actual)}, "")
		if q.Passed != (tc.reason == "") || !q.Passed && (len(q.Failures) != 1 || q.Failures[0].Reason != tc.reason) {
			t.Errorf("%+v: %+v", tc, q)
		}
	}
	for _, a := range []api.SandboxJobAssertion{
		{Field: "bad key", Operator: "eq", Value: []byte("1")},
		{Field: "score", Operator: "lt", Value: []byte("true")},
		{Field: "score", Operator: "eq", Value: []byte("null")},
		{Field: "score", Operator: "eq", Value: []byte("1e99999999")},
		{Field: "score", Operator: "eq", Value: []byte("[]")},
		{Field: "score", Operator: "unexpected", Value: []byte("1")},
	} {
		r := api.CreateSandboxJobRequest{Command: []string{"true"}, OutputFile: "r.json", Assertions: []api.SandboxJobAssertion{a}}
		if r.ValidateCommand() == nil {
			t.Errorf("accepted %+v", a)
		}
	}
}

func TestSandboxJobDefinitionValidation(t *testing.T) {
	spec := api.CreateSandboxJobRequest{Command: []string{"test"}, OutputFile: "reports/result.json"}
	if p := spec.ValidateDefinition(); p != nil {
		t.Fatal(p)
	}
	run := api.SandboxJobDefinitionRun{SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"}}
	req, p := run.Resolve(spec)
	if p != nil || req.Repository != run.Repository || req.OutputFile != spec.OutputFile || spec.Repository != "" {
		t.Fatalf("resolve %+v %v", req, p)
	}
	if req.ValidateDefinition() == nil {
		t.Fatal("source accepted in saved plan")
	}
	for _, file := range []string{"../result", "/result", "dir/../result", "."} {
		bad := spec
		bad.OutputFile = file
		if bad.ValidateDefinition() == nil {
			t.Errorf("accepted output_file %q", file)
		}
	}
	spec.Secrets = []api.SandboxJobSecretRef{{Env: "TEST", Reference: "demo/test/KEY"}}
	if spec.ValidateDefinition() == nil {
		t.Fatal("output collection enabled on secret job")
	}
	if (api.SandboxJobListParams{Revision: 1}).Validate() == nil {
		t.Fatal("revision filter requires a definition")
	}
	if api.ValidateSandboxJobDefinitionRef("ci", api.SandboxJobDefinitionRevisionsMax+1) == nil {
		t.Fatal("accepted invalid revision")
	}
}

func TestSandboxJobStepRetryValidation(t *testing.T) {
	valid := api.SandboxJobStep{Name: "install", Command: []string{"install"}, Retries: 2, RetryOnExitCodes: []int{1, 75, 255}, RetryBackoffSeconds: 5, RetryBackoff: "exponential"}
	spec := api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{valid}}
	if prob := spec.ValidateDefinition(); prob != nil {
		t.Fatal(prob)
	}
	raw, err := json.Marshal(spec)
	var saved api.CreateSandboxJobRequest
	if err != nil || json.Unmarshal(raw, &saved) != nil || !spec.SamePlan(saved) {
		t.Fatalf("retry policy lost on round trip %s %v", raw, err)
	}
	saved.Steps[0].RetryOnExitCodes[0] = 2
	if spec.SamePlan(saved) {
		t.Fatal("changed retry policy reused saved plan")
	}
	for name, change := range map[string]func(*api.SandboxJobStep){
		"without retries": func(s *api.SandboxJobStep) { s.Retries = 0 },
		"empty codes":     func(s *api.SandboxJobStep) { s.RetryOnExitCodes = []int{} },
		"duplicate codes": func(s *api.SandboxJobStep) { s.RetryOnExitCodes = []int{75, 75} },
		"success":         func(s *api.SandboxJobStep) { s.RetryOnExitCodes = []int{0} },
		"negative":        func(s *api.SandboxJobStep) { s.RetryOnExitCodes = []int{-1} },
		"out of range":    func(s *api.SandboxJobStep) { s.RetryOnExitCodes = []int{256} },
		"invalid backoff": func(s *api.SandboxJobStep) { s.RetryBackoff = "random" },
		"negative delay":  func(s *api.SandboxJobStep) { s.RetryBackoffSeconds = -1 },
		"missing delay":   func(s *api.SandboxJobStep) { s.RetryBackoffSeconds = 0 },
		"oversized delay": func(s *api.SandboxJobStep) { s.RetryBackoffSeconds = 1 << 30 },
	} {
		t.Run(name, func(t *testing.T) {
			step := valid
			change(&step)
			req := api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{step}}
			if req.ValidateDefinition() == nil {
				t.Fatal("invalid retry policy accepted")
			}
		})
	}
}

func TestSandboxJobRetryBudgetValidation(t *testing.T) {
	step := api.SandboxJobStep{Name: "test", Command: []string{"test"}, Retries: 1, TimeoutSeconds: 20, RetryMinRuntimeSeconds: 20, RetryReserveSeconds: 15}
	spec := api.CreateSandboxJobRequest{TimeoutSeconds: 40, Steps: []api.SandboxJobStep{step}}
	if prob := spec.ValidateDefinition(); prob != nil {
		t.Fatal(prob)
	}
	data, err := json.Marshal(spec)
	var saved api.CreateSandboxJobRequest
	if err != nil || json.Unmarshal(data, &saved) != nil || !spec.SamePlan(saved) {
		t.Fatalf("round trip %s %v", data, err)
	}
	saved.Steps[0].RetryReserveSeconds--
	if spec.SamePlan(saved) {
		t.Fatal("plan ignored retry reserve")
	}
	for _, tc := range []struct{ retries, minimum, reserve int }{
		{0, 1, 0}, {0, 0, 1}, {1, -1, 0}, {1, 0, -1}, {1, 21, 0}, {1, 20, 21}, {1, 0, 40}, {1, 0, 1 << 30}, {1, 1 << 30, 0},
	} {
		step.Retries, step.RetryMinRuntimeSeconds, step.RetryReserveSeconds = tc.retries, tc.minimum, tc.reserve
		spec.Steps[0] = step
		if spec.ValidateDefinition() == nil || spec.ValidateCommand() == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func TestSandboxJobStepsValidation(t *testing.T) {
	step := api.SandboxJobStep{Name: "test-go_1.26", Command: []string{"go", "test", "./..."}, TimeoutSeconds: 20}
	base := api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{step}, TimeoutSeconds: 30,
		Artifacts: []string{"build/dist", "coverage"}, OnFailure: api.SandboxJobSaveWorkspace}
	if p := base.ValidateCommand(); p != nil {
		t.Fatal(p)
	}
	for name, mutate := range map[string]func(*api.CreateSandboxJobRequest){
		"unknown predicate": func(r *api.CreateSandboxJobRequest) { r.Steps[0].If = "sometimes" },
		"failure only":      func(r *api.CreateSandboxJobRequest) { r.Steps[0].If = "failure" },
		"negative retry":    func(r *api.CreateSandboxJobRequest) { r.Steps[0].Retries = -1 },
		"retry limit":       func(r *api.CreateSandboxJobRequest) { r.Steps[0].Retries = api.SandboxJobStepRetriesMax + 1 },
		"empty group":       func(r *api.CreateSandboxJobRequest) { r.Concurrency = &api.SandboxJobConcurrency{} },
		"long group": func(r *api.CreateSandboxJobRequest) {
			r.Concurrency = &api.SandboxJobConcurrency{Group: strings.Repeat("g", api.SandboxJobGroupMaxBytes+1)}
		},
		"home cache": func(r *api.CreateSandboxJobRequest) {
			r.Cache = []api.SandboxJobCache{{Key: "go", Paths: []string{"~/go"}}}
		},
		"lock path": func(r *api.CreateSandboxJobRequest) {
			r.Cache = []api.SandboxJobCache{{Key: "go-${hashFiles(../go.sum)}", Paths: []string{"deps"}}}
		},
		"glob": func(r *api.CreateSandboxJobRequest) {
			r.Cache = []api.SandboxJobCache{{Key: "go-${hashFiles(**/*.sum)}", Paths: []string{"deps"}}}
		},
		"overlapping caches": func(r *api.CreateSandboxJobRequest) {
			r.Cache = []api.SandboxJobCache{{Key: "a", Paths: []string{"deps"}}, {Key: "b", Paths: []string{"deps/mod"}}}
		},
		"secret cache": func(r *api.CreateSandboxJobRequest) {
			r.Cache = []api.SandboxJobCache{{Key: "go", Paths: []string{"deps"}}}
			r.Secrets = []api.SandboxJobSecretRef{{Env: "TEST", Reference: "demo/test/KEY"}}
		},
		"both":      func(r *api.CreateSandboxJobRequest) { r.Command = []string{"true"} },
		"empty":     func(r *api.CreateSandboxJobRequest) { r.Steps = []api.SandboxJobStep{} },
		"missing":   func(r *api.CreateSandboxJobRequest) { r.Steps = nil },
		"too many":  func(r *api.CreateSandboxJobRequest) { r.Steps = make([]api.SandboxJobStep, api.SandboxJobStepsMax+1) },
		"duplicate": func(r *api.CreateSandboxJobRequest) { r.Steps = append(r.Steps, step) },
		"name":      func(r *api.CreateSandboxJobRequest) { r.Steps[0].Name = "test/connect" },
		"long name": func(r *api.CreateSandboxJobRequest) {
			r.Steps[0].Name = strings.Repeat("x", api.SandboxJobStepNameMaxBytes+1)
		},
		"invalid argv":       func(r *api.CreateSandboxJobRequest) { r.Steps[0].Command = []string{"true", "\x00"} },
		"missing argv":       func(r *api.CreateSandboxJobRequest) { r.Steps[0].Command = nil },
		"timeout":            func(r *api.CreateSandboxJobRequest) { r.TimeoutSeconds = 5 },
		"negative":           func(r *api.CreateSandboxJobRequest) { r.Steps[0].TimeoutSeconds = -1 },
		"two artifact forms": func(r *api.CreateSandboxJobRequest) { r.Artifact = "out" },
		"unsafe path":        func(r *api.CreateSandboxJobRequest) { r.Artifacts = []string{"../data"} },
		"overlap":            func(r *api.CreateSandboxJobRequest) { r.Artifacts = []string{"dir/test", "dir"} },
		"duplicate paths":    func(r *api.CreateSandboxJobRequest) { r.Artifacts = []string{"dir", "dir"} },
		"too many artifacts": func(r *api.CreateSandboxJobRequest) { r.Artifacts = make([]string, api.SandboxJobArtifactsMax+1) },
		"invalid failure":    func(r *api.CreateSandboxJobRequest) { r.OnFailure = "retry" },
	} {
		t.Run(name, func(t *testing.T) {
			request := base
			request.Steps = []api.SandboxJobStep{step}
			mutate(&request)
			if request.ValidateCommand() == nil {
				t.Fatal("accepted invalid job")
			}
		})
	}
}
