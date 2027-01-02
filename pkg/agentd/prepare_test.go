// adr: 20261027090010, 20261027090014
package agentd

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// What a preset's prompt ends with at a 120 s timeout, without and with models
// on the Pro plan's default budget.
var (
	limits120  = "\n\n" + agentharness.LimitsNote(120, 0)
	limitsPaid = "\n\n" + agentharness.LimitsNote(120, 200_000)
)

func TestPrepare(t *testing.T) {
	codex, _ := agentpresets.Lookup("codex")
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "hobby", TimeoutSec: 120,
		Harness: agentstore.Harness{Preset: "codex", Run: codex.Run}, Template: "Fix {{inputs.issue}}", Inputs: json.RawMessage(`{"issue":"#9"}`)}
	machine, req, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	if machine.RAMMB != codex.DefaultRAMMB || machine.VCPU != api.AgentRunVCPUMax[api.PlanHobby.PlanIndex()] || machine.CPUMillicores != 1000 {
		t.Fatalf("machine %+v", machine)
	}
	if req.Command[len(req.Command)-1] != "Fix #9"+limits120 || string(req.Files[0].Content) != "Fix #9" || string(req.Files[1].Content) != `{"issue":"#9"}` {
		t.Fatalf("request %+v", req)
	}
	if req.MaxResultBytes != api.AgentResultMaxBytes[api.PlanHobby.PlanIndex()] || req.TimeoutSec != 120 {
		t.Fatalf("limits %+v", req)
	}

	big := claim
	big.Plan, big.RAMMB = "hobby", 4096
	if machine, _, err := prepare(big); err != nil || machine.RAMMB != api.AgentRunRAMMBMax[api.PlanHobby.PlanIndex()] {
		t.Fatalf("a size above the plan is capped: %+v %v", machine, err)
	}
	claude := claim
	claude.Harness = agentstore.Harness{Preset: "claude-code"}
	if _, req, err := prepare(claude); err != nil || req.Env["DISABLE_AUTOUPDATER"] != "1" ||
		req.Env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] != "1" || req.Command[0] != "claude" {
		t.Fatalf("preset defaults: %+v %v", req, err)
	}
	image := claim
	image.Harness = agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"agent", "--task={prompt}"}}
	if machine, req, err := prepare(image); err != nil || !maps.Equal(req.Env, map[string]string{"GREGALE_RUN_ID": image.RunID, "GREGALE_RUN_TIMEOUT_SEC": "120"}) || req.Command[1] != "--task=Fix #9" || machine.RAMMB != api.AgentImageDefaultRAMMB {
		t.Fatalf("image harness: %+v %+v %v", machine, req, err)
	}
	for name, mutate := range map[string]func(*agentstore.Claim){
		"free plan":    func(c *agentstore.Claim) { c.Plan = "free" },
		"no command":   func(c *agentstore.Claim) { c.Harness = agentstore.Harness{Image: "x:1"} },
		"huge prompt":  func(c *agentstore.Claim) { c.Template = strings.Repeat("p", 300<<10) },
		"unknown plan": func(c *agentstore.Claim) { c.Plan = "gold" },
	} {
		c := claim
		mutate(&c)
		if _, _, err := prepare(c); err == nil {
			t.Errorf("%s: prepared", name)
		}
	}
}

