// adr: 20261202083459 §1 — a paid account registers its own egress proxy,
// accepting the AUP addendum, with its URL sealed and never returned; a
// web-mode session names it and is admitted with its id; Free, other
// network modes, unknown names and a switched-off control plane are
// refused.
package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) CreateEgressProxy(_ context.Context, p agentstore.NewEgressProxy) (agentstore.EgressProxy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, q := range f.proxies {
		if q.AccountID != p.AccountID {
			continue
		}
		if q.Name == p.Name {
			return agentstore.EgressProxy{}, agentstore.ErrEgressProxyExists
		}
		n++
	}
	if n >= p.Max {
		return agentstore.EgressProxy{}, &agentstore.LimitError{Limit: "SandboxEgressProxiesMax", Max: p.Max, Observed: n}
	}
	f.proxies = append(f.proxies, p)
	return proxyRow(p), nil
}

func proxyRow(p agentstore.NewEgressProxy) agentstore.EgressProxy {
	return agentstore.EgressProxy{ID: p.ID, Name: p.Name, Host: p.Host, Port: p.Port, Scheme: p.Scheme, AUPAcceptedBy: p.AUPAcceptedBy,
		Country: p.Country}
}

func (f *fakeStore) EgressProxies(_ context.Context, accountID string) ([]agentstore.EgressProxy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agentstore.EgressProxy
	for _, p := range f.proxies {
		if p.AccountID == accountID {
			out = append(out, proxyRow(p))
		}
	}
	return out, nil
}

func (f *fakeStore) EgressProxyRef(_ context.Context, accountID, name string) (agentstore.EgressProxyRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.proxies {
		if p.AccountID == accountID && p.Name == name {
			return agentstore.EgressProxyRef{ID: p.ID, Country: p.Country}, nil
		}
	}
	return agentstore.EgressProxyRef{}, agentstore.ErrNotFound
}

func (f *fakeStore) DeleteEgressProxy(_ context.Context, accountID, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.proxies {
		if p.AccountID == accountID && p.Name == name {
			if f.proxyInUse[name] {
				return agentstore.ErrEgressProxyInUse
			}
			f.proxies = append(f.proxies[:i], f.proxies[i+1:]...)
			return nil
		}
	}
	return agentstore.ErrNotFound
}

// proxyFixture is a fixture with proxies on and a sealer that records
// what it sealed.
func proxyFixture(t *testing.T) (*fixture, map[string]string) {
	t.Helper()
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressProxies = true, true
	sealed := map[string]string{}
	f.h.SealEgressProxy = func(namespace string, plain []byte) ([]byte, error) {
		sealed[namespace] = string(plain)
		return []byte("sealed:" + namespace), nil
	}
	return f, sealed
}

func TestEgressProxyRoutes(t *testing.T) {
	f, sealed := proxyFixture(t)
	body := `{"name":"office","url":"https://user:secret@proxy.example.com:8443","accept_aup":true}`
	var p api.SandboxEgressProxy
	if code := f.call(t, f.h.CreateEgressProxy, pro(), http.MethodPost, "/v1/sandbox-egress-proxies", body, "", &p); code != http.StatusCreated ||
		p.Name != "office" || p.Host != "proxy.example.com" || p.Port != 8443 || p.Scheme != "https" {
		t.Fatalf("create = %d %+v", code, p)
	}
	stored := f.store.proxies[0]
	ns := api.SandboxEgressProxyNamespace(stored.ID)
	if sealed[ns] != "https://user:secret@proxy.example.com:8443" || string(stored.SealedURL) != "sealed:"+ns || stored.AUPAcceptedBy != account {
		t.Fatalf("stored = %+v sealed = %v", stored, sealed)
	}
	if code := f.call(t, f.h.CreateEgressProxy, pro(), http.MethodPost, "/v1/sandbox-egress-proxies", body, "", nil); code != http.StatusConflict {
		t.Fatalf("a second proxy of one name = %d", code)
	}
	rec := httptest.NewRecorder()
	f.h.ListEgressProxies(rec, httptest.NewRequest(http.MethodGet, "/v1/sandbox-egress-proxies", nil), pro())
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "secret") || !strings.Contains(rec.Body.String(), `"office"`) {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	f.store.proxyInUse = map[string]bool{"office": true}
	if code := deleteProxy(f, pro(), "office"); code != http.StatusConflict {
		t.Fatalf("delete in use = %d", code)
	}
	f.store.proxyInUse = nil
	if code := deleteProxy(f, pro(), "office"); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if code := deleteProxy(f, pro(), "office"); code != http.StatusNotFound {
		t.Fatalf("delete again = %d", code)
	}
}

