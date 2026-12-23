package templates

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

func TestAgentTeamNodeStarter(t *testing.T) {
	runNodeStarterTests(t, "agent-team-node", "test/team.test.js")
}

// adr: 20261218143724 — the starter can lead and take handoffs: its manifest
// declares the card, both inboxes and the pull queue its workers claim from.
func TestAgentTeamNodeManifest(t *testing.T) {
	body, err := FS.ReadFile("agent-team-node/gregale.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := gregalemanifest.ParseBytes(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if card, err := m.AgentCard(); err != nil || len(card) == 0 {
		t.Fatalf("agent card %s: %v", card, err)
	}
	slugs := map[string]bool{}
	for _, e := range m.Realtime.Endpoints {
		slugs[e.Slug] = len(e.ConsumerGroups) == 1 && e.ConsumerGroups[0].Channel == "agent-inbox"
	}
	if !slugs["handoffs"] || !slugs["worker-jobs"] || len(m.Triggers) != 2 {
		t.Fatalf("inboxes %v with %d triggers", slugs, len(m.Triggers))
	}
	if len(m.QueueBindings) != 1 || m.QueueBindings[0].Mode != "pull" || m.QueueBindings[0].WorkloadClass != "worker" {
		t.Fatalf("queue bindings %+v", m.QueueBindings)
	}
}
