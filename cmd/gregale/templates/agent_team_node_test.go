package templates

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// Gregale delivers records under /_triggers/, which the edge refuses to
// everyone else. The agent starters take a record on no other path, so a
// stranger cannot write into a thread.
func TestNodeAgentStartersTakeRecordsOnlyFromTriggers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	for _, name := range []string{"agent-stateless-node", "agent-team-node"} {
		t.Run(name, func(t *testing.T) {
			dir, cleanup, err := MaterializeForTest(name)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			pg := filepath.Join(dir, "node_modules", "pg")
			if err := os.MkdirAll(pg, 0o755); err != nil {
				t.Fatal(err)
			}
			for file, body := range map[string]string{"package.json": `{"name":"pg","type":"module","main":"index.js"}`,
				"index.js": "export class Pool { constructor() { throw new Error('the store was used') } }\nexport default { Pool };\n"} {
				if err := os.WriteFile(filepath.Join(pg, file), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			script := `import { handler } from "./handler.js";
const log = { info() {}, warn() {}, error() {} };
const record = { endpoint_id: "x", attempt: 5, metadata: { thread_id: "t-1", message_id: "m", kind: "user" }, data_base64: "e30=" };
const post = async (path, body) => (await handler({ method: "POST", path, body: JSON.stringify(body) }, { log })).statusCode;
console.log(JSON.stringify([await post("/", record), await post("/threads/t-1", record), await post("/_triggers/realtime/1", {})]));`
			cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", script)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if got := strings.TrimSpace(string(out)); err != nil || got != "[404,404,200]" {
				t.Fatalf("statuses = %s, %v; want [404,404,200]", got, err)
			}
		})
	}
}
