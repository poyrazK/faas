package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestProductControlMCP is the customer MCP server journey
// (ADR-20261223083954): a product whose catalog has an mcp block serves its
// customers' agents an MCP server. The customer makes an API key, and an
// agent holding it lists the tools, reads the price of the next run, is
// refused a start above the price it accepts, starts one export at the
// price, repeats the start with the same key without a second run, and
// follows the run to its result. The server answers at the customer API
// address and on the product app's own domain, and a call without a key is
// told where sign-in is described.
//
// It needs what TestProductControlKeys needs, and the customer MCP server
// released: it skips when the catalog is refused with
// product_customer_mcp_unavailable (the operator's
// product_control_customer_mcp_enabled setting is off), or on a release
// that does not know the mcp block, unless
// GREGALE_JOURNEY_REQUIRE_PRODUCT_MCP=1.
//
// OAuth sign-in (an agent signing in as a workspace member through the
// product's Auth app) is not walked here: it needs the Auth app to name
// this server in its OAuth settings and a browser consent step.
func TestProductControlMCP(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "application-auth")
	auth := &authJourney{tg: tg, password: "Journey-" + tg.runID + "-Mcp-Battery-9"}
	auth.email = "product-mcp-" + strings.ToLower(tg.runID) + "@example.com"
	tg.addSensitive(auth.password)
	auth.app = tg.app(t, "pmauth")
	auth.base = tg.appURL(auth.app)
	auth.database = tg.slug("pmauth-db")
	t.Cleanup(func() { auth.cleanupDatabase(t) })
	t.Cleanup(func() { auth.cleanupApp(t) })
	m := &productMCPRun{productKeysRun: &productKeysRun{tg: tg, auth: auth, slug: tg.app(t, "pmcp")}}
	m.editCatalog = func(spec map[string]any) { spec["mcp"] = map[string]any{} }
	m.refusedCatalog = func(t *testing.T, res cliResult) {
		if problem := res.problem(); strings.Contains(problem, "product_customer_mcp_unavailable") || strings.Contains(problem, `unknown field "mcp"`) {
			m.unreleased(t, "the catalog's mcp block was refused: "+tg.redact(problem))
		}
	}
	s := newStory(t)

	s.step("reserve_app", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "deploy", "--name", m.slug, "--create-only", "--app", "--no-require-authn")
		tg.ok(t, 5*time.Minute, "env", "set", "--app", m.slug, "GREGALE_API_URL="+tg.api, "GREGALE_EXPORT_SCOPE=default", "HOST=0.0.0.0")
	})
	s.step("create_database", auth.createDatabase)
	s.step("create_auth_app", auth.createApp)
	s.step("publish_catalog", m.publishCatalog)
	m.skipIfUnreleased(t)
	s.step("sign_up", m.signUpWithWorkspace)
	s.step("link_customer", m.linkCustomer)
	s.step("customer_session", m.customerSession)
	s.step("create_key", m.createKey)
	s.step("list_tools", m.listTools)
	m.skipIfUnreleased(t)
	s.check("no_key_is_challenged", m.noKeyIsChallenged)
	s.step("deploy_operation", m.deployOperation)
	s.step("read_price", m.readPrice)
	s.check("start_above_max_price_is_refused", m.refusedAboveMaxPrice)
	s.step("start_run", m.startRun)
	s.check("retry_returns_same_run", m.retryReturnsSameRun)
	s.check("run_succeeds", m.runSucceeds)
	s.check("run_is_listed", m.runIsListed)
	s.check("charged_once", m.chargedOnce)
	s.check("app_domain_serves_mcp", m.appDomainServes)
	s.check("custom_path_serves_mcp", m.customPathServes)
}

type productMCPRun struct {
	*productKeysRun
	// price is what get_product says the next export costs.
	price int64
	idem  string
	// notReleased is why a step found the server unreleased. A skipped
	// step does not stop the story, so the journey itself skips on it.
	notReleased string
}

func (m *productMCPRun) skipIfUnreleased(t *testing.T) {
	t.Helper()
	if m.notReleased != "" {
		t.Skipf("the customer MCP server is not released here: %s", m.notReleased)
	}
}

// unreleased skips the journey where the customer MCP server is not
// released, and fails it when the run requires the server.
func (m *productMCPRun) unreleased(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("GREGALE_JOURNEY_REQUIRE_PRODUCT_MCP") == "1" {
		t.Fatalf("the customer MCP server is required (GREGALE_JOURNEY_REQUIRE_PRODUCT_MCP=1): %s", why)
	}
	m.notReleased = why
	t.Skipf("the customer MCP server is not released here (product_control_customer_mcp_enabled, on a release that has it): %s", why)
}

// rpc posts one JSON-RPC request to an MCP address as an agent does: the
// server keeps no session, so each call stands alone. secret "" sends no
// key.
func (m *productMCPRun) rpc(address, secret, method string, params any) httpResult {
	call := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		call["params"] = params
	}
	body, _ := json.Marshal(call)
	h := map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
	if secret != "" {
		h["Authorization"] = "Bearer " + secret
	}
	return send(http.MethodPost, address, h, body)
}

