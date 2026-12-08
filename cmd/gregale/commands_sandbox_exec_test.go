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
		{name: "timeout JSON", json: true, want: 124, out: api.SandboxForegroundExecResult{Stdout: "partial\n", TimedOut: true, ExitCode: 143, Signal: 15, OutputTruncated: true}},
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
					Cmd            []string `json:"cmd"`
					Workdir        string   `json:"workdir"`
					TimeoutMillis  int      `json:"timeout_ms"`
					MaxOutputBytes int      `json:"max_output_bytes"`
					Background     bool     `json:"background"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !reflect.DeepEqual(req.Cmd, remoteArgv) ||
					req.Workdir != "/workspace/repo" || req.TimeoutMillis != 45000 || req.MaxOutputBytes != 16384 || req.Background {
					t.Errorf("exec request = %+v, %v", req, err)
				}
				_ = json.NewEncoder(w).Encode(tt.out)
			})
			args := []string{"sandbox", "session", "exec", commandSandboxID, "--workdir", "/workspace/repo", "--timeout", "45s", "--max-output-bytes", "16384", "--"}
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
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.SandboxID != commandSandboxID || result.SandboxForegroundExecResult != tt.out {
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
	} {
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"sandbox", "session", "exec", commandSandboxID}, tt.args...)
		if code := main.Run(args); code == 0 || !strings.Contains(stderr.String(), tt.hint) || stdout.Len() != 0 {
			t.Errorf("%v exited %d: %s %s", tt.args, code, stdout, stderr)
		}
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
