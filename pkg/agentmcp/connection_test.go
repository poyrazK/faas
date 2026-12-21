package agentmcp_test

import (
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/runtask"
)

const endpoint = "11111111-1111-4111-8111-111111111111"
const integration = "22222222-2222-4222-8222-222222222222"

func TestConnectionIdentity(t *testing.T) {
	task, err := agentmcp.Definition("docs", 1, endpoint, integration, "/mcp", []string{"search", "get"})
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range []api.Plan{api.PlanHobby, api.PlanPro, api.PlanScale} {
		_, meta, err := runtask.Normalize(task, plan)
		if err != nil {
			t.Fatal(err)
		}
		if tools, ok := agentmcp.Match(meta, endpoint); !ok || !slices.Equal(tools, []string{"get", "search"}) {
			t.Fatalf("generated task not recognized on %s", plan)
		}
		if _, ok := agentmcp.Match(meta, integration); ok {
			t.Fatal("wrong inbox accepted")
		}
		meta.InputSchema = json.RawMessage(strings.ReplaceAll(string(meta.InputSchema), "search", "write"))
		if _, ok := agentmcp.Match(meta, endpoint); ok {
			t.Fatal("substituted catalog accepted")
		}
	}
	task.Definition.Source += "\n// changed"
	_, meta, err := runtask.Normalize(task, api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := agentmcp.Match(meta, endpoint); ok {
		t.Fatal("arbitrary source marked as reviewed adapter")
	}
}

func TestInvalidConnection(t *testing.T) {
	for _, path := range []string{"//elsewhere", "/a/../mcp", "https://example.test", "/mcp?token=x", "/%2f"} {
		if _, err := agentmcp.Definition("docs", 1, endpoint, integration, path, []string{"get"}); err == nil {
			t.Errorf("accepted path %q", path)
		}
	}
	for _, names := range [][]string{nil, {"*"}, {"a", "a"}, {"a/b"}, {"\r\nx"}, {strings.Repeat("a", 129)}} {
		if _, err := agentmcp.Definition("docs", 1, endpoint, integration, "/mcp", names); err == nil {
			t.Errorf("accepted names %q", names)
		}
	}
}

// Exercise the exact generated source against a recording implementation of
// the guest's outbound helper, with no network or provider credentials.
func TestConnectionAdapter(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js unavailable")
	}
	task, err := agentmcp.Definition("docs", 1, endpoint, integration, "/v1/mcp", []string{"search", "issue"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", "testdata/adapter.mjs")
	cmd.Stdin = strings.NewReader(task.Definition.Source)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("adapter: %v\n%s", err, out)
	}
}
