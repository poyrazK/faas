package journeys

// adr: 20261218142233 — a sandbox session published as a versioned tool
// other agents call.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	sandboxToolsCapability = "sandbox-tools"
	// sandboxToolPublishWait bounds a publish: two captures, a cold boot
	// and one example.
	sandboxToolPublishWait = 10 * time.Minute
	// sandboxToolPrice is what the second account owes per call. Its charge
	// stays on the month's open statement and is never invoiced.
	sandboxToolPrice           = "0.01"
	sandboxToolPriceMillicents = 1000
)

// sandboxToolProgram upper-cases its input's text and reports whether the
// publishing session's /tmp marker is there: only a call that carried the
// session's memory would see it. {"fail":true} exits 3; {"file":true} leaves
// a file for the caller.
const sandboxToolProgram = `const fs = require("fs");
const input = JSON.parse(fs.readFileSync(0, "utf8"));
if (input.fail) { console.error("asked to fail"); process.exit(3); }
if (input.file) {
  fs.mkdirSync("/workspace/.gregale/out", { recursive: true });
  fs.writeFileSync("/workspace/.gregale/out/report.txt", "report " + input.text);
}
console.log(JSON.stringify({ upper: input.text.toUpperCase(), marker: fs.existsSync("/tmp/publisher") }));
`

const (
	sandboxToolInput = `{"type":"object","properties":{"text":{"type":"string"},"fail":{"type":"boolean"},"file":{"type":"boolean"}},` +
		`"required":["text"],"additionalProperties":false}`
	sandboxToolOutput = `{"type":"object","properties":{"upper":{"type":"string"},"marker":{"type":"boolean"}},"required":["upper","marker"]}`
)

// sandboxToolJourney is one published tool.
type sandboxToolJourney struct {
	*sandboxJourney
	tool string
}

