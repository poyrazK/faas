package sandboxdata_test

// adr: 20261027090013 — Named services through the session gateway.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func serviceGuest(r sandboxproto.Request) (any, error) {
	switch r.ServiceName {
	case "old":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "unknown op service_start"}
	case "missing":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "no such service"}
	case "different":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeCommandConflict, Message: "different definition"}
	case "bad":
		return api.SandboxService{Name: "wrong", Handle: "c0123456789abcdef", State: "running"}, nil
	}
	if r.Op == sandboxproto.OpServiceList {
		return api.SandboxServiceList{Items: []api.SandboxService{}}, nil
	}
	m := map[string]any{"name": r.ServiceName, "state": "running", "handle": "c0123456789abcdef", "env": "private-value"}
	if r.HealthCheck != nil {
		m["health_check"] = r.HealthCheck
		m["health"] = map[string]any{"state": "healthy", "last_checked_at_unix_ms": 1234, "latency_ms": 8, "last_status": 200, "body": "private-value"}
	}
	if len(r.RestartOnEdit) > 0 {
		m["restart_policy"], m["restart_on_edit"] = r.RestartPolicy, r.RestartOnEdit
		m["edit_restart_history"] = []api.SandboxServiceEditRestart{{Operation: "apply", Paths: []string{"src/app.go"}, Handle: "c1111111111111111", Replacement: "c0123456789abcdef", AtUnix: 1234, State: "running"}}
	} else if r.RestartPolicy != nil {
		m["restart_policy"] = r.RestartPolicy
		m["state"], m["exit_code"], m["termination_reason"] = "restarting", 1, "exited"
		m["next_restart_at_unix_ms"], m["restart_count"] = 1234, 1
		m["restart_history"] = []map[string]any{{"handle": "c1111111111111111", "exit_code": 1, "termination_reason": "exited", "automatic": true, "env": "private-value"}}
	}
	if r.Op == sandboxproto.OpServiceStop {
		m["state"], m["exit_code"] = "stopped", 143
	}
	if r.Op == sandboxproto.OpServiceDelete {
		m["state"], m["exit_code"] = "removed", 143
	}
	return m, nil
}

func TestSandboxServicesGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/services"
	const body = `{"cmd":"npm run dev","readiness":{"port":3000,"path":"/health"}}`
	for _, tc := range []struct {
		suffix, body, token string
		code                int
	}{
		{"/api", body, "", 404}, {"/API", body, token, 400}, {"/api?debug=1", body, token, 400},
		{"/api", `{"cmd":null}`, token, 400}, {"/api", `{"cmd":[],"foo":1}`, token, 400},
		{"/api", `{"cmd":"dev","tty":true}`, token, 400},
		{"/api", `{"cmd":"dev","timeout_ms":-1}`, token, 400},
		{"/api", `{"cmd":"dev","restart_policy":{"mode":"always","max_restarts":11}}`, token, 400},
		{"/api", `{"cmd":"dev","restart_policy":{"mode":"always","unknown":true}}`, token, 400},
		{"/api", `{"cmd":"dev","restart_on_edit":["../bad"]}`, token, 400},
		{"/api", `{"cmd":"dev","restart_on_edit":["src"],"restart_policy":{"mode":"never"}}`, token, 400},
		{"/api", `{"cmd":"dev","restart_policy":{"mode":"on_edit"}}`, token, 400},
		{"/api", `{"cmd":"dev","health_check":{}}`, token, 400},
		{"/api", `{"cmd":"dev","readiness":{"port":3000},"health_check":{"interval_ms":-1}}`, token, 400},
		{"/api", `{"cmd":"dev","readiness":{"port":3000},"health_check":{"host":"other"}}`, token, 400},
		{"/api", `{"cmd":"dev","readiness":{"port":3000},"restart_policy":{"mode":"always","restart_on_unhealthy":true}}`, token, 400},
		{"/api", `{"cmd":"dev","readiness":{"port":2773}}`, token, 400},
		{"/api", `{"cmd":"dev","readiness":{"port":3000,"path":"//example"}}`, token, 400},
		{"/api", `{"cmd":"dev","timeout_ms":500,"readiness":{"port":3000,"timeout_ms":501}}`, token, 400},
	} {
		rec := f.do(t, http.MethodPut, route+tc.suffix, tc.token, strings.NewReader(tc.body))
		if rec.Code != tc.code {
			t.Errorf("%s: %d %s", tc.body, rec.Code, rec.Body)
		}
	}
	for _, bad := range []string{`{"cmd":"server","timeout_ms":300001}`, `{"cmd":"server","max_output_bytes":1048577}`} {
		if rec := f.do(t, http.MethodPut, route+"/api", token, strings.NewReader(bad)); rec.Code < 400 {
			t.Fatal("accepted over-limit start")
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid start reached guest")
	}
	rec := f.do(t, http.MethodPut, route+"/api", token, strings.NewReader(body))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "private-value") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("start %d %s", rec.Code, rec.Body)
	}
	r := f.vmmd.requests()[0]
	if !r.Background || !slices.Equal(r.Argv, []string{"/bin/sh", "-c", "npm run dev"}) || r.TimeoutMillis != 300000 || r.Ready == nil || r.Ready.ExpectedStatus != 200 || r.Ready.TimeoutMillis != 30000 {
		t.Fatalf("start %+v", r)
	}
	for name, code := range map[string]int{"bad": 502, "old": 422, "different": 409, "missing": 404} {
		if rec := f.do(t, http.MethodGet, route+"/"+name, token, nil); rec.Code != code {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestSandboxServiceEditGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account")
	req := api.SandboxServiceStartRequest{Command: []string{"dev"}, RestartOnEdit: []string{"src", "config/app.yml"}}
	item, err := client.StartSandboxService(t.Context(), "sbx-1", token, "api", req)
	if err != nil || item.RestartPolicy == nil || item.RestartPolicy.Mode != "on_edit" || !slices.Equal(item.RestartOnEdit, req.RestartOnEdit) || len(item.EditRestartHistory) != 1 {
		t.Fatalf("edit response %+v %v", item, err)
	}
	got := f.vmmd.requests()[0]
	if !slices.Equal(got.RestartOnEdit, req.RestartOnEdit) || got.RestartPolicy == nil || got.RestartPolicy.MaxRestarts != 3 {
		t.Fatal(got)
	}
	rec := f.do(t, http.MethodPut, "/v1/sandboxes/sbx-1/services/old", token, strings.NewReader(`{"cmd":"dev","restart_on_edit":["src"]}`))
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "service edit restarts") {
		t.Fatalf("legacy %d %s", rec.Code, rec.Body)
	}
	original := item.EditRestartHistory[0]
	for _, alter := range []func(*api.SandboxServiceEditRestart){
		func(h *api.SandboxServiceEditRestart) { h.Paths = []string{"src-other/app.go"} },
		func(h *api.SandboxServiceEditRestart) { h.Paths = []string{"src/a", "src/a"} },
		func(h *api.SandboxServiceEditRestart) { h.State = "invalid" },
		func(h *api.SandboxServiceEditRestart) { h.Reason = "unexpected" },
		func(h *api.SandboxServiceEditRestart) { h.Replacement = h.Handle },
	} {
		h := original
		alter(&h)
		item.EditRestartHistory[0] = h
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := api.DecodeSandboxService(raw, "api"); err == nil {
			t.Fatalf("accepted invalid edit history %+v", h)
		}
	}
}

func TestSandboxServiceRestartGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/services/"
	const body = `{"cmd":"dev","restart_policy":{"mode":"on_failure"}}`
	rec := f.do(t, http.MethodPut, route+"api", token, strings.NewReader(body))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "private-value") {
		t.Fatalf("start %d %s", rec.Code, rec.Body)
	}
	item, err := api.DecodeSandboxService(rec.Body.Bytes(), "api")
	if err != nil || item.State != "restarting" || item.NextRestartAtUnix != 1234 || item.RestartCount != 1 || len(item.RestartHistory) != 1 || !item.RestartHistory[0].Automatic {
		t.Fatalf("receipt %+v %v", item, err)
	}
	want := api.SandboxServiceRestartPolicy{Mode: "on_failure", MaxRestarts: 3, WindowMillis: 60000, BackoffMillis: 1000, MaxBackoffMillis: 30000}
	if p := f.vmmd.requests()[0].RestartPolicy; p == nil || *p != want {
		t.Fatalf("policy %+v", p)
	}
	rec = f.do(t, http.MethodPut, route+"old", token, strings.NewReader(body))
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "restart policy") || len(f.vmmd.requests()) != 2 {
		t.Fatalf("legacy %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{
		`{"name":"api","handle":"c0123456789abcdef","state":"restarting","exit_code":1}`,
		`{"name":"api","handle":"c0123456789abcdef","state":"running","restart_count":-1}`,
		`{"name":"api","handle":"c0123456789abcdef","state":"running","restart_policy":{"mode":"always"},"restart_history":[{"handle":"c1111111111111111","termination_reason":"private"}]}`,
	} {
		if _, err := api.DecodeSandboxService([]byte(bad), "api"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestSandboxServiceHealthGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/services/"
	const body = `{"cmd":"dev","readiness":{"port":3000,"path":"/health"},"health_check":{},"restart_policy":{"mode":"on_failure","restart_on_unhealthy":true}}`
	rec := f.do(t, http.MethodPut, route+"api", token, strings.NewReader(body))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "private-value") {
		t.Fatalf("health response %d %s", rec.Code, rec.Body)
	}
	req := f.vmmd.requests()[0]
	want := api.SandboxServiceHealthCheck{IntervalMillis: 30000, TimeoutMillis: 3000, FailureThreshold: 3}
	if req.HealthCheck == nil || *req.HealthCheck != want || req.RestartPolicy == nil || !req.RestartPolicy.RestartOnUnhealthy {
		t.Fatal(req)
	}
	got, err := api.DecodeSandboxService(rec.Body.Bytes(), "api")
	if err != nil || got.Health == nil || got.Health.State != "healthy" || got.Health.LatencyMillis != 8 || got.Health.LastStatus != 200 {
		t.Fatal(got, err)
	}
	rec = f.do(t, http.MethodPut, route+"old", token, strings.NewReader(body))
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "health checks") {
		t.Fatalf("legacy %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{
		`{"state":"unknown","latency_ms":-1}`,
		`{"state":"unhealthy","last_checked_at_unix_ms":1,"last_error":"private","consecutive_failures":3}`,
		`{"state":"healthy","last_checked_at_unix_ms":1,"last_status":999}`,
		`{"state":"unknown","history":[{"handle":"private","state":"healthy","at_unix_ms":1}]}`,
		`{"state":"unhealthy","last_checked_at_unix_ms":1,"last_error":"probe_timeout","consecutive_failures":1}`,
	} {
		raw := `{"name":"api","handle":"c0123456789abcdef","state":"running","health_check":{},"health":` + bad + `}`
		if _, err := api.DecodeSandboxService([]byte(raw), "api"); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestSandboxServicesClient(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account")
	const id = "sbx-1"
	ctx := t.Context()
	if _, err := client.GetSandboxService(ctx, id, token, "../bad"); err == nil {
		t.Fatal("allowed traversal")
	}
	if got, err := client.StartSandboxService(ctx, id, token, "api", api.SandboxServiceStartRequest{Command: []string{"dev", "--watch"}, Workdir: "/workspace", Env: map[string]string{"MODE": "dev"}}); err != nil || got.Name != "api" {
		t.Fatalf("start %+v %v", got, err)
	}
	if got, err := client.ListSandboxServices(ctx, id, token); err != nil || len(got.Items) != 0 {
		t.Fatalf("list %+v %v", got, err)
	}
	if got, err := client.GetSandboxService(ctx, id, token, "api"); err != nil || got.State != "running" {
		t.Fatalf("get %+v %v", got, err)
	}
	if got, err := client.StopSandboxService(ctx, id, token, "api"); err != nil || got.State != "stopped" {
		t.Fatalf("stop %+v %v", got, err)
	}
	if got, err := client.RestartSandboxService(ctx, id, token, "api"); err != nil || got.State != "running" {
		t.Fatalf("restart %+v %v", got, err)
	}
	if got, err := client.DeleteSandboxService(ctx, id, token, "api"); err != nil || got.State != "removed" {
		t.Fatalf("delete %+v %v", got, err)
	}
	calls := f.vmmd.requests()
	if len(calls) != 6 || calls[0].Env["MODE"] != "dev" || calls[4].TimeoutMillis != placed().ExecTimeoutMaxMillis || calls[4].MaxOutputBytes != placed().ExecOutputMaxBytes {
		t.Fatalf("unexpected requests %+v", calls)
	}
	for _, path := range []string{"/services", "/services/api", "/services/api/restart", "/services/api/stop"} {
		if !api.IsSandboxDataPath("/v1/sandboxes/" + id + path) {
			t.Errorf("unroutable %s", path)
		}
	}
}