func deleteProxy(f *fixture, acct state.Account, name string) int {
	r := httptest.NewRequest(http.MethodDelete, "/v1/sandbox-egress-proxies/"+name, nil)
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	f.h.DeleteEgressProxy(w, r, acct)
	return w.Code
}

func TestEgressProxyRefusals(t *testing.T) {
	free := pro()
	free.Plan = api.PlanFree
	ok := `{"name":"a","url":"http://proxy.example.com:3128","accept_aup":true}`
	for _, tc := range []struct {
		name  string
		acct  state.Account
		body  string
		setup func(*fixture)
		want  int
	}{
		{"no AUP", pro(), `{"name":"a","url":"http://proxy.example.com:3128"}`, nil, http.StatusBadRequest},
		{"bad name", pro(), `{"name":"A_b","url":"http://proxy.example.com:3128","accept_aup":true}`, nil, http.StatusBadRequest},
		{"private address", pro(), `{"name":"a","url":"http://10.0.0.1:3128","accept_aup":true}`, nil, http.StatusBadRequest},
		{"mail port", pro(), `{"name":"a","url":"http://proxy.example.com:25","accept_aup":true}`, nil, http.StatusBadRequest},
		{"socks", pro(), `{"name":"a","url":"socks5://proxy.example.com:1080","accept_aup":true}`, nil, http.StatusBadRequest},
		{"free plan", free, ok, nil, api.ErrAgentLimit(api.PlanFree, "SandboxEgressProxiesMax", 0, 1).Status},
		{"switch off", pro(), ok, func(f *fixture) { f.h.EgressProxies = false }, http.StatusUnprocessableEntity},
		{"no sealer", pro(), ok, func(f *fixture) { f.h.SealEgressProxy = nil }, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := proxyFixture(t)
			if tc.setup != nil {
				tc.setup(f)
			}
			if code := f.call(t, f.h.CreateEgressProxy, tc.acct, http.MethodPost, "/v1/sandbox-egress-proxies", tc.body, "", nil); code != tc.want {
				t.Fatalf("create = %d, want %d", code, tc.want)
			}
			if len(f.store.proxies) != 0 {
				t.Fatalf("stored %+v", f.store.proxies)
			}
		})
	}
}

func TestSessionNamesEgressProxy(t *testing.T) {
	f, _ := proxyFixture(t)
	if code := f.call(t, f.h.CreateEgressProxy, pro(), http.MethodPost, "/v1/sandbox-egress-proxies",
		`{"name":"office","url":"http://proxy.example.com:3128","accept_aup":true}`, "", nil); code != http.StatusCreated {
		t.Fatalf("create proxy = %d", code)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","network":{"mode":"web","egress_proxy":"office"}}`); code >= 300 ||
		f.store.admitted.EgressProxyID != f.store.proxies[0].ID {
		t.Fatalf("create = %d admitted %+v", code, f.store.admitted)
	}
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"unknown proxy", `{"preset":"codex","network":{"mode":"web","egress_proxy":"home"}}`, http.StatusUnprocessableEntity},
		{"not web", `{"preset":"codex","network":{"mode":"none","egress_proxy":"office"}}`, api.ErrValidation("").Status},
	} {
		if _, code := f.create(t, pro(), tc.body); code != tc.want {
			t.Fatalf("%s = %d, want %d", tc.name, code, tc.want)
		}
	}
	f.h.EgressProxies = false
	if _, code := f.create(t, pro(), `{"preset":"codex","network":{"mode":"web","egress_proxy":"office"}}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("switch off = %d", code)
	}
}
