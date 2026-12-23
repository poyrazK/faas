package main_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	commandSandboxID = "a87c61e7-3597-4235-97f6-273e80c97e26"
	commandSandbox   = "/v1/sandboxes/" + commandSandboxID
	commandHandle    = "c1234567890abcdef"
)

func commandSandboxCLI(t *testing.T, handler http.HandlerFunc) (*bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_command_fixture")
	t.Setenv("GREGALE_NO_AGENT_HINT", "1")
	var stdout, stderr bytes.Buffer
	originalOut, originalErr := *main.OsStdout, *main.OsStderr
	*main.OsStdout, *main.OsStderr = &stdout, &stderr
	t.Cleanup(func() { *main.OsStdout, *main.OsStderr = originalOut, originalErr })
	return &stdout, &stderr
}

func sandboxCommandRoute(t *testing.T, w http.ResponseWriter, r *http.Request, token string) bool {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	want := "Bearer " + token
	if r.Method == http.MethodGet && r.URL.Path == commandSandbox {
		if r.Header.Get("Authorization") != "Bearer fp_command_fixture" {
			t.Error("session read must use the account credential")
		}
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, Token: token, State: "ready"})
		return true
	}
	if r.Header.Get("Authorization") != want {
		t.Error("command call must use the sandbox session token")
	}
	return false
}

