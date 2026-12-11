package journeys

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A headless agent with a computer (ADR-20261208082038, ADR-20261209153953):
// an agent with no person present connects with a sandbox-only agent key. It
// starts a sandbox and runs code and files in it through Gregale MCP, cannot
// deploy, its sessions record the key that created them, and revoking the key
// closes its running session with the key's reason, which the account's
// webhook for sandbox.ended receives (ADR-20261210083328). The webhook check
// skips where events or account webhooks are not offered.
func TestHeadlessAgentSandbox(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &headlessAgentJourney{sandboxJourney: sandboxJourney{tg: tg, label: tg.slug("hla"), top: t}}
	if j.noEvents = capabilitiesUnavailable(t, tg, "events", "event-subscriptions"); j.noEvents == "" {
		j.receiver = tg.app(t, "hlaevents")
	}
	s := newStory(t)
	s.check("connect_hint_names_the_sandbox_toolset", j.connectHint)
	s.check("sandbox_ended_webhook", j.eventWebhook)
	if !s.step("sandbox_only_agent_key", j.mintKey) {
		return
	}
	s.check("mcp_lists_sandbox_tools_not_deploys", j.toolList)
	if !s.step("mcp_runs_code_and_files_in_a_sandbox", j.useSandbox) {
		return
	}
	s.check("key_cannot_deploy", j.cannotDeploy)
	s.check("session_records_its_creator_key", j.creatorKey)
	if !s.step("revoking_the_key_closes_its_session", j.revokeCloses) {
		return
	}
	s.check("webhook_names_the_revoked_key", j.revokedEvent)
}

type headlessAgentJourney struct {
	sandboxJourney
	keyID string
	// observer reads the session after the agent key is revoked.
	observer string
	// receiver is the sandbox-event-worker app; noEvents says why there is
	// none. hooked: its account webhook for sandbox.ended exists.
	receiver, noEvents string
	hooked             bool
}

// eventWebhook deploys the event receiver and points an account webhook for
// sandbox.ended at it.
func (j *headlessAgentJourney) eventWebhook(t *testing.T) {
	if j.receiver == "" {
		t.Skip(j.noEvents)
	}
	j.tg.deployWith(t, j.receiver, false, "--path", fixtureSource(t, "sandbox-event-worker"))
	sandboxEventWebhook(t, j.top, j.tg, j.receiver, "hla-hooks")
	j.hooked = true
}

// revokedEvent: the session's sandbox.ended reaches the account webhook with
// outcome key_revoked.
func (j *headlessAgentJourney) revokedEvent(t *testing.T) {
	if !j.hooked {
		t.Skip("no account webhook for sandbox.ended (see sandbox_ended_webhook)")
	}
	waitSandboxEventLog(t, j.tg, j.receiver, j.id,
		"e2e-sandbox-event via=webhook type=sandbox.ended sandbox="+j.id+" label="+j.label+" outcome=key_revoked")
}

// connectHint: a headless connection keeps the core toolset and says how to
// add sandboxes (ADR-20261208082038 amendment 1). --dry-run writes nothing
// and mints no key.
func (j *headlessAgentJourney) connectHint(t *testing.T) {
	res := j.tg.ok(t, time.Minute, "mcp", "connect", "--client", "codex", "--headless", "--dry-run")
	var out struct {
		SandboxHint string `json:"sandbox_hint"`
	}
	if err := json.Unmarshal(res.stdout, &out); err != nil {
		t.Fatalf("decode mcp connect: %v: %s", err, tail(string(res.stdout), 500))
	}
	if !strings.Contains(out.SandboxHint, "--toolsets core,sandbox") || !strings.Contains(out.SandboxHint, "--force") {
		t.Errorf("sandbox_hint = %q; want the rerun with --toolsets core,sandbox and --force", out.SandboxHint)
	}
	with := j.tg.ok(t, time.Minute, "mcp", "connect", "--client", "codex", "--headless", "--dry-run", "--toolsets", "core,sandbox")
	if strings.Contains(string(with.stdout), "sandbox_hint") {
		t.Errorf("a connection with the sandbox toolset still got the hint: %s", tail(string(with.stdout), 500))
	}
}

// mintKey makes the key `mcp connect --headless --toolsets sandbox` mints:
// agent plus sandboxes:write, no deploy authority.
func (j *headlessAgentJourney) mintKey(t *testing.T) {
	j.key, j.keyID = j.tg.scopedKeyWithID(t, j.top, "headless-sbx", "agent", "sandboxes:write")
	j.observer, _ = j.tg.scopedKeyWithID(t, j.top, "headless-sbx-observer", "sandboxes:read")
}

