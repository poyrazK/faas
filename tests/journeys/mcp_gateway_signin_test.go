package journeys

// adr: 20261122194324 20261123192254 20261125194510 — an MCP server whose
// only access control is the gateway: callers sign in with an OAuth issuer
// (oauth-proxy) or hold a consumer key (api-key), and the server itself
// checks no token. `mcp server deploy` could not promote such a server until
// v0.1.18-rc.425, and `--require-reviewed-tools` refused one whose account
// tools were on: TestMCPSeller's server is external-oauth, so neither showed.
//
// The issuer, plan and sign-up steps are TestMCPSeller's.

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMCPGatewaySignIn(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &mcpGatewayJourney{
		mcpSellerJourney: newMCPSellerJourney(t, tg, "mcp-gw-idp", "mcp-gw"),
		keyApp:           tg.app(t, "mcp-key"), keySource: filepath.Join(t.TempDir(), "mcp"),
	}
	s := newStory(t)
	s.step("monetization_released", j.monetizationReleased)
	s.step("issuer_deployed", j.issuerDeployed)
	s.step("deploy_needs_policy", j.deployNeedsPolicy)
	// Sign-up opens before the first call: the gateway keeps an app's
	// "sign-up off" answer for 5 minutes (oauthConsumersOffTTL).
	s.step("plan_created", j.planCreated)
	s.step("signup_opened", j.signupOpened)
	s.step("server_deployed", j.gatewayServerDeployed)
	s.check("strangers_refused", j.strangersRefused)
	s.step("sign_in_becomes_customer", j.signInBecomesCustomer)
	s.step("account_tools_listed", j.accountToolsListed)
	s.step("redeployed_with_reviewed_tools", j.redeployedWithReviewedTools)
	s.check("customer_served_after_redeploy", j.customerServedAfterRedeploy)
	s.check("strangers_refused_after_redeploy", j.strangersRefused)
	s.step("key_server_deployed", j.keyServerDeployed)
	s.check("key_callers_only", j.keyCallersOnly)
}

type mcpGatewayJourney struct {
	*mcpSellerJourney
	keyApp, keySource, consumerKey string // the api-key server
}

// scaffold writes the Node starter, which starts with open access.
func (j *mcpGatewayJourney) scaffold(t *testing.T, source string) {
	t.Helper()
	j.cliOK(t, 2*time.Minute, "mcp", "server", "init", "--path", source, "--runtime", "node")
}

// gatewayDeploy runs a production `mcp server deploy` with credential as the
// verification token.
func (j *mcpGatewayJourney) gatewayDeploy(t *testing.T, app, source, credential string) cliResult {
	t.Helper()
	j.tg.deploySlots <- struct{}{}
	defer func() { <-j.tg.deploySlots }()
	return j.tg.execInEnv(t, j.tg.token, source, "", append(append([]string{}, mcpSellerEnv...), "MCP_TOKEN="+credential),
		deployLimit+5*time.Minute, "mcp", "server", "deploy", "--path", source, "--name", app,
		"--token-env", "MCP_TOKEN", "--require-reviewed-tools", "--timeout", "1200")
}

func (j *mcpGatewayJourney) gatewayDeployOK(t *testing.T, app, source, credential string) {
	t.Helper()
	res := j.gatewayDeploy(t, app, source, credential)
	if res.exit != 0 {
		t.Fatalf("mcp server deploy %s failed (exit %d): %s\n%s", app, res.exit, j.tg.redact(res.problem()), j.tg.redact(tail(string(res.stdout), 1500)))
	}
	receipt := object(t, []byte(jsonTail(string(res.stdout))))
	if field(receipt, "promoted") != true {
		t.Fatalf("mcp server deploy %s exited 0 without promoting: %s", app, compact(receipt))
	}
}

