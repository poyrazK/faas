// commands_invocations_test.go — issue #315 / tier-2 DX.
//
// Tests for `gregale invocations get <id> [--replay]`. The Tier C
// `invocations list|get` surface (issue #394 follow-up) provides the
// get-by-id read shape; this test file adds the Tier B `--replay`
// extension that re-issues a failed or dead_letter invocation.
//
// Mirrors commands_metrics_test.go shape: httptest fake-apid that
// records the request, t.Setenv for FAAS_API / FAAS_TOKEN, swapIO
// for the human-mode labelled-block assertions, and an inline
// fixture for the api.Invocation payload.
package main_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// invocationFixture returns a deterministic invocation row for the
// happy-path tests. Source/method/path mirror what an async-invoke
// replay would carry; the customer-facing labels (App, Method,
// Path, etc.) are stable strings so the assertion blocks below can
// substring-match without coupling to the json marshaler.
func invocationFixture() api.Invocation {
	completed := time.Date(2026, 8, 7, 12, 34, 57, 0, time.UTC)
	created := completed.Add(-time.Second)
	return api.Invocation{
		ID:          "01abc-invocation",
		AppID:       "my-app",
		AccountID:   "acct-1",
		Source:      "async_invoke",
		State:       "completed",
		Method:      "POST",
		Path:        "/api/charge",
		Payload:     json.RawMessage(`{"amount":42}`),
		Result:      json.RawMessage(`{"ok":true,"txn_id":"t-1"}`),
		Attempts:    1,
		CreatedAt:   created,
		CompletedAt: &completed,
	}
}

// --- happy paths ------------------------------------------------------------

// TestCmdInvocationsGet_HappyPath pins the labelled-block render for a
// successful read. Verifies path, query (no flags → no query), and
// every human-mode label against the fixture.
func TestCmdInvocationsGet_HappyPath(t *testing.T) {
	inv := invocationFixture()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The app list names the invocation's app by slug (prod hunt r98).
		if r.URL.Path == "/v1/apps" {
			_ = json.NewEncoder(w).Encode([]api.AppResponse{{ID: inv.AppID, Slug: "charge-app"}})
			return
		}
		if r.URL.Path != "/v1/invocations/"+inv.ID {
			t.Errorf("path = %q, want /v1/invocations/%s", r.URL.Path, inv.ID)
		}
		_ = json.NewEncoder(w).Encode(inv)
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdInvocationsGet([]string{inv.ID}); code != 0 {
		t.Fatalf("invocation = %d, want 0", code)
	}
	out := stdout.String()
	for _, want := range []string{
		"Invocation:", inv.ID,
		"App:        charge-app (my-app)",
		"Source:", "async_invoke",
		"State:", "completed",
		"Method:", "POST",
		"Path:", "/api/charge",
		"Attempts:", "1",
		"Result:", `{"ok":true,"txn_id":"t-1"}`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nfull: %s", want, out)
		}
	}
}

// TestCmdInvocationsGet_NoPositional ensures the usage line renders when
// the customer forgets the id.
func TestCmdInvocationsGet_NoPositional(t *testing.T) {
	_, stderr, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", "http://example.invalid")
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	if code := main.CmdInvocationsGet(nil); code != 1 {
		t.Errorf("invocation bare = %d, want 1 (usage)", code)
	}
	if !strings.Contains(stderr(), "usage: gregale invocation get") {
		t.Errorf("stderr missing usage line\nfull: %s", stderr())
	}
}

func TestCmdInvocationsWait_PendingThenCompleted(t *testing.T) {
	inv := invocationFixture()
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/invocations/"+inv.ID {
			t.Errorf("path = %q, want /v1/invocations/%s", r.URL.Path, inv.ID)
		}
		current := inv
		if gets.Add(1) == 1 {
			current.State = "pending"
			current.Result = nil
			current.CompletedAt = nil
		}
		_ = json.NewEncoder(w).Encode(current)
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdInvocationsWait([]string{"--interval=100ms", "--timeout=1s", inv.ID}); code != 0 {
		t.Fatalf("invocations wait = %d, want 0", code)
	}
	if gets.Load() != 2 {
		t.Errorf("GET count = %d, want 2", gets.Load())
	}
	if !strings.Contains(stdout.String(), "State:      completed") || !strings.Contains(stdout.String(), `"txn_id":"t-1"`) {
		t.Errorf("output missing terminal result:\n%s", stdout.String())
	}
}

