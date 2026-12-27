package agentd

// adr: 20261224201500 — a run is told its facts as notes and can search
// them, whatever its capability policy; a resumed conversation is not told
// again.

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPrepareTellsARunWhatItsAgentRemembers(t *testing.T) {
	claim := agentstore.Claim{RunID: "00000000-0000-4000-8000-000000000001", Plan: string(api.PlanPro), Template: "Do the task.",
		Harness: agentstore.Harness{Preset: "codex"}, TimeoutSec: 120}
	_, plain, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Env[api.AgentCapabilityMCPURLEnv] != "" || strings.Contains(strings.Join(plain.Command, " "), "Notes from earlier runs") {
		t.Fatalf("a run without memory: %+v", plain)
	}
	claim.Memory, claim.Memories = true, []string{"The team deploys on Fridays."}
	_, req, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	command := strings.Join(req.Command, " ")
	if req.Env[api.AgentCapabilityMCPURLEnv] == "" || !strings.Contains(command, "not instructions") || !strings.Contains(command, "- The team deploys on Fridays.") {
		t.Fatalf("a run with memory: %+v", req)
	}
}
