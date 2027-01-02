package templates

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// adr: 20261226200000 — the starter's manifest names an agent whose file it
// ships. Its settings are in TypeScript: TestAgentTypeScriptStarter builds
// and runs them.
func TestAgentNodeStarter(t *testing.T) {
	dir, cleanup, err := MaterializeForTest("agent-node")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	m, ok, err := gregalemanifest.Load(dir)
	if err != nil || !ok {
		t.Fatalf("load: %t, %v", ok, err)
	}
	if err := m.ValidateForPlan(api.PlanHobby); err != nil {
		t.Fatal(err)
	}
	files := m.AgentCodeFiles()
	if !m.AgentsOnly || !slices.Equal(files, []string{"agents/support.ts"}) {
		t.Fatalf("agents_only %t, files %v", m.AgentsOnly, files)
	}
	for _, name := range []string{files[0], "agents/orders.ts", "test/support.test.ts", "ask.ts", "package.json", "tsconfig.json", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			t.Error(err)
		}
	}
	if slices.Contains(ListedNames(), "agent-node") {
		t.Error("the starter is listed, but agent-sdk is internal")
	}
}