func TestCmdInvocationsWait_FailedReturnsNonzero(t *testing.T) {
	inv := invocationFixture()
	inv.State = "failed"
	inv.LastError = "handler failed"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(inv)
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdInvocationsWait([]string{inv.ID}); code != 1 {
		t.Fatalf("invocations wait failed state = %d, want 1", code)
	}
	if !strings.Contains(stdout.String(), "State:      failed") || !strings.Contains(stdout.String(), "handler failed") {
		t.Errorf("output missing failure details:\n%s", stdout.String())
	}
}

func TestCmdInvocationsWait_TimeoutReturnsLastStatus(t *testing.T) {
	inv := invocationFixture()
	inv.State = "pending"
	inv.Result = nil
	inv.CompletedAt = nil
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(inv)
	}))
	defer srv.Close()

	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdInvocationsWait([]string{"--interval=5s", "--timeout=1s", inv.ID}); code != 124 {
		t.Fatalf("invocations wait timeout = %d, want 124", code)
	}
	if !strings.Contains(stdout.String(), "State:      pending") {
		t.Errorf("output missing last known state:\n%s", stdout.String())
	}
	if !strings.Contains(stderr(), fmt.Sprintf("timed out waiting for invocation %s", inv.ID)) {
		t.Errorf("stderr missing timeout message:\n%s", stderr())
	}
}

func TestCmdInvocationsWait_JSON(t *testing.T) {
	inv := invocationFixture()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(inv)
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	previousJSONOutput := (*main.JsonOutput)
	(*main.JsonOutput) = true
	defer func() { (*main.JsonOutput) = previousJSONOutput }()

	if code := main.CmdInvocationsWait([]string{inv.ID}); code != 0 {
		t.Fatalf("invocations wait --json = %d, want 0", code)
	}
	var got api.Invocation
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode JSON output: %v\n%s", err, stdout.String())
	}
	if got.ID != inv.ID || got.State != "completed" {
		t.Errorf("JSON invocation = %#v, want id=%s state=completed", got, inv.ID)
	}
}

func TestRunInvocationsWaitJSONAPIErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		exit   int
	}{
		{http.StatusNotFound, 1},
		{http.StatusForbidden, 1},
		{http.StatusConflict, 1},
		{http.StatusTooManyRequests, 1},
		{http.StatusUnauthorized, 2},
		{http.StatusServiceUnavailable, 3},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			main.ResetJSONOut(t)
			problem := api.Problem{Status: tc.status, Code: "wait_test_error", Title: "Invocation unavailable", Detail: "Cannot inspect this invocation"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/invocations/inv-json-error" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(problem)
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "test-token")
			out, stderr, restore := main.SwapIO(t)
			defer restore()
			if code := main.Run([]string{"invocations", "wait", "inv-json-error", "--json"}); code != tc.exit {
				t.Fatalf("exit = %d, want %d", code, tc.exit)
			}
			var got api.Problem
			if err := json.Unmarshal([]byte(stderr()), &got); err != nil {
				t.Fatalf("stderr is not one Problem: %v: %s", err, stderr())
			}
			var metadata struct {
				ExitCode int `json:"exit_code"`
			}
			if err := json.Unmarshal([]byte(stderr()), &metadata); err != nil || metadata.ExitCode != tc.exit {
				t.Fatalf("exit metadata: %+v error=%v", metadata, err)
			}
			if out.Len() != 0 || got.Status != problem.Status || got.Code != problem.Code || got.Detail != problem.Detail {
				t.Fatalf("stdout=%s problem=%+v", out.String(), got)
			}
			assertInvocationWaitRecovery(t, stderr(), "inv-json-error")
		})
	}
}