// Each provider with an integration gets its base URL under the relay and a
// placeholder key; a provider without one gets nothing (ADR-20261027090010 §3, §7).
func TestPrepareModelEnv(t *testing.T) {
	const id = "0b6a3c2e-8f47-4d3b-9a1e-2c5d7e9f1a3b"
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "go",
		Harness:      agentstore.Harness{Preset: "opencode", Models: map[string]string{"anthropic": "ANTHROPIC_BASE_URL", "openai": "OPENAI_BASE_URL"}},
		Integrations: map[string]string{"anthropic": id}}
	_, req, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	// OpenCode's AI SDK takes the base URL to include /v1; Claude Code's
	// Anthropic SDK appends /v1/messages itself.
	if req.Env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:2774/i/"+id+"/v1" || req.Env["ANTHROPIC_API_KEY"] != relayPlaceholderKey {
		t.Fatalf("anthropic env %v", req.Env)
	}
	claude := claim
	claude.Harness.Preset = "claude-code"
	if _, req, err := prepare(claude); err != nil || req.Env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:2774/i/"+id {
		t.Fatalf("claude-code anthropic env %v %v", req.Env, err)
	}
	if _, ok := req.Env["OPENAI_BASE_URL"]; ok {
		t.Fatalf("a provider without an integration got a base URL: %v", req.Env)
	}
	image := claim
	image.Harness = agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"agent"}, Models: map[string]string{"openai": "LLM_URL"}}
	image.Integrations = map[string]string{"openai": id}
	if _, req, err := prepare(image); err != nil || req.Env["LLM_URL"] != "http://127.0.0.1:2774/i/"+id+"/v1" || req.Env["OPENAI_API_KEY"] != relayPlaceholderKey {
		t.Fatalf("image env %v %v", req.Env, err)
	}
}

// adr: 20261027090016 amendment 1 — a run whose version allows a tool gets
// the capability gateway's MCP URL; one whose policy allows nothing does not.
func TestPrepareCapabilityEnv(t *testing.T) {
	base := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "go",
		Harness: agentstore.Harness{Preset: "opencode"}}
	allowed := base
	allowed.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow}}}
	denied := base
	denied.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityDeny}},
		Budgets: &api.AgentCapabilityBudgets{ToolCalls: 10}}
	turn := base // adr: 20261224213000 amendment 5: it may ask its user
	turn.ConversationID = "conv-1"
	for name, tc := range map[string]struct {
		claim agentstore.Claim
		want  string
	}{
		"allowed": {allowed, "http://127.0.0.1:2774/mcp"},
		"a turn":  {turn, "http://127.0.0.1:2774/mcp"},
		"denied":  {denied, ""},
		"none":    {base, ""},
	} {
		_, req, err := prepare(tc.claim)
		if err != nil {
			t.Fatal(err)
		}
		if got := req.Env[api.AgentCapabilityMCPURLEnv]; got != tc.want {
			t.Errorf("%s: %s=%q, want %q", name, api.AgentCapabilityMCPURLEnv, got, tc.want)
		}
	}
}

// adr: 20261230130000 §2 — the VM resolves the names of the version's private
// access and a preset's model is told of them; a platform tenant's run has none.
func TestPreparePrivateAccess(t *testing.T) {
	codex, _ := agentpresets.Lookup("codex")
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "go",
		Harness: agentstore.Harness{Preset: "codex", Run: codex.Run}, CapabilityPolicy: &api.AgentCapabilityPolicy{Private: &api.AgentPrivateAccess{
			Apps:       []api.AgentPrivateApp{{App: "orders", ReadOnly: true}, {App: "billing", Environment: "staging"}},
			Connectors: []api.AgentPrivateConnector{{Connector: "office", Services: []string{"db"}, Trusted: true}}}}}
	want := []string{"orders.internal", "billing.staging.internal", "db.office.connector.internal"}
	_, req, err := prepare(claim)
	if err != nil || !slices.Equal(req.PrivateHosts, want) {
		t.Fatalf("hosts %v, %v", req.PrivateHosts, err)
	}
	prompt := req.Command[len(req.Command)-1]
	for _, line := range []string{"http://orders.internal (read-only)", "http://billing.staging.internal\n", "db.office.connector.internal, over TCP"} {
		if !strings.Contains(prompt, line) {
			t.Errorf("the prompt does not say %q: %s", line, prompt)
		}
	}
	for name, change := range map[string]func(*agentstore.Claim){
		"a tenant's run": func(c *agentstore.Claim) { c.TenantID = "tenant-1" },
		"no policy":      func(c *agentstore.Claim) { c.CapabilityPolicy = nil },
	} {
		c := claim
		change(&c)
		if _, req, err := prepare(c); err != nil || len(req.PrivateHosts) != 0 || strings.Contains(req.Command[len(req.Command)-1], ".internal") {
			t.Errorf("%s: hosts %v, %v", name, req.PrivateHosts, err)
		}
	}
}

