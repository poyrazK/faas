// Tests for the `gregale edge-rules` subcommand dispatcher (PR 2 of
// the Edge Rules rollout). Mirrors commands_crons_runs_test.go and
// commands_deployments_test.go: httptest.NewServer fake + t.Setenv
// + osStdout swap. Per-kind builders are exercised via the public
// cmdEdgeRulesCreate leaves; the JSON path uses jsonOutput=true +
// the writeJSON/writeNDJSON envelope.
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// edgeRuleTestID is the 32-hex id every test uses. Matches the
// edgeRuleID regex in pkg/api/handlers_edge_rules.go.
const edgeRuleTestID = "0123456789abcdef0123456789abcdef"

// edgeRuleTestAppSlug is the slug every list/create test uses. Kept
// short so the human-mode table renders without truncation in
// asserts.
const edgeRuleTestAppSlug = "demo"

// edgeRuleTestAccountID is the account_id echoed by the fake server
// for every response. Used by the get-table assertion.
const edgeRuleTestAccountID = "acc_0123456789abcdef0123456789abcdef"

// resetJSONEnv clears jsonOutput between subtests. The run() helper
// sets it from --json; tests that exercise the human path must reset
// to false explicitly so prior subtests don't leak.
func resetJSONEnv(t *testing.T) {
	t.Helper()
	main.ResetJSONOutput()
}

// sampleEdgeRuleResponse builds a fully-populated EdgeRuleResponse
// for the table-rendering tests. All fields are realistic; tests
// that need a missing field build their own.
func sampleEdgeRuleResponse(id string) api.EdgeRuleResponse {
	return api.EdgeRuleResponse{
		ID:           id,
		AccountID:    edgeRuleTestAccountID,
		AppID:        "app_0123456789abcdef0123456789abcdef",
		MatchHost:    "demo.apps.gregale.dev",
		MatchPath:    "/",
		MatchMethods: []string{"GET", "POST"},
		Priority:     100,
		Enabled:      true,
		Kind:         "rewrite",
		Action:       json.RawMessage(`{"from":"/api","to":"/v1"}`),
		CreatedAt:    time.Date(2026, 8, 10, 9, 0, 0, 0, time.UTC),
		UpdatedAt:    time.Date(2026, 8, 10, 9, 0, 0, 0, time.UTC),
	}
}

// --- list -------------------------------------------------------------------

func TestCmdEdgeRulesList_HappyPath_ThreeRows(t *testing.T) {
	resetJSONEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.EdgeRuleResponse{
			sampleEdgeRuleResponse(edgeRuleTestID),
			sampleEdgeRuleResponse("abcdef0123456789abcdef0123456789"),
			sampleEdgeRuleResponse("fedcba9876543210fedcba9876543210"),
		})
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	var stdout bytes.Buffer
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &stdout
	defer func() { (*main.OsStdout) = oldOut }()

	if code := main.CmdEdgeRulesList([]string{}); code != 0 {
		t.Errorf("list = %d, want 0", code)
	}
	body := stdout.String()
	if !strings.Contains(body, edgeRuleTestID) {
		t.Errorf("body missing id; got:\n%s", body)
	}
	if !strings.Contains(body, "rewrite") {
		t.Errorf("body missing kind column; got:\n%s", body)
	}
}

func TestCmdEdgeRulesList_EmptySentinel(t *testing.T) {
	resetJSONEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	var stdout bytes.Buffer
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &stdout
	defer func() { (*main.OsStdout) = oldOut }()

	if code := main.CmdEdgeRulesList([]string{}); code != 0 {
		t.Errorf("list empty = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "(no edge rules)") {
		t.Errorf("missing empty-list sentinel; got: %q", stdout.String())
	}
}

func TestCmdEdgeRulesList_JSON_Envelope(t *testing.T) {
	resetJSONEnv(t)
	(*main.JsonOutput) = true
	defer func() { (*main.JsonOutput) = false }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.EdgeRuleResponse{
			sampleEdgeRuleResponse(edgeRuleTestID),
		})
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesList([]string{}); code != 0 {
		t.Errorf("list --json = %d, want 0", code)
	}
}

