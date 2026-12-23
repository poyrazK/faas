package journeys

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Agent connections (ADR-20261027090017 amendment 1) against a deployed
// Gregale. The seller's own MCP server is testdata/mcp-billing, deployed as
// an app and reached through an outbound integration. Runs make scripted
// calls, as in TestAgentRunTools, so no model is used.
//
// A provider's sign-in needs a person and an account there, so the journey
// goes as far as the page the customer agrees on.

const (
	agentConnectionsRef = "e2e-agent-connections"
	billingCredential   = "Bearer e2e-billing-fixture"
)

type agentConnectionsJourney struct {
	*agentToolsJourney
	integration string
	client      string
}

func TestAgentConnections(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentConnectionsJourney{agentToolsJourney: &agentToolsJourney{tg: tg, name: tg.slug("connections")}}
	j.available(t)
	if r := tg.apiCall(http.MethodGet, "/v1/oauth-clients", nil, j.key); r.status == http.StatusNotFound {
		t.Skip("agent connections are switched off on this target")
	} else if r.status != http.StatusOK {
		t.Fatalf("list OAuth clients: %s", r)
	}
	skipHidden(t, hiddenCapabilities(t, tg), "outbound-integrations")
	t.Cleanup(func() { j.cleanUp(t) })
	slug := tg.app(t, "mcp-billing")
	s := newStory(t)
	s.step("server_deployed", func(t *testing.T) { tg.deploy(t, slug, "--path", fixtureSource(t, "mcp-billing")) })
	s.step("integration_added", func(t *testing.T) { j.addIntegration(t, tg.appURL(slug)) })
	s.step("customer_added", j.addTenant)
	s.check("run_calls_the_server", j.runCallsTheServer)
	s.check("write_waits_for_approval", j.writeWaits)
	s.check("sign_in_page", j.signInPage)
	s.check("run_without_a_connection", j.runWithoutAConnection)
}

func (j *agentConnectionsJourney) cleanUp(t *testing.T) {
	j.deleteAgent(t)
	for path, id := range map[string]string{"/v1/outbound/integrations/": j.integration, "/v1/oauth-clients/": j.client} {
		if id == "" {
			continue
		}
		if r := j.tg.apiCall(http.MethodDelete, path+id, nil, j.key); r.status/100 != 2 && r.status != http.StatusNotFound {
			t.Logf("%s%s is not deleted: %s", path, id, r)
		}
	}
}

func (j *agentConnectionsJourney) addIntegration(t *testing.T, origin string) {
	r := j.tg.apiCall(http.MethodPost, "/v1/outbound/integrations", map[string]any{"name": j.name, "origin": strings.TrimSuffix(origin, "/"),
		"allowed_methods": []string{"POST"}, "allowed_path_prefixes": []string{"/mcp"}}, j.key)
	if r.status/100 != 2 {
		t.Fatalf("create the integration: %s", r)
	}
	doc := jsonBody(t, r)
	if j.integration = str(doc, "id"); j.integration == "" {
		t.Fatalf("the integration has no id: %s", compact(doc))
	}
	if r := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+j.integration+"/credential",
		map[string]any{"authorization": billingCredential}, j.key); r.status/100 != 2 {
		t.Fatalf("store the credential: %s", r)
	}
}

// addTenant uses one tenant for every run of the suite: tenants stay.
func (j *agentConnectionsJourney) addTenant(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "add", "--external-ref", agentConnectionsRef, "--name", "E2E Connections").stdout)
	if j.tenant = str(doc, "id"); j.tenant == "" {
		t.Fatalf("tenant add printed no id: %s", compact(doc))
	}
}

func (j *agentConnectionsJourney) policy() map[string]any {
	return map[string]any{"data": map[string]any{"connections": []any{map[string]any{"name": "billing", "integration": j.integration, "path": "/mcp",
		"trusted": true, "tools": []any{map[string]any{"name": "lookup_invoice", "read_only": true}, map[string]any{"name": "refund"}}}}}}
}

func invoiceCall(tool, id string) map[string]any {
	return map[string]any{"name": tool, "arguments": map[string]any{"id": id}}
}