func TestSandboxSessionExecCLI(t *testing.T) {
	remoteArgv := []string{"npm", "test", "--json", "a b", "--help", "--"}
	for _, tt := range []struct {
		name string
		json bool
		want int
		out  api.SandboxForegroundExecResult
	}{
		{name: "foreground exit", want: 7, out: api.SandboxForegroundExecResult{Stdout: "test summary\n", Stderr: "test error\n", ExitCode: 7}},
		{name: "timeout JSON", json: true, want: 124, out: api.SandboxForegroundExecResult{Stdout: "partial\n", TimedOut: true, ExitCode: 143, Signal: 15, OutputTruncated: true, Usage: &api.SandboxCommandUsage{WallTimeMillis: 200, CPUUserMillis: 13, PeakMemoryBytes: 4096}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
				if sandboxCommandRoute(t, w, r, "sandbox-exec-token") {
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != commandSandbox+"/exec" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				var req struct {
					Cmd            []string                 `json:"cmd"`
					Workdir        string                   `json:"workdir"`
					TimeoutMillis  int                      `json:"timeout_ms"`
					MaxOutputBytes int                      `json:"max_output_bytes"`
					Limits         api.SandboxCommandLimits `json:"limits"`
					Background     bool                     `json:"background"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !reflect.DeepEqual(req.Cmd, remoteArgv) ||
					req.Limits != (api.SandboxCommandLimits{CPUMillicores: 500, MemoryMB: 256, PIDs: 64}) ||
					req.Workdir != "/workspace/repo" || req.TimeoutMillis != 45000 || req.MaxOutputBytes != 16384 || req.Background {
					t.Errorf("exec request = %+v, %v", req, err)
				}
				_ = json.NewEncoder(w).Encode(tt.out)
			})
			args := []string{"sandbox", "session", "exec", commandSandboxID, "--workdir", "/workspace/repo", "--timeout", "45s", "--max-output-bytes", "16384",
				"--cpu-millicores", "500", "--memory-mb", "256", "--pids", "64", "--"}
			if tt.json {
				args = append([]string{"--json"}, args...)
			}
			if code := main.Run(append(args, remoteArgv...)); code != tt.want {
				t.Fatalf("exec returned %d, want %d: %s %s", code, tt.want, stdout, stderr)
			}
			if tt.json {
				var result struct {
					SandboxID string `json:"sandbox_id"`
					api.SandboxForegroundExecResult
				}
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.SandboxID != commandSandboxID || !reflect.DeepEqual(result.SandboxForegroundExecResult, tt.out) {
					t.Fatalf("result = %+v, %v", result, err)
				}
			} else if stdout.String() != tt.out.Stdout || stderr.String() != tt.out.Stderr {
				t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
			}
		})
	}
}

func TestSandboxSessionExecHelpPlacesFlagsBeforeTerminator(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("command help made an API request")
		http.NotFound(w, r)
	})
	if code := main.Run([]string{"sandbox", "session", "exec", "--help"}); code != 0 ||
		!strings.Contains(stdout.String(), "gregale sandbox session exec <id> [flags] -- <program> [args...]") {
		t.Fatalf("help exited %d: %s %s", code, stdout, stderr)
	}
}

func TestSandboxSessionExecValidation(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid command reached the API: %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	})
	for _, tt := range []struct {
		args []string
		hint string
	}{
		{[]string{"npm", "test"}, "followed by --"},
		{[]string{"--workdir", "/etc", "--", "npm"}, "must be inside /workspace"},
		{[]string{"--timeout", "2m", "--", "npm"}, "use --background"},
		{[]string{"--cpu-millicores", "9", "--", "npm"}, "cpu_millicores"},
		{[]string{"--background", "--pids", "0", "--", "npm"}, "positive integer"},
		{[]string{"--idempotency-key", "my-command", "--", "npm"}, "requires --background"},
		{[]string{"--background", "--idempotency-key", "not valid", "--", "npm"}, "visible ASCII"},
	} {
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"sandbox", "session", "exec", commandSandboxID}, tt.args...)
		if code := main.Run(args); code == 0 || !strings.Contains(stderr.String(), tt.hint) || stdout.Len() != 0 {
			t.Errorf("%v exited %d: %s %s", tt.args, code, stdout, stderr)
		}
	}
}

func TestSandboxSessionEventsCLI(t *testing.T) {
	var calls int
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "events-token") {
			return
		}
		calls++
		if calls > 3 || r.URL.Path != commandSandbox+"/events" || r.Method != http.MethodGet {
			t.Errorf("unexpected request %s", r.URL)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		q := r.URL.Query()
		if q.Get("type") != "service.unhealthy" || q.Get("service") != "api" || q.Get("handle") != commandHandle || q.Get("limit") != "2" {
			t.Errorf("bad filters %s", r.URL)
		}
		if q.Get("after") == "8" && q.Get("wait_ms") == "30000" {
			// End the follow after confirming it used the server's cursor.
			http.Error(w, "done", http.StatusBadRequest)
			return
		}
		if q.Get("after") != "2" || (q.Get("wait_ms") != "500" && q.Get("wait_ms") != "30000") {
			t.Errorf("bad cursor %s", r.URL)
			http.Error(w, "bad cursor", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxEventPage{NextAfter: 8, Dropped: 1, Items: []api.SandboxEvent{{Sequence: 4, AtUnix: 1000, Type: api.EventServiceUnhealthy, Service: "api", Handle: commandHandle, HTTPStatus: 503, Reason: "unexpected_status"}}})
	})
	args := []string{"sandbox", "session", "events", commandSandboxID, "--service", "api", "--handle", commandHandle, "--type", "service.unhealthy", "--after", "2", "--limit", "2"}
	if code := main.Run(append(args, "--wait", "500ms")); code != 0 || !strings.Contains(stdout.String(), "HTTP 503") || !strings.Contains(stderr.String(), "lost 1") || !strings.Contains(stdout.String(), "Next cursor 8") {
		t.Fatal(code, stdout, stderr)
	}
	stdout.Reset()
	if code := main.Run(append([]string{"--json"}, append(args, "--follow")...)); code == 0 || calls != 3 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), `"next_after":8`) {
		t.Fatal(code, calls, stdout, stderr)
	}
	for _, bad := range [][]string{{"--wait", "31s"}, {"--after", "-1"}, {"--limit", "0"}, {"--service", "BAD"}, {"--type", "bogus"}} {
		if main.Run(append(args[:4:4], bad...)) == 0 || calls != 3 {
			t.Fatal(bad)
		}
	}
}

func TestSandboxSessionServiceCLI(t *testing.T) {
	const route = commandSandbox + "/services"
	var calls []string
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "service-token") {
			return
		}
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		item := api.SandboxService{Name: "api", Handle: commandHandle, State: "running"}
		if r.Method == http.MethodPut {
			var req api.SandboxServiceStartRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !reflect.DeepEqual(req.Command, []string{"server", "--json", "a b"}) ||
				req.Limits == nil || req.Limits.MemoryMB != 256 ||
				req.RestartPolicy == nil || *req.RestartPolicy != (api.SandboxServiceRestartPolicy{Mode: "on_failure", MaxRestarts: 2, BackoffMillis: 500, MaxBackoffMillis: 4000, WindowMillis: 45000, RestartOnOOM: true, RestartOnUnhealthy: true}) ||
				req.HealthCheck == nil || *req.HealthCheck != (api.SandboxServiceHealthCheck{IntervalMillis: 15000, TimeoutMillis: 500, FailureThreshold: 2}) ||
				req.Readiness == nil || req.Readiness.Path != "/health" || req.Readiness.Port != 3000 || req.TimeoutMillis != 60000 {
				t.Errorf("start %+v %v", req, err)
			}
		}
		if r.URL.Path == route {
			_ = json.NewEncoder(w).Encode(api.SandboxServiceList{Items: []api.SandboxService{item}})
			return
		}
		_ = json.NewEncoder(w).Encode(item)
	})
	for _, args := range [][]string{
		{"start", commandSandboxID, "api", "--port", "3000", "--path", "/health", "--timeout", "1m", "--memory-mb", "256",
			"--health-interval", "15s", "--health-timeout", "500ms", "--health-failures", "2", "--restart-on-unhealthy",
			"--restart", "on_failure", "--max-restarts", "2", "--restart-window", "45s", "--restart-backoff", "500ms", "--restart-max-backoff", "4s", "--restart-on-oom", "--", "server", "--json", "a b"},
		{"list", commandSandboxID}, {"status", commandSandboxID, "api"}, {"stop", commandSandboxID, "api"},
		{"restart", commandSandboxID, "api"}, {"rm", commandSandboxID, "api"},
	} {
		stdout.Reset()
		if code := main.Run(append([]string{"--json", "sandbox", "session", "service"}, args...)); code != 0 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), commandHandle) {
			t.Fatalf("%s: %d %s %s", args[0], code, stdout, stderr)
		}
	}
	for _, args := range [][]string{{"start", commandSandboxID, "api", "--port", "2773", "--", "x"}, {"status", commandSandboxID, "../bad"}, {"start", commandSandboxID, "api"},
		{"start", commandSandboxID, "api", "--restart", "always", "--max-restarts", "0", "--", "x"},
		{"start", commandSandboxID, "api", "--restart", "always", "--restart-backoff", "1ms", "--", "x"},
		{"start", commandSandboxID, "api", "--health", "--", "x"},
		{"start", commandSandboxID, "api", "--port", "3000", "--health-timeout", "10us", "--", "x"},
		{"start", commandSandboxID, "api", "--port", "3000", "--health-failures", "0", "--", "x"},
		{"start", commandSandboxID, "api", "--port", "3000", "--restart", "always", "--restart-on-unhealthy", "--", "x"},
		{"start", commandSandboxID, "api", "--port", "3000", "--health", "--restart-on-unhealthy", "--", "x"},
		{"start", commandSandboxID, "api", "--restart-on-oom", "--", "x"}} {
		if code := main.Run(append([]string{"sandbox", "session", "service"}, args...)); code == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
	want := []string{"PUT " + route + "/api", "GET " + route, "GET " + route + "/api", "POST " + route + "/api/stop", "POST " + route + "/api/restart", "DELETE " + route + "/api"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls %v", calls)
	}
}

func TestSandboxSessionServiceHealthCLI(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "service-token") {
			return
		}
		check := api.SandboxServiceHealthCheck{IntervalMillis: 30000, TimeoutMillis: 3000, FailureThreshold: 3}
		if r.Method == http.MethodPut {
			var req api.SandboxServiceStartRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.HealthCheck == nil ||
				*req.HealthCheck != check || req.RestartPolicy != nil {
				t.Errorf("unexpected defaults %+v %v", req, err)
			}
		}
		_ = json.NewEncoder(w).Encode(api.SandboxService{
			Name: "api", Handle: commandHandle, State: "running", HealthCheck: &check,
			Health: &api.SandboxServiceHealth{State: "unhealthy", ConsecutiveFailures: 3, LatencyMillis: 12,
				LastStatus: 503, LastError: "unexpected_status", CheckedAtUnix: 12000,
				History: []api.SandboxServiceHealthChange{{Handle: commandHandle, State: "unhealthy", AtUnix: 12000}}},
		})
	})
	if code := main.Run([]string{"sandbox", "session", "service", "start", commandSandboxID, "api", "--health", "--port", "3000", "--path", "/live", "--", "server"}); code != 0 {
		t.Fatal(code, stderr)
	}
	stdout.Reset()
	if code := main.Run([]string{"sandbox", "session", "service", "status", commandSandboxID, "api"}); code != 0 {
		t.Fatal(code, stderr)
	}
	for _, field := range []string{"health=unhealthy", "failures=3", "latency=12ms", "http=503", "error=unexpected_status", "Health " + commandHandle} {
		if !strings.Contains(stdout.String(), field) {
			t.Fatalf("missing %q in %s", field, stdout)
		}
	}
}

func TestSandboxSessionStatsCLI(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "session-stats") {
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s", r.Method)
		}
		switch r.URL.RequestURI() {
		case commandSandbox + "/exec/" + commandHandle + "/stats":
			_ = json.NewEncoder(w).Encode(api.SandboxCommandStats{Handle: commandHandle, ExitCode: new(137), Signal: 9,
				SandboxCommandTermination: api.SandboxCommandTermination{TerminationReason: "oom_killed", Diagnostics: &api.SandboxCommandDiagnostics{
					PeakMemoryMB: new(uint64(256)), OOMKills: new(uint64(1)), CPUThrottledMillis: new(uint64(42)), PIDsLimitHits: new(uint64(0))}},
				SandboxCommandUsage: &api.SandboxCommandUsage{CPUUserMillis: 13, PeakMemoryBytes: 4096}})
		case commandSandbox + "/exec/c1111111111111111/stats":
			_ = json.NewEncoder(w).Encode(api.SandboxCommandStats{Handle: "c1111111111111111", Running: true, Limits: &api.SandboxCommandLimits{MemoryMB: 128, PIDs: 32}})
		case commandSandbox + "/exec/c1111111111111111/stats?live=true":
			_ = json.NewEncoder(w).Encode(api.SandboxCommandStats{Handle: "c1111111111111111", Running: true, Live: &api.SandboxCommandLiveStats{ProcessCount: 3, RSSBytes: 4096, Partial: true}})
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	if code := main.Run([]string{"--json", "sandbox", "session", "stats", commandSandboxID, commandHandle}); code != 0 ||
		!strings.Contains(stdout.String(), "oom_killed") || !strings.Contains(stdout.String(), "pids_limit_hits") ||
		!strings.Contains(stdout.String(), `"cpu_user_ms": 13`) && !strings.Contains(stdout.String(), `"cpu_user_ms":13`) {
		t.Fatalf("stats %d: %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	if code := main.Run([]string{"sandbox", "session", "stats", commandSandboxID, commandHandle}); code != 0 {
		t.Fatalf("stats %d: %s", code, stderr)
	}
	for _, s := range []string{"Termination reason oom_killed", "Process tree peak memory 256 MiB", "OOM kills 1", "CPU throttled time 42 ms", "Task limit hits 0"} {
		if !strings.Contains(stdout.String(), s) {
			t.Errorf("missing %q in %s", s, stdout)
		}
	}
	if strings.Contains(stdout.String(), "CPU throttled periods") {
		t.Fatal("missing counter shown as zero")
	}
	stdout.Reset()
	if code := main.Run([]string{"sandbox", "session", "stats", commandSandboxID, "c1111111111111111"}); code != 0 ||
		!strings.Contains(stdout.String(), "Running") || !strings.Contains(stdout.String(), "Limits 128 MiB, 32 tasks") || strings.Contains(stdout.String(), "CPU") {
		t.Fatalf("running stats %d: %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	if code := main.Run([]string{"sandbox", "session", "stats", commandSandboxID, "c1111111111111111", "--live"}); code != 0 ||
		!strings.Contains(stdout.String(), "Processes 3") || !strings.Contains(stdout.String(), "Partial sample true") ||
		!strings.Contains(stdout.String(), "Resident memory 4096 bytes") || strings.Contains(stdout.String(), "Peak") {
		t.Fatalf("live stats %d: %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	var got api.SandboxCommandStats
	if code := main.Run([]string{"--json", "sandbox", "session", "stats", "--live", commandSandboxID, "c1111111111111111"}); code != 0 ||
		json.Unmarshal(stdout.Bytes(), &got) != nil || got.Live == nil || got.Live.ProcessCount != 3 || !got.Live.Partial || got.SandboxCommandUsage != nil {
		t.Fatalf("live JSON %d: %s %s", code, stdout, stderr)
	}
}

func TestSandboxSessionExecKeyedReplay(t *testing.T) {
	var mu sync.Mutex
	var attempts int
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if sandboxCommandRoute(t, w, r, "session-token") {
			return
		}
		var req struct {
			Key        string `json:"idempotency_key"`
			Background bool   `json:"background"`
			Timeout    int64  `json:"timeout_ms"`
		}
		if r.URL.Path != commandSandbox+"/exec" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Key != "start-api" || !req.Background {
			t.Errorf("unexpected keyed start %+v", req)
		}
		attempts++
		if attempts == 1 {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Plan limit", "timeout_ms").WithLimit(300_000, req.Timeout))
			return
		}
		if req.Timeout != 300_000 {
			t.Errorf("renegotiated timeout %d", req.Timeout)
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.SandboxCommandStartResult{Handle: commandHandle, Replayed: true, ExitCode: new(int)})
	})
	args := []string{"--json", "sandbox", "session", "exec", commandSandboxID, "--background", "--idempotency-key", "start-api", "--", "npm", "run", "dev"}
	if code := main.Run(args); code != 0 {
		t.Fatalf("command failed: %d %s", code, stderr)
	}
	var result api.SandboxCommandStartResult
	if json.Unmarshal(stdout.Bytes(), &result) != nil || result.Handle != commandHandle || !result.Replayed || result.Running || result.ExitCode == nil ||
		strings.Contains(stdout.String()+stderr.String(), "start-api") || attempts != 2 {
		t.Fatalf("replay: %s %s", stdout, stderr)
	}
}

func TestSandboxSessionFollowsCommandFromSavedOffsets(t *testing.T) {
	var mu sync.Mutex
	var starts, sessionReads, polls int
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == commandSandbox {
			sessionReads++
		}
		token := fmt.Sprintf("sandbox-token-%d", sessionReads)
		if sandboxCommandRoute(t, w, r, token) {
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/exec":
			starts++
			var req struct {
				Background    bool  `json:"background"`
				TimeoutMillis int64 `json:"timeout_ms"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Background {
				t.Errorf("start request = %+v, %v", req, err)
			}
			if starts == 1 {
				if req.TimeoutMillis != 3600_000 {
					t.Errorf("first timeout = %d", req.TimeoutMillis)
				}
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Plan limit", "timeout_ms").WithLimit(1800_000, req.TimeoutMillis))
				return
			}
			if req.TimeoutMillis != 1800_000 {
				t.Errorf("retried timeout = %d", req.TimeoutMillis)
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: commandHandle})
		case r.Method == http.MethodGet && r.URL.Path == commandSandbox+"/exec/"+commandHandle:
			polls++
			q := r.URL.Query()
			if q.Get("max_bytes") != "49152" {
				t.Error("output page size was not bounded")
			}
			out := sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: commandHandle, Running: true}}
			if polls == 1 {
				if q.Has("wait_for") || q.Has("wait_ms") {
					t.Errorf("one-shot logs unexpectedly wait: %v", q)
				}
			} else if q.Get("wait_for") != "output" || q.Get("wait_ms") != "30000" {
				t.Errorf("follow lost its output wait: %v", q)
			} else {
				out.WaitedFor = sandboxproto.ExecWaitOutput
			}
			switch polls {
			case 1:
				if q.Get("stdout_offset") != "0" || q.Get("stderr_offset") != "0" {
					t.Errorf("initial cursors = %v", q)
				}
				out.Stdout, out.StdoutOffset = []byte("first\n"), 6
			case 2:
				api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox token out of date", "read the session again"))
				return
			case 3:
				if q.Get("stdout_offset") != "6" || q.Get("stderr_offset") != "0" || sessionReads != 4 {
					t.Errorf("reconnect did not resume both cursors with fresh credentials: %v, reads=%d", q, sessionReads)
				}
				out.Stdout, out.Stderr, out.StdoutOffset, out.StderrOffset = []byte("second\n"), []byte("error\n"), 13, 6
				out.SkippedOutput = true
			case 4:
				if q.Get("stdout_offset") != "13" || q.Get("stderr_offset") != "6" {
					t.Errorf("final cursors = %v", q)
				}
				exitCode := 9
				out.Running, out.ExitCode, out.StdoutOffset, out.StderrOffset = false, &exitCode, 13, 6
			default:
				t.Error("follow did not stop at the terminal page")
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	if code := main.Run([]string{"sandbox", "session", "exec", commandSandboxID, "--background", "--", "npm", "test"}); code != 0 || stdout.String() != commandHandle+"\n" {
		t.Fatalf("background exec exited %d: %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"--json", "sandbox", "session", "logs", commandSandboxID, commandHandle}); code != 0 {
		t.Fatalf("logs exited %d: %s %s", code, stdout, stderr)
	}
	var first struct {
		Stdout       string `json:"stdout"`
		StdoutOffset int64  `json:"stdout_offset"`
		StderrOffset int64  `json:"stderr_offset"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &first); err != nil || first.Stdout != "first\n" || first.StdoutOffset != 6 || first.StderrOffset != 0 {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"--json", "sandbox", "session", "logs", commandSandboxID, commandHandle, "--follow", "--stdout-offset", "6", "--stderr-offset", "0"}); code != 9 {
		t.Fatalf("follow returned %d, want 9: %s %s", code, stdout, stderr)
	}
	pages := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	var continued, finished map[string]any
	if len(pages) != 2 || json.Unmarshal([]byte(pages[0]), &continued) != nil || json.Unmarshal([]byte(pages[1]), &finished) != nil ||
		continued["stdout"] != "second\n" || continued["stderr"] != "error\n" || continued["skipped_output"] != true || finished["exit_code"] != float64(9) {
		t.Fatalf("unexpected NDJSON pages: %s", stdout)
	}
}

func TestSandboxSessionLogsLegacyWaitFallback(t *testing.T) {
	var mu sync.Mutex
	var polls int
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if sandboxCommandRoute(t, w, r, "legacy-session") {
			return
		}
		polls++
		q := r.URL.Query()
		if polls == 1 {
			if q.Get("wait_for") != "output" {
				t.Errorf("missing initial wait: %v", q)
			}
			_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: commandHandle, Running: true}, Stdout: []byte("old\n"), StdoutOffset: 4})
			return
		}
		if q.Has("wait_for") || q.Has("wait_ms") || q.Get("stdout_offset") != "4" {
			t.Errorf("unexpected legacy read: %v", q)
		}
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: commandHandle, ExitCode: new(int)}, StdoutOffset: 4})
	})
	if code := main.Run([]string{"sandbox", "session", "logs", commandSandboxID, commandHandle, "--follow"}); code != 0 || stdout.String() != "old\n" {
		t.Fatalf("follow returned %d: %s %s", code, stdout, stderr)
	}
}

// When other followers hold every command wait, a follow polls instead of
// failing.
func TestSandboxSessionLogsBusyWaitFallback(t *testing.T) {
	var mu sync.Mutex
	var polls int
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if sandboxCommandRoute(t, w, r, "busy-session") {
			return
		}
		polls++
		q := r.URL.Query()
		if polls == 1 {
			if q.Get("wait_for") != "output" {
				t.Errorf("missing initial wait: %v", q)
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Too Many Requests","status":429,"code":"sandbox_busy","detail":"the session already has 8 command waits"}`))
			return
		}
		if q.Has("wait_for") || q.Has("wait_ms") {
			t.Errorf("busy follow kept waiting: %v", q)
		}
		out := sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: commandHandle, ExitCode: new(int)}, StdoutOffset: 5}
		if q.Get("stdout_offset") == "0" {
			out.Stdout = []byte("done\n")
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	if code := main.Run([]string{"sandbox", "session", "logs", commandSandboxID, commandHandle, "--follow"}); code != 0 || stdout.String() != "done\n" {
		t.Fatalf("follow returned %d: %s %s", code, stdout, stderr)
	}
}

// When other clients hold every event wait, events --follow polls instead
// of failing.
func TestSandboxSessionEventsBusyWaitFallback(t *testing.T) {
	var calls int
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "events-busy") {
			return
		}
		calls++
		q := r.URL.Query()
		switch calls {
		case 1:
			if q.Get("wait_ms") != "30000" {
				t.Errorf("follow should start waiting: %s", r.URL)
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Too Many Requests","status":429,"code":"sandbox_busy","detail":"the session already has 4 event waits"}`))
		case 2:
			if q.Has("wait_ms") {
				t.Errorf("busy follow kept waiting: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxEventPage{NextAfter: 5, Items: []api.SandboxEvent{{Sequence: 5, AtUnix: 1000, Type: api.EventServiceUnhealthy, Service: "api", Handle: commandHandle, HTTPStatus: 503, Reason: "unexpected_status"}}})
		default:
			if q.Has("wait_ms") || q.Get("after") != "5" {
				t.Errorf("bad poll %s", r.URL)
			}
			// End the follow.
			http.Error(w, "done", http.StatusBadRequest)
		}
	})
	code := main.Run([]string{"sandbox", "session", "events", commandSandboxID, "--follow"})
	if code == 0 || calls != 3 || !strings.Contains(stdout.String(), "HTTP 503") {
		t.Fatal(code, calls, stdout, stderr)
	}
}
