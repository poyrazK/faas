// adr: 20261130214124
package secretgroups_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretgroups"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeHost struct {
	store  *state.MemStore
	kid    string
	events []string
	data   []map[string]any
	owners []string
}

func (h *fakeHost) Store() state.Store { return h.store }

func (h *fakeHost) EmitAudit(_ context.Context, kind string, accountID *string, data map[string]any) {
	h.events = append(h.events, kind)
	h.data = append(h.data, data)
	h.owners = append(h.owners, *accountID)
}

func (h *fakeHost) Seal(_, key, value string, maxBytes int) (secretgroups.Sealed, *api.Problem) {
	if len(value) > maxBytes {
		return secretgroups.Sealed{}, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeSecretValueTooLarge, "Secret value too large", "too large")
	}
	return secretgroups.Sealed{Ciphertext: []byte("sealed:" + key + "=" + value), Kid: h.kid, ValueHash: fmt.Sprintf("%x", len(value))}, nil
}

func (h *fakeHost) DisplayValueHash(ownerID, stored string) string { return ownerID[:4] + ":" + stored }

type fixture struct {
	host    *fakeHost
	mux     *http.ServeMux
	account state.Account
}

func newFixture(t *testing.T, plan api.Plan) fixture {
	t.Helper()
	store := state.NewMemStore()
	account, err := store.CreateAccount(t.Context(), "secret-groups-api@example.test", plan)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{store: store, kid: identity.Recipient().String()}
	service := secretgroups.Service{Host: host}
	with := func(h func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, account) }
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/secret-groups", with(service.List))
	mux.HandleFunc("POST /v1/secret-groups", with(service.Create))
	mux.HandleFunc("GET /v1/secret-groups/{name}", with(service.Get))
	mux.HandleFunc("DELETE /v1/secret-groups/{name}", with(service.Delete))
	mux.HandleFunc("PUT /v1/secret-groups/{name}/values/{key}", with(service.SetValue))
	mux.HandleFunc("POST /v1/secret-groups/{name}/values/{key}/rotate", with(service.RotateValue))
	mux.HandleFunc("DELETE /v1/secret-groups/{name}/values/{key}", with(service.DeleteValue))
	return fixture{host: host, mux: mux, account: account}
}

func (f fixture) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(raw)))
	return rec
}

func (f fixture) want(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var problem struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &problem)
	if rec.Code != status || problem.Code != code {
		t.Fatalf("got %d %q, want %d %q: %s", rec.Code, problem.Code, status, code, rec.Body)
	}
}

func TestSecretGroupLifecycle(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	if rec := f.do(t, "POST", "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "stripe-live"}); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	f.want(t, f.do(t, "POST", "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "stripe-live"}), http.StatusConflict, api.CodeConflict)

	rec := f.do(t, "PUT", "/v1/secret-groups/stripe-live/values/STRIPE_KEY", api.SetSecretGroupValueRequest{Value: "sk_live_1"})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sk_live_1") || strings.Contains(rec.Body.String(), "sealed:") {
		t.Fatalf("set = %d %s", rec.Code, rec.Body)
	}
	var written api.SecretGroupValueResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &written); err != nil || written.Group != "stripe-live" ||
		written.Value.Key != "STRIPE_KEY" || written.Value.Version != 1 || written.Value.Kid != f.host.kid ||
		written.Value.ValueHash != f.account.ID[:4]+":9" {
		t.Fatalf("set response = %+v, %v", written, err)
	}

	rec = f.do(t, "POST", "/v1/secret-groups/stripe-live/values/STRIPE_KEY/rotate", api.SetSecretGroupValueRequest{Value: "sk_live_2"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":2`) {
		t.Fatalf("rotate = %d %s", rec.Code, rec.Body)
	}

	rec = f.do(t, "GET", "/v1/secret-groups/stripe-live", nil)
	var got api.SecretGroupResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.Group.Keys != 1 ||
		len(got.Values) != 1 || got.Values[0].Version != 2 || got.KeyLimit != api.MustLimitsFor(api.PlanPro).SecretGroupKeyCountMax {
		t.Fatalf("get = %d %+v, %v", rec.Code, got, err)
	}
	if strings.Contains(rec.Body.String(), "sk_live") || strings.Contains(rec.Body.String(), "sealed:") {
		t.Fatalf("a read carried the value: %s", rec.Body)
	}

	rec = f.do(t, "GET", "/v1/secret-groups", nil)
	var list api.SecretGroupsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Groups) != 1 || list.Groups[0].Keys != 1 ||
		list.Limit != api.MustLimitsFor(api.PlanPro).SecretGroupCountMax {
		t.Fatalf("list = %d %+v, %v", rec.Code, list, err)
	}

	if rec := f.do(t, "DELETE", "/v1/secret-groups/stripe-live/values/STRIPE_KEY", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unset = %d %s", rec.Code, rec.Body)
	}
	if rec := f.do(t, "DELETE", "/v1/secret-groups/stripe-live", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	f.want(t, f.do(t, "GET", "/v1/secret-groups/stripe-live", nil), http.StatusNotFound, api.CodeNotFound)

	want := []string{"secret_group.created", "secret_group.value_set", "secret_group.value_rotated",
		"secret_group.value_deleted", "secret_group.deleted"}
	if strings.Join(f.host.events, ",") != strings.Join(want, ",") {
		t.Fatalf("audit = %v, want %v", f.host.events, want)
	}
	for i, data := range f.host.data {
		if data["group"] != "stripe-live" || f.host.owners[i] != f.account.ID || data["actor_account_id"] != f.account.ID {
			t.Fatalf("audit %d = %v (owner %s)", i, data, f.host.owners[i])
		}
		for _, v := range data {
			if s, ok := v.(string); ok && strings.Contains(s, "sk_live") {
				t.Fatalf("audit %d carried a value: %v", i, data)
			}
		}
	}
}

