package sandboxdata_test

// adr: 20261027090013 — Command resource statistics through the session gateway.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func commandStatsGuest(req sandboxproto.Request) (any, error) {
	switch req.Handle {
	case "c1111111111111111":
		if req.Live {
			return api.SandboxCommandStats{Handle: req.Handle, Running: true, Live: &api.SandboxCommandLiveStats{
				ProcessCount: 2, ElapsedMillis: 240, CPUUserMillis: 60, CPUSystemMillis: 10, RSSBytes: 8192, Partial: true}}, nil
		}
		return api.SandboxCommandStats{Handle: req.Handle, Running: true}, nil
	case "c5555555555555555":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "c6666666666666666":
		return api.SandboxCommandStats{Handle: req.Handle, Running: true}, nil
	case "c2222222222222222":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "missing command"}
	case "c3333333333333333":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "unknown op exec_stats"}
	case "c4444444444444444":
		return api.SandboxCommandStats{Handle: "c1111111111111111", Running: true}, nil
	}
	return map[string]any{"handle": req.Handle, "running": false, "exit_code": 143, "signal": 15, "timed_out": true,
		"termination_reason": "timeout", "diagnostics": map[string]any{"cpu_throttled_ms": 624, "pids_limit_hits": 0, "private": "private-output"},
		"wall_time_ms": 1000, "cpu_user_ms": 10, "cpu_system_ms": 0, "peak_memory_bytes": 16384, "stdout": "private-output"}, nil
}

func TestSandboxExecStatsRoute(t *testing.T) {
	f := newFixture(t)
	const prefix = "/v1/sandboxes/sbx-1/exec/"
	const handle = "c0123456789abcdef"
	const route = prefix + handle + "/stats"
	token := f.token(t, placed())
	for _, tc := range []struct {
		route, token string
		code         int
	}{
		{route, "", 404}, {prefix + "bad/stats", token, 400}, {route + "?path=output", token, 400},
		{route + "?live=", token, 400}, {route + "?live=1", token, 400}, {route + "?live=true&live=false", token, 400},
		{route + "?live=true&path=x", token, 400}, {route + "?live=true&bad=%zz", token, 400},
	} {
		if rec := f.do(t, http.MethodGet, tc.route, tc.token, nil); rec.Code != tc.code {
			t.Errorf("%s: %d", tc.route, rec.Code)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid stats call reached guest")
	}
	for h, code := range map[string]int{"c2222222222222222": 404, "c3333333333333333": 422, "c4444444444444444": 502, handle: 200} {
		rec := f.do(t, http.MethodGet, prefix+h+"/stats", token, nil)
		if rec.Code != code || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), "private-output") {
			t.Errorf("stats %s: %d %s", h, rec.Code, rec.Body)
		}
	}
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account")
	running, err := client.GetSandboxCommandStats(t.Context(), "sbx-1", token, "c1111111111111111")
	if err != nil || !running.Running || running.SandboxCommandUsage != nil {
		t.Fatalf("running %+v: %v", running, err)
	}
	done, err := client.GetSandboxCommandStats(t.Context(), "sbx-1", token, handle)
	if err != nil || done.Running || !done.TimedOut || done.ExitCode == nil || *done.ExitCode != 143 || done.Signal != 15 ||
		done.TerminationReason != "timeout" || done.Diagnostics == nil || done.Diagnostics.CPUThrottledMillis == nil || *done.Diagnostics.CPUThrottledMillis != 624 || done.Diagnostics.PIDsLimitHits == nil || done.Diagnostics.OOMKills != nil ||
		done.SandboxCommandUsage == nil || done.PeakMemoryBytes != 16384 || done.CPUUserMillis != 10 {
		t.Fatalf("done %+v: %v", done, err)
	}
	calls := f.vmmd.requests()
	if len(calls) != 6 {
		t.Fatal("unexpected stats fallback")
	}
	for _, req := range calls {
		if req.Op != sandboxproto.OpExecStats {
			t.Fatalf("unexpected op: %s", req.Op)
		}
	}
}

func TestSandboxCommandDiagnosticsDecode(t *testing.T) {
	const handle = "c0123456789abcdef"
	const done = `{"handle":"c0123456789abcdef","running":false,"exit_code":137,"signal":9,"timed_out":false,"wall_time_ms":1,"cpu_user_ms":1,"cpu_system_ms":0,"peak_memory_bytes":1024`
	for _, extra := range []string{``, `,"termination_reason":"signal"`, `,"termination_reason":"oom_killed","diagnostics":{"oom_kills":1}`} {
		if _, err := api.DecodeSandboxCommandStats([]byte(done+extra+"}"), handle); err != nil {
			t.Errorf("rejected %s: %v", extra, err)
		}
	}
	for _, raw := range []string{
		done + `,"termination_reason":"oom_killed"}`,
		done + `,"termination_reason":"oom_killed","diagnostics":{"oom_kills":0}}`,
		done + `,"termination_reason":"signal","diagnostics":{"cpu_throttled_ms":-1}}`,
		done + `,"termination_reason":"other"}`,
		done + `,"termination_reason":"timeout"}`,
		`{"handle":"c0123456789abcdef","running":true,"termination_reason":"exited"}`,
	} {
		if _, err := api.DecodeSandboxCommandStats([]byte(raw), handle); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestSandboxExecStatsLive(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const active = "c1111111111111111"
	const prefix = "/v1/sandboxes/sbx-1/exec/"
	for path, code := range map[string]int{
		active + "/stats?live=false":        200,
		"c5555555555555555/stats?live=true": 422,
		"c6666666666666666/stats?live=true": 502,
	} {
		rec := f.do(t, http.MethodGet, prefix+path, token, nil)
		if rec.Code != code || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), `"live":`) {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account")
	opts := api.SandboxCommandStatsOptions{Live: true}
	got, err := client.GetSandboxCommandStatsWithOptions(t.Context(), "sbx-1", token, active, opts)
	if err != nil || !got.Running || got.Live == nil || got.Live.ProcessCount != 2 || !got.Live.Partial || got.Live.RSSBytes != 8192 {
		t.Fatalf("live %+v: %v", got, err)
	}
	done, err := client.GetSandboxCommandStatsWithOptions(t.Context(), "sbx-1", token, "c0123456789abcdef", opts)
	if err != nil || done.Running || done.Live != nil || done.SandboxCommandUsage == nil || done.PeakMemoryBytes != 16384 {
		t.Fatalf("final %+v: %v", done, err)
	}
	if len(f.vmmd.requests()) != 5 {
		t.Fatal("a live sample must make exactly one request")
	}
}