func TestRunInvocationsWaitJSONTimeoutPreservesLastStatus(t *testing.T) {
	main.ResetJSONOut(t)
	inv := invocationFixture()
	inv.State = "pending"
	inv.Result = nil
	inv.CompletedAt = nil
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("wait must not cancel the invocation: %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(inv)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	out, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"invocations", "wait", inv.ID, "--json", "--timeout", "250ms", "--interval", "1s"}); code != 124 {
		t.Fatalf("exit = %d, want 124", code)
	}
	var got api.Invocation
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.ID != inv.ID || got.State != "pending" {
		t.Fatalf("last status: %v: %s", err, out.String())
	}
	var problem api.Problem
	if err := json.Unmarshal([]byte(stderr()), &problem); err != nil {
		t.Fatalf("stderr is not one Problem: %v: %s", err, stderr())
	}
	var metadata struct {
		ExitCode int `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(stderr()), &metadata); err != nil || metadata.ExitCode != 124 {
		t.Fatalf("timeout metadata: %+v error=%v", metadata, err)
	}
	if problem.Code != "invocation_wait_timeout" || problem.Status != http.StatusRequestTimeout || !strings.Contains(problem.Hint, "gregale invocation get "+inv.ID) {
		t.Fatalf("timeout problem = %+v", problem)
	}
	assertInvocationWaitRecovery(t, stderr(), inv.ID)
}

func TestCmdInvocationsWait_NoID(t *testing.T) {
	_, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.CmdInvocationsWait(nil); code != 1 {
		t.Fatalf("invocations wait without id = %d, want 1", code)
	}
	if !strings.Contains(stderr(), "usage: gregale invocation wait") {
		t.Errorf("stderr missing usage:\n%s", stderr())
	}
}

// TestCmdInvocationsGet_Unauthenticated: no token + empty HOME →
// authedClient fails. Mirrors TestCmdMetrics_Unauthenticated.
func TestCmdInvocationsGet_Unauthenticated(t *testing.T) {
	t.Setenv("FAAS_TOKEN", "")
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if code := main.CmdInvocationsGet([]string{"abc"}); code == 0 {
		t.Error("invocation without token must fail")
	}
}

// --- JSON output ------------------------------------------------------------

// TestCmdInvocationsGet_JSON_SingleRecord: --json emits one indented
// JSON object (writeJSON). Shape matches api.Invocation verbatim —
// no client-side reshaping.
func TestCmdInvocationsGet_JSON_SingleRecord(t *testing.T) {
	inv := invocationFixture()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(inv)
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	main.ResetJSONOutput()
	t.Cleanup(main.ResetJSONOutput)
	(*main.JsonOutput) = true

	if code := main.CmdInvocationsGet([]string{inv.ID}); code != 0 {
		t.Fatalf("invocation --json = %d, want 0", code)
	}
	var got api.Invocation
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("JSON unmarshal: %v\nfull: %s", err, stdout.String())
	}
	if got.ID != inv.ID {
		t.Errorf("id = %q, want %q", got.ID, inv.ID)
	}
	if got.State != "completed" {
		t.Errorf("state = %q, want completed", got.State)
	}
}

// --- replay happy path ------------------------------------------------------

// TestCmdInvocationsGet_ReplayHappyPath: --replay issues a POST against
// /v1/invocations/{id}/replay AND a prior GET against the read
// endpoint (cmdInvocationsGet always reads first, then replays). The
// fake-apid returns the replay's AsyncInvokeResponse and the test
// asserts the labelled-block contains the new id + status URL.
func TestCmdInvocationsGet_ReplayHappyPath(t *testing.T) {
	inv := invocationFixture()
	replayID := "01xyz-replayed"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/invocations/"+inv.ID:
			_ = json.NewEncoder(w).Encode(inv)
		case r.Method == "POST" && r.URL.Path == "/v1/invocations/"+inv.ID+"/replay":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.AsyncInvokeResponse{
				ID:        replayID,
				StatusURL: "/v1/invocations/" + replayID,
			})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdInvocationsGet([]string{"--replay", inv.ID}); code != 0 {
		t.Fatalf("invocations get --replay = %d, want 0", code)
	}
	out := stdout.String()
	for _, want := range []string{
		"Invocation:", inv.ID,
		"App:", "my-app",
		"Replay id:", replayID,
		"Replay status:", "/v1/invocations/" + replayID,
		"Poll with:", "gregale invocation get", replayID,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nfull: %s", want, out)
		}
	}
}

// TestCmdInvocationsGet_ReplayJSONEnvelope: --json + --replay emit a
// single {"original": ..., "replay": ...} object. Scripts depend on
// the stable shape (UX §3.2 "agents depend on it").
//
// Test pattern mirrors TestCmdMetrics_JSON_SingleRecord: set
// jsonOutput=true directly (rather than passing --json through the
// args) because cmdInvocationsGet's flag set only knows --replay.
// The top-level run() dispatcher strips --json before reaching
// the inner command; this test exercises the printer branch in
// isolation.
func TestCmdInvocationsGet_ReplayJSONEnvelope(t *testing.T) {
	inv := invocationFixture()
	replayID := "01xyz-replayed"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET":
			_ = json.NewEncoder(w).Encode(inv)
		case r.Method == "POST":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.AsyncInvokeResponse{
				ID:        replayID,
				StatusURL: "/v1/invocations/" + replayID,
			})
		}
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	main.ResetJSONOutput()
	t.Cleanup(main.ResetJSONOutput)
	(*main.JsonOutput) = true

	if code := main.CmdInvocationsGet([]string{"--replay", inv.ID}); code != 0 {
		t.Fatalf("invocation --replay (json mode) = %d, want 0", code)
	}
	var env struct {
		Original api.Invocation          `json:"original"`
		Replay   api.AsyncInvokeResponse `json:"replay"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("JSON unmarshal: %v\nfull: %s", err, stdout.String())
	}
	if env.Original.ID != inv.ID {
		t.Errorf("original.id = %q, want %q", env.Original.ID, inv.ID)
	}
	if env.Replay.ID != replayID {
		t.Errorf("replay.id = %q, want %q", env.Replay.ID, replayID)
	}
}