// tool calls one tool with the customer's key and returns its text answer
// and whether the tool marked it an error.
func (m *productMCPRun) tool(t *testing.T, name string, arguments map[string]any) (string, bool) {
	t.Helper()
	if arguments == nil {
		arguments = map[string]any{}
	}
	r := m.rpc(m.customerURL("/mcp"), m.secret, "tools/call", map[string]any{"name": name, "arguments": arguments})
	doc := jsonBody(t, r)
	text, ok := field(doc, "result.content.0.text").(string)
	if r.status != http.StatusOK || !ok {
		t.Fatalf("tool %s = %s; want a tool result", name, m.tg.redact(r.String()))
	}
	failed, _ := field(doc, "result.isError").(bool)
	return text, failed
}

// toolJSON calls a tool that must answer JSON without an error.
func (m *productMCPRun) toolJSON(t *testing.T, name string, arguments map[string]any) map[string]any {
	t.Helper()
	text, failed := m.tool(t, name, arguments)
	if failed {
		t.Fatalf("tool %s answered an error: %s", name, m.tg.redact(tail(text, 500)))
	}
	return object(t, []byte(text))
}

// toolNames lists the tools an address offers the key.
func (m *productMCPRun) toolNames(t *testing.T, address string) (map[string]map[string]any, httpResult) {
	t.Helper()
	r := m.rpc(address, m.secret, "tools/list", nil)
	names := map[string]map[string]any{}
	// An address the server does not take yet is the app's own page.
	if r.status != http.StatusOK || !strings.Contains(r.header.Get("Content-Type"), "json") {
		return names, r
	}
	tools, _ := field(jsonBody(t, r), "result.tools").([]any)
	for _, tool := range tools {
		if doc, ok := tool.(map[string]any); ok {
			names[str(doc, "name")] = doc
		}
	}
	return names, r
}

// listTools reads the tool list with the key: the tools to follow a run
// and, since the key may run work, a start tool for the plan's export that
// asks for the price the caller accepts.
func (m *productMCPRun) listTools(t *testing.T) {
	names, r := m.toolNames(t, m.customerURL("/mcp"))
	if r.status == http.StatusNotFound || r.status == http.StatusMethodNotAllowed {
		m.unreleased(t, "the MCP address answered "+strconv.Itoa(r.status))
	}
	for _, want := range []string{"get_product", "get_run", "list_runs", "cancel_run", "start_export"} {
		if names[want] == nil {
			t.Fatalf("tools/list = %s; want %s among the tools", m.tg.redact(r.String()), want)
		}
	}
	start := names["start_export"]
	required, _ := field(start, "inputSchema.required").([]any)
	if !strings.Contains(compact(required), "max_price_millicents") || !strings.Contains(str(start, "description"), "paid action") {
		t.Fatalf("start_export = %s; want a paid action that requires max_price_millicents", compact(start))
	}
}

// noKeyIsChallenged calls the server with no key: 401, naming the document
// that describes sign-in, which anyone may read.
func (m *productMCPRun) noKeyIsChallenged(t *testing.T) {
	r := m.rpc(m.customerURL("/mcp"), "", "tools/list", nil)
	challenge := r.header.Get("WWW-Authenticate")
	_, rest, found := strings.Cut(challenge, `resource_metadata="`)
	metadata, _, closed := strings.Cut(rest, `"`)
	if r.status != http.StatusUnauthorized || !found || !closed || !strings.HasPrefix(metadata, "https://") {
		t.Fatalf("call without a key = %s, WWW-Authenticate %q; want 401 naming resource_metadata", r.String(), challenge)
	}
	doc := fetch(http.MethodGet, metadata, nil)
	if servers, _ := field(jsonBody(t, doc), "authorization_servers").([]any); doc.status != http.StatusOK || len(servers) == 0 || str(jsonBody(t, doc), "resource") == "" {
		t.Fatalf("resource metadata %s = %s; want the server's address and its authorization server", metadata, doc.String())
	}
}

// readPrice asks get_product what the next export costs.
func (m *productMCPRun) readPrice(t *testing.T) {
	product := m.toolJSON(t, "get_product", nil)
	features, _ := field(product, "features").([]any)
	for _, f := range features {
		if str(f, "feature") != "export" {
			continue
		}
		if str(f, "tool") != "start_export" || str(f, "next_start_price_millicents") == "" {
			t.Fatalf("get_product export = %s; want its start tool and next price", compact(f))
		}
		m.price = int64(num(f, "next_start_price_millicents"))
		if m.price != productControlPrice {
			t.Fatalf("get_product prices the next export at %d millicents; the journey plan charges %d", m.price, productControlPrice)
		}
		return
	}
	t.Fatalf("get_product = %s; want the export feature", compact(product))
}