func TestAIBudget(t *testing.T) {
	for _, tc := range []struct {
		plan   string
		budget int64
		want   int64
	}{
		{"hobby", 0, 50_000}, {"pro", 0, 200_000}, {"scale", 0, 500_000}, {"pro", 12_345, 12_345}, {"gold", 0, 0},
	} {
		if got := aiBudget(agentstore.Claim{Plan: tc.plan, AIBudgetMillicents: tc.budget}); got != tc.want {
			t.Errorf("%s/%d: %d, want %d", tc.plan, tc.budget, got, tc.want)
		}
	}
}

// adr: 20261027090016 amendment 2 — a preset harness is told about the
// gateway with a tool timeout long enough for an approval; a seller's own
// command and a run without tools are left as they are.
func TestPrepareWiresPresetHarnesses(t *testing.T) {
	policy := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityApprove}}}
	const url = "http://127.0.0.1:2774/mcp"
	for _, name := range []string{"codex", "claude-code", "opencode"} {
		preset, _ := agentpresets.Lookup(name)
		claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "go",
			Harness: agentstore.Harness{Preset: name, Run: preset.Run}, CapabilityPolicy: policy}
		_, req, err := prepare(claim)
		if err != nil {
			t.Fatal(err)
		}
		cmd := strings.Join(req.Command, " ")
		if req.Command[0] != preset.Run[0] || !slices.Contains(req.Command, "go"+limits120) {
			t.Errorf("%s: command %q lost the binary or the prompt", name, cmd)
		}
		switch name {
		case "codex":
			if !strings.Contains(cmd, `-c mcp_servers.gregale.url="`+url+`"`) ||
				!strings.Contains(cmd, "mcp_servers.gregale.tool_timeout_sec=5520") || req.Command[1] != "-c" ||
				!strings.Contains(cmd, `-c mcp_servers.gregale.default_tools_approval_mode="approve" `) {
				t.Errorf("codex: %q", cmd)
			}
		case "claude-code":
			if !strings.HasSuffix(cmd, `--mcp-config {"mcpServers":{"gregale":{"type":"http","url":"`+url+`"}}} --allowedTools mcp__gregale`) ||
				req.Env["MCP_TOOL_TIMEOUT"] != "5520000" {
				t.Errorf("claude-code: %q %v", cmd, req.Env)
			}
		case "opencode":
			if req.Env["OPENCODE_CONFIG_CONTENT"] != `{"mcp":{"gregale":{"enabled":true,"timeout":5520000,"type":"remote","url":"`+url+`"}}}` ||
				!slices.Equal(req.Command, []string{"opencode", "run", "go" + limits120}) {
				t.Errorf("opencode: %q %v", cmd, req.Env)
			}
		}

		own := claim
		own.Harness.Run = []string{preset.Run[0], "{prompt}"}
		if _, req, err := prepare(own); err != nil || len(req.Command) != 2 || req.Env[api.AgentCapabilityMCPURLEnv] != url {
			t.Errorf("%s with the seller's command: %q %v", name, req.Command, err)
		}
		bare := claim
		bare.CapabilityPolicy = nil
		if _, req, err := prepare(bare); err != nil || strings.Contains(strings.Join(req.Command, " "), "mcp") {
			t.Errorf("%s without tools: %q %v", name, req.Command, err)
		}
	}
}

