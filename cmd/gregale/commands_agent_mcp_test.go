// adr: 20261215193000
package main_test

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/runtask"
)

func TestAgentMCPGenerate(t *testing.T) {
	const endpoint = "11111111-1111-4111-8111-111111111111"
	const integration = "22222222-2222-4222-8222-222222222222"
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	main.ResetJSONOut(t)
	args := []string{"agent", "mcp", "generate", "docs", "--endpoint", endpoint, "--integration", integration, "--version", "1", "--tools", "search,get"}
	stdout, restore := main.CaptureStdout(t)
	code := main.Run(args)
	restore()
	var request api.PublishExecutionTaskRequest
	if err := json.Unmarshal(stdout.Bytes(), &request); err != nil || code != 0 || request.Name != "mcp-docs" {
		t.Fatalf("generated manifest: exit %d, error %v", code, err)
	}
	_, meta, err := runtask.Normalize(request, api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := agentmcp.Match(meta, endpoint); !ok {
		t.Fatal("CLI did not generate a publishable MCP connection")
	}
}
