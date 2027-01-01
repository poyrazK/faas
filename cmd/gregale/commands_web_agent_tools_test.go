package main_test

// adr: 20261223163000

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// webAgentToolsAPI offers a shop with one read and one write.
type webAgentToolsAPI struct {
	inspected api.WebAgentServiceSource
	sent      *api.ConnectWebAgentServiceRequest
	services  []api.WebAgentService
	needsKey  bool
	gone      bool
}

func (a *webAgentToolsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	agent := api.WebAgent{App: "support", URL: "http://" + r.Host + "/app", Services: a.services}
	switch call := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/v1/apps/support/web-agent"); call {
	case "GET /app/config.json":
		reply(map[string]any{"handoff": false})
	case "GET ":
		reply(agent)
	case "POST /services/inspect":
		_ = json.NewDecoder(r.Body).Decode(&a.inspected)
		if a.needsKey && a.inspected.Authorization == "" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"status":422,"code":"validation","title":"The service needs a key","detail":"the service answers only with a key"}`)
			return
		}
		reply(api.WebAgentServiceOffer{Kind: "openapi", Title: "Shop", Actions: []api.WebAgentServiceActionOffer{
			{Name: "list_orders", Title: "List orders", ReadOnly: true, InputSchema: json.RawMessage(`{"properties":{"customer_id":{}}}`)},
			{Name: "refund", Title: "Refund\x1b[31m an order", InputSchema: json.RawMessage(`{"properties":{"body":{"properties":{"email":{}}}}}`)},
		}, Skipped: []api.WebAgentServiceSkip{{Name: "upload", Reason: "it takes no JSON"}}})
	case "PUT /services/shop":
		a.sent = &api.ConnectWebAgentServiceRequest{}
		_ = json.NewDecoder(r.Body).Decode(a.sent)
		agent.Services = []api.WebAgentService{{Name: "shop", URL: "https://api.shop.test", IntegrationID: "i1", Actions: []api.WebAgentServiceAction{{Name: "refund", Ask: true, SignedIn: true, Fill: map[string]string{"body.email": "user.claims.email"}}}}}
		a.services = agent.Services
		reply(agent)
	case "DELETE /services/shop":
		a.gone = true
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusTeapot)
		_, _ = fmt.Fprint(w, call)
	}
}

func serveWebAgentTools(t *testing.T) *webAgentToolsAPI {
	t.Helper()
	a := &webAgentToolsAPI{}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Chdir(t.TempDir())
	if err := os.WriteFile("shop.yaml", []byte("openapi: 3.1.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	return a
}

func webAgentToolsCmd(args ...string) int {
	return main.CmdWebAgents(append(append([]string{"tools"}, args...), "--app", "support"))
}

func TestCmdWebAgentToolsConnectsWhatIsNamed(t *testing.T) {
	a := serveWebAgentTools(t)
	out := captureAddDatadogStdout(t)
	if code := webAgentToolsCmd("inspect", "--openapi", "shop.yaml"); code != 0 || a.inspected.OpenAPI != "openapi: 3.1.0" {
		t.Fatalf("inspect = %d, sent %+v", code, a.inspected)
	}
	for _, want := range []string{"list_orders", "reads", "refund", "changes something", "upload", "it takes no JSON"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the list lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "\x1b[31m") {
		t.Error("the service's text reached the terminal as it is")
	}
	if code := webAgentToolsCmd("connect", "shop", "--openapi", "shop.yaml"); code == 0 || a.sent != nil {
		t.Fatalf("connect without an action = %d, sent %+v", code, a.sent)
	}
	t.Setenv("SHOP_KEY", "shop-test-value")
	if code := webAgentToolsCmd("connect", "shop", "--openapi", "https://api.shop.test/openapi.json", "--allow-reads", "--allow", "refund",
		"--user-field", "customer_id=user.id", "--user-field", "body.email=user.claims.email", "--key-env", "SHOP_KEY"); code != 0 {
		t.Fatalf("connect = %d\n%s", code, out)
	}
	want := []api.WebAgentServiceChoice{{Name: "refund", Fill: map[string]string{"body.email": "user.claims.email"}}, {Name: "list_orders", Fill: map[string]string{"customer_id": "user.id"}}}
	if a.sent.OpenAPIURL != "https://api.shop.test/openapi.json" || a.sent.Authorization != "shop-test-value" || !reflect.DeepEqual(a.sent.Actions, want) {
		t.Fatalf("sent %+v", a.sent)
	}
	if !strings.Contains(out.String(), "asks the visitor first") || strings.Contains(out.String(), "shop-test-value") {
		t.Errorf("connect says:\n%s", out)
	}
	if code := webAgentToolsCmd("list"); code != 0 || !strings.Contains(out.String(), "https://api.shop.test") {
		t.Errorf("list = %d\n%s", code, out)
	}
	if code := webAgentToolsCmd("disconnect", "shop"); code != 0 || !a.gone {
		t.Errorf("disconnect = %d", code)
	}
}

func TestCmdWebAgentToolsRefuses(t *testing.T) {
	a := serveWebAgentTools(t)
	captureAddDatadogStdout(t)
	for _, args := range [][]string{
		{"connect", "shop", "--allow", "refund"}, // no service
		{"connect", "shop", "--openapi", "shop.yaml", "--mcp", "https://a.test", "--allow", "refund"},
		{"connect", "--openapi", "shop.yaml", "--allow", "refund"},
		{"connect", "shop", "--openapi", "missing.yaml", "--allow", "refund"},
		{"connect", "shop", "--openapi", "shop.yaml", "--allow", "refund", "--read-only", "list_orders"}, // not allowed
		{"connect", "shop", "--openapi", "shop.yaml", "--allow", "refund", "--user-field", "customer_id=user.id"},
		{"connect", "shop", "--openapi", "shop.yaml", "--allow", "refund", "--user-field", "customer_id"},
		{"connect", "shop", "--mcp", "https://a.test", "--allow", "refund", "--integration", "i1"},
		{"connect", "shop", "--openapi", "shop.yaml", "--allow", "refund", "--key-env", "NOT_SET_ANYWHERE"},
		{"nope"},
	} {
		if code := webAgentToolsCmd(args...); code == 0 || a.sent != nil {
			t.Errorf("%v = %d, sent %+v", args, code, a.sent)
			a.sent = nil
		}
	}
	// Nobody is there to ask for the key.
	a.needsKey = true
	if code := webAgentToolsCmd("connect", "shop", "--mcp", "https://a.test", "--allow", "refund"); code == 0 || a.sent != nil {
		t.Errorf("connect without the key it needs = %d", code)
	}
}