func TestCmdEdgeRulesList_BadKind_NoServerCall(t *testing.T) {
	resetJSONEnv(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesList([]string{"--kind", "bogus"}); code == 0 {
		t.Errorf("expected non-zero exit on bad --kind")
	}
	if called {
		t.Errorf("server was called despite invalid --kind")
	}
}

// --- create -----------------------------------------------------------------

func TestCmdEdgeRulesCreate_BadKind_NoServerCall(t *testing.T) {
	resetJSONEnv(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdEdgeRulesCreate([]string{
		"--app", edgeRuleTestAppSlug,
		"--kind", "bogus",
		"--match-host", "x.example.com",
	})
	if code == 0 {
		t.Errorf("expected non-zero exit on bad --kind")
	}
	if called {
		t.Errorf("server was called despite invalid --kind")
	}
}

func TestCmdEdgeRulesCreate_Route_HappyPath(t *testing.T) {
	resetJSONEnv(t)
	var gotBody api.CreateEdgeRuleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdEdgeRulesCreate([]string{
		"--app", edgeRuleTestAppSlug,
		"--kind", "route",
		"--match-host", "x.example.com",
		"--route-target-slug", "target",
	})
	if code != 0 {
		t.Errorf("create route = %d, want 0", code)
	}
	if gotBody.Kind != "route" {
		t.Errorf("body.kind = %q, want route", gotBody.Kind)
	}
	var action api.EdgeRuleRouteAction
	if err := json.Unmarshal(gotBody.Action, &action); err != nil {
		t.Fatalf("action unmarshal: %v", err)
	}
	if action.TargetAppSlug != "target" {
		t.Errorf("action.target_app_slug = %q, want target", action.TargetAppSlug)
	}
}

func TestCmdEdgeRulesCreate_AsyncExecutionPolicy(t *testing.T) {
	resetJSONEnv(t)
	var gotBody api.CreateEdgeRuleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdEdgeRulesCreate([]string{
		"--app", edgeRuleTestAppSlug,
		"--kind", "async",
		"--match-host", "x.example.com",
		"--async-max-attempts", "4",
		"--async-retry-base-seconds", "1",
		"--async-retry-max-seconds", "30",
		"--async-retry-jitter-seconds", "0.2",
		"--async-max-age-seconds", "600",
	})
	if code != 0 {
		t.Fatalf("create async = %d, want 0", code)
	}
	var action api.EdgeRuleAsyncAction
	if err := json.Unmarshal(gotBody.Action, &action); err != nil {
		t.Fatalf("action unmarshal: %v", err)
	}
	if gotBody.Kind != "async" || action.RetryPolicy == nil {
		t.Fatalf("body.kind/action = %q / %+v", gotBody.Kind, action)
	}
	if *action.RetryPolicy != (api.RetryPolicyDTO{MaxAttempts: 4, BaseSeconds: 1, MaxSeconds: 30, JitterSeconds: 0.2}) || action.MaxAgeSeconds != 600 {
		t.Errorf("async execution policy = %+v, max_age_seconds=%d", action.RetryPolicy, action.MaxAgeSeconds)
	}
}

func TestCmdEdgeRulesCreate_HappyPaths_AllKinds(t *testing.T) {
	cases := []struct {
		kind string
		args []string
	}{
		{"rewrite", []string{"--rewrite-from", "/api", "--rewrite-to", "/v1"}},
		{"redirect", []string{"--redirect-to", "https://x.example.com", "--redirect-status", "308"}},
		{"headers", []string{"--headers-request-add", "X-Foo:bar"}},
		{"cors", []string{"--cors-allow-origin", "https://x.example.com", "--cors-allow-method", "GET"}},
		{"jwt", []string{"--jwt-issuer", "https://issuer.example.com", "--jwt-jwks-url", "https://issuer.example.com/.well-known/jwks.json", "--jwt-algorithm", "RS256"}},
		{"ip", []string{"--ip-allow", "10.0.0.0/8"}},
		{"budget", []string{"--budget-ms", "10000"}},
		{"maintenance", []string{"--maintenance-retry-after-seconds", "120"}},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			resetJSONEnv(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/apps/"+edgeRuleTestAppSlug {
					// The one-host warning reads the app's platform hostname.
					_ = json.NewEncoder(w).Encode(api.AppResponse{Slug: edgeRuleTestAppSlug, URL: "https://demo.apps.example.com"})
					return
				}
				var body api.CreateEdgeRuleRequest
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Kind != c.kind {
					t.Errorf("body.kind = %q, want %q", body.Kind, c.kind)
				}
				_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
			}))
			defer srv.Close()

			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_x")

			args := []string{
				"--app", edgeRuleTestAppSlug,
				"--kind", c.kind,
				"--match-host", "x.example.com",
			}
			args = append(args, c.args...)
			if code := main.CmdEdgeRulesCreate(args); code != 0 {
				t.Errorf("create %s = %d, want 0", c.kind, code)
			}
		})
	}
}

