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
			{SourceRoot: "web\x1b[31m", Framework: "express", StartCommand: "API_KEY=fp_live_secretvalue npm start"},
		}}
	got := m.toolErrorForCall(planFirstGitPreviewTool, api.FirstGitPreviewPlanRequest{RepositoryURL: "https://github.com/acme/mono"}, &api.APIError{Problem: problem}).StructuredContent.(ToolError)
	if got.Outcome != "refused" || got.Recovery.Action != "replan" || got.Recovery.Tool != planFirstGitPreviewTool || !got.Recovery.ReuseInputs {
		t.Fatalf("incorrect recovery: %+v", got)
	}
	if len(got.WorkloadCandidates) != 2 || got.WorkloadCandidates[0] != problem.WorkloadCandidates[0] {
		t.Fatalf("candidates not passed through: %+v", got.WorkloadCandidates)
	}
	second := got.WorkloadCandidates[1]
	if strings.Contains(second.SourceRoot, "\x1b") || strings.Contains(second.StartCommand, "secretvalue") || second.Framework != "express" {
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
