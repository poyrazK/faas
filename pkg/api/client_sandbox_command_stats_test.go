package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxCommandStatsClient(t *testing.T) {
	const handle = "c0123456789abcdef"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/sandboxes/sbx-1/exec/"+handle+"/stats" ||
			r.Header.Get("Authorization") != "Bearer session" {
			t.Errorf("unexpected stats request %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(`{"handle":"c0123456789abcdef","running":false,"exit_code":0,"timed_out":false,"wall_time_ms":450,"cpu_user_ms":30,"cpu_system_ms":0,"peak_memory_bytes":8192}`))
	}))
	defer server.Close()
	c := api.NewClient(server.URL, "account")
	if _, err := c.GetSandboxCommandStats(t.Context(), "sbx-1", "session", "../bad"); err == nil {
		t.Fatal("accepted invalid handle")
	}
	got, err := c.GetSandboxCommandStats(t.Context(), "sbx-1", "session", handle)
	if err != nil || got.Running || got.ExitCode == nil || *got.ExitCode != 0 || got.SandboxCommandUsage == nil ||
		got.WallTimeMillis != 450 || got.CPUUserMillis != 30 || got.CPUSystemMillis != 0 || got.PeakMemoryBytes != 8192 {
		t.Fatalf("stats %+v: %v", got, err)
	}
}

func TestSandboxCommandStatsValidation(t *testing.T) {
	const handle = "c0123456789abcdef"
	const valid = `{"handle":"c0123456789abcdef","running":false,"exit_code":0,"timed_out":false,"wall_time_ms":1,"cpu_user_ms":0,"cpu_system_ms":0,"peak_memory_bytes":0}`
	for _, bad := range []string{
		strings.Replace(valid, handle, "c1123456789abcdef", 1),
		strings.Replace(valid, `"running":false`, `"running":true`, 1),
		strings.Replace(valid, `"running":false,`, "", 1),
		strings.Replace(valid, `"cpu_user_ms":0,`, "", 1),
		strings.Replace(valid, `"exit_code":0`, `"exit_code":null`, 1),
		strings.Replace(valid, `"cpu_system_ms":0`, `"cpu_system_ms":null`, 1),
		strings.Replace(valid, `"peak_memory_bytes":0`, `"peak_memory_bytes":-1`, 1),
	} {
		if _, err := api.DecodeSandboxCommandStats(json.RawMessage(bad), handle); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestSandboxCommandLiveStats(t *testing.T) {
	const handle = "c0123456789abcdef"
	const valid = `{"handle":"c0123456789abcdef","running":true,"live":{"process_count":2,"elapsed_ms":51,"cpu_user_ms":10,"cpu_system_ms":0,"rss_bytes":4096,"partial":false}}`
	opts := api.SandboxCommandStatsOptions{Live: true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/sandboxes/sbx-1/exec/"+handle+"/stats?live=true" ||
			r.Header.Get("Authorization") != "Bearer session" {
			t.Errorf("unexpected stats request %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(valid))
	}))
	defer server.Close()
	got, err := api.NewClient(server.URL, "account").GetSandboxCommandStatsWithOptions(t.Context(), "sbx-1", "session", handle, opts)
	if err != nil || !got.Running || got.Live == nil || got.Live.ProcessCount != 2 || got.Live.CPUUserMillis != 10 ||
		got.Live.RSSBytes != 4096 || got.Live.Partial || got.SandboxCommandUsage != nil {
		t.Fatalf("live %+v: %v", got, err)
	}
	if _, err := api.DecodeSandboxCommandStats(json.RawMessage(valid), handle); err == nil {
		t.Fatal("accepted an unsolicited sample")
	}
	for _, bad := range []string{
		`{"handle":"c0123456789abcdef","running":true}`,
		strings.Replace(valid, `"partial":false`, `"partial":null`, 1),
		strings.Replace(valid, `"cpu_system_ms":0,`, "", 1),
		strings.Replace(valid, `"elapsed_ms":51`, `"elapsed_ms":-1`, 1),
		strings.Replace(valid, `"process_count":2`, `"process_count":0`, 1),
		strings.Replace(valid, `"rss_bytes":4096`, `"rss_bytes":-1`, 1),
		strings.Replace(valid, `"running":true`, `"running":true,"peak_memory_bytes":0`, 1),
		strings.Replace(valid, `"running":true`, `"running":false,"exit_code":0,"timed_out":false,"wall_time_ms":0,"cpu_user_ms":0,"cpu_system_ms":0,"peak_memory_bytes":0`, 1),
	} {
		if _, err := opts.Decode(json.RawMessage(bad), handle); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