func TestDeadlineCredit(t *testing.T) {
	approve := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityApprove}}}
	allow := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow}}}
	for name, tc := range map[string]struct {
		policy                   *api.AgentCapabilityPolicy
		timeout, credit, ceiling int
	}{
		"no policy":         {nil, 600, 0, 600},
		"no approve tool":   {allow, 600, 0, 600},
		"room for the cap":  {approve, 600, api.AgentRunApprovalCreditMaxSec, 600 + api.AgentRunApprovalCreditMaxSec},
		"scale plan max":    {approve, 28_800, 3600, 32_400},
		"ceiling bounds it": {approve, agentrunproto.MaxTimeoutSec, 0, agentrunproto.MaxTimeoutSec},
	} {
		credit, ceiling := deadlineCredit(agentstore.Claim{TimeoutSec: tc.timeout, CapabilityPolicy: tc.policy})
		if credit != tc.credit || ceiling != tc.ceiling {
			t.Errorf("%s: credit %d ceiling %d, want %d %d", name, credit, ceiling, tc.credit, tc.ceiling)
		}
	}
}

// Codex ignores OPENAI_BASE_URL, so its preset command selects a provider
// that points at the relay; a run without an OpenAI integration or with the
// seller's own command is left alone.
func TestPrepareRoutesCodexThroughTheRelay(t *testing.T) {
	preset, _ := agentpresets.Lookup("codex")
	const id = "int-1"
	base := agentrunproto.OutboundRelayEndpoint + "/i/" + id + "/v1"
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "go",
		Harness:      agentstore.Harness{Preset: "codex", Run: preset.Run, Models: map[string]string{"openai": "OPENAI_BASE_URL"}},
		Integrations: map[string]string{"openai": id}}
	_, req, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{"codex",
		"-c", `model_provider="gregale"`,
		"-c", `model_providers.gregale.name="gregale"`,
		"-c", `model_providers.gregale.base_url="` + base + `"`,
		"-c", `model_providers.gregale.env_key="OPENAI_API_KEY"`,
		"-c", `model_providers.gregale.wire_api="responses"`,
		"-c", "model_providers.gregale.supports_websockets=false",
		"-c", `sandbox_workspace_write.writable_roots=["/input/repo","/work"]`}, "exec", "--skip-git-repo-check", "-s", "workspace-write", "go"+limitsPaid)
	if !slices.Equal(req.Command, want) || req.Env["OPENAI_API_KEY"] != relayPlaceholderKey {
		t.Errorf("command %q env %v", req.Command, req.Env)
	}

	tools := claim
	tools.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow}}}
	if _, req, err := prepare(tools); err != nil || !strings.Contains(strings.Join(req.Command, " "), `model_provider="gregale"`) ||
		!strings.Contains(strings.Join(req.Command, " "), "mcp_servers.gregale.url=") || req.Command[len(req.Command)-1] != "go"+limitsPaid {
		t.Errorf("codex with tools: %q %v", req.Command, err)
	}
	none := claim
	none.Integrations = nil
	if _, req, err := prepare(none); err != nil || !slices.Equal(req.Command, []string{"codex", "-c", `sandbox_workspace_write.writable_roots=["/input/repo","/work"]`,
		"exec", "--skip-git-repo-check", "-s", "workspace-write", "go" + limits120}) {
		t.Errorf("codex without an integration: %q %v", req.Command, err)
	}
	own := claim
	own.Harness.Run = []string{"codex", "exec", "{prompt}"}
	if _, req, err := prepare(own); err != nil || !slices.Equal(req.Command, []string{"codex", "exec", "go"}) {
		t.Errorf("codex with the seller's command: %q %v", req.Command, err)
	}
	if !slices.Equal(preset.Run, []string{"codex", "exec", "--skip-git-repo-check", "-s", "workspace-write", "{prompt}"}) {
		t.Errorf("the preset's command was modified: %q", preset.Run)
	}
}

