// ADR-20261223083954: a workspace member signs an MCP client in with the
// product's own Application Auth app.
package apidserver_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductControlCustomerMCPOAuth(t *testing.T) {
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	ctx, store := t.Context(), state.NewMemStore()
	account, err := store.CreateAccount(ctx, "product-mcp-oauth@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "mcp-oauth", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	authApp, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "mcp-oauth-auth", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:mcp-oauth"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutOperationDefinition(ctx, state.OperationDefinition{AccountID: account.ID, OperationDefinitionResponse: api.OperationDefinitionResponse{AppID: app.ID, DeploymentID: dep.ID, Scope: dep.Scope, Spec: api.OperationDefinitionSpec{Name: "export", Method: "POST", Path: "/export", Owner: api.OperationOwnerPlatformTenant, ProgressStages: []string{"working"}, InputSchema: json.RawMessage(`{"type":"object"}`), OutputSchema: json.RawMessage(`{"type":"object"}`)}}}); err != nil {
		t.Fatal(err)
	}
	spec := api.ProductCatalogSpec{AuthApp: authApp.Slug, Currency: "EUR", MCP: &api.ProductMCPPolicy{},
		Access:   &api.ProductAccessPolicy{Roles: map[string][]api.ProductPermission{"admin": {api.ProductPermissionRunWork}, "viewer": {api.ProductPermissionViewWork}}},
		Features: map[string]api.ProductFeature{"export": {Label: "export", Operation: &api.ProductOperationBinding{Name: "export", Scope: dep.Scope}}},
		Plans:    map[string]api.ProductPlan{"starter": {Label: "Starter", Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 1000, IncludedStarts: 1}}}}}
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}
	customer := func(slug string) (string, string) {
		t.Helper()
		tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, slug, slug, 100)
		if err != nil {
			t.Fatal(err)
		}
		org := uuid.NewString()
		if _, err := store.SetProductCustomer(ctx, account.ID, app.ID, api.ProductCustomer{TenantID: tenant.ID, Plan: "starter", AuthOrganizationID: org}); err != nil {
			t.Fatal(err)
		}
		return tenant.ID, org
	}
	acmeTenant, acme := customer("acme")
	betaTenant, beta := customer("beta")
	stranger := uuid.NewString() // an organization that is no customer

	apiResource := "https://api.example.test/v1/product-control/customer/" + app.Slug + "/mcp"
	appResource := "https://" + app.Slug + ".example.test/mcp"
	token := func(claims map[string]any) string {
		payload, _ := json.Marshal(claims)
		return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".c2ln"
	}
	client := func(user, aud string) string {
		return token(map[string]any{"sub": user, "client_id": "client-1", "aud": aud})
	}
	type org = map[string]string
	// The Auth app: who each user is, and what it answers.
	members := map[string][]org{
		"one":     {{"id": acme, "name": "Acme", "role": "admin"}},
		"viewer":  {{"id": acme, "name": "Acme", "role": "viewer"}},
		"two":     {{"id": acme, "name": "Acme", "role": "admin"}, {"id": beta, "name": "Beta", "role": "admin"}, {"id": stranger, "name": "Stranger", "role": "admin"}},
		"outside": {{"id": stranger, "name": "Stranger", "role": "admin"}},
	}
	authCalls := 0
	auth := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCalls++
		if r.Method != http.MethodGet || r.URL.Path != "/authz/v1/orgs" {
			t.Errorf("Auth app got %s %s", r.Method, r.URL.Path)
		}
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		var claims struct {
			Sub string `json:"sub"`
		}
		if len(parts) == 3 {
			raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
			_ = json.Unmarshal(raw, &claims)
		}
		switch claims.Sub {
		case "expired":
			w.WriteHeader(http.StatusUnauthorized)
		case "unlisted": // the owner has not named this address
			w.WriteHeader(http.StatusForbidden)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"organizations": append([]org{}, members[claims.Sub]...)})
		}
	}))
	defer auth.Close()

	srv := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "example.test", apidserver.NoopNotifier{}).WithProductControlEnabled(true)
	srv.Operation().AdmissionEnabled = true
	srv.ProductControl().AuthOrigin = func(_ context.Context, acct state.Account, slug string) (state.App, string, error) {
		if acct.ID != account.ID || slug != authApp.Slug {
			return state.App{}, "", state.ErrNotFound
		}
		return authApp, auth.URL, nil
	}
	srv.ProductControl().AuthClient = auth.Client()
	srv.ProductControl().CustomerMCPEnabled = func() bool { return true }
	handler := srv.Handler()
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	calls := 0
	request := func(method, url, bearer, body string, onAppHost bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		// Each call comes from its own network: the refusals below are not
		// one client failing to sign in.
		calls++
		r.RemoteAddr = fmt.Sprintf("198.%d.%d.1:1234", 18+calls/256, calls%256)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		if onAppHost { // what the public edge forwards from the app's domain
			r.Header.Set(api.ProductMCPPublicPathHeader, "/mcp")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	post := func(bearer, query, body string) *httptest.ResponseRecorder {
		t.Helper()
		return request(http.MethodPost, apiResource+query, bearer, body, false)
	}
	code := func(w *httptest.ResponseRecorder) string {
		var problem struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &problem)
		return problem.Code
	}
	call := func(bearer, query, tool string, arguments any) (string, bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}})
		w := post(bearer, query, string(body))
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

	// With no credential the server says where to sign in: its resource
	// metadata, which names the product's Auth app.
	metadataURL := "https://api.example.test/v1/product-control/customer/" + app.Slug + "/mcp-resource"
	if w := post("", "", list); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != `Bearer resource_metadata="`+metadataURL+`"` {
		t.Fatalf("no credential = %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	var metadata api.ProductMCPResourceMetadata
	if w := request(http.MethodGet, metadataURL, "", "", false); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &metadata) != nil ||
		metadata.Resource != apiResource || len(metadata.AuthorizationServers) != 1 || metadata.AuthorizationServers[0] != auth.URL+"/auth/v1" {
		t.Fatalf("resource metadata = %d %s", w.Code, w.Body.String())
	}
	// On the product app's domain the address is the app's own.
	onApp := "https://" + app.Slug + ".example.test/v1/product-control/customer/" + app.Slug
	if w := request(http.MethodPost, onApp+"/mcp", "", list, true); !strings.Contains(w.Header().Get("WWW-Authenticate"), `"https://`+app.Slug+`.example.test/.well-known/oauth-protected-resource/mcp"`) {
		t.Fatalf("app host challenge = %q", w.Header().Get("WWW-Authenticate"))
	}
	if w := request(http.MethodGet, onApp+"/mcp-resource", "", "", true); json.Unmarshal(w.Body.Bytes(), &metadata) != nil || metadata.Resource != appResource {
		t.Fatalf("app host metadata = %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPost, onApp+"/mcp", client("one", appResource), list, true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "start_export") {
		t.Fatalf("app host sign-in = %d %s", w.Code, w.Body.String())
	}

	// The address is the same however the Host header writes it.
	for _, host := range []string{strings.ToUpper(app.Slug) + ".example.test", app.Slug + ".example.test:443", app.Slug + ".example.test."} {
		r := httptest.NewRequest(http.MethodPost, onApp+"/mcp", strings.NewReader(list))
		r.Host = host
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Authorization", "Bearer "+client("one", appResource))
		r.Header.Set(api.ProductMCPPublicPathHeader, "/mcp")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("Host %q = %d %s; want the sign-in accepted", host, w.Code, w.Body.String())
		}
	}
	// A browser-based client may call it from its own origin.
	if w := request(http.MethodOptions, apiResource, "", "", false); w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight = %d %v", w.Code, w.Header())
	}
	if w := post("", "", list); w.Header().Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(w.Header().Get("Access-Control-Expose-Headers"), "WWW-Authenticate") {
		t.Fatalf("challenge CORS headers = %v", w.Header())
	}

	// Only a client's token for this address reaches the Auth app.
	authCalls = 0
	for name, bearer := range map[string]string{
		"another address":      client("one", "https://api.example.test/v1/product-control/customer/other/mcp"),
		"the app address":      client("one", appResource),
		"no resource":          client("one", "oauth-client"),
		"a session, no client": token(map[string]any{"sub": "one", "aud": apiResource}),
		"two audiences":        token(map[string]any{"sub": "one", "client_id": "c", "aud": []string{apiResource, "x"}}),
		"not a token":          "opaque",
	} {
		if w := post(bearer, "", list); w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
			t.Errorf("%s = %d %s; want 401 invalid_token", name, w.Code, w.Body.String())
		}
	}
	if authCalls != 0 {
		t.Fatalf("the Auth app was asked %d times about tokens for other audiences", authCalls)
	}
	if w := post(client("expired", apiResource), "", list); w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"), "invalid_token") {
		t.Fatalf("expired token = %d %s", w.Code, w.Body.String())
	}
	if w := post(client("unlisted", apiResource), "", list); w.Code != http.StatusForbidden || code(w) != api.CodeProductCustomerMCPSignInUnavailable {
		t.Fatalf("address the Auth app does not list = %d %s", w.Code, w.Body.String())
	}

	// A member of one workspace is that workspace, with their role.
	one := client("one", apiResource)
	if w := post(one, "", list); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "start_export") || !strings.Contains(w.Body.String(), "cancel_run") {
		t.Fatalf("member tools = %d %s", w.Code, w.Body.String())
	}
	if w := post(client("viewer", apiResource), "", list); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "start_export") || !strings.Contains(w.Body.String(), "list_runs") {
		t.Fatalf("viewer tools = %d %s", w.Code, w.Body.String())
	}
	// The one included start is free. The member's role has no
	// billing:view, and the next start is still priced.
	text, failed := call(one, "", "start_export", map[string]any{"input": map[string]any{}, "max_price_millicents": 0, "idempotency_key": "k1"})
	var started struct {
		RunID   string `json:"run_id"`
		Retried bool   `json:"retried"`
	}
	if err := json.Unmarshal([]byte(text), &started); failed || err != nil || started.RunID == "" {
		t.Fatalf("start = %q (error %v, %v)", text, failed, err)
	}
	if text, failed = call(one, "", "start_export", map[string]any{"input": map[string]any{}, "max_price_millicents": 0, "idempotency_key": "k2"}); !failed || !strings.Contains(text, "at least 1000") {
		t.Fatalf("second start at max price 0 = %q (error %v); want it refused at 1000", text, failed)
	}
	// A retry of the first start returns its run, although the next start
	// now costs more than the retry allows.
	first := started.RunID
	text, failed = call(one, "", "start_export", map[string]any{"input": map[string]any{}, "max_price_millicents": 0, "idempotency_key": "k1"})
	if err := json.Unmarshal([]byte(text), &started); failed || err != nil || started.RunID != first || !started.Retried {
		t.Fatalf("retry = %q (error %v, %v); want run %s", text, failed, err, first)
	}
	op, err := store.OperationByID(ctx, account.ID, acmeTenant, started.RunID)
	if err != nil || op.ProductControl == nil || op.ProductControl.CustomerKeyID != "" || op.ProductControl.Feature != "export" {
		t.Fatalf("run not in the member's workspace: %+v %v", op.ProductControl, err)
	}
	if text, failed = call(one, "", "get_run", map[string]any{"run_id": started.RunID}); failed || !strings.Contains(text, started.RunID) {
		t.Fatalf("get_run = %q (error %v)", text, failed)
	}
	if text, failed = call(client("viewer", apiResource), "", "list_runs", map[string]any{}); failed || !strings.Contains(text, started.RunID) {
		t.Fatalf("viewer list_runs = %q (error %v)", text, failed)
	}

	// A member of several names one in the address; with none the server
	// lists them. Another workspace's run is not theirs to read.
	two := client("two", apiResource)
	w := post(two, "", list)
	if w.Code != http.StatusBadRequest || code(w) != api.CodeProductCustomerMCPWorkspaceRequired || !strings.Contains(w.Body.String(), apiResource+"?workspace="+acme) ||
		!strings.Contains(w.Body.String(), apiResource+"?workspace="+beta) || strings.Contains(w.Body.String(), stranger) {
		t.Fatalf("several workspaces = %d %s", w.Code, w.Body.String())
	}
	if text, failed = call(two, "?workspace="+beta, "list_runs", map[string]any{}); failed || strings.Contains(text, started.RunID) {
		t.Fatalf("beta list_runs = %q (error %v); want none of acme's runs", text, failed)
	}
	if text, failed = call(two, "?workspace="+beta, "get_run", map[string]any{"run_id": started.RunID}); !failed {
		t.Fatalf("beta read acme's run: %q", text)
	}
	text, failed = call(two, "?workspace="+beta, "start_export", map[string]any{"input": map[string]any{}, "max_price_millicents": 1000})
	if err := json.Unmarshal([]byte(text), &started); failed || err != nil {
		t.Fatalf("beta start = %q (error %v, %v)", text, failed, err)
	}
	if _, err := store.OperationByID(ctx, account.ID, betaTenant, started.RunID); err != nil {
		t.Fatalf("beta's run is not beta's: %v", err)
	}
	for name, attempt := range map[string]*httptest.ResponseRecorder{
		"a workspace that is no customer":  post(two, "?workspace="+stranger, list),
		"a workspace the member is not in": post(one, "?workspace="+beta, list),
		"a member of no customer":          post(client("outside", apiResource), "", list),
	} {
		if attempt.Code != http.StatusForbidden && attempt.Code != http.StatusNotFound {
			t.Errorf("%s = %d %s; want it refused", name, attempt.Code, attempt.Body.String())
		}
	}

	// The token signs in to the MCP server only: the customer routes
	// themselves do not take it.
	if w := request(http.MethodGet, "https://api.example.test/v1/product-control/customer/"+app.Slug+"/product", one, "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("customer route with an OAuth token = %d %s; want 401", w.Code, w.Body.String())
	}
}