func TestCmdEdgeRulesCreate_ValidateSupportsInlineFileAndStdin(t *testing.T) {
	const schema = `{"type":"object","properties":{"name":{"type":"string","minLength":2}},"required":["name"],"additionalProperties":false}`
	filePath := t.TempDir() + "/schema.json"
	if err := os.WriteFile(filePath, []byte(schema), 0600); err != nil {
		t.Fatalf("write schema: %v", err)
	}

	for _, tc := range []struct {
		name  string
		value string
		stdin string
	}{
		{name: "inline", value: schema},
		{name: "file", value: "@" + filePath},
		{name: "stdin", value: "-", stdin: schema},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetJSONEnv(t)
			var got api.CreateEdgeRuleRequest
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/apps/"+edgeRuleTestAppSlug {
					// The one-host warning reads the app's platform hostname.
					_ = json.NewEncoder(w).Encode(api.AppResponse{Slug: edgeRuleTestAppSlug, URL: "https://demo.apps.example.com"})
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/edge-rules" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Errorf("decode request: %v", err)
				}
				out := sampleEdgeRuleResponse(edgeRuleTestID)
				out.Kind = "validate"
				out.ValidateMode = api.ValidateModeWarn
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_x")

			oldStdin := (*main.OsStdin)
			(*main.OsStdin) = strings.NewReader(tc.stdin)
			t.Cleanup(func() { (*main.OsStdin) = oldStdin })

			args := []string{
				"--app", edgeRuleTestAppSlug,
				"--kind", "validate",
				"--match-host", "x.example.com",
				"--validate-schema", tc.value,
				"--validate-mode", api.ValidateModeWarn,
				"--validate-content-type", "application/json",
				"--validate-content-type", "application/vnd.example+json",
				"--validate-max-body-bytes", "8192",
				"--validate-apply-while-streaming",
				"--validate-reject-unknown-fields",
			}
			if code := main.CmdEdgeRulesCreate(args); code != 0 {
				t.Fatalf("create validate = %d, want 0", code)
			}
			if got.Kind != "validate" || got.ValidateMode != api.ValidateModeWarn {
				t.Fatalf("kind/mode = %q/%q, want validate/warn", got.Kind, got.ValidateMode)
			}
			var action api.EdgeRuleValidateAction
			if err := json.Unmarshal(got.Action, &action); err != nil {
				t.Fatalf("decode action: %v", err)
			}
			if action.Schema == nil || !bytes.Equal(action.Schema, []byte(schema)) {
				t.Errorf("schema = %s, want full schema %s", action.Schema, schema)
			}
			if strings.Join(action.ContentTypes, ",") != "application/json,application/vnd.example+json" ||
				action.MaxBodyBytes != 8192 || !action.ApplyWhileStreaming || !action.RejectOnUnknownFields {
				t.Errorf("validate action fields = %+v", action)
			}
			var actionObject map[string]json.RawMessage
			if err := json.Unmarshal(got.Action, &actionObject); err != nil {
				t.Fatalf("decode action object: %v", err)
			}
			if _, ok := actionObject["validate_mode"]; ok {
				t.Errorf("deprecated action.validate_mode unexpectedly sent; mode belongs on the rule DTO")
			}
		})
	}
}

