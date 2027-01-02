//go:build metal

// adr: 20261226200000 §3 — the image built from an agent in TypeScript boots as
// a run's own image, and its command answers with the agent's result.
package fcvm

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/wire"
)

// codeAgentModel stands in for the model and for the capability gateway. The
// model calls the agent's lookup_price tool, and answers only when the tool's
// result came back; the tool runs only once the gateway admitted the call.
const codeAgentModel = `import { createServer } from 'node:http';
createServer(async (q, r) => {
  let body = ''; for await (const c of q) body += c;
  r.setHeader('content-type', 'application/json');
  if (q.url === '/mcp') {
    const { id, method, params } = JSON.parse(body);
    if (method === 'tools/call') console.log('gateway: ' + params.name + ' ' + params.arguments.tool);
    return r.end(JSON.stringify({ jsonrpc: '2.0', id, result: method === 'tools/list' ? { tools: [] }
      : { content: [{ type: 'text', text: '{"call_id":"c1"}' }] } }));
  }
  const last = JSON.stringify(JSON.parse(body).messages.at(-1).content);
  const block = last.includes('tool_result')
    ? { type: 'tool_use', id: 'b', name: 'submit_result', input: { answer: last.includes('12') ? '12 USD' : 'wrong price' } }
    : { type: 'tool_use', id: 'a', name: 'lookup_price', input: { id: 'x1' } };
  r.end(JSON.stringify({ content: [block], stop_reason: 'tool_use', usage: { input_tokens: 1, output_tokens: 1 } }));
}).listen(18977, '127.0.0.1');
`

func TestMetalAgentRunInTypeScript(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	imageRoot := os.Getenv("FAAS_TEST_AGENT_CODE_IMAGE_ROOT")
	if kernel == "" || base == "" || imageRoot == "" {
		t.Skip("set FAAS_TEST_KERNEL, FAAS_TEST_AGENT_RUN_BASE and FAAS_TEST_AGENT_CODE_IMAGE_ROOT (the unpacked image of an agent with a lookup_price tool, built from agentcode.Dockerfile)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	definition, err := agentcode.ReadDefinition(imageRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := gregalemanifest.ParseAgentDefinition("support", "agents/support.ts", []byte(definition.JSON), api.PlanPro); err != nil {
		t.Fatalf("settings %s: %v", definition.JSON, err)
	}
	image := sellerImageDrive(t, imageRoot)
	before := fileSHA256(t, image)
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	ctx := context.Background()
	const id = "agent-run-code"
	if _, err := m.WakeAgentRun(ctx, AgentRunWakeRequest{Instance: id, AccountID: "acct-agent-run", Plan: api.PlanPro,
		BaseKey: base, LayerKey: agentRunLayer(t), ImageKey: image, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000}); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), id) })
	// The version's own command runs unchanged after the model is up.
	script := `node /input/model.mjs & model=$!; sleep 2; "$@"; code=$?; kill $model; exit $code`
	result, _, err := m.RunAgent(ctx, id, agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-code",
		Command: append([]string{"sh", "-c", script, "run"}, agentcode.RunCommand()...),
		Env: map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:18977", "ANTHROPIC_API_KEY": "test",
			api.AgentCapabilityMCPURLEnv: "http://127.0.0.1:18977/mcp"},
		Files: []agentrunproto.File{{Path: "prompt.txt", Content: []byte("What does x1 cost?")}, {Path: "event.json", Content: []byte("{}")},
			{Path: "model.mjs", Content: []byte(codeAgentModel)}},
		TimeoutSec: 60, MaxLogBytes: 1 << 20, MaxResultBytes: 64 << 10, MaxOutputFiles: 8, MaxOutputBytes: 1 << 20}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var answer struct{ Answer string }
	if result.Status != agentrunproto.StatusSucceeded || json.Unmarshal(result.Result, &answer) != nil || !strings.Contains(answer.Answer, "12 USD") {
		t.Fatalf("status %s failure %q result %s\nstdout %s\nstderr %s", result.Status, result.FailureCode, result.Result, result.Stdout, result.Stderr)
	}
	for _, asked := range []string{"gateway: gregale_admit lookup_price", "gateway: gregale_report lookup_price"} {
		if !strings.Contains(string(result.Stdout), asked) {
			t.Errorf("no %q in\n%s", asked, result.Stdout)
		}
	}
	if fileSHA256(t, image) != before {
		t.Error("the run changed the shared image")
	}
}