// toolCallView is `gregale sandbox tool call --json`.
type toolCallView struct {
	ID       string `json:"id"`
	Version  int    `json:"version"`
	State    string `json:"state"`
	ExitCode *int   `json:"exit_code"`
	Output   struct {
		Upper  string `json:"upper"`
		Marker bool   `json:"marker"`
	} `json:"output"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
	Files *struct {
		Bytes int64  `json:"bytes"`
		URL   string `json:"url"`
	} `json:"files"`
	PriceMillicents int64 `json:"price_millicents"`
	Charged         bool  `json:"charged"`
}

func TestSandboxTools(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxToolJourney{sandboxJourney: &sandboxJourney{tg: tg, label: tg.slug("sbxt"), top: t}}
	j.tool = j.label
	s := newStory(t)
	s.check("gating", j.gating)
	if j.storageHidden(t, sandboxToolsCapability) {
		t.Skipf("capability %s is not released to this account (`gregale feature list` lists it hidden)", sandboxToolsCapability)
	}
	j.key = tg.scopedKey(t, "sandbox-tools", "agent", "apps:read", "sandboxes:write")
	j.sweepTools(t)
	if !s.step("publish", j.publish) {
		return
	}
	if j.tool == "" {
		t.Skip("sandbox tools are not offered here")
	}
	s.check("cli_call", j.cliCall)
	s.check("call_returns_files", j.callFiles)
	s.check("mcp_call", j.mcpCall)
	s.check("agent_builds_and_publishes", j.mcpPublish)
	s.check("granted_call_is_charged", j.grantedCall)
	s.step("delete", j.deleteTool)
}

// gating checks that the API and the CLI follow the capability view.
func (j *sandboxToolJourney) gating(t *testing.T) {
	hidden := j.storageHidden(t, sandboxToolsCapability)
	t.Logf("%s hidden for this account: %t", sandboxToolsCapability, hidden)
	res := j.tg.run(t, time.Minute, "sandbox", "tool", "list", "--json")
	switch {
	case hidden && res.exit == 0:
		t.Errorf("hidden, `gregale sandbox tool list` succeeded: %s", tail(string(res.stdout), 200))
	case !hidden && res.exit != 0:
		t.Errorf("released, `gregale sandbox tool list` exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 300)))
	}
}

// sweepTools deletes tools a crashed run left more than two hours ago; each
// keeps a stored checkpoint.
func (j *sandboxToolJourney) sweepTools(t *testing.T) {
	res := j.tg.run(t, time.Minute, "sandbox", "tool", "list", "--json")
	if res.exit != 0 {
		return
	}
	docs := objects(t, res.stdout)
	for _, d := range docs {
		d["slug"] = d["name"]
	}
	for _, name := range staleSlugs(docs, time.Now().Add(-2*time.Hour), j.tg.runID) {
		j.tg.run(t, time.Minute, "sandbox", "tool", "delete", name)
	}
}

// publish writes the program into a session, publishes the session and
// closes it: the tool outlives it.
func (j *sandboxToolJourney) publish(t *testing.T) {
	src := j.cliSession(t, "--preset", "codex", "--label", "e2ej="+j.label)
	token := j.waitReady(t, src)
	if out := j.run(t, src, token, "", "cat > /workspace/tool.js <<'EOF'\n"+sandboxToolProgram+"EOF\necho here > /tmp/publisher"); out.ExitCode != 0 {
		t.Fatalf("write the program: exit %d: %s", out.ExitCode, tail(out.Stderr, 300))
	}
	dir := t.TempDir()
	file := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	start := time.Now()
	res := j.tg.run(t, sandboxToolPublishWait+time.Minute, "sandbox", "tool", "publish", src, "--name", j.tool, "--entrypoint", "tool.js",
		"--description", "Upper-cases text (end-to-end journey)", "--schema", file("input.json", sandboxToolInput),
		"--output-schema", file("output.json", sandboxToolOutput), "--example", "hello="+file("hello.json", `{"text":"hello"}`),
		"--wait-timeout", sandboxToolPublishWait.String(), "--json")
	tool := j.tool
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandbox-tools/"+tool, nil, j.key) })
	if res.exit != 0 {
		j.tool = ""
		j.skipCLIUnavailable(t, res, "sandbox tools", "SandboxToolsMax")
		t.Fatalf("publish: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stdout)+string(res.stderr), 1000)))
	}
	v := object(t, res.stdout)
	if v["state"] != "ready" || v["n"] != json.Number("1") {
		t.Fatalf("publish printed %s, want version 1 ready", tail(string(res.stdout), 500))
	}
	t.Logf("version ready in %s", time.Since(start).Round(time.Millisecond))
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+src, nil, j.key)
	j.tg.ok(t, time.Minute, "sandbox", "tool", "price", "set", j.tool, sandboxToolPrice, "--json")
}

// callAs runs `gregale sandbox tool call ref` with token's account. A failed
// call prints itself and exits 1, as a refused one prints a problem.
func (j *sandboxToolJourney) callAs(t *testing.T, token, ref, input string, extra ...string) (toolCallView, cliResult) {
	t.Helper()
	start := time.Now()
	res := j.tg.runAs(t, token, 6*time.Minute, append([]string{"sandbox", "tool", "call", ref, "--input-json", input,
		"--wait-timeout", "5m", "--json"}, extra...)...)
	var c toolCallView
	_ = json.Unmarshal(res.stdout, &c)
	t.Logf("call %s: %s after %s", c.ID, c.State, time.Since(start).Round(time.Millisecond))
	return c, res
}

// succeeded checks a call's result: from the published disk, without the
// publishing session's memory.
func (j *sandboxToolJourney) succeeded(t *testing.T, c toolCallView, res cliResult, upper string) {
	t.Helper()
	if res.exit != 0 || c.State != "succeeded" || c.Version != 1 || c.Output.Upper != upper {
		t.Fatalf("call: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stdout)+string(res.stderr), 800)))
	}
	if c.Output.Marker {
		t.Error("the call saw the publishing session's /tmp: a version must keep its disk only")
	}
}

func (j *sandboxToolJourney) cliCall(t *testing.T) {
	key := j.label + "-once"
	first, res := j.callAs(t, j.tg.token, j.tool, `{"text":"acme"}`, "--key", key)
	j.succeeded(t, first, res, "ACME")
	if first.Charged || first.PriceMillicents != 0 {
		t.Errorf("the owner's own call is priced %d, charged %t; want free", first.PriceMillicents, first.Charged)
	}
	again, res := j.callAs(t, j.tg.token, j.tool+"@1", `{"text":"acme"}`, "--key", key)
	j.succeeded(t, again, res, "ACME")
	if again.ID != first.ID {
		t.Errorf("the same --key ran a second call (%s, then %s)", first.ID, again.ID)
	}

	failed, res := j.callAs(t, j.tg.token, j.tool, `{"text":"x","fail":true}`)
	if res.exit != 1 || failed.State != "failed" || failed.Error == nil || failed.Error.Code != "tool_error" ||
		failed.ExitCode == nil || *failed.ExitCode != 3 {
		t.Errorf("a failing command: exit %d: %s; want tool_error with exit code 3", res.exit, tail(string(res.stdout)+string(res.stderr), 500))
	}
	if _, res := j.callAs(t, j.tg.token, j.tool, `{"text":7}`); res.exit == 0 || res.problemCode() != "sandbox_tool_input_invalid" {
		t.Errorf("an input the schema refuses: exit %d, code %q; want sandbox_tool_input_invalid", res.exit, res.problemCode())
	}
}

// callFiles checks that files the command leaves come back as one archive.
func (j *sandboxToolJourney) callFiles(t *testing.T) {
	c, res := j.callAs(t, j.tg.token, j.tool, `{"text":"acme","file":true}`)
	j.succeeded(t, c, res, "ACME")
	if c.Files == nil || c.Files.URL == "" || c.Files.Bytes == 0 {
		t.Fatalf("the call answered no files: %s", j.tg.redact(tail(string(res.stdout), 500)))
	}
	j.tg.addSensitive(c.Files.URL)
	resp, err := httpClient.Get(c.Files.URL)
	if err != nil {
		t.Fatalf("download the files: %s", j.tg.redact(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK || int64(len(body)) != c.Files.Bytes {
		t.Fatalf("the archive downloads %d bytes with status %d (%v), want %d", len(body), resp.StatusCode, err, c.Files.Bytes)
	}
}

// mcpSession connects an agent to the hosted MCP server with toolsets.
func (j *sandboxToolJourney) mcpSession(ctx context.Context, t *testing.T, toolsets string) *mcp.ClientSession {
	t.Helper()
	client := &http.Client{Transport: journeyAgentBearer{token: j.key, toolsets: toolsets}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "sandbox-tools-journey", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: j.tg.api + "/mcp", HTTPClient: client, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// mcpPublish has an agent do the whole job over MCP: write a program into a
// session, try it, publish it as its own tool and call that.
func (j *sandboxToolJourney) mcpPublish(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), sandboxToolPublishWait+2*time.Minute)
	defer cancel()
	session := j.mcpSession(ctx, t, "sandbox,"+sandboxToolsCapability)
	tool := j.tg.slug("sbxm")
	created := j.mcpResult(ctx, t, session, "gregale_create_sandbox", map[string]any{"preset": "codex", "labels": map[string]any{"e2ej": j.label}})
	id := str(created, "id")
	if id == "" {
		t.Fatalf("gregale_create_sandbox answered no session id: %v", created["state"])
	}
	j.top.Cleanup(func() {
		j.tg.apiCall(http.MethodDelete, "/v1/sandbox-tools/"+tool, nil, j.key)
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
	})
	j.mcpResult(ctx, t, session, "gregale_write_sandbox_file", map[string]any{"sandbox_id": id, "path": "tool.js", "content": sandboxToolProgram})
	ran := j.mcpResult(ctx, t, session, "gregale_run_sandbox_command",
		map[string]any{"sandbox_id": id, "shell": `echo '{"text":"tried"}' | node tool.js`})
	if !strings.Contains(str(ran, "stdout"), "TRIED") {
		t.Fatalf("the command answered %v, want TRIED on stdout", ran)
	}
	j.mcpResult(ctx, t, session, "gregale_publish_sandbox_tool", map[string]any{"sandbox_id": id, "name": tool, "entrypoint": "tool.js",
		"description": "Upper-cases text (end-to-end journey, over MCP)", "input_schema": json.RawMessage(sandboxToolInput),
		"output_schema": json.RawMessage(sandboxToolOutput),
		"examples":      []any{map[string]any{"name": "hello", "input": map[string]any{"text": "hello"}}}})
	for state := "publishing"; state != "ready"; {
		described := j.mcpResult(ctx, t, session, "gregale_describe_sandbox_tool", map[string]any{"name": tool})
		versions, _ := described["versions"].([]any)
		if len(versions) != 1 {
			t.Fatalf("the published tool has %d versions, want 1", len(versions))
		}
		version, _ := versions[0].(map[string]any)
		if state = str(version, "state"); state == "failed" {
			t.Fatalf("the version failed: %v", version["error"])
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the version is still %s", state)
		case <-time.After(time.Second):
		}
	}
	out := j.mcpFinished(ctx, t, session, tool, j.mcpResult(ctx, t, session, "gregale_call_sandbox_tool",
		map[string]any{"name": tool, "input": map[string]any{"text": "built by an agent"}}))
	if str(out, "output.upper") != "BUILT BY AN AGENT" {
		t.Errorf("the published tool answered %v", out)
	}
	plan := j.mcpResult(ctx, t, session, "gregale_delete_sandbox_tool", map[string]any{"name": tool, "all_versions": true})
	if plan["deleted"] != false || len(j.mcpResult(ctx, t, session, "gregale_describe_sandbox_tool", map[string]any{"name": tool})) == 0 {
		t.Errorf("an unconfirmed delete answered %v", plan)
	}
	j.mcpDelete(ctx, t, session, tool, str(plan, "confirm"))
}

// mcpDelete deletes the tool over MCP, or checks that the connection asks a
// person first, which an agent key's delete does by default.
func (j *sandboxToolJourney) mcpDelete(ctx context.Context, t *testing.T, session *mcp.ClientSession, tool, confirm string) {
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_delete_sandbox_tool", Arguments: map[string]any{"name": tool, "all_versions": true, "confirm": confirm}})
	if err != nil {
		t.Fatalf("gregale_delete_sandbox_tool: %v", err)
	}
	if result.IsError {
		if raw, _ := json.Marshal(result.Content); !strings.Contains(string(raw), "approval_required") {
			t.Errorf("delete over MCP failed: %s", j.tg.redact(tail(string(raw), 500)))
		}
		return
	}
	result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_describe_sandbox_tool", Arguments: map[string]any{"name": tool}})
	if err != nil {
		t.Fatalf("gregale_describe_sandbox_tool: %v", err)
	}
	if raw, _ := json.Marshal(result.Content); !result.IsError || !strings.Contains(string(raw), "sandbox_tool_not_found") {
		t.Errorf("describe after the delete answered %s, want sandbox_tool_not_found", j.tg.redact(tail(string(raw), 500)))
	}
}

// mcpCall has an agent list the tool under its own name and call it.
func (j *sandboxToolJourney) mcpCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	session := j.mcpSession(ctx, t, sandboxToolsCapability)
	listed := false
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("list MCP tools: %v", err)
		}
		listed = listed || tool.Name == j.tool
	}
	if !listed {
		t.Fatalf("tools/list has no tool named %s", j.tool)
	}
	out := j.mcpFinished(ctx, t, session, j.tool, j.mcpResult(ctx, t, session, j.tool, map[string]any{"text": "agent"}))
	if str(out, "output.upper") != "AGENT" {
		t.Errorf("the MCP call answered %v, want upper AGENT", out)
	}
}

// mcpFinished reads a call until it is done.
func (j *sandboxToolJourney) mcpFinished(ctx context.Context, t *testing.T, session *mcp.ClientSession, tool string, out map[string]any) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Minute); out["done"] != true; {
		if time.Now().After(deadline) {
			t.Fatalf("the call still runs: %v", out)
		}
		out = j.mcpResult(ctx, t, session, "gregale_get_sandbox_tool_call",
			map[string]any{"name": tool, "call_id": out["call_id"], "wait_seconds": 20})
	}
	return out
}

func (j *sandboxToolJourney) mcpResult(ctx context.Context, t *testing.T, session *mcp.ClientSession, name string,
	args map[string]any) map[string]any {
	t.Helper()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	raw, _ := json.Marshal(result.StructuredContent)
	if result.IsError {
		if raw, err = json.Marshal(result.Content); err != nil {
			t.Fatal(err)
		}
		t.Fatalf("%s failed: %s", name, j.tg.redact(tail(string(raw), 500)))
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s answered %s", name, tail(string(raw), 300))
	}
	return out
}

// grantedCall lets the second account call the tool as OWNER.NAME for the
// version's price, sees the charge on the owner's statement, and revokes
// the grant.
func (j *sandboxToolJourney) grantedCall(t *testing.T) {
	other := j.tg.otherToken
	if other == "" {
		t.Skip("needs a second account: set GREGALE_E2E_OTHER_TOKEN (see tests/journeys/README.md)")
	}
	view := j.tg.runAs(t, other, time.Minute, "feature", "list")
	if hidden, _ := field(object(t, view.stdout), "hidden_capabilities").([]any); view.exit != 0 || slices.Contains(hidden, any(sandboxToolsCapability)) {
		t.Skipf("capability %s is not released to the second account", sandboxToolsCapability)
	}
	email := str(object(t, j.tg.runAs(t, other, time.Minute, "whoami").stdout), "email")
	if email == "" {
		t.Fatal("the second account's whoami shows no email")
	}
	grant := j.tg.run(t, time.Minute, "sandbox", "tool", "grant", j.tool, "--to", email, "--calls-per-day", "5", "--expires-in-days", "1", "--json")
	if grant.exit != 0 {
		t.Fatalf("grant: exit %d, code %q", grant.exit, grant.problemCode())
	}
	id := str(object(t, grant.stdout), "id")

	var name string
	for _, g := range objects(t, j.tg.runAs(t, other, time.Minute, "sandbox", "tool", "granted", "list", "--json").stdout) {
		if str(g, "grant_id") == id {
			name = str(g, "name")
		}
	}
	if !strings.HasSuffix(name, "."+j.tool) {
		t.Fatalf("the second account's granted list names the tool %q, want OWNER.%s", name, j.tool)
	}
	c, res := j.callAs(t, other, name, `{"text":"granted"}`)
	j.succeeded(t, c, res, "GRANTED")
	if !c.Charged || c.PriceMillicents != sandboxToolPriceMillicents {
		t.Errorf("the granted call is priced %d, charged %t; want %d charged", c.PriceMillicents, c.Charged, sandboxToolPriceMillicents)
	}
	if failed, _ := j.callAs(t, other, name, `{"text":"x","fail":true}`); failed.State != "failed" || failed.Charged {
		t.Errorf("a failed granted call is %s, charged %t; want failed, not charged", failed.State, failed.Charged)
	}
	if calls, amount := j.statementLine(t); calls != 1 || amount != sandboxToolPriceMillicents {
		t.Errorf("the owner's open statement has %d calls for %d millicents, want 1 for %d", calls, amount, sandboxToolPriceMillicents)
	}

	history := object(t, j.tg.ok(t, time.Minute, "sandbox", "tool", "history", j.tool, "--caller", email, "--json").stdout)
	calls, _ := field(history, "calls").([]any)
	totals, _ := field(history, "totals").(map[string]any)
	if len(calls) != 2 || num(totals, "succeeded") != 1 || num(totals, "failed") != 1 || num(totals, "charged_millicents") != float64(sandboxToolPriceMillicents) {
		t.Errorf("the owner's history of the second account has %d calls, totals %v; want one succeeded and charged, one failed", len(calls), totals)
	}

	// The smallest cap has no room for another call; the owner's own calls
	// and a removed cap are not refused.
	j.tg.ok(t, time.Minute, "sandbox", "tool", "spend-cap", "set", j.tool, "0.00001", "--json")
	if _, res := j.callAs(t, other, name, `{"text":"capped"}`); res.exit == 0 || res.problemCode() != "sandbox_tool_spend_cap_reached" {
		t.Errorf("a granted call past the cap: exit %d, code %q; want sandbox_tool_spend_cap_reached", res.exit, res.problemCode())
	}
	own, res := j.callAs(t, j.tg.token, j.tool, `{"text":"own"}`)
	j.succeeded(t, own, res, "OWN")
	j.tg.ok(t, time.Minute, "sandbox", "tool", "spend-cap", "delete", j.tool)

	if res := j.tg.run(t, time.Minute, "sandbox", "tool", "revoke", j.tool, id); res.exit != 0 {
		t.Fatalf("revoke: exit %d, code %q", res.exit, res.problemCode())
	}
	if _, res := j.callAs(t, other, name, `{"text":"late"}`); res.exit == 0 || res.problemCode() != "sandbox_tool_not_found" {
		t.Errorf("a call after the revoke: exit %d, code %q; want sandbox_tool_not_found", res.exit, res.problemCode())
	}
}

// statementLine sums this tool's charges over the owner's statements of the
// current month, and of the last one when the run crossed into a new month.
func (j *sandboxToolJourney) statementLine(t *testing.T) (calls, amount int64) {
	t.Helper()
	now := time.Now().UTC()
	months := []string{now.Format("2006-01")}
	if last := now.Add(-time.Hour).Format("2006-01"); last != months[0] {
		months = append(months, last)
	}
	for _, month := range months {
		dec := json.NewDecoder(strings.NewReader(string(j.tg.ok(t, time.Minute, "sandbox", "tool", "statements", "--period", month, "--json").stdout)))
		for dec.More() {
			var st struct {
				Lines []struct {
					Tool   string `json:"tool"`
					Calls  int64  `json:"calls"`
					Amount int64  `json:"amount_millicents"`
				} `json:"lines"`
			}
			if err := dec.Decode(&st); err != nil {
				t.Fatalf("read the statements: %v", err)
			}
			for _, l := range st.Lines {
				if l.Tool == j.tool {
					calls += l.Calls
					amount += l.Amount
				}
			}
		}
	}
	return calls, amount
}

func (j *sandboxToolJourney) deleteTool(t *testing.T) {
	j.tg.ok(t, time.Minute, "sandbox", "tool", "delete", j.tool)
	if res := j.tg.run(t, time.Minute, "sandbox", "tool", "get", j.tool, "--json"); res.exit == 0 || res.problemCode() != "sandbox_tool_not_found" {
		t.Errorf("get after delete: exit %d, code %q; want sandbox_tool_not_found", res.exit, res.problemCode())
	}
	if hasObject(objects(t, j.tg.ok(t, time.Minute, "sandbox", "tool", "list", "--json").stdout), "name", j.tool) {
		t.Errorf("sandbox tool list still shows %s", j.tool)
	}
}