// mcpSession connects to Gregale MCP as the agent with the sandbox toolset.
func (j *headlessAgentJourney) mcpSession(t *testing.T, ctx context.Context) *mcp.ClientSession {
	t.Helper()
	client := &http.Client{Transport: journeyAgentBearer{token: j.key, toolsets: "core,sandbox"}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "headless-agent-journey", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: j.tg.api + "/mcp", HTTPClient: client, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// toolList: the sandbox write tools are listed; deploy tools are not.
func (j *headlessAgentJourney) toolList(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	tools, err := j.mcpSession(t, ctx).ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"gregale_create_sandbox", "gregale_run_sandbox_command", "gregale_write_sandbox_file", "gregale_read_sandbox_file", "gregale_close_sandbox"} {
		if !names[want] {
			t.Errorf("%s is not listed for a sandbox-only agent key", want)
		}
	}
	for name := range names {
		if strings.Contains(name, "deploy") || strings.Contains(name, "promote") || strings.Contains(name, "rollback") {
			t.Errorf("%s is listed for a key without deploy authority", name)
		}
	}
}

// useSandbox creates a session, writes a file, runs code that reads it and
// reads the result back, all through MCP tools.
func (j *headlessAgentJourney) useSandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	session := j.mcpSession(t, ctx)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, _ := json.Marshal(result.StructuredContent)
		if result.IsError {
			text := string(raw)
			for _, c := range result.Content {
				if tc, ok := c.(*mcp.TextContent); ok {
					text = tc.Text
				}
			}
			if strings.Contains(text, "sandbox_unsupported") || strings.Contains(text, "capability_not_released") {
				t.Skipf("sandboxes are not offered here: %s", tail(text, 300))
			}
			t.Fatalf("%s failed: %s", name, tail(text, 500))
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	created := call("gregale_create_sandbox", map[string]any{"preset": "codex", "labels": map[string]string{"e2ej": j.label}, "wait_seconds": 0})
	j.id, _ = created["id"].(string)
	if j.id == "" {
		t.Fatalf("gregale_create_sandbox answered no id: %v", created)
	}
	id, observer := j.id, j.observer
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, observer) })
	j.token = j.waitReady(t, j.id)

	call("gregale_write_sandbox_file", map[string]any{"sandbox_id": j.id, "path": "in.txt", "content": "headless " + j.label + "\n"})
	run := call("gregale_run_sandbox_command", map[string]any{"sandbox_id": j.id, "shell": "tr a-z A-Z < in.txt > out.txt && cat out.txt"})
	if raw, _ := json.Marshal(run); !strings.Contains(string(raw), strings.ToUpper("headless "+j.label)) {
		t.Errorf("the command's output does not show the file it read: %s", tail(string(raw), 500))
	}
	read := call("gregale_read_sandbox_file", map[string]any{"sandbox_id": j.id, "path": "out.txt"})
	if content, _ := read["content"].(string); strings.TrimSpace(content) != strings.ToUpper("headless "+j.label) {
		t.Errorf("out.txt = %q", content)
	}
}

// cannotDeploy: the agent key reaches sandboxes only; creating an app is
// refused for the missing scope.
func (j *headlessAgentJourney) cannotDeploy(t *testing.T) {
	res := j.tg.apiCall(http.MethodPost, "/v1/apps", map[string]any{"slug": j.tg.slug("hla-app")}, j.key)
	if res.err != nil {
		t.Fatalf("create app: %v", res.err)
	}
	if res.status != http.StatusForbidden {
		if res.status/100 == 2 {
			var app struct {
				Slug string `json:"slug"`
			}
			if json.Unmarshal(res.body, &app) == nil && app.Slug != "" {
				j.tg.run(t, time.Minute, "app", "delete", app.Slug, "--yes")
			}
		}
		t.Errorf("a sandbox-only agent key creating an app answered %d, want 403: %s", res.status, tail(string(res.body), 300))
	}
}

// creatorKey: the session records the key that created it and lists by it
// (ADR-20261209153953 §1).
func (j *headlessAgentJourney) creatorKey(t *testing.T) {
	res := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+j.id, nil, j.observer)
	var v struct {
		CreatedByKeyID string `json:"created_by_key_id"`
	}
	if res.err != nil || res.status != http.StatusOK || json.Unmarshal(res.body, &v) != nil {
		t.Fatalf("get sandbox: %s", j.tg.redact(res.String()))
	}
	if v.CreatedByKeyID != j.keyID {
		t.Errorf("created_by_key_id = %q, want the agent key %q", v.CreatedByKeyID, j.keyID)
	}
	list := j.tg.apiCall(http.MethodGet, "/v1/sandboxes?created_by_key="+j.keyID, nil, j.observer)
	if list.err != nil || list.status != http.StatusOK || !strings.Contains(string(list.body), j.id) {
		t.Errorf("listing by creator key does not show the session: %s", j.tg.redact(list.String()))
	}
}

// revokeCloses: revoking the agent key closes its running session, and the
// session's outcome names the revoked key (ADR-20261209153953 §2,
// amendment 1).
func (j *headlessAgentJourney) revokeCloses(t *testing.T) {
	j.tg.ok(t, time.Minute, "key", "delete", j.keyID)
	deadline := time.Now().Add(3 * time.Minute)
	for {
		res := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+j.id, nil, j.observer)
		var v sandboxView
		if res.err == nil && res.status == http.StatusOK && json.Unmarshal(res.body, &v) == nil {
			switch v.State {
			case "closed", "expired", "failed":
				if v.Outcome == nil || v.Outcome.Code != "key_revoked" {
					t.Errorf("the session ended %s with outcome %+v; want key_revoked", v.State, v.Outcome)
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session is still open 3 minutes after its key was revoked: %s", j.tg.redact(res.String()))
		}
		time.Sleep(5 * time.Second)
	}
}
