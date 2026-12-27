// adr: 20261226103000 §1 — a paid account adds OpenTelemetry destinations
// with its headers sealed and never returned; a changed endpoint needs its
// headers again; Free, unusable endpoints, reserved headers and a
// switched-off control plane are refused.
package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// telemetryStore is the fake store with telemetry destinations.
type telemetryStore struct {
	*fakeStore
	rows []agentstore.NewSandboxTelemetryDestination
	off  map[string]bool
}

func (s *telemetryStore) view(d agentstore.NewSandboxTelemetryDestination) agentstore.SandboxTelemetryDestination {
	return agentstore.SandboxTelemetryDestination{ID: d.ID, Name: d.Name, Endpoint: d.Endpoint, HeaderNames: d.HeaderNames, Signals: d.Signals, Enabled: !s.off[d.Name]}
}

func (s *telemetryStore) CreateSandboxTelemetryDestination(_ context.Context, d agentstore.NewSandboxTelemetryDestination) (agentstore.SandboxTelemetryDestination, error) {
	if slices.ContainsFunc(s.rows, func(r agentstore.NewSandboxTelemetryDestination) bool { return r.Name == d.Name }) {
		return agentstore.SandboxTelemetryDestination{}, agentstore.ErrSandboxTelemetryExists
	}
	if len(s.rows) >= d.Max {
		return agentstore.SandboxTelemetryDestination{}, &agentstore.LimitError{Limit: "SandboxTelemetryDestinationsMax", Max: d.Max, Observed: len(s.rows)}
	}
	s.rows = append(s.rows, d)
	return s.view(d), nil
}

func (s *telemetryStore) SandboxTelemetryDestinations(context.Context, string) ([]agentstore.SandboxTelemetryDestination, error) {
	var out []agentstore.SandboxTelemetryDestination
	for _, d := range s.rows {
		out = append(out, s.view(d))
	}
	return out, nil
}

func (s *telemetryStore) UpdateSandboxTelemetryDestination(_ context.Context, _, name string, u agentstore.SandboxTelemetryUpdate) (agentstore.SandboxTelemetryDestination, error) {
	for i := range s.rows {
		d := &s.rows[i]
		if d.Name != name {
			continue
		}
		if u.ID != "" && u.ID != d.ID {
			return agentstore.SandboxTelemetryDestination{}, agentstore.ErrNotFound
		}
		if u.Endpoint != nil && *u.Endpoint != d.Endpoint && !u.SetHeaders && len(d.HeaderNames) > 0 {
			return agentstore.SandboxTelemetryDestination{}, agentstore.ErrSandboxTelemetryHeadersNeeded
		}
		if u.Endpoint != nil {
			d.Endpoint = *u.Endpoint
		}
		if u.Signals != nil {
			d.Signals = u.Signals
		}
		if u.SetHeaders {
			d.HeaderNames, d.HeadersSealed = u.HeaderNames, u.HeadersSealed
		}
		if u.Enabled != nil {
			s.off[name] = !*u.Enabled
		}
		return s.view(*d), nil
	}
	return agentstore.SandboxTelemetryDestination{}, agentstore.ErrNotFound
}

func (s *telemetryStore) DeleteSandboxTelemetryDestination(_ context.Context, _, name string) error {
	n := len(s.rows)
	if s.rows = slices.DeleteFunc(s.rows, func(d agentstore.NewSandboxTelemetryDestination) bool { return d.Name == name }); len(s.rows) == n {
		return agentstore.ErrNotFound
	}
	return nil
}

func telemetryFixture(t *testing.T) (*fixture, *telemetryStore, map[string]string) {
	t.Helper()
	f := newFixture(t)
	st := &telemetryStore{fakeStore: f.store, off: map[string]bool{}}
	sealed := map[string]string{}
	f.h.Store, f.h.Telemetry = st, true
	f.h.SealTelemetryHeaders = func(ns string, plain []byte) ([]byte, error) {
		sealed[ns] = string(plain)
		return []byte("sealed:" + ns), nil
	}
	f.h.CheckTelemetryEgress = func(_ context.Context, endpoint string) *api.Problem {
		if strings.Contains(endpoint, "10.0.0.1") {
			return api.ErrValidation("private address")
		}
		return nil
	}
	return f, st, sealed
}