func TestCmdEdgeRulesCreate_ValidateRejectsOversizedSchemaBeforeRequest(t *testing.T) {
	resetJSONEnv(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	tooLarge := strings.Repeat(" ", api.MaxEdgeRuleValidateSchemaBytes+1)
	if code := main.CmdEdgeRulesCreate([]string{
		"--app", edgeRuleTestAppSlug,
		"--kind", "validate",
		"--match-host", "x.example.com",
		"--validate-schema", tooLarge,
	}); code == 0 {
		t.Fatal("oversized schema unexpectedly succeeded")
	}
	if called {
		t.Fatal("API was called with oversized schema")
	}
}

func TestCmdEdgeRulesCreate_JSON_Envelope(t *testing.T) {
	resetJSONEnv(t)
	(*main.JsonOutput) = true
	defer func() { (*main.JsonOutput) = false }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdEdgeRulesCreate([]string{
		"--app", edgeRuleTestAppSlug,
		"--kind", "route",
		"--match-host", "x.example.com",
		"--route-target-slug", "target",
	})
	if code != 0 {
		t.Errorf("create route --json = %d, want 0", code)
	}
}

func TestCmdEdgeRulesCreate_BadCIDR_NoServerCall(t *testing.T) {
	resetJSONEnv(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdEdgeRulesCreate([]string{
		"--app", edgeRuleTestAppSlug,
		"--kind", "ip",
		"--match-host", "x.example.com",
		"--ip-allow", "not-a-cidr",
	})
	if code == 0 {
		t.Errorf("expected non-zero exit on bad CIDR")
	}
	if called {
		t.Errorf("server was called despite invalid CIDR")
	}
}

func TestCmdEdgeRulesCreate_BadJWTAlgorithm_NoServerCall(t *testing.T) {
	resetJSONEnv(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdEdgeRulesCreate([]string{
		"--app", edgeRuleTestAppSlug,
		"--kind", "jwt",
		"--match-host", "x.example.com",
		"--jwt-issuer", "https://issuer.example.com",
		"--jwt-jwks-url", "https://issuer.example.com/.well-known/jwks.json",
		"--jwt-algorithm", "BOGUS256",
	})
	if code == 0 {
		t.Errorf("expected non-zero exit on bad JWT algorithm")
	}
	if called {
		t.Errorf("server was called despite invalid JWT algorithm")
	}
}

// --- get --------------------------------------------------------------------

func TestCmdEdgeRulesGet_HappyPath(t *testing.T) {
	resetJSONEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	var stdout bytes.Buffer
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &stdout
	defer func() { (*main.OsStdout) = oldOut }()

	if code := main.CmdEdgeRulesGet([]string{edgeRuleTestID}); code != 0 {
		t.Errorf("get = %d, want 0", code)
	}
	body := stdout.String()
	if !strings.Contains(body, edgeRuleTestID) {
		t.Errorf("body missing id; got:\n%s", body)
	}
	if !strings.Contains(body, "rewrite") {
		t.Errorf("body missing kind; got:\n%s", body)
	}
}

func TestCmdEdgeRulesGet_JSON_Envelope(t *testing.T) {
	resetJSONEnv(t)
	(*main.JsonOutput) = true
	defer func() { (*main.JsonOutput) = false }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesGet([]string{edgeRuleTestID}); code != 0 {
		t.Errorf("get --json = %d, want 0", code)
	}
}

// --- update -----------------------------------------------------------------

func TestCmdEdgeRulesUpdate_EnableFlag_SendsTruePointer(t *testing.T) {
	resetJSONEnv(t)
	var gotBody api.UpdateEdgeRuleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesUpdate([]string{edgeRuleTestID, "--enable"}); code != 0 {
		t.Errorf("update --enable = %d, want 0", code)
	}
	if gotBody.Enabled == nil {
		t.Fatalf("enabled = nil, want pointer to true")
	}
	if !*gotBody.Enabled {
		t.Errorf("enabled = false, want true")
	}
}

func TestCmdEdgeRulesUpdate_PriorityZero_SendsPointer(t *testing.T) {
	// Regression: --priority 0 is a valid priority (DB CHECK
	// `BETWEEN 0 AND 10000` per migrations/00192_edge_rules.sql:46,
	// "lower wins"). The prior `&& *priority != 0` guard silently
	// dropped the highest-precedence update; fs.Visit alone should
	// decide whether to send the field.
	resetJSONEnv(t)
	var gotBody api.UpdateEdgeRuleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesUpdate([]string{"--priority", "0", edgeRuleTestID}); code != 0 {
		t.Errorf("update --priority 0 = %d, want 0", code)
	}
	if gotBody.Priority == nil {
		t.Fatalf("priority = nil, want pointer to 0")
	}
	if *gotBody.Priority != 0 {
		t.Errorf("priority = %d, want 0", *gotBody.Priority)
	}
}

func TestCmdEdgeRulesUpdate_PriorityOmitted_NoPointer(t *testing.T) {
	// Counterpart: when --priority is not passed, the field must
	// remain nil so the server preserves the existing priority.
	resetJSONEnv(t)
	var gotBody api.UpdateEdgeRuleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesUpdate([]string{"--enable", edgeRuleTestID}); code != 0 {
		t.Errorf("update no-priority = %d, want 0", code)
	}
	if gotBody.Priority != nil {
		t.Errorf("priority = %v, want nil when --priority not passed", *gotBody.Priority)
	}
}

func TestCmdEdgeRulesUpdate_ValidateActionAndTopLevelMode(t *testing.T) {
	resetJSONEnv(t)
	const schema = `{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`
	var gotBody api.UpdateEdgeRuleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/v1/edge-rules/"+edgeRuleTestID {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesUpdate([]string{
		edgeRuleTestID,
		"--kind", "validate",
		"--validate-schema", schema,
		"--validate-mode", api.ValidateModeBlock,
		"--validate-content-type", "application/json",
		"--validate-max-body-bytes", "4096",
		"--validate-apply-while-streaming",
		"--validate-reject-unknown-fields",
	}); code != 0 {
		t.Fatalf("update validate action = %d, want 0", code)
	}
	if gotBody.ValidateMode == nil || *gotBody.ValidateMode != api.ValidateModeBlock {
		t.Fatalf("validate_mode = %v, want pointer to block", gotBody.ValidateMode)
	}
	if gotBody.Action == nil {
		t.Fatal("action = nil, want replacement validate action")
	}
	var action api.EdgeRuleValidateAction
	if err := json.Unmarshal(*gotBody.Action, &action); err != nil {
		t.Fatalf("decode action: %v", err)
	}
	if string(action.Schema) != schema || action.MaxBodyBytes != 4096 || len(action.ContentTypes) != 1 ||
		action.ContentTypes[0] != "application/json" || !action.ApplyWhileStreaming || !action.RejectOnUnknownFields {
		t.Errorf("updated action = %+v", action)
	}
}

func TestCmdEdgeRulesUpdate_ValidateModeOnlyLeavesActionAlone(t *testing.T) {
	resetJSONEnv(t)
	var gotBody api.UpdateEdgeRuleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesUpdate([]string{edgeRuleTestID, "--kind", "validate", "--validate-mode", api.ValidateModeObserve}); code != 0 {
		t.Fatalf("update validate mode = %d, want 0", code)
	}
	if gotBody.ValidateMode == nil || *gotBody.ValidateMode != api.ValidateModeObserve {
		t.Fatalf("validate_mode = %v, want pointer to observe", gotBody.ValidateMode)
	}
	if gotBody.Action != nil {
		t.Errorf("action = %s, want nil for mode-only patch", *gotBody.Action)
	}
}

func TestCmdEdgeRulesUpdate_MutuallyExclusiveFlags(t *testing.T) {
	resetJSONEnv(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	code := main.CmdEdgeRulesUpdate([]string{"--enable", "--disable", edgeRuleTestID})
	if code == 0 {
		t.Errorf("expected non-zero exit on --enable + --disable")
	}
	if called {
		t.Errorf("server was called despite conflicting flags")
	}
}

// --- delete -----------------------------------------------------------------

func TestCmdEdgeRulesRm_QuietBypass_HappyPath(t *testing.T) {
	resetJSONEnv(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.Method != http.MethodDelete {
			t.Errorf("method = %q, want DELETE", r.Method)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdEdgeRulesRm([]string{edgeRuleTestID, "--quiet"}); code != 0 {
		t.Errorf("rm --quiet = %d, want 0", code)
	}
	if !called {
		t.Errorf("server was not called")
	}
}

func TestCmdEdgeRulesRm_CancelledByRequireTyped_NoServerCall(t *testing.T) {
	resetJSONEnv(t)
	// requireTyped reads from osStdin. Swap it for a buffer that
	// returns the wrong phrase so the confirm aborts.
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	oldIn := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("no, don't delete it\n")
	defer func() { (*main.OsStdin) = oldIn }()

	if code := main.CmdEdgeRulesRm([]string{edgeRuleTestID}); code == 0 {
		t.Errorf("expected non-zero exit on cancel")
	}
	if called {
		t.Errorf("server was called despite cancelled confirm")
	}
}

// --- helpers ----------------------------------------------------------------

func TestBuildEdgeRuleAction_Headers_ConflictDetected(t *testing.T) {
	_, err := main.BuildEdgeRuleAction("headers", main.EdgeRuleActionInputs{
		HeadersReqAdd: []string{"X-Foo:bar"},
		HeadersReqSet: []string{"X-Foo:baz"},
	})
	if err == nil {
		t.Errorf("expected error on duplicate header name across add/set")
	}
}

func TestBuildEdgeRuleAction_JWT_BadAlgorithm(t *testing.T) {
	_, err := main.BuildEdgeRuleAction("jwt", main.EdgeRuleActionInputs{
		JWTIssuer:     "https://issuer.example.com",
		JWTJWKS:       "https://issuer.example.com/.well-known/jwks.json",
		JWTAlgorithms: []string{"BOGUS256"},
	})
	if err == nil {
		t.Errorf("expected error on bad JWT algorithm")
	}
}

func TestBuildEdgeRuleAction_IP_BadCIDR(t *testing.T) {
	_, err := main.BuildEdgeRuleAction("ip", main.EdgeRuleActionInputs{
		IPAllow: []string{"not-a-cidr"},
	})
	if err == nil {
		t.Errorf("expected error on bad CIDR")
	}
}

func TestBuildEdgeRuleAction_Throttle_ConsumerID(t *testing.T) {
	raw, err := main.BuildEdgeRuleAction("throttle", main.EdgeRuleActionInputs{
		ThrottleRPS:     10,
		ThrottleBurst:   20,
		ThrottleKeyBy:   api.ThrottleKeyByConsumerID,
		ThrottleMaxKeys: 250,
	})
	if err != nil {
		t.Fatalf("buildEdgeRuleAction(throttle) = %v, want nil", err)
	}
	var got api.EdgeRuleThrottleAction
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal action: %v", err)
	}
	if got.KeyBy != api.ThrottleKeyByConsumerID {
		t.Errorf("key_by = %q, want %q", got.KeyBy, api.ThrottleKeyByConsumerID)
	}
	if got.MaxKeysPerRule != 250 {
		t.Errorf("max_keys_per_rule = %d, want 250", got.MaxKeysPerRule)
	}
}

func TestBuildEdgeRuleAction_Throttle_CountryAndStrictMissingKey(t *testing.T) {
	raw, err := main.BuildEdgeRuleAction("throttle", main.EdgeRuleActionInputs{
		ThrottleRPS:              10,
		ThrottleBurst:            20,
		ThrottleKeyBy:            api.ThrottleKeyByCountry,
		ThrottleMaxKeys:          250,
		ThrottleMissingKeyPolicy: api.ThrottleMissingKeyReject,
	})
	if err != nil {
		t.Fatalf("buildEdgeRuleAction(throttle) = %v, want nil", err)
	}
	var got api.EdgeRuleThrottleAction
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal action: %v", err)
	}
	if got.KeyBy != api.ThrottleKeyByCountry {
		t.Errorf("key_by = %q, want %q", got.KeyBy, api.ThrottleKeyByCountry)
	}
	if got.MissingKeyPolicy != api.ThrottleMissingKeyReject {
		t.Errorf("missing_key_policy = %q, want %q", got.MissingKeyPolicy, api.ThrottleMissingKeyReject)
	}
}

// TestBuildEdgeRuleAction_Budget_Marshals pins the regression that
// motivated this change: `budget` was in edgeRuleKindVocab but had no
// case in buildEdgeRuleAction, so every `--kind budget` create fell
// through to "unknown kind". Because the x-faas-budget-ms override
// header only applies when a kind=budget rule exists, that left the
// 3 s RequestBudgetDefault unescapable for every customer.
func TestBuildEdgeRuleAction_Budget_Marshals(t *testing.T) {
	raw, err := main.BuildEdgeRuleAction("budget", main.EdgeRuleActionInputs{
		BudgetMs:             10000,
		TotalDeadlineMs:      15000,
		BudgetOverrideHeader: "X-My-Budget",
	})
	if err != nil {
		t.Fatalf("buildEdgeRuleAction(budget) = %v, want nil", err)
	}
	var got api.EdgeRuleBudgetAction
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal action: %v", err)
	}
	if got.BudgetMs != 10000 {
		t.Errorf("budget_ms = %d, want 10000", got.BudgetMs)
	}
	if got.TotalDeadlineMs != 15000 {
		t.Errorf("total_deadline_ms = %d, want 15000", got.TotalDeadlineMs)
	}
	if got.AllowOverrideHeader != "X-My-Budget" {
		t.Errorf("allow_override_header = %q, want X-My-Budget", got.AllowOverrideHeader)
	}
}

func TestBuildEdgeRuleAction_Budget_RejectsNonPositive(t *testing.T) {
	for _, ms := range []int{0, -1} {
		if _, err := main.BuildEdgeRuleAction("budget", main.EdgeRuleActionInputs{BudgetMs: ms}); err == nil {
			t.Errorf("budget_ms=%d: expected error (a no-budget rule is a silent no-op)", ms)
		}
	}
}

// A budget rule may not widen past the platform ceiling (ADR-1150); the
// plan's own ceiling clamps it again at request time.
func TestBuildEdgeRuleAction_Budget_RejectsOverCeiling(t *testing.T) {
	over := int(api.RequestBudgetPlanMax.Milliseconds()) + 1
	if _, err := main.BuildEdgeRuleAction("budget", main.EdgeRuleActionInputs{BudgetMs: over}); err == nil {
		t.Errorf("budget_ms=%d: expected error above the %s ceiling", over, api.RequestBudgetPlanMax)
	}
}

func TestBuildEdgeRuleAction_Budget_RejectsBadOverrideHeader(t *testing.T) {
	// Not an RFC 7230 token — a space would break header parsing.
	_, err := main.BuildEdgeRuleAction("budget", main.EdgeRuleActionInputs{
		BudgetMs:             3000,
		BudgetOverrideHeader: "not a token",
	})
	if err == nil {
		t.Errorf("expected error on non-token override header")
	}
}

// Maintenance carries two optional fields, so the bare rule (no
// flags) is the valid "hard down, no hint" shape and must marshal.
func TestBuildEdgeRuleAction_Maintenance_BareRuleIsValid(t *testing.T) {
	if _, err := main.BuildEdgeRuleAction("maintenance", main.EdgeRuleActionInputs{}); err != nil {
		t.Fatalf("buildEdgeRuleAction(maintenance) = %v, want nil", err)
	}
}

func TestBuildEdgeRuleAction_Maintenance_RejectsNegativeRetryAfter(t *testing.T) {
	_, err := main.BuildEdgeRuleAction("maintenance", main.EdgeRuleActionInputs{MaintenanceRetryAfter: -1})
	if err == nil {
		t.Errorf("expected error on negative retry_after_seconds")
	}
}

func TestBuildEdgeRuleAction_Validate_UsesDTOAndPreservesSchema(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","required":["name"],"properties":{"name":{"type":"string","minLength":2}}}`)
	raw, err := main.BuildEdgeRuleAction("validate", main.EdgeRuleActionInputs{
		ValidateSchema:              schema,
		ValidateContentTypes:        []string{"application/json"},
		ValidateMaxBodyBytes:        2048,
		ValidateApplyWhileStreaming: true,
		ValidateRejectUnknownFields: true,
	})
	if err != nil {
		t.Fatalf("build validate action: %v", err)
	}
	var action api.EdgeRuleValidateAction
	if err := json.Unmarshal(raw, &action); err != nil {
		t.Fatalf("decode action: %v", err)
	}
	if !bytes.Equal(action.Schema, schema) || action.MaxBodyBytes != 2048 || !action.ApplyWhileStreaming || !action.RejectOnUnknownFields {
		t.Errorf("decoded action = %+v", action)
	}
	if len(action.ContentTypes) != 1 || action.ContentTypes[0] != "application/json" {
		t.Errorf("content types = %v, want application/json", action.ContentTypes)
	}
	if action.ValidateMode != "" {
		t.Errorf("action.validate_mode = %q, want omitted (mode is top-level)", action.ValidateMode)
	}
}

// Every kind the CLI advertises must either build an action or fail
// with a reason that is not "unknown kind" — otherwise the vocab and
// the builder have drifted apart again.
func TestBuildEdgeRuleAction_EveryVocabKindIsHandled(t *testing.T) {
	for _, kind := range *main.EdgeRuleKindVocab {
		if _, err := main.BuildEdgeRuleAction(kind, main.EdgeRuleActionInputs{}); err != nil {
			if strings.Contains(err.Error(), "unknown kind") {
				t.Errorf("kind %q is in edgeRuleKindVocab but has no case in buildEdgeRuleAction", kind)
			}
		}
	}
}

// Hunt #9: an edge rule created without --match-path stores "/", an exact
// glob that covers only the root. A maintenance rule made that way returned
// 503 on / and 200 on every other path, so gates must say so on create.
func TestWarnRootOnlyProtectiveRule(t *testing.T) {
	cases := []struct {
		kind      string
		pathGiven bool
		warn      bool
	}{
		{kind: "ip", warn: true},
		{kind: "jwt", warn: true},
		{kind: "maintenance", warn: true},
		{kind: "ip", pathGiven: true},
		{kind: "waf"},
		{kind: "challenge"},
		{kind: "redirect"},
		{kind: "cors"},
	}
	for _, tc := range cases {
		var stderr bytes.Buffer
		old := (*main.OsStderr)
		(*main.OsStderr) = &stderr
		main.WarnRootOnlyProtectiveRule(tc.kind, tc.pathGiven)
		(*main.OsStderr) = old
		got := strings.Contains(stderr.String(), "covers only the root path")
		if got != tc.warn {
			t.Errorf("kind=%s pathGiven=%v: warned=%v, want %v (stderr %q)", tc.kind, tc.pathGiven, got, tc.warn, stderr.String())
		}
	}
}

// A waf or challenge rule created without --match-path covers every path; a
// WAF made with the obvious command inspected only / and left the rest open.
func TestDefaultEdgeRuleMatchPath(t *testing.T) {
	cases := []struct {
		kind, given string
		pathGiven   bool
		want        string
	}{
		{kind: "waf", given: "/", want: "/**"},
		{kind: "challenge", given: "/", want: "/**"},
		{kind: "waf", given: "/", pathGiven: true, want: "/"},
		{kind: "waf", given: "/api/**", pathGiven: true, want: "/api/**"},
		{kind: "ip", given: "/", want: "/"},
		{kind: "validate", given: "/", want: "/"},
		{kind: "redirect", given: "/", want: "/"},
	}
	for _, tc := range cases {
		if got := main.DefaultEdgeRuleMatchPath(tc.kind, tc.given, tc.pathGiven); got != tc.want {
			t.Errorf("kind=%s given=%q pathGiven=%v: got %q, want %q", tc.kind, tc.given, tc.pathGiven, got, tc.want)
		}
	}
}

// adr: 091 — amendment 2026-11-02: an app is always served at its platform
// hostname too, so a gate naming one exact host leaves the app's other hosts
// open and says so on create.
func TestWarnSingleHostProtectiveRule(t *testing.T) {
	cases := []struct {
		kind, host string
		warn       bool
	}{
		{kind: "waf", host: "shop.example.com", warn: true},
		{kind: "challenge", host: "shop.example.com", warn: true},
		{kind: "ip", host: "shop.gregale.dev", warn: true},
		{kind: "waf", host: "@app"},
		{kind: "ip", host: "*"},
		{kind: "geo", host: "*.example.com"},
		{kind: "redirect", host: "shop.example.com"},
	}
	for _, tc := range cases {
		var stderr bytes.Buffer
		old := (*main.OsStderr)
		(*main.OsStderr) = &stderr
		main.WarnSingleHostProtectiveRule(tc.kind, tc.host, "shop", "shop.gregale.dev")
		(*main.OsStderr) = old
		got := strings.Contains(stderr.String(), "--match-host @app")
		if got != tc.warn {
			t.Errorf("kind=%s host=%s: warned=%v, want %v (stderr %q)", tc.kind, tc.host, got, tc.warn, stderr.String())
		}
		// Hunt 33 H33-19: a rule on the platform hostname must not say the
		// app is "also" served there.
		if tc.host == "shop.gregale.dev" && (strings.Contains(stderr.String(), "its own platform hostname") || !strings.Contains(stderr.String(), "custom domains")) {
			t.Errorf("platform-host warning: %q", stderr.String())
		}
	}
}

// adr: 091 — amendment 2026-11-02, later: a gate scoped by a header, cookie
// or query parameter is skipped by a client that sends something else.
func TestWarnClientScopedProtectiveRule(t *testing.T) {
	cases := []struct {
		name      string
		kind      string
		headers   map[string]string
		condition *api.EdgeRuleMatchExpr
		want      string
	}{
		{name: "match header", kind: "jwt", headers: map[string]string{"X-Client": "web"}, want: "scoped by header X-Client"},
		{name: "nested condition", kind: "ip", condition: &api.EdgeRuleMatchExpr{All: []api.EdgeRuleMatchExpr{
			{Field: "country", Op: "eq", Value: "US"},
			{Not: &api.EdgeRuleMatchExpr{Field: "cookie:session", Op: "exists"}},
			{Any: []api.EdgeRuleMatchExpr{{Field: "query:debug", Op: "eq", Value: "1"}}},
		}}, want: "scoped by cookie session, query debug"},
		{name: "server-derived fields", kind: "waf", condition: &api.EdgeRuleMatchExpr{Field: "client_ip", Op: "cidr", Value: "203.0.113.0/24"}},
		{name: "not a gate", kind: "headers", headers: map[string]string{"X-Client": "web"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			old := (*main.OsStderr)
			(*main.OsStderr) = &stderr
			main.WarnClientScopedProtectiveRule(tc.kind, tc.headers, tc.condition)
			(*main.OsStderr) = old
			if tc.want == "" {
				if stderr.Len() != 0 {
					t.Fatalf("unexpected warning %q", stderr.String())
				}
				return
			}
			if !strings.Contains(stderr.String(), tc.want) || !strings.Contains(stderr.String(), "which the client chooses") {
				t.Fatalf("warning %q, want it to contain %q", stderr.String(), tc.want)
			}
		})
	}
}