// runCallsTheServer: only the listed tools are offered, the server learns
// whose run it is, and the credential it echoes does not reach the run.
func (j *agentConnectionsJourney) runCallsTheServer(t *testing.T) {
	run := j.start(t, j.policy(), false, invoiceCall("billing__lookup_invoice", "read"), invoiceCall("billing__delete_all", "read"))
	got := j.result(t, run, 2)
	slices.Sort(got.Tools)
	if !slices.Equal(got.Tools, []string{"billing__lookup_invoice", "billing__refund"}) {
		t.Fatalf("the run was offered %v", got.Tools)
	}
	text := got.Calls[0].Text
	if got.Calls[0].Error || !strings.Contains(text, "tenant="+j.tenant) || !strings.Contains(text, "run="+run) {
		t.Fatalf("lookup: %q, want tenant %s and run %s", text, j.tenant, run)
	}
	if strings.Contains(text, "e2e-billing-fixture") {
		t.Fatalf("the run was given the credential: %q", text)
	}
	got.wantRefused(t, 1, "not allowed by this agent version's capability policy")
}

// writeWaits: a tool that is not read-only waits, whatever the server says
// of it. A denied call never reaches the server.
func (j *agentConnectionsJourney) writeWaits(t *testing.T) {
	invoice := j.name
	run := j.start(t, j.policy(), false, invoiceCall("billing__refund", invoice), invoiceCall("billing__refund", invoice), invoiceCall("billing__lookup_invoice", invoice))
	j.mustDecide(t, run, j.pendingCall(t, run, 1, "billing__refund", "policy", invoice), "approve", "approved")
	j.mustDecide(t, run, j.pendingCall(t, run, 2, "billing__refund", "policy", invoice), "deny", "denied")
	got := j.result(t, run, 3)
	if got.Calls[0].Error || !strings.Contains(got.Calls[0].Text, "refunded "+invoice) {
		t.Fatalf("the approved refund: %q", got.Calls[0].Text)
	}
	got.wantRefused(t, 1, "the seller denied this billing__refund call")
	if !strings.Contains(got.Calls[2].Text, "refunds=1 ") {
		t.Fatalf("the server counts other than one refund: %q", got.Calls[2].Text)
	}
}

// signInPage: the CLI registers a client and makes a link. The page names
// the seller and the customer, and revoking ends the link.
func (j *agentConnectionsJourney) signInPage(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "agent", "oauth", "client", "create", "--provider", "linear", "--name", "E2E Seller",
		"--client-id", "e2e-not-a-client", "--return-origin", "https://seller.example", "--tenant", j.tenant).stdout)
	if j.client = str(doc, "id"); j.client == "" {
		t.Fatalf("oauth client create printed no id: %s", compact(doc))
	}
	doc = object(t, j.tg.ok(t, time.Minute, "agent", "connection", "start", "--tenant", j.tenant, "--provider", "linear", "--scope", "read",
		"--return-url", "https://seller.example/done").stdout)
	link, id := str(doc, "url"), str(doc, "connection.id")
	if link == "" || id == "" {
		t.Fatalf("connection start printed no link: %s", compact(doc))
	}
	j.tg.addSensitive(link)
	page := get(link)
	if body := string(page.body); page.status != http.StatusOK || !strings.Contains(body, "E2E Seller") || !strings.Contains(body, "E2E Connections") || !strings.Contains(body, "Linear") {
		t.Fatalf("the connect page: %s", page)
	}
	if csp := page.header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("the connect page may be framed: %q", csp)
	}
	j.tg.ok(t, time.Minute, "agent", "connection", "revoke", id, "--yes")
	if page := get(link); page.status != http.StatusGone {
		t.Fatalf("a revoked connection's link: %s, want 410", page)
	}
}

// runWithoutAConnection: the customer has not signed in, so the provider's
// tools are not offered and a call says what is missing.
func (j *agentConnectionsJourney) runWithoutAConnection(t *testing.T) {
	policy := j.policy()
	data := policy["data"].(map[string]any)
	data["connections"] = append(data["connections"].([]any), map[string]any{"name": "tasks", "provider": "linear",
		"tools": []any{map[string]any{"name": "list_issues", "read_only": true}}})
	got := j.result(t, j.start(t, policy, false, map[string]any{"name": "tasks__list_issues", "arguments": map[string]any{}}), 1)
	if slices.Contains(got.Tools, "tasks__list_issues") {
		t.Fatalf("the run was offered a provider nobody connected: %v", got.Tools)
	}
	got.wantRefused(t, 0, "the customer has to connect linear")
}
