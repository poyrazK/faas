package mcpmanagement

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261218222848 §3 — the agent sees the candidate app directories and
// is told to re-plan with the same inputs plus one source_root.
func TestFirstGitPlanCandidatesReachTheAgent(t *testing.T) {
	m := &management{toolNames: map[string]bool{planFirstGitPreviewTool: true}}
	problem := api.Problem{Status: 422, Code: "validation_failed", Detail: "the repository has 2 HTTP server workloads",
		WorkloadCandidates: []api.FirstGitWorkloadCandidate{
			{SourceRoot: "api", Framework: "fastapi", StartCommand: "uvicorn main:app"},
			{SourceRoot: "web\x00", Framework: "express", StartCommand: "API_KEY=fp_live_secretvalue npm start"},
		}}
	got := m.toolErrorForCall(planFirstGitPreviewTool, api.FirstGitPreviewPlanRequest{RepositoryURL: "https://github.com/acme/mono"}, &api.APIError{Problem: problem}).StructuredContent.(ToolError)
	if got.Outcome != "refused" || got.Recovery.Action != "replan" || got.Recovery.Tool != planFirstGitPreviewTool || !got.Recovery.ReuseInputs {
		t.Fatalf("incorrect recovery: %+v", got)
	}
	if len(got.WorkloadCandidates) != 2 || got.WorkloadCandidates[0] != problem.WorkloadCandidates[0] {
		t.Fatalf("candidates not passed through: %+v", got.WorkloadCandidates)
	}
	second := got.WorkloadCandidates[1]
	if strings.Contains(second.SourceRoot, "\x00") || strings.Contains(second.StartCommand, "secretvalue") || second.Framework != "express" {
		t.Fatalf("repository text not cleaned: %+v", second)
	}

	other := m.toolErrorForCall(planFirstGitPreviewTool, nil, &api.APIError{Problem: api.Problem{Status: 422, Code: "validation_failed"}}).StructuredContent.(ToolError)
	if other.WorkloadCandidates != nil || other.Outcome != "" {
		t.Fatalf("plain refusal gained candidates: %+v", other)
	}
	elsewhere := m.toolErrorForCall(continueFirstGitPreviewTool, nil, &api.APIError{Problem: problem}).StructuredContent.(ToolError)
	if elsewhere.WorkloadCandidates != nil {
		t.Fatalf("candidates leaked into another tool: %+v", elsewhere)
	}
}

// adr: 20261218222848 amendment 1 — the agent is asked to confirm a start
// command and re-plan with start_command.
func TestFirstGitPlanStartCommandRequiredReachesTheAgent(t *testing.T) {
	m := &management{toolNames: map[string]bool{planFirstGitPreviewTool: true}}
	problem := api.Problem{Status: 422, Code: "validation_failed", StartCommandRequired: true, SuggestedStartCommand: "gunicorn app:app\x00"}
	got := m.toolErrorForCall(planFirstGitPreviewTool, nil, &api.APIError{Problem: problem}).StructuredContent.(ToolError)
	if !got.StartCommandRequired || got.SuggestedStartCommand == "" || strings.Contains(got.SuggestedStartCommand, "\x00") ||
		got.Outcome != "refused" || got.Recovery.Action != "replan" || got.Recovery.Tool != planFirstGitPreviewTool || !got.Recovery.ReuseInputs {
		t.Fatalf("incorrect start command refusal: %+v", got)
	}
	elsewhere := m.toolErrorForCall(continueFirstGitPreviewTool, nil, &api.APIError{Problem: problem}).StructuredContent.(ToolError)
	if elsewhere.StartCommandRequired || elsewhere.SuggestedStartCommand != "" {
		t.Fatalf("start command fields leaked into another tool: %+v", elsewhere)
	}
}