// TestCmdInvocationsGet_Replay_NotReplayable: server returns 409
// ErrInvocationNotReplayable. The CLI surfaces it via renderAPIError
// and exits with the status-mapped exit code (4 for 409).
func TestCmdInvocationsGet_Replay_NotReplayable(t *testing.T) {
	inv := invocationFixture()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET":
			_ = json.NewEncoder(w).Encode(inv)
		case r.Method == "POST":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(api.Problem{
				Code:   api.CodeInvocationNotReplayable,
				Status: http.StatusConflict,
				Title:  "Invocation is not in a replayable state",
				Detail: "only invocations in state 'failed' or 'dead_letter' can be replayed; current state is \"completed\".",
			})
		}
	}))
	defer srv.Close()

	_, stderr, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdInvocationsGet([]string{"--replay", inv.ID})
	if code == 0 {
		t.Fatalf("replay on completed invocation must fail; got exit 0")
	}
	// exitCodeForStatus(409) — confirm via stderr hint.
	if !strings.Contains(stderr(), "not in a replayable state") {
		t.Errorf("stderr missing problem detail\nfull: %s", stderr())
	}
}

// TestCmdInvocationsGet_Replay_NotFound: cross-tenant or unknown id —
// 404 ErrInvocationNotFound. Mirrors the IDOR-safe contract.
func TestCmdInvocationsGet_Replay_NotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(api.Problem{
			Code:   api.CodeInvocationNotFound,
			Status: http.StatusNotFound,
			Title:  "Invocation not found",
			Detail: "no invocation with id \"x\" on this account.",
		})
	}))
	defer srv.Close()

	_, stderr, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdInvocationsGet([]string{"--replay", "x"})
	if code == 0 {
		t.Fatalf("replay on missing invocation must fail; got exit 0")
	}
	if !strings.Contains(stderr(), "Invocation not found") {
		t.Errorf("stderr missing 404 title\nfull: %s", stderr())
	}
}