// adr: 20261223080000 amendment 1 — only after a run that did not succeed, and
// never for a conversation's turn, whose workspace holds every turn's files.
func TestPrepareReturnsKeptOutputs(t *testing.T) {
	prompt := "go on"
	for name, tc := range map[string]struct {
		unsuccessful bool
		conversation string
		want         string
	}{
		"after a success":     {false, "", ""},
		"after a failure":     {true, "", "1"},
		"a conversation turn": {true, "conv", ""},
	} {
		_, req, err := prepare(agentstore.Claim{RunID: "run-2", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Prompt: &prompt, ConversationID: tc.conversation,
			Harness: agentstore.Harness{Preset: "claude-code"}, Continue: &agentstore.Continuation{FromRunID: "run-1", FromUnsuccessful: tc.unsuccessful}})
		if err != nil || req.Env[agentrunproto.ReturnKeptOutputsEnv] != tc.want {
			t.Errorf("%s: %q, %v; want %q", name, req.Env[agentrunproto.ReturnKeptOutputsEnv], err, tc.want)
		}
		if told := strings.Contains(strings.Join(req.Command, " "), agentharness.KeptOutputsNote); told != (tc.want == "1") {
			t.Errorf("%s: the agent is told of the files it returns: %v", name, told)
		}
	}
}

// adr: 20261223080000 — a follow-up resumes the harness's own session with
// the new prompt alone, wired like a first run; without a session it is a
// fresh conversation on the same files.
func TestPrepareContinuesASession(t *testing.T) {
	prompt := "now fix the tests"
	policy := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow}}}
	for _, preset := range agentpresets.All() {
		claim := agentstore.Claim{RunID: "run-2", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "You triage. {{prompt}}", Prompt: &prompt,
			Harness: agentstore.Harness{Preset: preset.Name, Models: preset.Models}, Continue: &agentstore.Continuation{FromRunID: "run-1", Session: true},
			Integrations: map[string]string{api.AgentModelOpenAI: "integration"}, CapabilityPolicy: policy}
		_, req, err := prepare(claim)
		if err != nil {
			t.Fatal(err)
		}
		cmd := strings.Join(req.Command, " ")
		if !slices.Contains(req.Command, prompt+limitsPaid) || strings.Contains(cmd, "You triage") || req.Env["GREGALE_CONTINUED_FROM"] != "run-1" {
			t.Errorf("%s: %q %v", preset.Name, cmd, req.Env)
		}
		switch preset.Name {
		case "codex":
			if !strings.HasSuffix(cmd, "resume --last "+prompt+limitsPaid) || !strings.Contains(cmd, "mcp_servers.gregale.url") || !strings.Contains(cmd, `model_provider="gregale"`) {
				t.Errorf("codex: %q", cmd)
			}
		case "claude-code":
			if !strings.Contains(cmd, " claude --add-dir /input/repo /work --allowedTools Bash --continue -p "+prompt) || !strings.Contains(cmd, "--mcp-config") {
				t.Errorf("claude-code: %q", cmd)
			}
		case "opencode":
			if !strings.HasSuffix(cmd, " sh opencode run --continue "+prompt+limitsPaid) {
				t.Errorf("opencode: %q", cmd)
			}
		}
		claim.Continue.Session = false
		if _, req, err := prepare(claim); err != nil || !slices.Contains(req.Command, "You triage. "+prompt+"\n\n"+agentharness.RepositoryNote+limitsPaid) || slices.Contains(req.Command, "--continue") || slices.Contains(req.Command, "resume") {
			t.Errorf("%s without a session: %q %v", preset.Name, req.Command, err)
		}
		claim.Continue.Session, claim.Harness.Run = true, []string{preset.Run[0], "mine", "{prompt}"}
		if _, req, err := prepare(claim); err != nil || !slices.Equal(req.Command, []string{preset.Run[0], "mine", "You triage. " + prompt}) {
			t.Errorf("%s with the seller's command: %q %v", preset.Name, req.Command, err)
		}
	}
}