func telemetryNamed(h func(http.ResponseWriter, *http.Request, state.Account), method, name, body string) (int, string) {
	r := httptest.NewRequest(method, "/v1/sandbox-telemetry/"+name, strings.NewReader(body))
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	h(w, r, pro())
	return w.Code, w.Body.String()
}

func TestTelemetryRoutes(t *testing.T) {
	f, st, sealed := telemetryFixture(t)
	body := `{"name":"grafana","endpoint":"https://otlp.example.com/otlp","headers":{"authorization":"Basic c2VjcmV0","X-Scope":"a"}}`
	var d api.SandboxTelemetryDestination
	if code := f.call(t, f.h.CreateTelemetry, pro(), http.MethodPost, "/v1/sandbox-telemetry", body, "", &d); code != http.StatusCreated ||
		!slices.Equal(d.Signals, []string{"metrics", "logs"}) || !slices.Equal(d.HeaderNames, []string{"Authorization", "X-Scope"}) || !d.Enabled {
		t.Fatalf("create = %d %+v", code, d)
	}
	ns := api.SandboxTelemetryNamespace(st.rows[0].ID)
	if sealed[ns] != `{"Authorization":"Basic c2VjcmV0","X-Scope":"a"}` || string(st.rows[0].HeadersSealed) != "sealed:"+ns {
		t.Fatalf("sealed = %v, stored %+v", sealed, st.rows[0])
	}
	if code := f.call(t, f.h.CreateTelemetry, pro(), http.MethodPost, "/v1/sandbox-telemetry", body, "", nil); code != http.StatusConflict {
		t.Errorf("a second of one name = %d", code)
	}
	if code, got := telemetryNamed(f.h.ListTelemetry, http.MethodGet, "", ""); code != http.StatusOK || strings.Contains(got, "c2VjcmV0") || !strings.Contains(got, `"grafana"`) {
		t.Errorf("list = %d %s", code, got)
	}

	// The stored headers never follow a changed endpoint.
	move := `"endpoint":"https://elsewhere.example.com"`
	if code, got := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "grafana", `{`+move+`}`); code/100 != 4 || st.rows[0].Endpoint != "https://otlp.example.com/otlp" {
		t.Errorf("a moved endpoint kept its headers: %d %s", code, got)
	}
	if code, got := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "grafana", `{`+move+`,"headers":{"Authorization":"new"}}`); code != http.StatusOK ||
		sealed[ns] != `{"Authorization":"new"}` {
		t.Errorf("move with headers = %d %s, sealed %v", code, got, sealed)
	}
	if code, got := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "grafana", `{"headers":{},"signals":["logs"],"enabled":false}`); code != http.StatusOK ||
		strings.Contains(got, "header_names") || !strings.Contains(got, `"enabled":false`) || !strings.Contains(got, `"signals":["logs"]`) {
		t.Errorf("clear and disable = %d %s", code, got)
	}
	if code, got := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "grafana", `{"signals":[]}`); code/100 != 4 {
		t.Errorf("no signals = %d %s", code, got)
	}
	if code, got := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "grafana", `{"endpoint":"HTTPS://Otel.example.com/x"}`); code != http.StatusOK ||
		st.rows[0].Endpoint != "https://Otel.example.com/x" {
		t.Errorf("an upper-case scheme = %d %s, stored %q", code, got, st.rows[0].Endpoint)
	}
	if code, _ := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "none", `{"enabled":true}`); code != http.StatusNotFound {
		t.Errorf("update of an unknown name = %d", code)
	}
	if code, _ := telemetryNamed(f.h.DeleteTelemetry, http.MethodDelete, "grafana", ""); code != http.StatusNoContent {
		t.Errorf("delete = %d", code)
	}
	if code, _ := telemetryNamed(f.h.DeleteTelemetry, http.MethodDelete, "grafana", ""); code != http.StatusNotFound {
		t.Errorf("second delete = %d", code)
	}
}