// deployNeedsPolicy: the server admits every request itself, so a deploy is
// refused until the gateway's policy is stored and the source matches it.
func (j *mcpGatewayJourney) deployNeedsPolicy(t *testing.T) {
	j.scaffold(t, j.source)
	if got := j.tg.createOnly(t, j.tg.token, j.app); got != j.app {
		t.Fatalf("created app %q, want %q", got, j.app)
	}
	j.cliOK(t, 2*time.Minute, "mcp", "server", "auth", "enable", "--mode", "oauth-proxy", "--app", j.app,
		"--path", j.source, "--issuer", j.issuer, "--scopes", "mcp:tools")
	raw, err := os.ReadFile(filepath.Join(j.source, "gregale-mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if auth := field(object(t, raw), "auth"); str(auth, "mode") != "oauth-proxy" || str(auth, "resource") != j.resource {
		t.Fatalf("auth enable wrote %s, want oauth-proxy for %s", compact(auth), j.resource)
	}
	// The other app gets the same reviewed source for its own endpoint, but
	// no stored policy.
	if got := j.tg.createOnly(t, j.tg.token, j.keyApp); got != j.keyApp {
		t.Fatalf("created app %q, want %q", got, j.keyApp)
	}
	j.scaffold(t, j.keySource)
	writeFile(t, j.keySource, "gregale-mcp.json", strings.ReplaceAll(string(raw), j.resource, j.keyEndpoint()))
	res := j.gatewayDeploy(t, j.keyApp, j.keySource, j.token(t, "seller-deploy"))
	if res.exit == 0 || !strings.Contains(res.problem(), "gateway policy") {
		t.Fatalf("mcp server deploy to an app without a gateway policy: exit %d: %s", res.exit, j.tg.redact(res.problem()))
	}
}

// keyEndpoint is the api-key server's MCP endpoint.
func (j *mcpGatewayJourney) keyEndpoint() string {
	return strings.Replace(j.resource, "https://"+j.app+".", "https://"+j.keyApp+".", 1)
}

// gatewayServerDeployed: the first deploy of an oauth-proxy server verifies
// and promotes.
func (j *mcpGatewayJourney) gatewayServerDeployed(t *testing.T) {
	j.gatewayDeployOK(t, j.app, j.source, j.token(t, "seller-deploy"))
}

// strangersRefused: the gateway answers callers without a valid token, also
// when they send the header it sets for the server, and points clients at
// the issuer.
func (j *mcpGatewayJourney) strangersRefused(t *testing.T) {
	forged := map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Gregale-Mcp-Gateway-Authorized": "true"}
	r := send(http.MethodPost, j.resource, forged, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if r.err != nil || r.status != http.StatusUnauthorized {
		t.Errorf("call without a token = %s, want 401", r)
	}
	if r := mcpPost(j.resource, j.token(t, "stranger")+"x", "", initializeRequest()); r.err != nil || r.status != http.StatusUnauthorized {
		t.Errorf("call with a broken token signature = %s, want 401", r)
	}
	m := resourceMetadataRe.FindStringSubmatch(r.header.Get("WWW-Authenticate"))
	if m == nil {
		t.Fatalf("challenge %q names no resource_metadata", r.header.Get("WWW-Authenticate"))
	}
	meta := jsonBody(t, get(m[1]))
	if servers := asList(field(meta, "authorization_servers")); str(meta, "resource") != j.resource || len(servers) != 1 || servers[0] != j.issuer {
		t.Errorf("resource metadata = %s, want %s signed in at %s", compact(meta), j.resource, j.issuer)
	}
}

// redeployedWithReviewedTools: the deploy token's caller now sees the account
// tools the gateway adds. They are not the server's, so a strict deploy of
// the reviewed tools still promotes. On 2026-12-29 it was refused.
func (j *mcpGatewayJourney) redeployedWithReviewedTools(t *testing.T) {
	names := openMCP(t, j.resource, j.token(t, "seller-deploy")).toolNames(t)
	if !names["account_usage"] || !names["account_plans"] {
		t.Fatalf("the deploy token's caller sees no account tools, so this deploy would prove nothing: %v", names)
	}
	j.gatewayDeployOK(t, j.app, j.source, j.token(t, "seller-deploy"))
}

func (j *mcpGatewayJourney) customerServedAfterRedeploy(t *testing.T) {
	session := openMCP(t, j.resource, j.token(t, "customer-"+j.tg.runID))
	if out := session.callTool(t, "add", map[string]any{"a": 1, "b": 2}); !strings.Contains(out, "3") {
		t.Errorf("add after the redeploy = %q", out)
	}
}

// keyServerDeployed: the other gateway-only mode, consumer keys.
func (j *mcpGatewayJourney) keyServerDeployed(t *testing.T) {
	j.cliOK(t, time.Minute, "app", j.keyApp, "--consumer-auth-mode", "optional")
	j.cliOK(t, 2*time.Minute, "mcp", "server", "auth", "enable", "--mode", "api-key", "--app", j.keyApp,
		"--path", j.keySource, "--scopes", "tools")
	key := object(t, j.cliOK(t, time.Minute, "mcp", "server", "keys", "create", "--app", j.keyApp,
		"--path", j.keySource, "--new-consumer", "journey", "--name", "journey").stdout)
	j.consumerKey = str(key, "key")
	if j.consumerKey == "" {
		t.Fatalf("keys create returned no key for consumer %s", str(key, "consumer_id"))
	}
	j.tg.addSensitive(j.consumerKey)
	j.gatewayDeployOK(t, j.keyApp, j.keySource, j.consumerKey)
}

func (j *mcpGatewayJourney) keyCallersOnly(t *testing.T) {
	endpoint := j.keyEndpoint()
	if out := openMCP(t, endpoint, j.consumerKey).callTool(t, "greet", map[string]any{"name": "journey"}); !strings.Contains(out, "Hello, journey") {
		t.Errorf("greet with a consumer key = %q", out)
	}
	if r := mcpPost(endpoint, "ck_not-a-key", "", initializeRequest()); r.err != nil || r.status != http.StatusUnauthorized {
		t.Errorf("call with an unknown key = %s, want 401", r)
	}
}
