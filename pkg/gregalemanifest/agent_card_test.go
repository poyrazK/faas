package gregalemanifest

import (
	"strings"
	"testing"
)

func TestAgentCardFromYAML(t *testing.T) {
	m, err := ParseBytes([]byte(`
agent:
  card:
    name: Payments reviewer
    description: Reviews payment-flow changes for PCI issues.
    accepts: [handoffs]
    skills:
      - id: review-diff
        description: Review a diff and report findings.
        input_schema:
          type: object
          required: [diff]
          properties:
            diff: {type: string}
        output:
          result_schema: {type: object, required: [findings]}
          publications: [report]
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	card, err := m.AgentCard()
	if err != nil || !strings.Contains(string(card), `"input_schema":{"properties":{"diff":{"type":"string"}},"required":["diff"],"type":"object"}`) {
		t.Fatalf("card %s, %v", card, err)
	}
	bad, err := ParseBytes([]byte("agent:\n  card:\n    name: X\n    description: Y\n    skills:\n      - id: Bad_ID\n        description: z\n"))
	if err == nil {
		err = bad.Validate()
	}
	if err == nil || !strings.Contains(err.Error(), "agent.card.skills[0].id") {
		t.Fatalf("bad skill id: %v", err)
	}
}
