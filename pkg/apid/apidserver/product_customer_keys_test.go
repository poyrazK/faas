// ADR-20261216185411: customer API keys call the product without a session.
package apidserver_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductControlCustomerKeys(t *testing.T) {
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	ctx, store := t.Context(), state.NewMemStore()
	account, err := store.CreateAccount(ctx, "product-keys@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "product-keys", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	authApp, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "product-keys-auth", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:product-keys"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"export", "report"} {
		if _, err := store.PutOperationDefinition(ctx, state.OperationDefinition{AccountID: account.ID, OperationDefinitionResponse: api.OperationDefinitionResponse{AppID: app.ID, DeploymentID: dep.ID, Scope: dep.Scope, Spec: api.OperationDefinitionSpec{Name: name, Method: "POST", Path: "/" + name, Owner: api.OperationOwnerPlatformTenant, ProgressStages: []string{"working"}, InputSchema: json.RawMessage(`{"type":"object"}`), OutputSchema: json.RawMessage(`{"type":"object"}`)}}}); err != nil {
			t.Fatal(err)
		}
	}
	feature := func(name string) api.ProductFeature {
		return api.ProductFeature{Label: name, Operation: &api.ProductOperationBinding{Name: name, Scope: dep.Scope}}
	}
	spec := api.ProductCatalogSpec{AuthApp: authApp.Slug, Currency: "EUR", Features: map[string]api.ProductFeature{"export": feature("export"), "report": feature("report")}, Plans: map[string]api.ProductPlan{
		"starter": {Label: "Starter", Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 1000}, "report": {MonthlyStarts: 10, UnitPriceMillicents: 1000}}},
	}}
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}
	tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, "keys-customer", "Keys customer", 100)
	if err != nil {
		t.Fatal(err)
	}
	org, actor := uuid.NewString(), uuid.NewString()
	if _, err := store.SetProductCustomer(ctx, account.ID, app.ID, api.ProductCustomer{TenantID: tenant.ID, Plan: "starter", AuthOrganizationID: org}); err != nil {
		t.Fatal(err)
	}
	var role atomic.Value
	role.Store("admin")
	var unverified atomic.Bool
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/auth/v1/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "keys.access.jwt", "refresh_token": "refresh", "expires_in": 600})
		case r.Header.Get("Authorization") != "Bearer keys.access.jwt":
			w.WriteHeader(401)
		case r.URL.Path == "/auth/v1/user":
			user := map[string]any{"id": actor, "email": "member@example.com", "email_confirmed_at": "2026-12-01T00:00:00Z"}
			if unverified.Load() {
				delete(user, "email_confirmed_at")
			}
			_ = json.NewEncoder(w).Encode(user)
		case strings.HasSuffix(r.URL.Path, "/email-recipient"):
			// An Auth app without Product Control email: keys must not need it.
			w.WriteHeader(404)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"organizations": []map[string]string{{"id": org, "name": "Keys", "role": role.Load().(string)}}})
		}
	}))
	defer upstream.Close()
	srv := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "example.test", apidserver.NoopNotifier{}).WithProductControlEnabled(true)
	srv.Operation().AdmissionEnabled = true
	srv.ProductControl().AuthClient = upstream.Client()
	srv.ProductControl().AuthOrigin = func(_ context.Context, acct state.Account, slug string) (state.App, string, error) {
		if acct.ID != account.ID || slug != authApp.Slug {
			return state.App{}, "", state.ErrNotFound
		}
		return authApp, upstream.URL, nil
	}
	handler := srv.Handler()
	base := "/v1/product-control/customer/" + app.Slug
	var cookies []*http.Cookie
	call := func(method, path, bearer string, body any, idem string) *httptest.ResponseRecorder {
		t.Helper()
		data, _ := json.Marshal(body)
		if body == nil {
			data = nil
		}
		r := httptest.NewRequest(method, "https://portal.example"+path, strings.NewReader(string(data)))
		r.Header.Set("Content-Type", "application/json")
		if idem != "" {
			r.Header.Set("Idempotency-Key", idem)
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		} else {
			r.Header.Set("Origin", "https://portal.example")
			r.Header.Set("X-Product-Organization", org)
			for _, c := range cookies {
				r.AddCookie(c)
			}
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if w.Code != status || code != "" && !strings.Contains(w.Body.String(), `"`+code+`"`) {
			t.Fatalf("want %d %s, got %d: %s", status, code, w.Code, w.Body.String())
		}
	}
	login := call("POST", base+"/session", "", map[string]string{"email": "a@example.com", "password": "pw"}, "")
	check(login, 200, "")
	cookies = login.Result().Cookies()
	// start sends the feature's current quote, read with bearer, as a
	// machine caller must.
	start := func(bearer, feature, idem string) *httptest.ResponseRecorder {
		t.Helper()
		var view api.ProductPortal
		if err := json.Unmarshal(call("GET", base+"/product", bearer, nil, "").Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return call("POST", base+"/start", bearer, api.ProductStartRequest{Feature: feature, ExpectedQuote: view.Quotes[feature], Input: json.RawMessage(`{}`)}, idem)
	}

	// An admin may not grant what the role lacks, nor a non-key permission.
	check(call("POST", base+"/keys", "", map[string]any{"name": "ci", "permissions": []string{"billing:manage"}}, ""), 400, "")
	check(call("POST", base+"/keys", "", map[string]any{"name": "ci", "permissions": []string{"work:run"}, "features": []string{"missing"}}, ""), 400, "")
	check(call("POST", base+"/keys", "", map[string]any{"name": "ci", "permissions": []string{"work:run"}, "expires_in_days": 366}, ""), 400, "")
	starts := int64(1)
	w := call("POST", base+"/keys", "", map[string]any{"name": "ci", "permissions": []string{"work:run"}, "features": []string{"export"}, "monthly_starts": starts}, "")
	check(w, 201, "")
	var created api.ProductCustomerKeyCreated
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || !strings.HasPrefix(created.Secret, created.Key.Prefix+"_") || created.Key.CreatedBy.ActorID != actor || created.Key.State != api.ProductCustomerKeyActive {
		t.Fatalf("created key: %s %v", w.Body.String(), err)
	}
	if strings.Contains(call("GET", base+"/keys", "", nil, "").Body.String(), created.Secret) {
		t.Fatal("key list disclosed the secret")
	}

	// The key works without a session or Origin, within its permissions,
	// feature list and monthly cap.
	key := created.Secret
	check(call("GET", base+"/product", key, nil, ""), 200, "")
	check(call("GET", base+"/billing", key, nil, ""), 403, "product_permission_denied")
	check(call("GET", base+"/keys", key, nil, ""), 401, "")
	check(start(key, "report", "r1"), 403, api.CodeProductKeyFeatureDenied)
	w = start(key, "export", "e1")
	check(w, 202, "")
	var accepted api.OperationAcceptedResponse
	_ = json.Unmarshal(w.Body.Bytes(), &accepted)
	op, err := store.OperationByID(ctx, account.ID, tenant.ID, accepted.ID)
	if err != nil || op.ProductControl == nil || op.ProductControl.CustomerKeyID != created.Key.ID {
		t.Fatalf("run not attributed to the key: %+v %v", op.ProductControl, err)
	}
	check(start(key, "export", "e2"), 429, "")
	check(start("", "export", "s1"), 202, "")
	check(call("GET", base+"/product", key+"x", nil, ""), 401, api.CodeProductKeyInvalid)
	check(call("GET", "/v1/product-control/customer/product-keys-auth/product", key, nil, ""), 404, "")

	// Rotation keeps the old key; a role that loses work:run cuts the key.
	w = call("POST", base+"/keys/"+created.Key.ID+"/rotate", "", nil, "")
	check(w, 201, "")
	var rotated api.ProductCustomerKeyCreated
	if err := json.Unmarshal(w.Body.Bytes(), &rotated); err != nil || rotated.Key.ReplacesKeyID != created.Key.ID || rotated.Secret == key {
		t.Fatalf("rotated key: %s %v", w.Body.String(), err)
	}
	check(call("GET", base+"/product", key, nil, ""), 200, "")
	access := api.ProductAccessPolicy{Roles: map[string][]api.ProductPermission{"owner": {api.ProductPermissionViewWork}, "admin": {api.ProductPermissionViewWork}, "member": {api.ProductPermissionViewWork}}}
	spec.Access = &access
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}
	check(call("POST", base+"/start", rotated.Secret, api.ProductStartRequest{Feature: "export", Input: json.RawMessage(`{}`)}, "e3"), 403, "product_permission_denied")
	spec.Access = nil
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}

	// A key list totals each key's month; the charge shows only to a member
	// who may view billing.
	if body := call("GET", base+"/keys", "", nil, "").Body.String(); !strings.Contains(body, `"usage"`) || !strings.Contains(body, `"amount_millicents"`) {
		t.Fatalf("key list without its month's totals: %s", body)
	}
	keysOnly := api.ProductAccessPolicy{Roles: map[string][]api.ProductPermission{"owner": {api.ProductPermissionViewWork}, "admin": {api.ProductPermissionManageKeys}, "member": {api.ProductPermissionViewWork}}}
	spec.Access = &keysOnly
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}
	w = call("GET", base+"/keys", "", nil, "")
	check(w, 200, "")
	if body := w.Body.String(); !strings.Contains(body, `"starts"`) || strings.Contains(body, "amount_millicents") {
		t.Fatalf("keys:manage without billing:view saw charges: %s", body)
	}
	spec.Access = nil
	if _, err := store.PutProductCatalog(ctx, account.ID, app.ID, spec); err != nil {
		t.Fatal(err)
	}

	// A key a day from expiry with no replacement shows in the inbox of
	// members who manage keys.
	check(call("POST", base+"/keys", "", map[string]any{"name": "short", "permissions": []string{"work:read"}, "expires_in_days": 1}, ""), 201, "")
	inbox := call("GET", base+"/notifications", "", nil, "")
	check(inbox, 200, "")
	if !strings.Contains(inbox.Body.String(), api.ProductKeyExpiresTomorrow) || strings.Contains(inbox.Body.String(), created.Key.ID) {
		t.Fatalf("key expiry notice: %s", inbox.Body.String())
	}

	// A member cannot manage keys; revocation by the workspace or the owner
	// takes effect at once.
	role.Store("member")
	check(call("GET", base+"/keys", "", nil, ""), 403, "product_permission_denied")
	role.Store("admin")
	// A member who has not confirmed an email address cannot make a key.
	unverified.Store(true)
	if w = call("POST", base+"/keys", "", api.ProductCustomerKeyCreate{Name: "unverified", Permissions: []api.ProductPermission{api.ProductPermissionViewWork}}, ""); w.Code < 400 || strings.Contains(w.Body.String(), "gpk_") {
		t.Fatalf("an unverified member made a key: %d %s", w.Code, w.Body.String())
	}
	unverified.Store(false)
	w = call("DELETE", base+"/keys/"+created.Key.ID, "", nil, "")
	check(w, 200, "")
	check(call("GET", base+"/product", key, nil, ""), 401, api.CodeProductKeyInvalid)
	keys, err := store.ListProductCustomerKeys(ctx, account.ID, app.ID, tenant.ID, op.CreatedAt)
	if err != nil || len(keys) != 3 {
		t.Fatalf("owner list: %+v %v", keys, err)
	}
	if _, err := store.RevokeProductCustomerKey(ctx, account.ID, app.ID, tenant.ID, rotated.Key.ID, api.ProductCustomerKeyRevokedByOwner, op.CreatedAt); err != nil {
		t.Fatal(err)
	}
	check(call("GET", base+"/product", rotated.Secret, nil, ""), 401, api.CodeProductKeyInvalid)
}