func TestTelemetryRefusals(t *testing.T) {
	f, st, _ := telemetryFixture(t)
	free := pro()
	free.Plan = api.PlanFree
	create := func(acct state.Account, body string) int {
		return f.call(t, f.h.CreateTelemetry, acct, http.MethodPost, "/v1/sandbox-telemetry", body, "", nil)
	}
	ok := `{"name":"a","endpoint":"https://otel.example.com"}`
	if code := create(free, ok); code/100 != 4 {
		t.Errorf("a Free account = %d", code)
	}
	for name, body := range map[string]string{
		"http":             `{"name":"a","endpoint":"http://otel.example.com"}`,
		"userinfo":         `{"name":"a","endpoint":"https://u:p@otel.example.com"}`,
		"query":            `{"name":"a","endpoint":"https://otel.example.com?key=x"}`,
		"empty query":      `{"name":"a","endpoint":"https://otel.example.com?"}`,
		"no host":          `{"name":"a","endpoint":"https:///x"}`,
		"private":          `{"name":"a","endpoint":"https://10.0.0.1"}`,
		"name":             `{"name":"A b","endpoint":"https://otel.example.com"}`,
		"signal":           `{"name":"a","endpoint":"https://otel.example.com","signals":["traces"]}`,
		"signal twice":     `{"name":"a","endpoint":"https://otel.example.com","signals":["logs","logs"]}`,
		"reserved header":  `{"name":"a","endpoint":"https://otel.example.com","headers":{"host":"x"}}`,
		"header injection": `{"name":"a","endpoint":"https://otel.example.com","headers":{"X-A":"a\r\nX-B: b"}}`,
		"header name":      `{"name":"a","endpoint":"https://otel.example.com","headers":{"X A":"a"}}`,
		"header twice":     `{"name":"a","endpoint":"https://otel.example.com","headers":{"x-a":"a","X-A":"b"}}`,
		"large headers":    `{"name":"a","endpoint":"https://otel.example.com","headers":{"X-A":"` + strings.Repeat("a", api.SandboxTelemetryHeadersMaxBytes) + `"}}`,
	} {
		if code := create(pro(), body); code/100 != 4 {
			t.Errorf("%s = %d, want a refusal", name, code)
		}
	}
	if len(st.rows) != 0 {
		t.Fatalf("a refused destination was stored: %+v", st.rows)
	}
	f.h.Telemetry = false
	if code := create(pro(), ok); code/100 != 4 && code/100 != 5 {
		t.Errorf("switched off = %d", code)
	}
	f.h.Telemetry = true
	if code := create(pro(), ok); code != http.StatusCreated {
		t.Errorf("a plain destination = %d", code)
	}

	// With the switch off, an account can still stop what it has.
	f.h.Telemetry = false
	if code, got := telemetryNamed(f.h.ListTelemetry, http.MethodGet, "", ""); code != http.StatusOK || !strings.Contains(got, `"a"`) {
		t.Errorf("list while off = %d %s", code, got)
	}
	if code, _ := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "a", `{"enabled":true}`); code/100 == 2 {
		t.Errorf("enable while off = %d", code)
	}
	if code, _ := telemetryNamed(f.h.UpdateTelemetry, http.MethodPatch, "a", `{"enabled":false}`); code != http.StatusOK || !st.off["a"] {
		t.Errorf("disable while off = %d", code)
	}
	if code, _ := telemetryNamed(f.h.DeleteTelemetry, http.MethodDelete, "a", ""); code != http.StatusNoContent {
		t.Errorf("delete while off = %d", code)
	}
}