func TestSecretGroupRefusals(t *testing.T) {
	f := newFixture(t, api.PlanFree)
	limits := api.MustLimitsFor(api.PlanFree)
	cases := []struct {
		name, method, path string
		body               any
		status             int
		code               string
	}{
		{"bad name", "POST", "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "Stripe_Live"}, http.StatusBadRequest, api.CodeValidation},
		{"missing group set", "PUT", "/v1/secret-groups/none/values/KEY", api.SetSecretGroupValueRequest{Value: "v"}, http.StatusNotFound, api.CodeNotFound},
		{"missing group rotate", "POST", "/v1/secret-groups/none/values/KEY/rotate", api.SetSecretGroupValueRequest{Value: "v"}, http.StatusNotFound, api.CodeNotFound},
		{"missing group delete", "DELETE", "/v1/secret-groups/none", nil, http.StatusNotFound, api.CodeNotFound},
		{"platform identity key", "PUT", "/v1/secret-groups/a/values/" + api.PlatformAppIDEnv, api.SetSecretGroupValueRequest{Value: "v"}, http.StatusBadRequest, api.CodeSecretInvalidKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { f.want(t, f.do(t, tc.method, tc.path, tc.body), tc.status, tc.code) })
	}

	for i := range limits.SecretGroupCountMax {
		if rec := f.do(t, "POST", "/v1/secret-groups", api.CreateSecretGroupRequest{Name: fmt.Sprintf("g%d", i)}); rec.Code != http.StatusCreated {
			t.Fatalf("create %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	f.want(t, f.do(t, "POST", "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "one-more"}), http.StatusForbidden, api.CodePlanLimitSecretGroups)

	f.want(t, f.do(t, "POST", "/v1/secret-groups/g0/values/NEW/rotate", api.SetSecretGroupValueRequest{Value: "v"}), http.StatusNotFound, api.CodeNotFound)
	for i := range limits.SecretGroupKeyCountMax {
		if rec := f.do(t, "PUT", fmt.Sprintf("/v1/secret-groups/g0/values/K%d", i), api.SetSecretGroupValueRequest{Value: "v"}); rec.Code != http.StatusOK {
			t.Fatalf("set %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	f.want(t, f.do(t, "PUT", "/v1/secret-groups/g0/values/ONE_MORE", api.SetSecretGroupValueRequest{Value: "v"}), http.StatusForbidden, api.CodePlanLimitSecretGroupKeys)
	if rec := f.do(t, "PUT", "/v1/secret-groups/g0/values/K0", api.SetSecretGroupValueRequest{Value: "replaced"}); rec.Code != http.StatusOK {
		t.Fatalf("replacing a key at the limit = %d %s", rec.Code, rec.Body)
	}
	big := strings.Repeat("x", limits.SecretValueMaxBytes+1)
	f.want(t, f.do(t, "PUT", "/v1/secret-groups/g0/values/K1", api.SetSecretGroupValueRequest{Value: big}), http.StatusRequestEntityTooLarge, api.CodeSecretValueTooLarge)
}
