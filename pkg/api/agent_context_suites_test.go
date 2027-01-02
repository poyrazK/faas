package api

import (
	"strings"
	"testing"
)

func TestAgentContextSuiteRequestProblem(t *testing.T) {
	ok := func() AgentContextSuiteRequest {
		return AgentContextSuiteRequest{Version: 2, Checkpoint: "base", Run: []string{"./agent.sh"},
			Tasks: []AgentContextSuiteTask{{Name: "dialog", Prompt: "Add a dialog.", Check: []string{"npm", "test"}}}}
	}
	n := func(v int) *int { return &v }
	many := make([]AgentContextSuiteTask, AgentContextSuiteTasksMax)
	for i := range many {
		many[i] = AgentContextSuiteTask{Name: "t" + strings.Repeat("x", i), Prompt: "p"}
	}
	for _, tc := range []struct {
		name string
		edit func(*AgentContextSuiteRequest)
		want string
	}{
		{"valid", func(*AgentContextSuiteRequest) {}, ""},
		{"agent without check", func(r *AgentContextSuiteRequest) {
			r.Run, r.Agent, r.Tasks[0].Check, r.Checkpoint = nil, "coder", nil, ""
		}, ""},
		{"agent's own test cases", func(r *AgentContextSuiteRequest) { r.Run, r.Agent, r.Tasks, r.Checkpoint = nil, "coder", nil, "" }, ""},
		{"from_run", func(r *AgentContextSuiteRequest) { r.Tasks[0].FromRun = "a b" }, "from_run"},
		{"agent with checkpoint", func(r *AgentContextSuiteRequest) { r.Run, r.Agent, r.Tasks[0].Check = nil, "coder", nil }, "no checkpoint"},
		{"version and proposal", func(r *AgentContextSuiteRequest) { r.Proposal = "x" }, "candidate"},
		{"no candidate", func(r *AgentContextSuiteRequest) { r.Version = 0 }, "candidate"},
		{"no checkpoint", func(r *AgentContextSuiteRequest) { r.Checkpoint = "" }, "checkpoint"},
		{"run and agent", func(r *AgentContextSuiteRequest) { r.Agent = "coder" }, "not both"},
		{"neither runner", func(r *AgentContextSuiteRequest) { r.Run = nil }, "not both"},
		{"empty program", func(r *AgentContextSuiteRequest) { r.Run = []string{""} }, "run must"},
		{"no tasks", func(r *AgentContextSuiteRequest) { r.Tasks = nil }, "tasks must"},
		{"trials", func(r *AgentContextSuiteRequest) { r.Trials = n(AgentContextSuiteTrialsPerTaskMax + 1) }, "trials must"},
		{"too many trials in all", func(r *AgentContextSuiteRequest) { r.Tasks, r.Trials = many, n(3) }, "at most"},
		{"timeout", func(r *AgentContextSuiteRequest) { r.TimeoutSeconds = n(AgentContextSuiteTimeoutMaxSec + 1) }, "timeout_seconds"},
		{"drop", func(r *AgentContextSuiteRequest) { r.MaxSuccessRateDrop = n(101) }, "max_success_rate_drop"},
		{"task name", func(r *AgentContextSuiteRequest) { r.Tasks[0].Name = "Bad Name" }, "tasks[0]"},
		{"duplicate task", func(r *AgentContextSuiteRequest) { r.Tasks = append(r.Tasks, r.Tasks[0]) }, "tasks[1]"},
		{"empty prompt", func(r *AgentContextSuiteRequest) { r.Tasks[0].Prompt = " " }, "prompt"},
		{"check with agent", func(r *AgentContextSuiteRequest) { r.Run, r.Agent, r.Checkpoint = nil, "coder", "" }, "check is for run commands"},
	} {
		req := ok()
		tc.edit(&req)
		got := req.Problem()
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: problem = %q, want it to contain %q", tc.name, got, tc.want)
		}
	}
}
