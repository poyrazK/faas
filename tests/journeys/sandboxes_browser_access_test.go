package journeys

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Sandbox browser access (ADR-20261202083459): an MCP client drives a
// browser session with the gregale_sandbox_browser_ tools, and a session
// leaves the internet through the account's own egress proxy.
//
// The proxy check needs a proxy the operator runs:
// GREGALE_E2E_EGRESS_PROXY_URL is its URL (credentials allowed; it is
// read from stdin, never put on a command line), GREGALE_E2E_EGRESS_PROXY_IP
// the public address it sends from, and GREGALE_E2E_IP_ECHO_URL, default
// https://api.ipify.org, a page that answers the caller's address. Without
// the first two the check skips.
func TestSandboxBrowserAccess(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxa")}
	// /mcp takes agent keys only (agent + apps:read); sandboxes:write
	// gives it the sandbox write tools.
	j.key = tg.scopedKey(t, "sandbox-browser", "agent", "apps:read", "sandboxes:write")
	s := newStory(t)
	s.check("mcp_drives_a_browser", j.mcpBrowser)
	s.check("egress_proxy_browse", j.egressProxyBrowse)
}

// mcpBrowser starts a browser session with gregale_create_sandbox and
// navigates, snapshots and screenshots it through Gregale MCP.
func (j *sandboxJourney) mcpBrowser(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	client := &http.Client{Transport: journeyAgentBearer{token: j.key, toolsets: "sandbox"}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "sandbox-browser-journey", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: j.tg.api + "/mcp", HTTPClient: client, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	defer func() { _ = session.Close() }()
	call := func(name string, args map[string]any) (map[string]any, *mcp.CallToolResult) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, _ := json.Marshal(result.StructuredContent)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		if result.IsError {
			text := string(raw)
			for _, c := range result.Content {
				if tc, ok := c.(*mcp.TextContent); ok {
					text = tc.Text
				}
			}
			if strings.Contains(text, "sandbox_unsupported") || strings.Contains(text, "capability_not_released") {
				t.Skipf("browser sessions are not offered here: %s", tail(text, 300))
			}
			t.Fatalf("%s failed: %s", name, tail(text, 500))
		}
		return out, result
	}
	created, _ := call("gregale_create_sandbox", map[string]any{"preset": "codex", "browser": true, "network": "web", "ram_mb": 2048,
		"labels": map[string]string{"e2ej": j.label}, "wait_seconds": 0})
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("gregale_create_sandbox answered no id: %v", created)
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	j.waitReady(t, id)

	nav, _ := call("gregale_sandbox_browser_navigate", map[string]any{"sandbox_id": id, "url": "https://example.com/"})
	if text, _ := nav["text"].(string); !strings.Contains(text, "Example Domain") {
		t.Errorf("navigate answered no page snapshot: %s", tail(text, 500))
	}
	snap, _ := call("gregale_sandbox_browser_snapshot", map[string]any{"sandbox_id": id})
	text, _ := snap["text"].(string)
	if !strings.Contains(text, "Example Domain") || !strings.Contains(text, "[ref=") {
		t.Errorf("snapshot has no refs for the page: %s", tail(text, 500))
	}
	_, shot := call("gregale_sandbox_browser_screenshot", map[string]any{"sandbox_id": id})
	var image *mcp.ImageContent
	for _, c := range shot.Content {
		if ic, ok := c.(*mcp.ImageContent); ok {
			image = ic
		}
	}
	if image == nil || image.MIMEType != "image/jpeg" || len(image.Data) < 1024 {
		t.Errorf("screenshot answered no JPEG")
	}
	j.mcpExtract(ctx, t, session, id)
}

