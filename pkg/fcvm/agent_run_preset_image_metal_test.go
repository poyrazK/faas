//go:build metal

package fcvm

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

// presetImageModel answers both model APIs the presets speak: it asks for one
// shell command and then repeats what the command printed.
const presetImageModel = `import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
CMD = "echo TOOLRAN; . /etc/os-release; echo os-$ID; echo uid-$(id -u); echo path-$PATH"
def anthropic(b):
    names = {t["name"].lower(): t["name"] for t in b.get("tools", []) if "name" in t}
    res = [c for m in b["messages"] if isinstance(m["content"], list) for c in m["content"] if c.get("type") == "tool_result"]
    if "bash" in names and not res:
        block = {"type": "tool_use", "id": "toolu_1", "name": names["bash"], "input": {}}
        delta, stop = {"type": "input_json_delta", "partial_json": json.dumps({"command": CMD, "description": "check"})}, "tool_use"
    else:
        block, stop = {"type": "text", "text": ""}, "end_turn"
        delta = {"type": "text_delta", "text": "RESULT " + (json.dumps(res[-1]["content"]) if res else "title")}
    return [("message_start", {"message": {"id": "m", "type": "message", "role": "assistant", "model": b["model"], "content": [],
             "stop_reason": None, "stop_sequence": None, "usage": {"input_tokens": 5, "output_tokens": 1}}}),
            ("content_block_start", {"index": 0, "content_block": block}), ("content_block_delta", {"index": 0, "delta": delta}),
            ("content_block_stop", {"index": 0}),
            ("message_delta", {"delta": {"stop_reason": stop, "stop_sequence": None}, "usage": {"output_tokens": 5}}), ("message_stop", {})]
def openai(b):
    names = {t.get("name") for t in b.get("tools", [])}
    res = [i for i in b["input"] if isinstance(i, dict) and i.get("type") == "function_call_output"]
    args = {"exec_command": {"cmd": CMD}, "shell_command": {"command": CMD}, "shell": {"command": ["sh", "-c", CMD]}}
    tool = next((n for n in args if n in names), None)
    if tool and not res:
        item = {"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": tool, "arguments": json.dumps(args[tool])}
    else:
        text = "RESULT " + (json.dumps(res[-1]["output"]) if res else "no shell tool in " + str(names))
        item = {"type": "message", "id": "msg_1", "role": "assistant", "content": [{"type": "output_text", "text": text}]}
    usage = {"input_tokens": 5, "input_tokens_details": None, "output_tokens": 5, "output_tokens_details": None, "total_tokens": 10}
    return [("response.created", {"response": {"id": "r"}}), ("response.output_item.done", {"output_index": 0, "item": item}),
            ("response.completed", {"response": {"id": "r", "usage": usage}})]
class Model(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_HEAD(self): self.send_response(200); self.end_headers()
    def do_GET(self): self.send_response(404); self.end_headers()
    def do_POST(self):
        b = json.loads(self.rfile.read(int(self.headers["content-length"])) or "{}")
        self.send_response(200)
        if "count_tokens" in self.path:
            self.send_header("content-type", "application/json"); self.end_headers(); self.wfile.write(b'{"input_tokens":5}'); return
        self.send_header("content-type", "text/event-stream"); self.end_headers()
        for name, data in (openai if "responses" in self.path else anthropic)(b):
            self.wfile.write(f"event: {name}\ndata: {json.dumps({'type': name, **data})}\n\n".encode())
ThreadingHTTPServer(("127.0.0.1", 18991), Model).serve_forever()
`