// TestCmdInvocationsGet_Read_NotFound: bare read with unknown id → 404.
// Sanity test that the read path also routes through renderAPIError.
func TestCmdInvocationsGet_Read_NotFound(t *testing.T) {
	hits := int32(0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(api.Problem{
			Code:   api.CodeInvocationNotFound,
			Status: http.StatusNotFound,
			Title:  "Invocation not found",
		})
	}))
	defer srv.Close()

	_, stderr, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdInvocationsGet([]string{"missing-id"})
	if code == 0 {
		t.Fatalf("read on missing invocation must fail; got exit 0")
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Errorf("server hits = %d, want 1 (the read path)", hits)
	}
	if !strings.Contains(stderr(), "Invocation not found") {
		t.Errorf("stderr missing 404 title\nfull: %s", stderr())
	}
}

// --- dispatch ---------------------------------------------------------------

// TestRun_DispatchInvocationsGet: main.go's case "invocations" routes to
// cmdInvocations which dispatches "get" to cmdInvocationsGet. Mirrors
// TestRun_DispatchMetrics.
func TestRun_DispatchInvocationsGet(t *testing.T) {
	inv := invocationFixture()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(inv)
	}))
	defer srv.Close()

	stdout, _, restore := main.SwapIO(t)
	defer restore()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.Run([]string{"invocations", "get", inv.ID}); code != 0 {
		t.Fatalf("run invocations get = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "Invocation:") {
		t.Errorf("dispatch did not reach cmdInvocationsGet; got %q", stdout.String())
	}
}

// TestOneLine: peer review (PR #733 finding F3) flagged that
// oneLine used s[:max-1] (byte slice) which can split a multibyte
// rune and emit invalid UTF-8 to the terminal. The fix truncates
// on rune boundaries — this test pins the contract for both
// short (no truncation), exact-cap (no truncation), and the
// over-cap path that previously emitted invalid UTF-8.
//
// CJK rebar: 宁 = 3 bytes (E5 AE 81), so a 119-byte input with
// enough 3-byte glyphs forces the cut inside a multibyte sequence
// under the old code. The new path keeps the rune count at or
// under max-1 and emits a valid UTF-8 "…" suffix.
func TestOneLine(t *testing.T) {
	t.Run("short ASCII passes through", func(t *testing.T) {
		got := main.OneLine("hello world")
		if got != "hello world" {
			t.Errorf("oneLine(short ASCII) = %q, want %q", got, "hello world")
		}
	})
	t.Run("exact-rune-cap not truncated", func(t *testing.T) {
		// 120 runes of ASCII sits exactly at the cap; no truncation.
		s := strings.Repeat("a", 120)
		got := main.OneLine(s)
		if got != s {
			t.Errorf("oneLine(120 'a's) was truncated; rune count = %d", utf8.RuneCountInString(got))
		}
	})
	t.Run("over-cap truncated on rune boundary", func(t *testing.T) {
		// 200 3-byte CJK runes = 600 bytes. Under the old byte-slice
		// logic, s[:119] would split in the middle of a glyph and
		// emit invalid UTF-8. The new path keeps 119 runes + "…".
		s := strings.Repeat("宁", 200)
		got := main.OneLine(s)
		if !utf8.ValidString(got) {
			t.Fatalf("oneLine(%d '宁') = %q is not valid UTF-8", len(s), got)
		}
		if utf8.RuneCountInString(got) > 120 {
			t.Errorf("oneLine rune count = %d, want ≤ 120", utf8.RuneCountInString(got))
		}
		if !strings.HasSuffix(got, "…") {
			t.Errorf("oneLine over-cap must end with the ellipsis sentinel; got %q", got)
		}
	})
	t.Run("newlines collapsed to spaces", func(t *testing.T) {
		got := main.OneLine("line1\nline2\r\nline3")
		if got != "line1 line2  line3" {
			t.Errorf("oneLine(newlines) = %q, want %q", got, "line1 line2  line3")
		}
	})
}
