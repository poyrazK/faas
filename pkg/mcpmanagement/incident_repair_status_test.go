package mcpmanagement

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func TestCoreIncidentRepairRequiresDiagnosticConsent(t *testing.T) {
	const id = "regression-57c51126-7207-45d8-8e5f-d2b10984c883"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/incidents/"+id {
			t.Errorf("unexpected request with no diagnostic consent: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"incident":{"id":"` + id + `","source":"regression","app":"shop"}}`))
	}))
	t.Cleanup(backend.Close)
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken,
		Toolsets: []string{ToolsetCore}, Environments: &EnvironmentConsent{}}, "2026-07-28")
	got := callTool(t, ctx, cs, incidentRepairStatusTool, incidentRepairStatusArgs{IncidentID: id}, true)
	if string(got["code"]) != `"request_access_denied"` || got["production"] != nil || got["next"] != nil {
		t.Fatalf("lookup outside diagnostic consent exposed a repair: %s", got)
	}
}

func TestIncidentRepairStatusReadOnlyWriteRequirement(t *testing.T) {
	for _, opts := range []Options{{}, {AllowWrites: true, Environments: &EnvironmentConsent{}}} {
		m := management{opts: opts}
		for _, status := range []string{"awaiting_promotion", "awaiting_verification"} {
			view := incidentRepairStatusView{IncidentRepairStatus: previewrepro.IncidentRepairStatus{Status: status}}
			if err := m.continueIncidentRepair(t.Context(), api.AppResponse{}, &view); err != nil ||
				view.Next != nil || view.RequiredAccess == "" || view.Status != status {
				t.Fatalf("read-only continuation for %s: %+v (%v)", status, view, err)
			}
		}
	}
}