// adr: 20261224162000 — a member of a fan-out runs its variant, the test
// command or the judge's prompt instead of its version's harness.
func TestPrepareFanoutMembers(t *testing.T) {
	claude, _ := agentpresets.Lookup("claude-code")
	codex, _ := agentpresets.Lookup("codex")
	prompt := "look at {{prompt}}"
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "Triage: {{prompt}}", Prompt: &prompt,
		Harness: agentstore.Harness{Preset: "codex", Run: codex.Run, Models: codex.Models}, Integrations: map[string]string{"openai": "i-1", "anthropic": "i-2"},
		CapabilityPolicy: &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: "allow"}}}}

	variant := claim
	variant.Override.Preset = "claude-code"
	_, req, err := prepare(overridden(variant))
	if err != nil || req.Command[0] != claude.Run[0] || req.Env[claude.Models["anthropic"]] == "" || req.Env[codex.Models["openai"]] != "" {
		t.Fatalf("variant %+v %v", req, err)
	}

	// A variant runs in the agent's own image too, from the shared base.
	variant.Harness.Image = agentimage.Ref(strings.Repeat("a", 64))
	if _, req, err := prepare(overridden(variant)); err != nil || req.PresetBase != "claude-code" {
		t.Fatalf("variant in the agent's image %+v %v", req, err)
	}
	if req.PresetBase != "" {
		t.Fatal("a preset without an image asks for the base")
	}

	test := claim
	test.Override.TestCommand = `echo "{prompt}" && npm test`
	test.Harness.Image = agentimage.Ref(strings.Repeat("a", 64))
	_, req, err = prepare(overridden(test))
	if err != nil || req.PresetBase != "" || req.Command[0] != "/bin/sh" || req.Env["GREGALE_TEST_COMMAND"] != test.Override.TestCommand || req.Env[codex.Models["openai"]] != "" {
		t.Fatalf("test %+v %v", req, err)
	}
	for _, arg := range req.Command {
		if strings.Contains(arg, "npm test") {
			t.Errorf("the test command is in the argv, where placeholders are filled in: %q", arg)
		}
	}

	judge := claim
	judge.Override.Preset, judge.Override.ModelsOnly = "codex", true
	judge.Harness.Image, judge.ImageKey = agentimage.Ref(strings.Repeat("a", 64)), "images/a"
	if o := overridden(judge); o.Harness.Image != "" || o.ImageKey != "" {
		t.Errorf("the judge runs in the agent's image: %+v", o.Harness)
	}
	if _, req, err = prepare(overridden(judge)); err != nil || string(req.Files[0].Content) != prompt || req.Env[codex.Models["openai"]] == "" {
		t.Fatalf("judge %+v %v", req, err)
	}
	_, plain, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	for name := range plain.Env {
		if strings.Contains(name, "MCP") && req.Env[name] != "" {
			t.Errorf("the judge got the agent's tools through %s", name)
		}
	}
}

// adr: 20261027090010 amendment 1 — a preset run with a
// repository starts in it with the permissions to edit it and write its
// outputs; one without starts in /work, and a seller's command never changes.
func TestPrepareStartsPresetsInTheRepository(t *testing.T) {
	for _, preset := range agentpresets.All() {
		claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "Write output/result.json",
			Harness: agentstore.Harness{Preset: preset.Name, Run: preset.Run}, Checkout: &agentstore.Checkout{}}
		_, req, err := prepare(claim)
		if err != nil {
			t.Fatal(err)
		}
		if req.Command[0] != "sh" || !strings.Contains(req.Command[2], "cd /input/repo") || req.Command[4] != preset.Run[0] ||
			!slices.Contains(req.Command, "Write output/result.json\n\n"+agentharness.RepositoryNote+limits120) {
			t.Errorf("%s: %q", preset.Name, req.Command)
		}
		if string(req.Files[0].Content) != "Write output/result.json" {
			t.Errorf("%s: prompt.txt %q", preset.Name, req.Files[0].Content)
		}

		own := claim
		own.Harness.Run = []string{preset.Run[0], "{prompt}"}
		if _, req, err := prepare(own); err != nil || !slices.Equal(req.Command, []string{preset.Run[0], "Write output/result.json"}) {
			t.Errorf("%s with the seller's command: %q %v", preset.Name, req.Command, err)
		}

		prompt := "go on"
		resumed := claim
		resumed.Checkout, resumed.Prompt, resumed.Continue = nil, &prompt, &agentstore.Continuation{FromRunID: "run-0", Session: true}
		if _, req, err := prepare(resumed); err != nil || req.Command[0] != "sh" || !slices.Contains(req.Command, prompt+limits120) {
			t.Errorf("%s resumed: %q %v", preset.Name, req.Command, err)
		}
	}
}

