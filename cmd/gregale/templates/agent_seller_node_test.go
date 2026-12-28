package templates

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentSellerNodeStarter(t *testing.T) {
	runNodeStarterTests(t, "agent-seller-node", "test/server.test.js")
}

// adr: 20261222164500 — the starter's agent uses only fields the API knows,
// and its price in the README covers what a run may spend on models.
func TestAgentSellerNodeAgent(t *testing.T) {
	body, err := FS.ReadFile("agent-seller-node/agent.json")
	if err != nil {
		t.Fatal(err)
	}
	var known api.CreateAgentRequest
	var sent map[string]any
	if err := json.Unmarshal(body, &known); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(known)
	var kept map[string]any
	if err := json.Unmarshal(encoded, &kept); err != nil {
		t.Fatal(err)
	}
	for field := range sent {
		if _, ok := kept[field]; !ok {
			t.Errorf("agent.json sends %s, which the API does not know", field)
		}
	}
	const readmePrice = 250_000 // --price 2.50
	if known.AIBudgetMillicents <= 0 || known.AIBudgetMillicents > readmePrice {
		t.Errorf("a run may spend %d millicents on models and is sold for %d", known.AIBudgetMillicents, readmePrice)
	}
}