// refusedAboveMaxPrice offers one millicent less than the price: nothing
// starts, and the answer names the price to accept.
func (m *productMCPRun) refusedAboveMaxPrice(t *testing.T) {
	text, failed := m.tool(t, "start_export", map[string]any{"input": map[string]int{"count": 3}, "max_price_millicents": m.price - 1})
	if !failed || !strings.Contains(text, "Not started") || !strings.Contains(text, "at least "+strconv.FormatInt(m.price, 10)) {
		t.Fatalf("start below the price = %q (error %v); want a refusal naming %d", tail(text, 400), failed, m.price)
	}
	runs := m.toolJSON(t, "list_runs", nil)
	if entries, _ := field(runs, "entries").([]any); len(entries) != 0 {
		t.Fatalf("list_runs after a refused start = %s; want no run", m.tg.redact(compact(runs)))
	}
}

// startRun accepts the price and starts one export under an idempotency
// key.
func (m *productMCPRun) startRun(t *testing.T) {
	before := time.Now().UTC().Format("2006-01")
	m.idem = "journey-" + m.tg.runID + "-mcp-start"
	started := m.toolJSON(t, "start_export", map[string]any{"input": map[string]int{"count": 3}, "max_price_millicents": m.price, "idempotency_key": m.idem})
	if m.runID = str(started, "run_id"); m.runID == "" || int64(num(started, "max_charge_millicents")) != m.price || str(started, "idempotency_key") != m.idem {
		t.Fatalf("start_export = %s; want a run id, the charge %d and the key", compact(started), m.price)
	}
	if after := time.Now().UTC().Format("2006-01"); after == before {
		m.runPeriod = before
	}
}

// retryReturnsSameRun repeats the start with the same key: the same run
// comes back, also when the caller now offers less than the next price.
func (m *productMCPRun) retryReturnsSameRun(t *testing.T) {
	for _, offer := range []int64{m.price, 0} {
		again := m.toolJSON(t, "start_export", map[string]any{"input": map[string]int{"count": 3}, "max_price_millicents": offer, "idempotency_key": m.idem})
		if str(again, "run_id") != m.runID {
			t.Fatalf("retry offering %d = %s; want run %s again", offer, compact(again), m.runID)
		}
	}
}

// runSucceeds follows the run with get_run until it has succeeded.
func (m *productMCPRun) runSucceeds(t *testing.T) {
	eventually(t, "get_run shows the export succeeded", 6*time.Minute, 5*time.Second, func() (bool, string) {
		text, failed := m.tool(t, "get_run", map[string]any{"run_id": m.runID})
		if failed {
			t.Fatalf("get_run answered an error: %s", m.tg.redact(tail(text, 500)))
		}
		run := object(t, []byte(text))
		state := str(run, "state")
		if state == "" {
			state = str(run, "status")
		}
		if state == "failed" || state == "cancelled" {
			t.Fatalf("the export ended %s: %s", state, m.tg.redact(compact(run)))
		}
		return state == "succeeded", compact(run)
	})
}

// runIsListed finds the run in list_runs.
func (m *productMCPRun) runIsListed(t *testing.T) {
	text, failed := m.tool(t, "list_runs", nil)
	if failed || !strings.Contains(text, m.runID) {
		t.Fatalf("list_runs = %q (error %v); want run %s", m.tg.redact(tail(text, 500)), failed, m.runID)
	}
}

// chargedOnce reads the key's month: the refusal and the retries started
// and charged nothing, so it shows one start at the price.
func (m *productMCPRun) chargedOnce(t *testing.T) {
	eventually(t, "the key's month shows one charged start", 6*time.Minute, 5*time.Second, func() (bool, string) {
		u := m.customerKeyUsage(t)[m.keyID]
		if !m.runInListedMonth(u.Period) {
			t.Skipf("the UTC month turned after the run started (run in %q, list shows %q)", m.runPeriod, u.Period)
		}
		if u.AmountMillicents == nil {
			t.Fatalf("key usage has no amount: %+v", u)
		}
		if u.Starts > 1 || *u.AmountMillicents > m.price {
			t.Fatalf("key usage counts more than the one run: %+v", u)
		}
		return u.Starts == 1 && u.Succeeded == 1 && *u.AmountMillicents == m.price, compact(u)
	})
}

// appDomainServes reads the same tools at /mcp on the product app's own
// domain, the address a customer gives their agent.
func (m *productMCPRun) appDomainServes(t *testing.T) {
	address := m.tg.appURL(m.slug) + "/mcp"
	eventually(t, "the product app's domain serves the MCP server", 2*time.Minute, 5*time.Second, func() (bool, string) {
		names, r := m.toolNames(t, address)
		return names["start_export"] != nil && names["get_run"] != nil, m.tg.redact(r.String())
	})
}

// customPathServes republishes the catalog with mcp.path and reads the
// tools at that path on the product app's domain. The edge learns a
// catalog's path within its cache time, so this waits for it.
func (m *productMCPRun) customPathServes(t *testing.T) {
	const path = "/agents/mcp"
	m.editCatalog = func(spec map[string]any) { spec["mcp"] = map[string]any{"path": path} }
	m.publishCatalog(t)
	eventually(t, "the product app's domain serves the MCP server at "+path, 3*time.Minute, 5*time.Second, func() (bool, string) {
		names, r := m.toolNames(t, m.tg.appURL(m.slug)+path)
		return names["get_product"] != nil, m.tg.redact(r.String())
	})
}