// mcpExtract has a model read the session's page (ADR-20261210083758)
// through an AI integration whose provider is the run's shared probe: its
// stand-in answers a json_schema request with the title and the first line
// of page text it read in the prompt, so the answer proves the page reached
// the model.
// An extract naming no integration of the account is refused first; while
// extraction is switched off that refusal says so and the step skips.
func (j *sandboxJourney) mcpExtract(ctx context.Context, t *testing.T, session *mcp.ClientSession, id string) {
	if _, problem := browserExtract(ctx, t, session, id, "00000000-0000-4000-8000-00000000e2e0"); !strings.Contains(problem, "sandbox_extract_integration_not_found") {
		if strings.Contains(problem, "sandbox_extract_unavailable") {
			t.Skipf("browser extraction is switched off here: %s", tail(problem, 300))
		}
		t.Fatalf("an extract through another account's integration should be refused: %s", tail(problem, 500))
	}
	integration := j.probeAIIntegration(t) //nolint:contextcheck // the harness's CLI and API calls carry their own timeouts, like every sharedProbe caller
	raw, problem := browserExtract(ctx, t, session, id, integration)
	if problem != "" {
		t.Fatalf("gregale_sandbox_browser_extract failed: %s", tail(problem, 500))
	}
	var out struct {
		Data struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"data"`
		IntegrationID string `json:"integration_id"`
		Usage         struct {
			Calls int `json:"calls"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("extract answered unreadable JSON: %s", tail(string(raw), 500))
	}
	// example.com's page is a title and one paragraph, with no heading, so
	// the body's first line, not the title again, proves the page text
	// reached the model.
	if out.Data.Title != "Example Domain" || out.Data.Text == "" || out.Data.Text == out.Data.Title {
		t.Errorf("the model did not see the page: %s", tail(string(raw), 500))
	}
	if out.IntegrationID != integration || out.Usage.Calls != 1 {
		t.Errorf("extract should report one call through %s: %s", integration, tail(string(raw), 500))
	}
}

// browserExtract asks for the page's title and first line of text; it answers
// the result, or the refusal's text.
func browserExtract(ctx context.Context, t *testing.T, session *mcp.ClientSession, id, integration string) (json.RawMessage, string) {
	t.Helper()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_sandbox_browser_extract", Arguments: map[string]any{
		"sandbox_id": id, "integration_id": integration, "model": "gpt-e2e-probe", "selector": "body",
		"schema": map[string]any{"type": "object", "required": []string{"title", "text"},
			"properties": map[string]any{"title": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}}},
	}})
	if err != nil {
		t.Fatalf("gregale_sandbox_browser_extract: %v", err)
	}
	raw, _ := json.Marshal(result.StructuredContent)
	if !result.IsError {
		return raw, ""
	}
	text := string(raw)
	for _, c := range result.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	return nil, text
}

// probeAIIntegration makes an OpenAI-format AI integration whose provider
// is the shared probe, with a made-up key, deleted when the test ends. It
// makes its raw API calls with a key of its own, so it also runs under the
// CLI's `gregale login`, where the target has no token.
func (j *sandboxJourney) probeAIIntegration(t *testing.T) string {
	t.Helper()
	_, provider := j.tg.sharedProbe(t)
	owner := j.tg.scopedKey(t, "sbx-extract")
	created := j.tg.apiCall(http.MethodPost, "/v1/outbound/integrations", map[string]any{
		"name": j.tg.slug("sbx-extract"), "origin": provider, "allowed_methods": []string{"GET", "POST"},
		"allowed_path_prefixes": []string{"/v1"}, "ai_provider": "openai"}, owner)
	var integration struct {
		ID string `json:"id"`
	}
	if created.err != nil || created.status/100 != 2 || json.Unmarshal(created.body, &integration) != nil || integration.ID == "" {
		t.Fatalf("create the AI integration: %d %v %s", created.status, created.err, tail(string(created.body), 300))
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/outbound/integrations/"+integration.ID, nil, owner) })
	key := "sk-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	if res := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential",
		map[string]any{"authorization": "Bearer " + key}, owner); res.err != nil || res.status/100 != 2 {
		t.Fatalf("store the provider key: %d %v %s", res.status, res.err, tail(string(res.body), 300))
	}
	return integration.ID
}

