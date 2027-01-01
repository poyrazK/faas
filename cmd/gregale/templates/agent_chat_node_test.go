package templates

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentChatNodeStarter(t *testing.T) {
	runNodeStarterTests(t, "agent-chat-node", "test/chat.test.js")
}

// adr: 20261224213000 — the starter's agent uses only fields the API knows.
func TestAgentChatNodeAgent(t *testing.T) {
	body, err := FS.ReadFile("agent-chat-node/agent.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var agent api.CreateAgentRequest
	if err := dec.Decode(&agent); err != nil {
		t.Fatal(err)
	}
	if agent.Name != "support" || agent.AIBudgetMillicents <= 0 {
		t.Errorf("agent %q with a model budget of %d; the server's default agent is support", agent.Name, agent.AIBudgetMillicents)
	}
}