// adr: 20261231150500 §2 — every preset runs in an image of the agent's own,
// of another distribution, and its commands see that image. The same runs in
// the shared base show that a failure is the image's.
func TestMetalAgentRunPresetInItsOwnImage(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	imageRoot := os.Getenv("FAAS_TEST_SANDBOX_IMAGE_ROOT")
	if kernel == "" || base == "" || imageRoot == "" {
		t.Skip("set FAAS_TEST_KERNEL, FAAS_TEST_AGENT_RUN_BASE and FAAS_TEST_SANDBOX_IMAGE_ROOT (an unpacked Debian image; the agent base is Alpine)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	image, layer := sellerImageDrive(t, imageRoot), agentRunLayer(t)
	imageBefore, baseBefore := fileSHA256(t, image), fileSHA256(t, base)
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	ctx := context.Background()

	harnesses := map[string]string{
		"claude": `ANTHROPIC_BASE_URL=http://127.0.0.1:18991 ANTHROPIC_API_KEY=x claude -p hi --allowedTools Bash`,
		"opencode": `echo '{"provider":{"anthropic":{"options":{"baseURL":"http://127.0.0.1:18991/v1"}}},"permission":"allow","autoupdate":false}' > opencode.json
ANTHROPIC_API_KEY=x opencode run -m anthropic/claude-sonnet-5-5 hi`,
		"codex": `codex exec --skip-git-repo-check -s workspace-write -m gpt-5 -c model_provider=fake \
  -c 'model_providers.fake={name="fake",base_url="http://127.0.0.1:18991/v1",wire_api="responses"}' hi`,
	}
	for _, where := range []struct{ name, image, os, python string }{
		{"base", "", "os-alpine", "python3"},
		{"debian", image, "os-debian", agentPresetBaseMount + "/usr/bin/python3"},
	} {
		for name, command := range harnesses {
			t.Run(where.name+"/"+name, func(t *testing.T) {
				id := "agent-preset-" + where.name + "-" + name
				if _, err := m.WakeAgentRun(ctx, AgentRunWakeRequest{Instance: id, AccountID: "acct-agent-run", Plan: api.PlanPro,
					BaseKey: base, LayerKey: layer, ImageKey: where.image, VcpuCount: 1, MemSizeMiB: 2048, CPUMillicores: 1000}); err != nil {
					t.Fatalf("wake: %v", err)
				}
				t.Cleanup(func() { _ = m.Destroy(context.Background(), id) })
				script := where.python + ` /input/model.py & sleep 2
command -v ` + name + `; ` + command + ` </dev/null; code=$?; kill %1; exit $code`
				preset := ""
				if where.image != "" {
					preset = strings.Replace(name, "claude", "claude-code", 1)
				}
				result, _, err := m.RunAgent(ctx, id, agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-preset", Command: []string{"sh", "-c", script},
					Env:        map[string]string{"DISABLE_AUTOUPDATER": "1", "USE_BUILTIN_RIPGREP": "0", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"},
					Files:      []agentrunproto.File{{Path: "model.py", Content: []byte(presetImageModel)}},
					PresetBase: preset, TimeoutSec: 90, MaxLogBytes: 1 << 20, MaxResultBytes: 64 << 10, MaxOutputFiles: 8, MaxOutputBytes: 1 << 20}, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				out := string(result.Stdout)
				_, answer, answered := strings.Cut(out, "RESULT ")
				if result.Status != agentrunproto.StatusSucceeded || !answered || !strings.Contains(answer, "TOOLRAN") || !strings.Contains(answer, where.os) || !strings.Contains(answer, "uid-1000") {
					t.Fatalf("status %s exit %d failure %q %s\nstdout %s\nstderr %s", result.Status, result.ExitCode, result.FailureCode, result.FailureMessage, out, result.Stderr)
				}
				if where.image != "" && !strings.Contains(out, "/run/gregale/bin/"+name) {
					t.Errorf("the preset's own command is not the first on PATH:\n%s", out)
				}
				// A login shell would have replaced PATH with Debian's own.
				if where.image != "" && !strings.Contains(answer, "/run/gregale/bin:") {
					t.Errorf("the harness's commands lost the image's PATH:\n%s", answer)
				}
			})
		}
	}
	if fileSHA256(t, image) != imageBefore || fileSHA256(t, base) != baseBefore {
		t.Error("a run changed a shared image")
	}
}

// agentPresetBaseMount is where guest-init mounts the shared base.
const agentPresetBaseMount = "/run/gregale/base"
