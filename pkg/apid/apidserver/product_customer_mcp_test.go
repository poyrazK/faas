// ADR-20261223083954: a product's customers reach its features as MCP tools.
package apidserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/productcontrol"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductControlCustomerMCP(t *testing.T) {
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	ctx, store := t.Context(), state.NewMemStore()
	account, err := store.CreateAccount(ctx, "product-mcp@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "product-mcp", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	authApp, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "product-mcp-auth", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:product-mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"export", "report"} {
		if _, err := store.PutOperationDefinition(ctx, state.OperationDefinition{AccountID: account.ID, OperationDefinitionResponse: api.OperationDefinitionResponse{AppID: app.ID, DeploymentID: dep.ID, Scope: dep.Scope, Spec: api.OperationDefinitionSpec{Name: name, Method: "POST", Path: "/" + name, Owner: api.OperationOwnerPlatformTenant, ProgressStages: []string{"working"}, InputSchema: json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer"}}}`), OutputSchema: json.RawMessage(`{"type":"object"}`)}}}); err != nil {
			t.Fatal(err)
		}
	}
	feature := func(name string) api.ProductFeature {
		return api.ProductFeature{Label: name, Operation: &api.ProductOperationBinding{Name: name, Scope: dep.Scope}}
	}
	spec := api.ProductCatalogSpec{AuthApp: authApp.Slug, Currency: "EUR", Features: map[string]api.ProductFeature{"export": feature("export"), "report": feature("report")}, Plans: map[string]api.ProductPlan{
		"starter": {Label: "Starter", Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 1000}, "report": {MonthlyStarts: 10, UnitPriceMillicents: 2000}}},
	}}
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}
	tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, "mcp-customer", "MCP customer", 100)
	if err != nil {
		t.Fatal(err)
	}
	org := uuid.NewString()
	if _, err := store.SetProductCustomer(ctx, account.ID, app.ID, api.ProductCustomer{TenantID: tenant.ID, Plan: "starter", AuthOrganizationID: org}); err != nil {
		t.Fatal(err)
	}
	newKey := func(mutate func(*api.ProductCustomerKey)) (string, string) {
		t.Helper()
		token, prefix, hash, err := productcontrol.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Second)
		key := api.ProductCustomerKey{ID: uuid.NewString(), Prefix: prefix, Name: "agent", TenantID: tenant.ID,
			Permissions: []api.ProductPermission{api.ProductPermissionViewWork, api.ProductPermissionRunWork},
			CreatedBy:   api.ProductCustomerKeyCreator{ActorID: uuid.NewString(), Role: "admin"}, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)}
		if mutate != nil {
			mutate(&key)
		}
		if _, err := store.CreateProductCustomerKey(ctx, state.ProductCustomerKeyRecord{AccountID: account.ID, AppID: app.ID, AuthAppID: authApp.ID, OrganizationID: org, Hash: hash, Key: key}); err != nil {
			t.Fatal(err)
		}
		return token, key.ID
	}
	full, fullID := newKey(nil)
	readOnly, _ := newKey(func(k *api.ProductCustomerKey) {
		k.Permissions = []api.ProductPermission{api.ProductPermissionViewWork}
	})
	exportOnly, _ := newKey(func(k *api.ProductCustomerKey) { k.Features = []string{"export"} })

	srv := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "example.test", apidserver.NoopNotifier{}).WithProductControlEnabled(true)
	srv.Operation().AdmissionEnabled = true
	srv.ProductControl().AuthOrigin = func(_ context.Context, acct state.Account, slug string) (state.App, string, error) {
		if acct.ID != account.ID || slug != authApp.Slug {
			return state.App{}, "", state.ErrNotFound
		}
		return authApp, "https://auth.invalid", nil
	}
	enabled := false
	srv.ProductControl().CustomerMCPEnabled = func() bool { return enabled }
	handler := srv.Handler()
	endpoint := "https://api.example.test/v1/product-control/customer/" + app.Slug + "/mcp"
	post := func(bearer, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	tools := func(bearer string) map[string]map[string]any {
		t.Helper()
		w := post(bearer, list)
		var answer struct {
			Result struct {
				Tools []map[string]any `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); w.Code != http.StatusOK || err != nil {
			t.Fatalf("tools/list = %d %s (%v)", w.Code, w.Body.String(), err)
		}
		out := map[string]map[string]any{}
		for _, tool := range answer.Result.Tools {
			out[tool["name"].(string)] = tool
		}
		return out
	}
	names := func(listed map[string]map[string]any) []string {
		out := make([]string, 0, len(listed))
		for name := range listed {
			out = append(out, name)
		}
		slices.Sort(out)
		return out
	}
	call := func(bearer, tool string, arguments any) (string, bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}})
		w := post(bearer, string(body))
		var answer struct {
			Result *struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); w.Code != http.StatusOK || err != nil || answer.Result == nil || len(answer.Result.Content) != 1 {
			t.Fatalf("%s = %d %s (%v)", tool, w.Code, w.Body.String(), err)
		}
		return answer.Result.Content[0].Text, answer.Result.IsError
	}

	// Off until the release gate is on and the catalog opts in.
	if w := post(full, list); w.Code != http.StatusNotFound {
		t.Fatalf("gate off = %d %s; want 404", w.Code, w.Body.String())
	}
	enabled = true
	if w := post(full, list); w.Code != http.StatusNotFound {
		t.Fatalf("catalog without mcp = %d %s; want 404", w.Code, w.Body.String())
	}
	spec.MCP = &api.ProductMCPPolicy{}
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}
	if w := post("", list); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
		t.Fatalf("no credential = %d %s; want it refused", w.Code, w.Body.String())
	}

	// The tools follow the key's permissions and feature list.
	listed := tools(full)
	if got := names(listed); !slices.Equal(got, []string{"cancel_run", "get_product", "get_run", "list_runs", "start_export", "start_report"}) {
		t.Fatalf("tools = %v", got)
	}
	description, _ := listed["start_report"]["description"].(string)
	if !strings.Contains(description, "0.02 EUR") || !strings.Contains(description, "10 starts are left") {
		t.Fatalf("start_report description = %q; want its price and starts left", description)
	}
	if raw, _ := json.Marshal(listed["start_export"]["inputSchema"]); !strings.Contains(string(raw), `"count"`) || !strings.Contains(string(raw), `"max_price_millicents"`) {
		t.Fatalf("start_export schema = %s; want the Operation's input and max_price_millicents", raw)
	}
	if got := names(tools(readOnly)); !slices.Equal(got, []string{"get_product", "get_run", "list_runs"}) {
		t.Fatalf("read-only key tools = %v", got)
	}
	if got := names(tools(exportOnly)); !slices.Equal(got, []string{"cancel_run", "get_product", "get_run", "list_runs", "start_export"}) {
		t.Fatalf("export-only key tools = %v", got)
	}
	// A feature outside the key's list is no tool at all for that key.
	if w := post(exportOnly, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"start_report","arguments":{"input":{},"max_price_millicents":5000}}}`); !strings.Contains(w.Body.String(), "unknown tool") {
		t.Fatalf("a key called a feature it does not list: %d %s", w.Code, w.Body.String())
	}

	// A start above max_price_millicents starts nothing and names the charge.
	text, failed := call(full, "start_export", map[string]any{"input": map[string]any{"count": 3}, "max_price_millicents": 999})
	if !failed || !strings.Contains(text, "Not started") || !strings.Contains(text, "at least 1000") {
		t.Fatalf("start under the price = %q (error %v)", text, failed)
	}
	if text, failed = call(full, "start_export", map[string]any{"input": map[string]any{"count": 3}}); !failed {
		t.Fatalf("start with no max price = %q", text)
	}
	if text, _ = call(full, "get_product", map[string]any{}); !strings.Contains(text, `"plan":"starter"`) || !strings.Contains(text, `"remaining_starts":10`) {
		t.Fatalf("get_product after refused starts = %s; want nothing used", text)
	}

	// At or above the price it starts one run, attributed to the key; the
	// same idempotency key returns the same run.
	start := func() string {
		t.Helper()
		text, failed := call(full, "start_export", map[string]any{"input": map[string]any{"count": 3}, "max_price_millicents": 1000, "idempotency_key": "agent-1"})
		var started struct {
			RunID     string `json:"run_id"`
			MaxCharge int64  `json:"max_charge_millicents"`
		}
		if err := json.Unmarshal([]byte(text), &started); failed || err != nil || started.RunID == "" || started.MaxCharge != 1000 {
			t.Fatalf("start = %q (error %v, %v)", text, failed, err)
		}
		return started.RunID
	}
	run := start()
	op, err := store.OperationByID(ctx, account.ID, tenant.ID, run)
	if err != nil || op.ProductControl == nil || op.ProductControl.CustomerKeyID != fullID || op.ProductControl.Feature != "export" {
		t.Fatalf("run not attributed to the key: %+v %v", op.ProductControl, err)
	}
	if again := start(); again != run {
		t.Fatalf("retry returned %s; want the first run %s", again, run)
	}
	if text, failed = call(full, "get_run", map[string]any{"run_id": run}); failed || !strings.Contains(text, run) {
		t.Fatalf("get_run = %q (error %v)", text, failed)
	}
	if text, failed = call(readOnly, "list_runs", map[string]any{}); failed || !strings.Contains(text, run) {
		t.Fatalf("list_runs = %q (error %v)", text, failed)
	}
	if text, failed = call(full, "get_run", map[string]any{"run_id": "../keys"}); !failed {
		t.Fatalf("get_run with a path as id = %q", text)
	}
	if text, _ = call(full, "get_product", map[string]any{}); !strings.Contains(text, `"remaining_starts":9`) {
		t.Fatalf("get_product after one start = %s", text)
	}

	// A retry is answered with its run even when the caller now offers
	// less than the next start costs: nothing more is charged for it.
	var first, retried struct {
		RunID   string `json:"run_id"`
		Retried bool   `json:"retried"`
	}
	text, failed = call(full, "start_report", map[string]any{"input": map[string]any{"count": 3}, "max_price_millicents": 2000, "idempotency_key": "agent-report-1"})
	if err := json.Unmarshal([]byte(text), &first); failed || err != nil || first.RunID == "" {
		t.Fatalf("report start = %q (error %v, %v)", text, failed, err)
	}
	text, failed = call(full, "start_report", map[string]any{"input": map[string]any{"count": 3}, "max_price_millicents": 0, "idempotency_key": "agent-report-1"})
	if err := json.Unmarshal([]byte(text), &retried); failed || err != nil || retried.RunID != first.RunID || !retried.Retried {
		t.Fatalf("retry offering 0 = %q (error %v, %v); want run %s again", text, failed, err, first.RunID)
	}
	if text, _ = call(full, "get_product", map[string]any{}); !strings.Contains(text, `"feature":"report"`) || strings.Count(text, `"remaining_starts":9`) != 2 {
		t.Fatalf("get_product after the retry = %s; want one report start used", text)
	}

	// A key whose workspace has no plan gets the plan read's own refusal,
	// not a tool list that looks like a plan with no features.
	other, _, err := store.CreatePlatformTenant(ctx, account.ID, "mcp-no-plan", "No plan", 100)
	if err != nil {
		t.Fatal(err)
	}
	noPlan, _ := newKey(func(k *api.ProductCustomerKey) { k.TenantID = other.ID })
	if w := post(noPlan, list); w.Code/100 == 2 || !strings.Contains(w.Header().Get("Content-Type"), "application/problem+json") || !strings.Contains(w.Body.String(), `"code"`) {
		t.Fatalf("tools/list without a plan = %d %s %s; want the plan read's problem", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}

	// Calls with nothing to sign in with are discovery: they never use up
	// the address's failed-sign-in limit, with or without an unrelated
	// cookie or another kind of Authorization. Wrong keys still do.
	from := func(addr string, header map[string]string) int {
		r := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(list))
		r.RemoteAddr = addr
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		for name, value := range header {
			r.Header.Set(name, value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	for i, header := range []map[string]string{nil, {"Cookie": "theme=dark"}, {"Authorization": "Basic dXNlcjpwYXNz"}} {
		addr := fmt.Sprintf("198.51.100.%d:1234", 7+i)
		for n := range 30 {
			if code := from(addr, header); code != http.StatusUnauthorized {
				t.Fatalf("call %d with %v = %d; want 401 every time", n+1, header, code)
			}
		}
		if code := from(addr, map[string]string{"Authorization": "Bearer " + full}); code != http.StatusOK {
			t.Fatalf("a valid key after discovery calls with %v = %d; want 200", header, code)
		}
	}
	limited := false
	for range 30 {
		limited = limited || from("198.51.100.20:1234", map[string]string{"Authorization": "Bearer " + api.ProductCustomerKeyPrefix + "wrong"}) == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("wrong keys never reached the failed-sign-in limit")
	}
	// Discovery has its own, larger limit per address; reaching it does
	// not stop a caller that then presents a valid key.
	answered := 0
	for answered < 2*api.ProductControlMCPDiscoveryPerMinuteDefault && from("198.51.100.21:1234", nil) == http.StatusUnauthorized {
		answered++
	}
	if answered != api.ProductControlMCPDiscoveryPerMinuteDefault {
		t.Fatalf("%d discovery calls were answered before the limit; want %d", answered, api.ProductControlMCPDiscoveryPerMinuteDefault)
	}
	if code := from("198.51.100.21:1234", map[string]string{"Authorization": "Bearer " + full}); code != http.StatusOK {
		t.Fatalf("a valid key from an address over the discovery limit = %d; want 200", code)
	}
}