// adr: 20261027090010 amendment 2 — a preset is told its limits and where its
// pull request is; a seller's command gets the limits in its environment only.
func TestPrepareTellsLimitsAndPullRequest(t *testing.T) {
	preset, _ := agentpresets.Lookup("codex")
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 600, Template: "go", AIBudgetMillicents: 150_000,
		Harness:      agentstore.Harness{Preset: "codex", Run: preset.Run, Models: preset.Models},
		Integrations: map[string]string{api.AgentModelOpenAI: "integration"}, GitHub: &agentstore.GitHubTarget{Repository: "acme/app", Number: 7}}
	_, req, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	if req.Env[api.AgentRunTimeoutEnv] != "600" || req.Env[api.AgentRunBudgetEnv] != "1.50" ||
		!slices.Contains(req.Command, "go\n\n"+agentharness.PullRequestNote+"\n\n"+agentharness.LimitsNote(600, 150_000)) {
		t.Fatalf("%q %v", req.Command, req.Env)
	}
	own := claim
	own.Harness.Run = []string{"codex", "{prompt}"}
	if _, req, err := prepare(own); err != nil || req.Env[api.AgentRunTimeoutEnv] != "600" || !slices.Equal(req.Command, []string{"codex", "go"}) {
		t.Fatalf("seller's command %q %v %v", req.Command, req.Env, err)
	}
	prompt := "go on"
	resumed := claim
	resumed.Prompt, resumed.Continue = &prompt, &agentstore.Continuation{FromRunID: "run-0", Session: true}
	if _, req, err := prepare(resumed); err != nil || !slices.Contains(req.Command, "go on\n\n"+agentharness.LimitsNote(600, 150_000)) {
		t.Fatalf("resumed %q %v", req.Command, err)
	}
}

// adr: 20261027090010 amendment 1 — the longest template and prompt apid
// accepts still start: the notes send the harness to prompt.txt instead.
func TestPrepareLongestPrompt(t *testing.T) {
	prompt := strings.Repeat("p", api.AgentRunPromptMaxBytes)
	for _, preset := range agentpresets.All() {
		claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Prompt: &prompt,
			Template: strings.Repeat("t", api.AgentPromptTemplateMaxBytes-len("{{prompt}}")) + "{{prompt}}",
			Harness:  agentstore.Harness{Preset: preset.Name, Run: preset.Run}, Checkout: &agentstore.Checkout{}}
		_, req, err := prepare(claim)
		if err != nil {
			t.Fatalf("%s: %v", preset.Name, err)
		}
		if !strings.HasSuffix(string(req.Files[0].Content), prompt) {
			t.Errorf("%s: prompt.txt lost the prompt", preset.Name)
		}
	}
}

