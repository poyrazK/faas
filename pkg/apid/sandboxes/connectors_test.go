// adr: 20261226073706 §1 — a paid account registers connectors, sees each
// token once and lists which run; a session names their services only with
// what private.apps needs.
package sandboxes_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) CreateSandboxConnector(_ context.Context, accountID, name string, digest []byte, limit int) (agentstore.SandboxConnector, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.connectors) >= limit {
		return agentstore.SandboxConnector{}, &agentstore.LimitError{Limit: "SandboxConnectorsMax", Max: limit, Observed: len(f.connectors)}
	}
	for _, c := range f.connectors {
		if c.Name == name {
			return agentstore.SandboxConnector{}, agentstore.ErrSandboxConnectorExists
		}
	}
	c := agentstore.SandboxConnector{ID: "id-" + name, AccountID: accountID, Name: name}
	f.connectors, f.connectorDigest = append(f.connectors, c), digest
	return c, nil
}

func (f *fakeStore) SandboxConnectors(context.Context, string) ([]agentstore.SandboxConnector, error) {
	return f.connectors, nil
}

func (f *fakeStore) DeleteSandboxConnector(_ context.Context, _, name string) error {
	for i, c := range f.connectors {
		if c.Name == name {
			f.connectors = append(f.connectors[:i], f.connectors[i+1:]...)
			return nil
		}
	}
	return agentstore.ErrNotFound
}

func TestConnectorRoutes(t *testing.T) {
	f := newFixture(t)
	f.h.Connectors = true
	var c api.SandboxConnector
	if code := f.call(t, f.h.CreateConnector, pro(), http.MethodPost, "", `{"name":"office"}`, "", &c); code != http.StatusCreated ||
		c.Name != "office" || !sandboxconnector.ValidToken(c.Token) || string(f.store.connectorDigest) != string(sandboxconnector.Hash(c.Token)) {
		t.Fatalf("create = %d %+v", code, c)
	}
	if code := f.call(t, f.h.CreateConnector, pro(), http.MethodPost, "", `{"name":"office"}`, "", nil); code != http.StatusConflict {
		t.Errorf("second of one name = %d", code)
	}
	if code := f.call(t, f.h.CreateConnector, pro(), http.MethodPost, "", `{"name":"Bad.Name"}`, "", nil); code != http.StatusBadRequest {
		t.Errorf("bad name = %d", code)
	}
	free := pro()
	free.Plan = api.PlanFree
	if code := f.call(t, f.h.CreateConnector, free, http.MethodPost, "", `{"name":"lab"}`, "", nil); code == http.StatusCreated {
		t.Error("a Free account created a connector")
	}
	_, _ = f.store.CreateSandboxConnector(t.Context(), account, "lab", nil, 9)
	for _, tc := range []struct {
		status      func(context.Context, string) (map[string]sandboxconnector.Status, error)
		office, lab string
	}{
		{nil, "unknown", "unknown"},
		{func(context.Context, string) (map[string]sandboxconnector.Status, error) {
			return nil, errors.New("down")
		}, "unknown", "unknown"},
		{func(context.Context, string) (map[string]sandboxconnector.Status, error) {
			return map[string]sandboxconnector.Status{"id-office": {Connections: 2, Services: []string{"db"}}}, nil
		}, "connected", "disconnected"},
	} {
		f.h.ConnectorStatus = tc.status
		w := httptest.NewRecorder()
		f.h.ListConnectors(w, httptest.NewRequest(http.MethodGet, "/v1/sandbox-connectors", nil), pro())
		body := w.Body.String()
		if w.Code != http.StatusOK || strings.Contains(body, "gsc_") || !strings.Contains(body, `"name":"office","state":"`+tc.office+`"`) || !strings.Contains(body, `"name":"lab","state":"`+tc.lab+`"`) {
			t.Errorf("list = %d %s", w.Code, body)
		}
	}
	remove := func() int {
		r := httptest.NewRequest(http.MethodDelete, "/v1/sandbox-connectors/office", nil)
		r.SetPathValue("name", "office")
		w := httptest.NewRecorder()
		f.h.DeleteConnector(w, r, pro())
		return w.Code
	}
	if code := remove(); code != http.StatusNoContent {
		t.Errorf("delete = %d", code)
	}
	if code := remove(); code != http.StatusNotFound {
		t.Errorf("delete again = %d", code)
	}
	f.h.Connectors = false
	if code := f.call(t, f.h.CreateConnector, pro(), http.MethodPost, "", `{"name":"office"}`, "", nil); code != http.StatusUnprocessableEntity {
		t.Errorf("switched off = %d", code)
	}
}

func TestSessionNamesConnectorServices(t *testing.T) {
	const body = `{"preset":"codex","private":{"connectors":[{"connector":"office","services":["db"]}]}}`
	reader := &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeAppsRead, api.ScopeDeployWrite}}
	for _, tc := range []struct {
		name   string
		key    *state.APIKey
		on     bool
		status int
	}{
		{"reader", reader, true, http.StatusCreated},
		{"off", reader, false, http.StatusUnprocessableEntity},
		{"without apps:read", &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeDeployWrite}}, true, http.StatusForbidden},
		{"tenant", &state.APIKey{PlatformTenantID: "tenant", Scopes: []string{api.ScopeAdmin}}, true, http.StatusForbidden},
	} {
		f := newFixture(t)
		// PrivateTenants opens apps to tenants' sessions, never a connector.
		f.h.PrivateApps, f.h.PrivateTenants, f.h.Connectors = true, true, tc.on
		status, problem, _ := f.createAs(tc.key, body)
		if status != tc.status {
			t.Errorf("%s: got %d %+v", tc.name, status, problem)
		}
		if a := f.store.admitted; tc.status == http.StatusCreated && (a.Private == nil || len(a.Private.Connectors) != 1 || a.CLIAppIssuerKeyID != tc.key.ID) {
			t.Errorf("%s: admitted %+v", tc.name, a)
		}
	}
	f := newFixture(t)
	f.h.Connectors = true
	f.store.err = &agentstore.SandboxConnectorError{Connector: "office"}
	if status, problem, _ := f.createAs(reader, body); status != http.StatusNotFound || problem.Code != api.CodeSandboxConnectorNotFound {
		t.Errorf("no such connector: %d %+v", status, problem)
	}
}