// egressProxyBrowse registers the operator's proxy with the CLI, starts a
// web session through it and sees the proxy's address from inside the
// session, from both a command and the browser.
func (j *sandboxJourney) egressProxyBrowse(t *testing.T) {
	proxyURL, proxyIP := os.Getenv("GREGALE_E2E_EGRESS_PROXY_URL"), os.Getenv("GREGALE_E2E_EGRESS_PROXY_IP")
	if proxyURL == "" || proxyIP == "" {
		t.Skip("GREGALE_E2E_EGRESS_PROXY_URL and GREGALE_E2E_EGRESS_PROXY_IP are not set")
	}
	j.tg.addSensitive(proxyURL)
	echo := os.Getenv("GREGALE_E2E_IP_ECHO_URL")
	if echo == "" {
		echo = "https://api.ipify.org"
	}
	name := "e2e-" + strings.ToLower(j.label)
	if len(name) > 63 {
		name = name[:63]
	}
	add := j.tg.execStdin(t, proxyURL+"\n", time.Minute, "sandbox", "browser", "proxies", "add", name, "--accept-aup")
	if add.exit != 0 {
		if p := add.problem(); strings.Contains(p, "sandbox_unsupported") || strings.Contains(p, "agent_limit") {
			t.Skipf("egress proxies are not offered to this account: %s", tail(p, 300))
		}
		t.Fatalf("add the egress proxy: %s", add.problem())
	}
	t.Cleanup(func() { j.deleteProxy(t, name) })
	if strings.Contains(string(add.stdout)+string(add.stderr), proxyURL) {
		t.Error("the CLI echoed the proxy URL")
	}

	id := j.createSession(t, map[string]any{"browser": true, "ram_mb": 2048, "network": map[string]any{"mode": "web", "egress_proxy": name}})
	token := j.waitReady(t, id)
	out := j.run(t, id, token, "user", "curl -sS --max-time 30 "+echo)
	if out.ExitCode != 0 || strings.TrimSpace(out.Stdout) != proxyIP {
		t.Errorf("a command saw %q (exit %d, %s); want the proxy's address %s", strings.TrimSpace(out.Stdout), out.ExitCode, tail(out.Stderr, 200), proxyIP)
	}
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/actions", map[string]any{"kind": "navigate", "url": echo}, j.key)
	var accepted struct {
		Seq int `json:"seq"`
	}
	if res.status/100 != 2 || json.Unmarshal(res.body, &accepted) != nil || accepted.Seq == 0 {
		t.Fatalf("navigate action: %s", j.tg.redact(res.String()))
	}
	var got httpResult
	for deadline := time.Now().Add(2 * time.Minute); ; {
		got = j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+id+"/actions/"+strconv.Itoa(accepted.Seq)+"?wait=20", nil, j.key)
		var v struct {
			State string `json:"state"`
		}
		if got.status != http.StatusOK || json.Unmarshal(got.body, &v) != nil || v.State == "done" || time.Now().After(deadline) {
			break
		}
	}
	if got.status != http.StatusOK || !strings.Contains(string(got.body), proxyIP) {
		t.Errorf("the browser did not see the proxy's address %s: %s", proxyIP, tail(j.tg.redact(got.String()), 500))
	}
}

// deleteProxy deletes the proxy once its session has ended; a delete is
// refused while a session that has not ended names it.
func (j *sandboxJourney) deleteProxy(t *testing.T, name string) {
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(5 * time.Second) {
		res := j.tg.apiCall(http.MethodDelete, "/v1/sandbox-egress-proxies/"+name, nil, j.key)
		if res.status/100 == 2 || res.status == http.StatusNotFound {
			return
		}
		if time.Now().After(deadline) {
			t.Logf("warning: the egress proxy %s was not deleted: %s", name, tail(string(res.body), 300))
			return
		}
	}
}