// An agent in code finds its notes in a file: in prompt.txt they would take
// the place of the run's inputs.
func TestPrepareCodeNotes(t *testing.T) {
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: agentcode.PromptTemplate,
		Harness: agentstore.Harness{Image: "image", Run: agentcode.RunCommand()}, Memories: []string{"Orders start with 7."},
		EarlierTries: []agentfanout.EarlierTry{{Ordinal: 1, Reason: "it failed"}}}
	files := func(claim agentstore.Claim) map[string]string {
		_, req, err := prepare(claim)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, f := range req.Files {
			out[f.Path] = string(f.Content)
		}
		return out
	}
	got := files(claim)
	if notes := got[agentcode.NotesFile]; got["prompt.txt"] != "" || !strings.Contains(notes, "Orders start with 7.") || !strings.Contains(notes, "/input/earlier-tries/1") {
		t.Errorf("files %q", got)
	}
	claim.EarlierTries, claim.Continue = nil, &agentstore.Continuation{FromRunID: "run-0"}
	if _, noted := files(claim)[agentcode.NotesFile]; noted {
		t.Error("a continued conversation holds the facts already")
	}
}

// A later try of an escalation gets files about the earlier ones and is told
// of them, whatever its harness; too much of it never fails the run.
func TestPrepareEarlierTries(t *testing.T) {
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "Fix it",
		Harness:      agentstore.Harness{Preset: "codex"},
		EarlierTries: []agentfanout.EarlierTry{{Ordinal: 1, Reason: "the test command exited with code 1", TestCommand: "npm test", TestOutput: "1 failed"}}}
	file := func(req agentrunproto.Request, path string) string {
		for _, f := range req.Files {
			if f.Path == path {
				return string(f.Content)
			}
		}
		return ""
	}
	_, req, err := prepare(claim)
	if err != nil {
		t.Fatal(err)
	}
	if got := file(req, "earlier-tries/1/test-output.txt"); got != "1 failed" {
		t.Errorf("test output %q", got)
	}
	if last := req.Command[len(req.Command)-1]; !strings.HasPrefix(last, "Fix it\n\n") || strings.Count(last, "/input/earlier-tries/1") != 1 || file(req, "prompt.txt") != "Fix it" {
		t.Errorf("prompt %q", last)
	}
	claim.Harness = agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"agent", "{prompt}"}}
	if _, req, err := prepare(claim); err != nil || strings.Count(req.Command[1], "/input/earlier-tries/1") != 1 {
		t.Errorf("an agent of its own: %v %q", err, req.Command)
	}
	// The note does not fit an argument that holds more than the prompt, or
	// holds it often; prompt.txt still has it.
	roomy := claim
	for name, tc := range map[string]struct {
		arg    string
		prompt int
	}{
		"embedded": {"my-agent --task '{prompt}' --out " + strings.Repeat("o", 500), agentrunproto.MaxCommandArgBytes - 900},
		"twice":    {"{prompt} {prompt}", agentrunproto.MaxCommandArgBytes/2 - 100},
	} {
		roomy.Template = strings.Repeat("p", tc.prompt)
		roomy.Harness.Run = []string{"sh", "-c", tc.arg}
		_, req, err := prepare(roomy)
		if err != nil || strings.Contains(req.Command[2], "earlier-tries") || !strings.Contains(file(req, "prompt.txt"), "/input/earlier-tries/1") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Every amount of room left beside the inputs gives a run that starts.
	for room := 0; room < 2500; room += 50 {
		tight := claim
		tight.Inputs = json.RawMessage(`{"n":"` + strings.Repeat("x", api.AgentRunInputFilesMaxBytes-room-len("Fix it")-len(`{"n":""}`)) + `"}`)
		if _, _, err := prepare(tight); err != nil {
			t.Errorf("%d bytes of room: %v", room, err)
		}
	}
	claim.Inputs = json.RawMessage(`{"n":"` + strings.Repeat("x", api.AgentRunInputFilesMaxBytes-100) + `"}`)
	if _, req, err := prepare(claim); err != nil || file(req, "earlier-tries/1/why.txt") != "" || strings.Contains(req.Command[1], "earlier-tries") {
		t.Errorf("without room: %v", err)
	}
}
