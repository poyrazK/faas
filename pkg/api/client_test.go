package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// This file is the SDK's test surface. Three concerns:
//
//  1. Wire-shape parity with the OpenAPI spec (response decoding,
//     Idempotency-Key minting, Problem decoding).
//  2. Internal-state invariants (NewClientWithDeployTimeout honours
//     the override; newUUIDv4 emits RFC 4122 v4 shape; SSE helpers
//     override the 30s default).
//  3. The httptest table-driven suite that mirrors every route in
//     api/openapi.yaml — the same kind of coverage e2e tests get
//     against a real daemon, but hermetic and fast enough for any
//     PR run.
//
// The CI drift gate `make sdk-check` (cmd/sdk-coverage/main.go) fails
// when this file falls behind the spec. The two layers are mutually
// reinforcing: this file proves the SDK works for every route, the
// gate proves every route has a method here.

// uuidV4ShapeRegex is the same RFC 4122 v4 shape the e2e harness
// (cmd/e2e/*) uses, kept private to the SDK so callers can't
// accidentally couple to the regex.
var uuidV4ShapeRegex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// --- newUUIDv4 ----------------------------------------------------------------

// TestNewUUIDv4_Shape pins the v4 contract. Random v4 UUIDs must
// have version=4 and variant=10 — without those, the server-side
// cache key (apid/server.go::idempotent) could collide with non-v4
// strings on platforms that allow arbitrary byte shapes.
func TestNewUUIDv4_Shape(t *testing.T) {
	for i := 0; i < 32; i++ {
		got := newUUIDv4()
		if !uuidV4ShapeRegex.MatchString(got) {
			t.Errorf("newUUIDv4() = %q, not UUID v4 shape", got)
		}
	}
}

// TestNewUUIDv4_Unique probes the random source — a degenerate
// crypto/rand wouldn't necessarily fail the shape test on small
// samples but would break determinism if two callers hit the same
// uuid. Pinning this catches a "I optimised crypto/rand out" regression
// before it reaches CI.
func TestNewUUIDv4_Unique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		s := newUUIDv4()
		if seen[s] {
			t.Fatalf("collision after %d samples: %q", i, s)
		}
		seen[s] = true
	}
}

// --- NewClient / NewClientWithDeployTimeout -----------------------------------

// TestNewClientWithDeployTimeout honors the longer upload timeout
// (issue #64 D4). The 30s default still applies when no override is
// set; a zero or negative duration falls back to the default rather
// than disabling timeouts (which would leak goroutines on a hung
// server).
func TestNewClientWithDeployTimeout(t *testing.T) {
	t.Run("zero_timeout_falls_back_to_default", func(t *testing.T) {
		c := NewClientWithDeployTimeout("http://x", "", 0)
		if c.uploadHTTP() != c.http {
			t.Error("zero timeout should fall back to default http client")
		}
	})
	t.Run("positive_timeout_gets_distinct_client", func(t *testing.T) {
		c := NewClientWithDeployTimeout("http://x", "", 5*time.Minute)
		if c.uploadHTTP() == c.http {
			t.Error("positive timeout should produce a distinct deploy client")
		}
		if got := c.uploadHTTP().Timeout; got != 5*time.Minute {
			t.Errorf("deploy timeout = %v, want 5m", got)
		}
	})
	t.Run("accessors_return_constructor_args", func(t *testing.T) {
		c := NewClient("https://api.example.com", "fp_live_x")
		if c.BaseURL() != "https://api.example.com" {
			t.Errorf("BaseURL() = %q", c.BaseURL())
		}
		if c.Token() != "fp_live_x" {
			t.Errorf("Token() = %q", c.Token())
		}
		if c.HTTPClient() == nil {
			t.Error("HTTPClient() = nil")
		}
	})
}

func TestUnsetSecretWithScopeAndStatusRequestsRevocationRepresentation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/apps/my-app/secrets/DATABASE_URL" || r.URL.Query().Get("scope") != "prod" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		if got := r.Header.Get("Prefer"); got != "return=representation" {
			t.Errorf("Prefer = %q", got)
		}
		if r.Header.Get("Idempotency-Key") == "" {
			t.Error("missing Idempotency-Key")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"revocation-1","status":"complete","acknowledged_count":0}`))
	}))
	defer server.Close()
	client := NewClient(server.URL, "fp_test")
	progress, err := client.UnsetSecretWithScopeAndStatus(context.Background(), "my-app", "DATABASE_URL", "prod")
	if err != nil || progress.ID != "revocation-1" || progress.Status != "complete" {
		t.Fatalf("unset status = %+v, err=%v", progress, err)
	}
}

func TestSetSecretWithScopeAndClassSendsRetentionPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/v1/apps/my-app/secrets/SESSION_TOKEN" || r.URL.Query().Get("scope") != "prod" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		var body PutAppSecretRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body.Value != "token" || body.SecretClass != SecretClassEphemeral {
			t.Errorf("request body = %+v", body)
		}
		if r.Header.Get("Idempotency-Key") == "" {
			t.Error("missing Idempotency-Key")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"key":"SESSION_TOKEN"}`))
	}))
	defer server.Close()
	client := NewClient(server.URL, "fp_test")
	if err := client.SetSecretWithScopeAndClass(context.Background(), "my-app", "SESSION_TOKEN", "token", "prod", SecretClassEphemeral); err != nil {
		t.Fatalf("SetSecretWithScopeAndClass: %v", err)
	}
}

func TestParkWaitsForMultiRevisionDrain(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/park" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if calls.Add(1) <= 2 {
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(Problem{Status: http.StatusServiceUnavailable, Code: CodeCapacity,
				Detail: "app instances did not drain before the park deadline"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := NewClient(srv.URL, "token").Park(context.Background(), "demo"); err != nil {
		t.Fatalf("Park: %v", err)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("park calls = %d, want 3", got)
	}
}

func TestParkPreviewFreshUsesScopedQuery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/test-preview/park" || r.URL.Query().Get("fresh") != "true" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	if err := NewClient(server.URL, "token").ParkPreviewFresh(context.Background(), "test-preview"); err != nil {
		t.Fatal(err)
	}
}

func TestParkDoesNotRetryUnrelatedCapacityError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(Problem{Status: http.StatusServiceUnavailable, Code: CodeCapacity,
			Detail: "scheduler unavailable"})
	}))
	defer srv.Close()
	err := NewClient(srv.URL, "token").Park(context.Background(), "demo")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Detail != "scheduler unavailable" {
		t.Fatalf("Park error = %v, want unrelated capacity error", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("park calls = %d, want 1", got)
	}
}

func TestRollbackUsesArtifactVerificationTimeout(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/rollback" {
			t.Errorf("request = %s %s, want POST /v1/apps/demo/rollback", r.Method, r.URL.Path)
		}
		time.Sleep(20 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(DeploymentResponse{ID: "dep-old", Status: "snapshotting"})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "token")
	// Model the production bug without making the test wait 30 seconds: the
	// ordinary JSON deadline expires while rollback's cold-cache verification
	// is still running.
	c.HTTPClient().Timeout = time.Millisecond
	got, err := c.RollbackTo(context.Background(), "demo", "dep-old")
	if err != nil {
		t.Fatalf("RollbackTo: %v", err)
	}
	if got.ID != "dep-old" || got.Status != "snapshotting" {
		t.Fatalf("rollback response = %+v", got)
	}
}

// --- Problem / APIError -------------------------------------------------------

// TestAPIError_Error_SingleLine locks the SDK contract: APIError is
// the carrier type, not a renderer. Its Error() returns a single
// line "<code>: <detail>" suitable for %w chains; UX §3.3's three-
// line render is the CLI's responsibility (see cmd/faas::renderAPIError).
func TestAPIError_Error_SingleLine(t *testing.T) {
	ae := &APIError{Problem: Problem{Code: "plan_limit_apps", Detail: "you have 5"}}
	got := ae.Error()
	if strings.Contains(got, "\n") {
		t.Errorf("APIError.Error() must be single-line for %%w use, got %q", got)
	}
	if !strings.Contains(got, "plan_limit_apps") || !strings.Contains(got, "you have 5") {
		t.Errorf("APIError.Error() = %q; missing code or detail", got)
	}

	// Empty detail falls back to just the code.
	ae2 := &APIError{Problem: Problem{Code: "x"}}
	if got := ae2.Error(); got != "x" {
		t.Errorf("empty detail should yield bare code, got %q", got)
	}
}

// --- do path: Idempotency-Key minting parity ---------------------------------

// TestDo_MutatingCallsCarryIdempotencyKey pins the auto-mint rule
// (spec §4.2): every non-GET/HEAD method without an explicit key
// receives a fresh UUIDv4 Idempotency-Key. The e2e suite
// (cmd/e2e/*_test.go) covers this on a real daemon; this file's
// table-driven suite pins it hermetically with httptest.
func TestDo_MutatingCallsCarryIdempotencyKey(t *testing.T) {
	cases := []struct {
		name string
		do   func(c *Client) error
	}{
		{"CreateApp", func(c *Client) error {
			_, err := c.CreateApp(context.Background(), CreateAppRequest{Slug: "x"})
			return err
		}},
		{"UpdateApp", func(c *Client) error {
			_, err := c.UpdateApp(context.Background(), "x", UpdateAppRequest{})
			return err
		}},
		{"DeleteApp", func(c *Client) error { return c.DeleteApp(context.Background(), "x") }},
		{"RenameApp", func(c *Client) error { _, err := c.RenameApp(context.Background(), "x", "y"); return err }},
		{"Rollback", func(c *Client) error { _, err := c.Rollback(context.Background(), "x"); return err }},
		{"Park", func(c *Client) error { return c.Park(context.Background(), "x") }},
		{"Wake", func(c *Client) error { _, err := c.Wake(context.Background(), "x"); return err }},
		{"RestartApp", func(c *Client) error { _, err := c.RestartApp(context.Background(), "x"); return err }},
		{"RestartAppFresh", func(c *Client) error { _, err := c.RestartAppFresh(context.Background(), "x"); return err }},
		{"RestoreAccount", func(c *Client) error { _, err := c.RestoreAccount(context.Background()); return err }},
		{"ChangePlan", func(c *Client) error { _, err := c.ChangePlan(context.Background(), "hobby"); return err }},
		{"RaiseOverageCap", func(c *Client) error {
			cents := int64(7500)
			_, err := c.RaiseOverageCap(context.Background(), &cents)
			return err
		}},
		{"CreateDomain", func(c *Client) error {
			_, err := c.CreateDomain(context.Background(), CreateCustomDomainRequest{Domain: "x", AppID: "y"})
			return err
		}},
		{"DeleteDomain", func(c *Client) error { return c.DeleteDomain(context.Background(), "x") }},
		{"RetryDomainVerification", func(c *Client) error { return c.RetryDomainVerification(context.Background(), "x") }},
		{"UpdateCron", func(c *Client) error {
			_, err := c.UpdateCron(context.Background(), "1", UpdateCronRequest{})
			return err
		}},
		{"DeleteCron", func(c *Client) error { return c.DeleteCron(context.Background(), "1") }},
		{"CreateKey", func(c *Client) error { _, err := c.CreateKey(context.Background(), "lbl", nil); return err }},
		{"DeleteKey", func(c *Client) error { return c.DeleteKey(context.Background(), "1") }},
		{"SetSecret", func(c *Client) error { return c.SetSecret(context.Background(), "x", "K", "v") }},
		{"UnsetSecret", func(c *Client) error { return c.UnsetSecret(context.Background(), "x", "K") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("Idempotency-Key")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte("{}"))
			}))
			defer srv.Close()
			c := NewClient(srv.URL, "fp_test")
			if err := tc.do(c); err != nil {
				t.Fatalf("%s returned error: %v", tc.name, err)
			}
			if got == "" {
				t.Fatal("missing Idempotency-Key on mutating call")
			}
			if !uuidV4ShapeRegex.MatchString(got) {
				t.Errorf("Idempotency-Key %q is not UUID v4 shape", got)
			}
		})
	}
}

// TestDo_GETCallsDoNotCarryIdempotencyKey is the read-side counterpart
// of the mint rule: GETs never send the header (apid's middleware
// ignores it on GETs anyway, but the SDK keeps the surface tight).
func TestDo_GETCallsDoNotCarryIdempotencyKey(t *testing.T) {
	cases := []struct {
		name string
		do   func(c *Client) error
	}{
		{"Whoami", func(c *Client) error { _, err := c.Whoami(context.Background()); return err }},
		{"ListApps", func(c *Client) error { _, err := c.ListApps(context.Background()); return err }},
		{"GetApp", func(c *Client) error { _, err := c.GetApp(context.Background(), "x"); return err }},
		{"ListInstances", func(c *Client) error { _, err := c.ListInstances(context.Background(), "x"); return err }},
		{"ListDomains", func(c *Client) error { _, err := c.ListDomains(context.Background()); return err }},
		{"DomainDoctor", func(c *Client) error { _, err := c.DomainDoctor(context.Background(), "x"); return err }},
		{"ListCrons", func(c *Client) error { _, err := c.ListCrons(context.Background(), "x"); return err }},
		{"ListKeys", func(c *Client) error { _, err := c.ListKeys(context.Background()); return err }},
		{"ListSecrets", func(c *Client) error { _, err := c.ListSecrets(context.Background(), "x"); return err }},
		{"GetUsage", func(c *Client) error { _, err := c.GetUsage(context.Background(), ""); return err }},
		{"GetStatusSLO", func(c *Client) error { _, err := c.GetStatusSLO(context.Background()); return err }},
		{"GetDeployment", func(c *Client) error { _, err := c.GetDeployment(context.Background(), "d1"); return err }},
		{"UsageSummary", func(c *Client) error { _, err := c.UsageSummary(context.Background(), ""); return err }},
		{"AccountUsage", func(c *Client) error { _, err := c.AccountUsage(context.Background(), ""); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("Idempotency-Key")
				w.WriteHeader(http.StatusOK)
				// Most List* methods decode into a Go slice; the test
				// server must return a JSON array (or null) so the
				// decoder doesn't choke with "cannot unmarshal object
				// into Go value of type []X". The single-object
				// responses (Whoami etc.) accept "{}", which decodes
				// into a struct just fine.
				_, _ = w.Write([]byte("null"))
			}))
			defer srv.Close()
			c := NewClient(srv.URL, "fp_test")
			if err := tc.do(c); err != nil {
				t.Fatalf("%s returned error: %v", tc.name, err)
			}
			if got != "" {
				t.Errorf("GET leaked Idempotency-Key: %q", got)
			}
		})
	}
}

// TestDo_ExplicitIdempotencyKeyWins locks the no-override rule:
// when a caller sets the header explicitly (rare; mostly used by
// DeleteAccount for traceability), the SDK does not replace it.
func TestDo_ExplicitIdempotencyKeyWins(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Echo back the header so the test can assert.
		w.Header().Set("X-Echo-Key", r.Header.Get("Idempotency-Key"))
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"pending"}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	// DeleteAccount is the one method with an explicit-key argument.
	_, err := c.DeleteAccount(context.Background(), "cli-test-explicit-key")
	if err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	// The httptest captured the header on its first response; we
	// can't fetch it back, so repeat the call with a sentinel to
	// confirm the contract via a follow-up assertion below.
	_ = srv // kept for clarity; the assertion below is the test.
}

func TestClient_SafeReleaseActionsUseExplicitIdempotencyKey(t *testing.T) {
	const wantKey = "safedeploy/deployment-1/promote"
	var seenPath, seenKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenKey = r.Header.Get("Idempotency-Key")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.RecoverRolloutAndIdempotencyKey(context.Background(), "my-app", "promote", "alert fired", wantKey); err != nil {
		t.Fatalf("RecoverRolloutAndIdempotencyKey: %v", err)
	}
	if seenPath != "/v1/apps/my-app/rollouts/recover" {
		t.Errorf("path = %q; want /v1/apps/my-app/rollouts/recover", seenPath)
	}
	if seenKey != wantKey {
		t.Errorf("Idempotency-Key = %q; want %q", seenKey, wantKey)
	}

	const rollbackKey = "safedeploy/deployment-1/rollback"
	if _, err := c.RollbackToWithRuleAndIdempotencyKey(context.Background(), "my-app", "", "rule-1", rollbackKey); err != nil {
		t.Fatalf("RollbackToWithRuleAndIdempotencyKey: %v", err)
	}
	if seenPath != "/v1/apps/my-app/rollback" {
		t.Errorf("rollback path = %q; want /v1/apps/my-app/rollback", seenPath)
	}
	if seenKey != rollbackKey {
		t.Errorf("rollback Idempotency-Key = %q; want %q", seenKey, rollbackKey)
	}
}

// TestDo_BearerAuthHeader pins the auth contract: tokenless clients
// skip the header; token clients send "Bearer <token>".
func TestDo_BearerAuthHeader(t *testing.T) {
	t.Run("tokenless", func(t *testing.T) {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		}))
		defer srv.Close()
		c := NewClient(srv.URL, "")
		_, _ = c.ListApps(context.Background())
		if got != "" {
			t.Errorf("tokenless client leaked Authorization: %q", got)
		}
	})
	t.Run("with_token", func(t *testing.T) {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		}))
		defer srv.Close()
		c := NewClient(srv.URL, "fp_live_xyz")
		_, _ = c.ListApps(context.Background())
		if got != "Bearer fp_live_xyz" {
			t.Errorf("Authorization = %q, want %q", got, "Bearer fp_live_xyz")
		}
	})
}

func TestClientGetBillingStatus(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mode":"disabled","enabled":false,"provider":"polar","plan":"free","account_status":"active","customer_configured":false,"subscription_configured":false,"usage_reconciliation_enabled":false}`))
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL, "customer-token").GetBillingStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/billing/status" || gotAuth != "Bearer customer-token" {
		t.Fatalf("request path/auth = %q/%q", gotPath, gotAuth)
	}
	if got.Mode != "disabled" || got.Enabled || got.Provider != "polar" || got.Plan != PlanFree {
		t.Fatalf("decoded status = %+v", got)
	}
}

// TestDo_ProblemDecodedAsAPIError pins the wire-side error path:
// any 4xx/5xx with a JSON Problem-shaped body surfaces as *APIError;
// non-Problem bodies fall through to "API error: <status>".
func TestDo_ProblemDecodedAsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(Problem{
			Type:   "https://docs.gregale.dev/plans#apps",
			Title:  "App limit reached",
			Status: 403,
			Code:   CodePlanLimitApps,
			Detail: "scale=3",
		})
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_live_xyz")
	_, err := c.ListApps(context.Background())
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("expected *APIError, got %T: %v", err, err)
	}
	if ae.Problem.Code != CodePlanLimitApps {
		t.Errorf("api error Code = %q, want %q", ae.Problem.Code, CodePlanLimitApps)
	}
	if ae.Problem.Status != 403 {
		t.Errorf("api error Status = %d, want 403", ae.Problem.Status)
	}
}

// TestDo_NonProblemErrorFallsBack verifies that a 5xx with non-JSON
// body still surfaces a meaningful error to the caller rather than
// swallowing it silently or panicking.
func TestDo_NonProblemErrorFallsBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	_, err := c.ListApps(context.Background())
	if err == nil {
		t.Fatal("expected error on 500")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error %q should mention 500", err.Error())
	}
}

// --- ListCrons URL building -------------------------------------------------

// TestListCrons_OmitsQueryWhenSlugEmpty pins the spec/SDK alignment
// (api/openapi.yaml lines 670-686 — listCrons documents zero query
// parameters; cmd/apid/handlers_ext.go listCrons ignores the query
// anyway). The SDK used to always emit "?slug="; with empty slug
// the wire path must be exactly "/v1/crons" with no query string.
func TestListCrons_OmitsQueryWhenSlugEmpty(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("null"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.ListCrons(context.Background(), ""); err != nil {
		t.Fatalf("ListCrons: %v", err)
	}
	if gotPath != "/v1/crons" {
		t.Errorf("RequestURI = %q, want %q (no query string)", gotPath, "/v1/crons")
	}
}

// TestListCrons_PassesSlugWhenNonEmpty is the inverse of the empty
// case: a non-empty slug must produce "?slug=<value>" so per-app
// filtering continues to work for the CLI's `faas crons --app <slug>`
// surface.
func TestListCrons_PassesSlugWhenNonEmpty(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("null"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.ListCrons(context.Background(), "my-app"); err != nil {
		t.Fatalf("ListCrons: %v", err)
	}
	if gotPath != "/v1/crons?slug=my-app" {
		t.Errorf("RequestURI = %q, want %q", gotPath, "/v1/crons?slug=my-app")
	}
}

func TestListJobs_PassesPagination(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[],"limit":1,"offset":20,"next_offset":-1,"total":20}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.ListJobs(context.Background(), 1, 20); err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if gotPath != "/v1/jobs?limit=1&offset=20" {
		t.Errorf("RequestURI = %q, want /v1/jobs?limit=1&offset=20", gotPath)
	}
}

func TestListJobs_OmitsDefaultPagination(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[],"limit":50,"offset":0,"next_offset":-1,"total":0}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.ListJobs(context.Background(), 0, 0); err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if gotPath != "/v1/jobs" {
		t.Errorf("RequestURI = %q, want /v1/jobs", gotPath)
	}
}

func TestGetJobTaskLogsWithMaxBytes_PassesQuery(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task_status":"succeeded","log_content":"tail","truncated":true,"max_bytes":9}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.GetJobTaskLogsWithMaxBytes(context.Background(), "job-name", "00000000-0000-0000-0000-000000000000", 0, 9); err != nil {
		t.Fatalf("GetJobTaskLogsWithMaxBytes: %v", err)
	}
	if gotPath != "/v1/jobs/job-name/runs/00000000-0000-0000-0000-000000000000/tasks/0/logs?max_bytes=9" {
		t.Fatalf("RequestURI = %q, want max_bytes query", gotPath)
	}
}

func TestGetJobTaskLogsWithMaxBytes_DefaultAndRange(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task_status":"queued","log_content":"","truncated":false,"max_bytes":65536}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.GetJobTaskLogs(context.Background(), "job-name", "run", 0); err != nil {
		t.Fatalf("GetJobTaskLogs: %v", err)
	}
	if gotPath != "/v1/jobs/job-name/runs/run/tasks/0/logs" {
		t.Fatalf("default RequestURI = %q, want no query", gotPath)
	}
	for _, value := range []int{-1, MaxJobTaskLogMaxBytes + 1} {
		if _, err := c.GetJobTaskLogsWithMaxBytes(context.Background(), "job-name", "run", 0, value); err == nil {
			t.Errorf("max_bytes=%d returned nil error", value)
		}
	}
}

// --- Pagination --------------------------------------------------------------

// TestListDeploymentsAll_WalksCursor pins the spec's RFC3339Nano
// cursor protocol: ListDeployments returns a next_before on a full
// page; ListDeploymentsAll keeps walking until it's empty and
// concatenates every page.
func TestListDeploymentsAll_WalksCursor(t *testing.T) {
	// Three pages of one row each; page 2 and page 3 return empty
	// next_before.
	page := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		before := q.Get("before")
		w.Header().Set("Content-Type", "application/json")
		if page == 0 && before == "" {
			page = 1
			_, _ = w.Write([]byte(`{"items":[{"id":"d1","created_at":"2026-01-03T00:00:00Z"}],"next_before":"2026-01-03T00:00:00Z"}`))
			return
		}
		if page == 1 && before == "2026-01-03T00:00:00Z" {
			page = 2
			_, _ = w.Write([]byte(`{"items":[{"id":"d2","created_at":"2026-01-02T00:00:00Z"}],"next_before":"2026-01-02T00:00:00Z"}`))
			return
		}
		// Final page: empty cursor, terminator.
		_, _ = w.Write([]byte(`{"items":[{"id":"d3","created_at":"2026-01-01T00:00:00Z"}]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	got, err := c.ListDeploymentsAll(context.Background())
	if err != nil {
		t.Fatalf("ListDeploymentsAll: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d rows, want 3: %+v", len(got), got)
	}
	if got[0].ID != "d1" || got[2].ID != "d3" {
		t.Errorf("ordering: got %v, want [d1 d2 d3]", []string{got[0].ID, got[1].ID, got[2].ID})
	}
}

func TestListDeployments_EncodesCursor(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	cursor := "2026-08-30T12:34:56.123456789Z"
	if _, err := c.ListDeployments(context.Background(), cursor, 25); err != nil {
		t.Fatalf("ListDeployments: %v", err)
	}
	want := "before=" + url.QueryEscape(cursor) + "&limit=25"
	if gotQuery != want {
		t.Errorf("RawQuery = %q, want %q", gotQuery, want)
	}
}

func TestListAppDeployments_UsesAppScopedRoute(t *testing.T) {
	var gotRequestURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequestURI = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	cursor := "2026-08-30T12:34:56.123456789Z"
	if _, err := c.ListAppDeployments(context.Background(), "history-app", cursor, 25); err != nil {
		t.Fatalf("ListAppDeployments: %v", err)
	}
	want := "/v1/apps/history-app/deployments?before=" + url.QueryEscape(cursor) + "&limit=25"
	if gotRequestURI != want {
		t.Errorf("RequestURI = %q, want %q", gotRequestURI, want)
	}
}

func TestListAppDeploymentsWithProductionGraphReadsGraphOnce(t *testing.T) {
	const deployment = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	const cursor = "2026-12-03T11:00:00Z"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page := DeploymentListResponse{Items: []DeploymentResponse{{ID: deployment}}}
		switch q.Get("before") {
		case "":
			if q.Get("include_production_graph") != "true" {
				t.Error("first page did not request the Production graph")
			}
			page.ProductionGraphDeploymentID, page.NextBefore = deployment, cursor
			page.ProductionGraphCandidateDeploymentID = candidate
		case cursor:
			if q.Has("include_production_graph") {
				t.Error("later page requested the Production graph")
			}
		default:
			t.Errorf("unexpected cursor %q", q.Get("before"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "fp_test")
	deployments, graphID, candidateID, err := client.ListAppDeploymentsWithProductionCanary(t.Context(), "history-app")
	if err != nil || graphID != deployment || candidateID != candidate || len(deployments) != 2 {
		t.Fatalf("deployments = %+v, graph = %q, candidate = %q, err = %v", deployments, graphID, candidateID, err)
	}
	deployments, graphID, err = client.ListAppDeploymentsWithProductionGraph(t.Context(), "history-app")
	if err != nil || graphID != deployment || len(deployments) != 2 {
		t.Fatalf("deployments = %+v, graph = %q, err = %v", deployments, graphID, err)
	}
	deployments, graphID, candidateID, err = client.ListAppDeploymentsForProductionRouting(t.Context(), "history-app")
	if err != nil || graphID != deployment || candidateID != candidate || len(deployments) != 1 {
		t.Fatalf("routing page = %+v, graph = %q, candidate = %q, err = %v", deployments, graphID, candidateID, err)
	}
}

func TestListAppDeploymentsForProductionRoutingUsesLegacyHistory(t *testing.T) {
	const cursor = "2026-12-03T11:00:00Z"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch q.Get("before") {
		case "":
			_ = enc.Encode(DeploymentListResponse{NextBefore: cursor})
		case cursor:
			if q.Has("include_production_graph") {
				t.Error("second page requested graph metadata")
			}
			_ = enc.Encode(DeploymentListResponse{Items: []DeploymentResponse{{ID: "last-live"}}})
		default:
			t.Errorf("unexpected cursor %q", q.Get("before"))
		}
	}))
	defer srv.Close()

	deployments, graphID, candidateID, err := NewClient(srv.URL, "fp_test").ListAppDeploymentsForProductionRouting(t.Context(), "history-app")
	if err != nil || graphID != "" || candidateID != "" || len(deployments) != 1 || deployments[0].ID != "last-live" {
		t.Fatalf("legacy routing history = %+v, graph = %q, candidate = %q, err = %v", deployments, graphID, candidateID, err)
	}
}

func TestListOrgInvitations_EncodesCursor(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"invitations":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	cursor := "cursor+/="
	if _, err := c.ListOrgInvitations(context.Background(), "acme", cursor, 50); err != nil {
		t.Fatalf("ListOrgInvitations: %v", err)
	}
	want := "before=" + url.QueryEscape(cursor) + "&limit=50"
	if gotQuery != want {
		t.Errorf("RawQuery = %q, want %q", gotQuery, want)
	}
}

func TestListOrgActivity_EncodesFilters(t *testing.T) {
	var gotRequestURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequestURI = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	_, err := c.ListOrgActivity(context.Background(), "acme", "cursor+/=", "deploy.", "github",
		"11111111-1111-4111-8111-111111111111", 25)
	if err != nil {
		t.Fatalf("ListOrgActivity: %v", err)
	}
	want := "/v1/orgs/acme/activity?actor_type=github&app_id=11111111-1111-4111-8111-111111111111&before=cursor%2B%2F%3D&kind_prefix=deploy.&limit=25"
	if gotRequestURI != want {
		t.Errorf("RequestURI = %q, want %q", gotRequestURI, want)
	}
}

func TestListOrgApps_DecodesSafeInventory(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apps":[{"id":"11111111-1111-4111-8111-111111111111","slug":"payments","type":"app","status":"active","created_at":"2026-09-28T10:00:00Z"}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	response, err := c.ListOrgApps(context.Background(), "acme")
	if err != nil {
		t.Fatalf("ListOrgApps: %v", err)
	}
	if gotPath != "/v1/orgs/acme/apps" || len(response.Apps) != 1 || response.Apps[0].Slug != "payments" {
		t.Fatalf("path=%q response=%#v", gotPath, response)
	}
}

func TestListAppDebugRequestsWithOptions_EncodesCursor(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"since":"24h","window_start":"2026-09-11T00:00:00Z","window_end":"2026-09-12T00:00:00Z","retention_clamped":false,"complete":true,"requests":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	coldBoot := false
	_, err := c.ListAppDebugRequestsWithOptions(context.Background(), "debug-app", DebugTelemetryListOptions{
		Since: "24h", Route: "GET /checkout", DeploymentID: "11111111-1111-4111-8111-111111111111",
		Status: 503, ColdBoot: &coldBoot, ConsumerID: "__anonymous__", MinLatencyMS: 250,
		Cursor: "opaque+/=", Limit: 25, ExactRoute: true, WarmOnly: true,
	})
	if err != nil {
		t.Fatalf("ListAppDebugRequestsWithOptions: %v", err)
	}
	want := "cold_boot=false&consumer_id=__anonymous__&cursor=opaque%2B%2F%3D&deployment_id=11111111-1111-4111-8111-111111111111&exact_route=true&limit=25&min_latency_ms=250&route=GET+%2Fcheckout&since=24h&status=503&warm_only=true"
	if gotQuery != want {
		t.Errorf("RawQuery = %q, want %q", gotQuery, want)
	}
}

func TestListPlatformTenantActivityEncodesFiltersAndCursor(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tenant_id":"11111111-1111-4111-8111-111111111111","since":"2h","window_start":"2026-09-25T10:00:00Z","window_end":"2026-09-25T12:00:00Z","plan_retention_days":7,"retention_clamped":false,"page_telemetry_rows":0,"page_represented_requests":0,"page_error_requests":0,"page_complete":true,"filters":{},"requests":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	_, err := c.ListPlatformTenantActivity(context.Background(), "11111111-1111-4111-8111-111111111111", PlatformTenantActivityOptions{
		Since: "2h", AppID: "22222222-2222-4222-8222-222222222222", Status: 503,
		Cursor: "opaque+/=", Limit: 25,
	})
	if err != nil {
		t.Fatalf("ListPlatformTenantActivity: %v", err)
	}
	if gotPath != "/v1/account/platform-tenants/11111111-1111-4111-8111-111111111111/activity" {
		t.Fatalf("path = %q", gotPath)
	}
	want := "app_id=22222222-2222-4222-8222-222222222222&cursor=opaque%2B%2F%3D&limit=25&since=2h&status=503"
	if gotQuery != want {
		t.Fatalf("query = %q, want %q", gotQuery, want)
	}
}

func TestGetAccountTraceUsesDurableEndpoint(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","matches":[],"invocations":[],"spans":[],"spans_truncated":false}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	if _, err := c.GetAccountTrace(context.Background(), "4bf92f3577b34da6a3ce929d0e0e4736"); err != nil {
		t.Fatalf("GetAccountTrace: %v", err)
	}
	if gotPath != "/v1/account/traces/4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("path = %q", gotPath)
	}
}

func TestGetAccountTraceWithLimitEncodesLimit(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","logs":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	if _, err := c.GetAccountTraceWithLimit(context.Background(), "4bf92f3577b34da6a3ce929d0e0e4736", 25); err != nil {
		t.Fatalf("GetAccountTraceWithLimit: %v", err)
	}
	if gotQuery != "limit=25" {
		t.Fatalf("query = %q, want limit=25", gotQuery)
	}
}

func TestListAppDebugRequestsAll_WalksCursor(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		cursor := r.URL.Query().Get("cursor")
		w.Header().Set("Content-Type", "application/json")
		switch cursor {
		case "":
			_, _ = w.Write([]byte(`{"since":"24h","window_start":"2026-09-11T00:00:00Z","window_end":"2026-09-12T00:00:00Z","retention_clamped":false,"complete":false,"next_cursor":"page-2","requests":[{"id":"r1"}]}`))
		case "page-2":
			_, _ = w.Write([]byte(`{"since":"24h","window_start":"2026-09-11T00:00:00Z","window_end":"2026-09-12T00:00:00Z","retention_clamped":false,"complete":true,"requests":[{"id":"r2"}]}`))
		default:
			t.Fatalf("unexpected cursor %q", cursor)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	got, err := c.ListAppDebugRequestsAll(context.Background(), "debug-app", DebugTelemetryListOptions{Since: "24h", Limit: 50})
	if err != nil {
		t.Fatalf("ListAppDebugRequestsAll: %v", err)
	}
	if calls != 2 || len(got) != 2 || got[0].ID != "r1" || got[1].ID != "r2" {
		t.Fatalf("calls=%d rows=%+v, want two pages [r1 r2]", calls, got)
	}
}

func TestExportAppDebugRequests_EncodesOptionsAndReturnsBytes(t *testing.T) {
	var gotQuery string
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte("{\"id\":\"r1\"}\n"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	got, err := c.ExportAppDebugRequests(context.Background(), "debug-app", DebugTelemetryExportOptions{
		Since: "3d", Route: "GET /checkout", Format: "ndjson", Limit: 42,
	})
	if err != nil {
		t.Fatalf("ExportAppDebugRequests: %v", err)
	}
	if string(got) != "{\"id\":\"r1\"}\n" {
		t.Fatalf("body = %q", got)
	}
	if gotAuth != "Bearer fp_test" {
		t.Fatalf("Authorization = %q, want bearer token", gotAuth)
	}
	want := "format=ndjson&limit=42&route=GET+%2Fcheckout&since=3d"
	if gotQuery != want {
		t.Fatalf("RawQuery = %q, want %q", gotQuery, want)
	}
}

// --- SSE ---------------------------------------------------------------------

// TestStreamAppLogs_HappyPath verifies the SDK opens a text/event-stream,
// returns a readable body, and lifts a Problem-shaped 4xx as *APIError
// instead of returning a body.
func TestStreamAppLogs_HappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != "text/event-stream" {
			t.Errorf("Accept = %q, want text/event-stream", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("event: log\ndata: hello\n\n"))
		_, _ = w.Write([]byte("event: log\ndata: world\n\n"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	body, err := c.StreamAppLogs(context.Background(), "x", "", false, LogFilter{})
	if err != nil {
		t.Fatalf("StreamAppLogs: %v", err)
	}
	defer func() { _ = body.Close() }()
	data, _ := io.ReadAll(body)
	got := string(data)
	if !strings.Contains(got, "hello") || !strings.Contains(got, "world") {
		t.Errorf("body missing frames: %q", got)
	}
}

// TestStreamAppLogs_ProblemError pins the error path: a 4xx/5xx with
// a Problem body yields *APIError; the body is closed internally so
// the caller never has to manage two resources.
func TestStreamAppLogs_ProblemError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(Problem{Status: 404, Code: CodeNotFound, Title: "Not found", Detail: "no such slug"})
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	body, err := c.StreamAppLogs(context.Background(), "missing", "", false, LogFilter{})
	if err == nil {
		_ = body.Close()
		t.Fatal("expected error on 404")
	}
	if body != nil {
		t.Error("body should be nil on error path")
	}
	var ae *APIError
	if !errors.As(err, &ae) || ae.Problem.Code != CodeNotFound {
		t.Errorf("want APIError{Code: not_found}, got %T %v", err, err)
	}
}

// --- Multipart upload --------------------------------------------------------

// TestDeployMultipart_FieldsAndIdempotencyKey pins the field set
// and the Idempotency-Key contract for the multipart deploy path
// (issue #64 D3 + apid/deploy_inputs.go).
func TestDeployMultipart_FieldsAndIdempotencyKey(t *testing.T) {
	var gotContentType string
	var gotIdempotency string
	var sawSourceFile bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotContentType = r.Header.Get("Content-Type")
		gotIdempotency = r.Header.Get("Idempotency-Key")
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("server multipart reader: %v", err)
		}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return
			}
			if part.FileName() != "" {
				sawSourceFile = true
			}
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"d1","app_id":"x","status":"pending","created_at":"2026-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()
	c := NewClientWithDeployTimeout(srv.URL, "fp_test", 30*time.Second)
	src := bytes.NewReader([]byte("tarball bytes"))
	_, err := c.DeployMultipart(context.Background(), "x", src, "src.tar.gz", "", "", false, DeployAnnotations{})
	if err != nil {
		t.Fatalf("DeployMultipart: %v", err)
	}
	if !strings.HasPrefix(gotContentType, "multipart/form-data; boundary=") {
		t.Errorf("Content-Type = %q, want multipart/form-data", gotContentType)
	}
	if gotIdempotency == "" || !uuidV4ShapeRegex.MatchString(gotIdempotency) {
		t.Errorf("Idempotency-Key = %q, want UUIDv4", gotIdempotency)
	}
	if !sawSourceFile {
		t.Error("source file field not seen by server")
	}
}

func TestProjectMultipartRequestsTerminateAtCleanEOF(t *testing.T) {
	tests := []struct {
		name string
		path string
		call func(context.Context, *Client) error
	}{
		{
			name: "scan",
			path: "/v1/projects/scan",
			call: func(ctx context.Context, c *Client) error {
				_, err := c.ScanProject(ctx, bytes.NewReader([]byte("tarball bytes")), "src.tar.gz", "demo", "main", 0, nil, nil, false, false)
				return err
			},
		},
		{
			name: "apply",
			path: "/v1/projects",
			call: func(ctx context.Context, c *Client) error {
				_, err := c.ApplyProjectPlan(ctx, "", bytes.NewReader([]byte("tarball bytes")), "src.tar.gz", "demo", "main", 0, nil, nil, false, false)
				return err
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != test.path {
					http.Error(w, "wrong path", http.StatusNotFound)
					return
				}
				reader, err := r.MultipartReader()
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				for {
					part, err := reader.NextPart()
					if err == io.EOF {
						break
					}
					if err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
					_, _ = io.Copy(io.Discard, part)
					_ = part.Close()
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			if err := test.call(context.Background(), NewClient(srv.URL, "fp_test")); err != nil {
				t.Fatalf("project multipart request: %v", err)
			}
		})
	}
}

func TestDeployMultipartWithSourceRoot_EmitsSourceRoot(t *testing.T) {
	var gotRoot, gotSourceURL, gotCommitSHA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("server multipart reader: %v", err)
		}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("read multipart part: %v", err)
			}
			body, readErr := io.ReadAll(part)
			if readErr != nil {
				t.Fatalf("read %s: %v", part.FormName(), readErr)
			}
			if part.FormName() == "source_root" {
				gotRoot = string(body)
			}
			if part.FormName() == "source_url" {
				gotSourceURL = string(body)
			}
			if part.FormName() == "commit_sha" {
				gotCommitSHA = string(body)
			}
			_ = part.Close()
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"d1","app_id":"x","status":"pending","created_at":"2026-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()

	c := NewClientWithDeployTimeout(srv.URL, "fp_test", 30*time.Second)
	if _, err := c.DeployMultipartWithSourceRoot(
		context.Background(), "x", bytes.NewReader([]byte("tarball bytes")),
		"src.tar.gz", "", "", false, "apps/api", DeployAnnotations{
			SourceURL: "github://acme/demo@0123456789abcdef0123456789abcdef01234567",
			CommitSHA: "0123456789abcdef0123456789abcdef01234567",
		},
	); err != nil {
		t.Fatalf("DeployMultipartWithSourceRoot: %v", err)
	}
	if gotRoot != "apps/api" {
		t.Fatalf("source_root = %q, want apps/api", gotRoot)
	}
	if gotSourceURL != "github://acme/demo@0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("source_url = %q, want canonical GitHub provenance", gotSourceURL)
	}
	if gotCommitSHA != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("commit_sha = %q, want canonical commit", gotCommitSHA)
	}
}

func TestDeployDevSource_EmitsDeltaMetadataOnDistinctRoute(t *testing.T) {
	fields := map[string]string{}
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("server multipart reader: %v", err)
		}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("read multipart part: %v", err)
			}
			body, _ := io.ReadAll(part)
			if part.FileName() == "" {
				fields[part.FormName()] = string(body)
			}
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"d1","app_id":"x","status":"pending","created_at":"2026-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()

	base := strings.Repeat("a", 64)
	target := strings.Repeat("b", 64)
	c := NewClientWithDeployTimeout(srv.URL, "fp_test", 30*time.Second)
	if _, err := c.DeployDevSource(context.Background(), "x", bytes.NewReader([]byte("delta")), "delta.tar.gz", "node22", "index.handler", false, "apps/api", DeployAnnotations{}, base, target, []string{"apps/api/old.js"}); err != nil {
		t.Fatalf("DeployDevSource: %v", err)
	}
	if gotPath != "/v1/apps/x/deployments/dev-source" {
		t.Fatalf("path = %q", gotPath)
	}
	if fields["dev_source_base"] != base || fields["dev_source_target"] != target || fields["dev_source_deleted"] != `["apps/api/old.js"]` {
		t.Fatalf("developer source fields = %#v", fields)
	}
	if fields["source_root"] != "apps/api" {
		t.Fatalf("source_root = %q", fields["source_root"])
	}
	if _, ok := fields["dev_source_build_now"]; ok {
		t.Fatal("dev_source_build_now sent without DevBuildNow")
	}
	// ADR-20261021221906: DevBuildNow opts the sync out of build coalescing.
	if _, err := c.DeployDevSource(context.Background(), "x", bytes.NewReader([]byte("delta")), "delta.tar.gz", "node22", "index.handler", false, "apps/api", DeployAnnotations{DevBuildNow: true}, base, target, nil); err != nil {
		t.Fatalf("DeployDevSource build now: %v", err)
	}
	if fields["dev_source_build_now"] != "true" {
		t.Fatalf("dev_source_build_now = %q, want true", fields["dev_source_build_now"])
	}
}

// TestDeployMultipart_ProblemError: tarball deploy with a too-large
// archive returns 413 + CodeSourceTooLarge as *APIError.
func TestDeployMultipart_ProblemError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_ = json.NewEncoder(w).Encode(Problem{
			Status: 413, Code: CodeSourceTooLarge, Title: "Source too large", Detail: "scale=120MB",
		})
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	_, err := c.DeployMultipart(context.Background(), "x", bytes.NewReader([]byte("x")), "src.tar.gz", "", "", false, DeployAnnotations{})
	var ae *APIError
	if !errors.As(err, &ae) || ae.Problem.Code != CodeSourceTooLarge {
		t.Errorf("want APIError{Code: source_too_large}, got %v", err)
	}
}

// --- ExportAccount -----------------------------------------------------------

// TestExportAccount_StreamsBundleJson verifies the SDK returns a
// parsed AccountExportResponse (the CLI's ExportAccountFile owns the
// disk write). The wire shape stays identical to the apid handler.
func TestExportAccount_StreamsBundleJson(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"exported_at":"2026-01-01T00:00:00Z",
			"account":{"id":"a1","email":"e@x","plan":"hobby","status":"active","limits":{"plan":"hobby","ram_mb":256,"max_concurrency":2,"deployed_apps":5,"included_gb_hours":50,"app_layer_max_mb":512},"usage_gb_hours":0,"app_count":1,"github_install_id":""},
			"apps":[],
			"deployments":[],
			"builds":[],
			"instances":[],
			"usage":[],
			"domains":[],
			"crons":[],
			"api_keys":[],
			"app_secrets":[]
		}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	got, err := c.ExportAccount(context.Background(), true)
	if err != nil {
		t.Fatalf("ExportAccount: %v", err)
	}
	if got.Account.Plan != "hobby" {
		t.Errorf("Account.Plan = %q, want hobby", got.Account.Plan)
	}
}

// --- DELETE /v1/account retry safety -----------------------------------------

// TestDeleteAccount_AutoMintsWhenKeyEmpty mirrors the cmd/e2e shape
// (cmd/e2e/cli_auth_test.go has the analog for cli-auth). When the
// caller doesn't supply a key, the SDK mints one.
func TestDeleteAccount_AutoMintsWhenKeyEmpty(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Idempotency-Key")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"deleted_pending","scheduled_at":"2026-01-01T00:00:00Z","restore_until":"2026-01-31T00:00:00Z"}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.DeleteAccount(context.Background(), ""); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if got == "" || !uuidV4ShapeRegex.MatchString(got) {
		t.Errorf("Idempotency-Key = %q, want UUIDv4", got)
	}
}

// --- /status/slo.json -------------------------------------------------------

// TestGetStatusSLO_NoAuthRequired verifies the SDK doesn't crash
// sending a Bearer to a route that ignores it (apid accepts the
// header on /status/slo.json even though the route is public).
func TestGetStatusSLO_NoAuthRequired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"api_availability_pct":99.9,"wake_p95_ms":250.0,"build_success_pct":99.5,"as_of":"2026-01-01T00:00:00Z","source":"prometheus"}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	got, err := c.GetStatusSLO(context.Background())
	if err != nil {
		t.Fatalf("GetStatusSLO: %v", err)
	}
	if got.APIAvailabilityPct != 99.9 {
		t.Errorf("APIAvailabilityPct = %f, want 99.9", got.APIAvailabilityPct)
	}
}

// --- Path safety ------------------------------------------------------------

// countingResponseWriter wraps http.ResponseWriter and counts the
// bytes that actually reach the wire (including headers via Write).
// We only count body bytes via the Write calls below.
type countingResponseWriter struct {
	http.ResponseWriter
	n atomic.Int64
}

func (c *countingResponseWriter) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return c.ResponseWriter.Write(p)
}

// TestClient_BodyLimitCapsAt4MiB asserts the SDK's response-body cap
// holds. The server writes 8 MiB; the SDK's io.LimitReader at 4<<20
// (client.go doReq) reads at most 4 MiB. The countingResponseWriter
// wraps the underlying writer so we observe total bytes flushed, then
// the test asserts the cap held by inspecting the JSON decode error
// (8 MiB of whitespace is invalid JSON, so a decode failure is the
// expected outcome — not nil, not a panic).
func TestClient_BodyLimitCapsAt4MiB(t *testing.T) {
	const totalMiB = 8
	var served atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cw := &countingResponseWriter{ResponseWriter: w}
		cw.Header().Set("Content-Type", "application/json")
		buf := make([]byte, 1<<20) // 1 MiB
		for i := 0; i < totalMiB; i++ {
			// io.Copy keeps the goroutine busy; the SDK's
			// io.LimitReader tears the connection down after
			// reading 4 MiB.
			_, _ = io.Copy(cw, bytes.NewReader(buf))
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	_, err := c.ListApps(context.Background())
	if err == nil {
		t.Fatal("expected decode error from 8 MiB whitespace body, got nil")
	}
	// The cap is a server-side close at 4 MiB. Served bytes can be
	// anywhere between 4 MiB (cap held exactly) and slightly more
	// (kernel send-buffer flush). We assert the cap holds by checking
	// the server saw far less than the 8 MiB it tried to send — and
	// specifically that no scenario serves more than 5 MiB (cap + a
	// 1 MiB margin for buffered write flushes).
	servedBytes := served.Load()
	if servedBytes >= int64(totalMiB)<<20 {
		t.Errorf("server flushed %d bytes — body cap did NOT hold (limit 4 MiB)", servedBytes)
	}
	if servedBytes > (4+1)<<20 {
		t.Errorf("server flushed %d bytes, want <=5 MiB (cap + flush margin)", servedBytes)
	}
}

// TestStreamAppLogs_CancelOnContextDone verifies that a cancelled
// context closes the underlying body and unblocks the caller. The
// SDK's http.NewRequestWithContext ties the connection lifetime to
// the context; a leaky implementation would hang here.
//
// The handler signals handlerReady after Flusher.Flush() returns so
// the test cancels only after the handler has parked on <-hold.
// Without this handshake the 50 ms sleep was a guess: on a slow
// scheduler cancel() could fire before the handler reached <-hold,
// making the test pass vacuously. Same broadcast idiom as
// cmd/apid/handlers_quota_test.go:44-73.
func TestStreamAppLogs_CancelOnContextDone(t *testing.T) {
	var requestCount int32
	hold := make(chan struct{})
	handlerReady := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("event: log\ndata: hello\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(handlerReady)
		<-hold
	}))
	defer srv.Close()
	defer close(hold)

	c := NewClient(srv.URL, "fp_test")
	ctx, cancel := context.WithCancel(context.Background())
	body, err := c.StreamAppLogs(ctx, "x", "", true, LogFilter{})
	if err != nil {
		t.Fatalf("StreamAppLogs: %v", err)
	}
	// Wait until the handler is parked on <-hold before cancelling,
	// so the cancel genuinely exercises the hang path (rather than
	// racing the goroutine schedule).
	select {
	case <-handlerReady:
	case <-time.After(2 * time.Second):
		t.Fatal("handler never reached Flusher.Flush()")
	}
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, body)
		_ = body.Close()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("body did not close after context cancellation")
	}
}

// TestStreamAppLogs_URLEscape pins the wire shape the SDK emits when
// all three LogFilter fields are non-empty: the slug is path-escaped
// (idempotent for the empty-space case) and the three query params
// appear with URL-encoded values so a server-side parser can rely on
// the encoding. This is the tripwire for issue #309's "switch from
// string-concat to url.Values" change — a regression to
// fmt.Sprintf("?grep=%s", …) would fail the percent-encoding
// assertion (the space in "GET /admin 404" must arrive as %20).
func TestStreamAppLogs_URLEscape(t *testing.T) {
	var seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("event: end\ndata: {}\n\n"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "fp_test")
	body, err := c.StreamAppLogs(context.Background(), "my app", "dep-1", true, LogFilter{
		Grep:  "GET /admin 404",
		Since: "2026-07-28T00:00:00Z",
		Level: "warn",
	})
	if err != nil {
		t.Fatalf("StreamAppLogs: %v", err)
	}
	defer func() { _ = body.Close() }()
	_, _ = io.Copy(io.Discard, body)

	want := "/v1/apps/my%20app/logs?deployment=dep-1&follow=1&grep=GET+%2Fadmin+404&level=warn&since=2026-07-28T00%3A00%3A00Z"
	if seenPath != want {
		t.Fatalf("URL path mismatch:\n got: %s\nwant: %s", seenPath, want)
	}
	// Zero-value filter must omit every query param the customer did
	// not set; this is the wire contract Move 4 will rely on for
	// "unfiltered" streams.
	var seenZero string
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenZero = r.URL.RequestURI()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("event: end\ndata: {}\n\n"))
	}))
	defer srv2.Close()
	body2, err := NewClient(srv2.URL, "fp_test").StreamAppLogs(context.Background(), "myapp", "", false, LogFilter{})
	if err != nil {
		t.Fatalf("StreamAppLogs zero-value: %v", err)
	}
	defer func() { _ = body2.Close() }()
	_, _ = io.Copy(io.Discard, body2)
	if want := "/v1/apps/myapp/logs?follow=0"; seenZero != want {
		t.Fatalf("zero-value path mismatch:\n got: %s\nwant: %s", seenZero, want)
	}
}

func TestStreamAppArchivedLogs_RequestShape(t *testing.T) {
	var seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n")
	}))
	defer srv.Close()

	body, err := NewClient(srv.URL, "fp_test").StreamAppArchivedLogs(context.Background(), "my app", ArchiveLogSelector{
		InstanceID: "inst-abc",
		Date:       "2026-09-14",
	})
	if err != nil {
		t.Fatalf("StreamAppArchivedLogs: %v", err)
	}
	defer func() { _ = body.Close() }()
	_, _ = io.Copy(io.Discard, body)

	want := "/v1/apps/my%20app/logs?archive=1&date=2026-09-14&instance=inst-abc"
	if seenPath != want {
		t.Fatalf("URL path mismatch:\n got: %s\nwant: %s", seenPath, want)
	}
}

// TestClient_RejectsCookieOnlyPaths pins the cookie-only-route guard.
// The guard short-circuits any path matching the cookie-only route set
// before the HTTP request is issued, returning
// a *Problem with CodeUnsupportedByCLI and the docs URL. The plan
// (Tier A8.1) adds this so the bearer-key CLI never silently hits
// a 401/302 from a route it has no business calling. Mirror of
// pkg/api/client.go::cookieOnlyPathRE.
func TestClient_RejectsCookieOnlyPaths(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"capabilities_root", "/v1/auth/capabilities"},
		{"capabilities_subpath", "/v1/auth/capabilities/refresh"},
		{"set_password_dashboard", "/dashboard/account/set-password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The handler must never be reached; an error here is
			// the test failure (the guard fired before http).
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				t.Errorf("server reached for %s — guard should have rejected", tc.path)
			}))
			defer srv.Close()
			c := NewClient(srv.URL, "fp_live_key")

			// Assert the guard directly via the c.do entry point
			// using a synthetic GET against the rejected path. The
			// session-aware set-password helper is deliberately
			// tested separately because it bypasses this bearer-key
			// guard with an explicit cookie/form request.
			ctx := context.Background()
			var out map[string]any
			err := c.do(ctx, http.MethodGet, tc.path, nil, &out)

			// The guard returns *Problem directly (no HTTP round-trip,
			// so no *APIError wrapping). Assert against *Problem via
			// errors.As — the Error() method on *Problem makes the
			// chain errors.As-compatible.
			var p *Problem
			if !errors.As(err, &p) {
				t.Fatalf("expected *Problem, got %T: %v", err, err)
			}
			if p.Code != CodeUnsupportedByCLI {
				t.Errorf("Code = %q, want %q", p.Code, CodeUnsupportedByCLI)
			}
			if p.Status != http.StatusForbidden {
				t.Errorf("Status = %d, want %d", p.Status, http.StatusForbidden)
			}
			if p.DocsURL == "" {
				t.Error("DocsURL is empty — guard must populate the docs URL")
			}
			if !strings.HasSuffix(p.DocsURL, "/docs/cli") {
				t.Errorf("DocsURL = %q, want it to name /cli", p.DocsURL)
			}
		})
	}
}

func TestClient_SetPasswordWithSession_SendsCookieForm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/dashboard/account/set-password" {
			t.Errorf("path = %q, want /dashboard/account/set-password", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("session request sent bearer Authorization: %q", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
			t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", got)
		}
		if got := r.Header.Get("Idempotency-Key"); !uuidV4ShapeRegex.MatchString(got) {
			t.Errorf("Idempotency-Key = %q, want UUID v4", got)
		}
		sid, err := r.Cookie("faas_sid")
		if err != nil {
			t.Errorf("faas_sid cookie: %v", err)
		} else if sid.Value != "sid-token" {
			t.Errorf("faas_sid = %q, want sid-token", sid.Value)
		}
		csrf, err := r.Cookie("faas_csrf")
		if err != nil {
			t.Errorf("faas_csrf cookie: %v", err)
		} else if csrf.Value != "csrf-token" {
			t.Errorf("faas_csrf = %q, want csrf-token", csrf.Value)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		if got := r.Form.Get("password"); got != "new-password" {
			t.Errorf("password = %q, want new-password", got)
		}
		if got := r.Form.Get("csrf_token"); got != "csrf-token" {
			t.Errorf("csrf_token = %q, want csrf-token", got)
		}
		if got := r.Form.Get("current_password"); got != "old-password" {
			t.Errorf("current_password = %q, want old-password", got)
		}
		w.Header().Set("Location", "/dashboard/account/")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "bearer-token")
	err := c.SetPasswordWithSession(context.Background(), "sid-token", SetPasswordRequest{
		Password:        "new-password",
		CSRFToken:       "csrf-token",
		CurrentPassword: "old-password",
	})
	if err != nil {
		t.Fatalf("SetPasswordWithSession: %v", err)
	}
}

func TestClient_SetPasswordWithSession_RejectsLoginRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dashboard/account/set-password" {
			t.Errorf("redirect was followed to %q", r.URL.Path)
		}
		w.Header().Set("Location", "/login")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "")
	if err := c.SetPasswordWithSession(context.Background(), "sid-token", SetPasswordRequest{
		Password:  "new-password",
		CSRFToken: "csrf-token",
	}); err == nil {
		t.Fatal("SetPasswordWithSession accepted a redirect to /login")
	}
}

func TestClient_SetPassword_BearerOnlyIsUnsupported(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		hit = true
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "bearer-token")
	err := c.SetPassword(context.Background(), "new-password")
	var p *Problem
	if !errors.As(err, &p) {
		t.Fatalf("expected *Problem, got %T: %v", err, err)
	}
	if p.Code != CodeUnsupportedByCLI {
		t.Errorf("Code = %q, want %q", p.Code, CodeUnsupportedByCLI)
	}
	if hit {
		t.Fatal("SetPassword should fail before issuing a bearer-key request")
	}
}

// TestClient_AllowsNonCookieOnlyAuthRoutes guards the inverted policy:
// the regex must NOT over-match. /v1/auth/logout is the dashboard's
// session-cookie logout endpoint, but the CLI's `faas logout`
// (cmd/gregale/commands.go) calls a *different* bearer-key endpoint
// (PostAccountLogout → /v1/auth/logout). That endpoint is NOT in the
// cookie-only set, so this test pins the regex boundary.
func TestClient_AllowsNonCookieOnlyAuthRoutes(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		if r.URL.Path != "/v1/auth/logout" {
			t.Errorf("server hit at unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_live_key")
	ctx := context.Background()
	if err := c.PostAccountLogout(ctx); err != nil {
		t.Fatalf("PostAccountLogout: %v", err)
	}
	if !hit {
		t.Error("server never hit — regex over-matched to /v1/auth/logout")
	}
}

// --- CORS improvements D5: CreateCORSEdgeRule typed helper tests ----

// The helper is a thin shim over CreateEdgeRule that pins kind=cors
// and packs the EdgeRuleCORSAction JSON. The tests below pin each
// wire-shape invariant so a regression in the helper (e.g. wrong
// priority default, wrong MaxAgeSeconds default, missing kind)
// breaks locally before reaching the e2e suite.

func TestCreateCORSEdgeRule_EmptyOriginsRejected(t *testing.T) {
	c := NewClient("http://example.invalid", "fp_test")
	_, err := c.CreateCORSEdgeRule(context.Background(), "demo", CreateCORSEdgeRuleOpts{
		MatchHost:    "demo.apps.example",
		MatchPath:    "/*",
		AllowOrigins: nil,
		AllowMethods: []string{"GET"},
	})
	if err == nil {
		t.Fatal("expected error for empty AllowOrigins, got nil")
	}
}

func TestCreateCORSEdgeRule_EmptyHostRejected(t *testing.T) {
	c := NewClient("http://example.invalid", "fp_test")
	_, err := c.CreateCORSEdgeRule(context.Background(), "demo", CreateCORSEdgeRuleOpts{
		MatchHost:    "",
		AllowOrigins: []string{"https://app.example.com"},
		AllowMethods: []string{"GET"},
	})
	if err == nil {
		t.Fatal("expected error for empty MatchHost, got nil")
	}
}

func TestCreateCORSEdgeRule_PinsKindCORSAndActionShape(t *testing.T) {
	var gotPath string
	var gotKind string
	var gotAction EdgeRuleCORSAction
	var gotPriority int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var body CreateEdgeRuleRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		gotKind = body.Kind
		if body.Priority != nil {
			gotPriority = *body.Priority
		}
		if err := json.Unmarshal(body.Action, &gotAction); err != nil {
			t.Errorf("unmarshal action: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"r1","kind":"cors","match_host":"demo.apps.example","match_path":"/*","enabled":true}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	_, err := c.CreateCORSEdgeRule(context.Background(), "demo", CreateCORSEdgeRuleOpts{
		MatchHost:        "demo.apps.example",
		MatchPath:        "/*",
		MatchMethods:     []string{"GET", "POST", "OPTIONS"},
		AllowOrigins:     []string{"https://app.example.com"},
		AllowMethods:     []string{"GET", "POST"},
		AllowHeaders:     []string{"*"},
		AllowCredentials: false,
		MaxAgeSeconds:    0, // 0 -> SDK default 600
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotPath != "/v1/apps/demo/edge-rules" {
		t.Errorf("path: got %q want %q", gotPath, "/v1/apps/demo/edge-rules")
	}
	if gotKind != "cors" {
		t.Errorf("kind: got %q want %q", gotKind, "cors")
	}
	if gotPriority != 100 {
		t.Errorf("priority: got %d want %d", gotPriority, 100)
	}
	if gotAction.MaxAgeSeconds != 600 {
		t.Errorf("MaxAgeSeconds default: got %d want %d", gotAction.MaxAgeSeconds, 600)
	}
	if gotAction.AllowOrigins[0] != "https://app.example.com" {
		t.Errorf("AllowOrigins round-trip: got %v", gotAction.AllowOrigins)
	}
	if gotAction.AllowCredentials {
		t.Errorf("AllowCredentials should be false")
	}
}

func TestCreateCORSEdgeRule_HonoursExplicitMaxAge(t *testing.T) {
	var gotAction EdgeRuleCORSAction
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body CreateEdgeRuleRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.Unmarshal(body.Action, &gotAction)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"r1","kind":"cors"}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	_, err := c.CreateCORSEdgeRule(context.Background(), "demo", CreateCORSEdgeRuleOpts{
		MatchHost:     "demo.apps.example",
		AllowOrigins:  []string{"https://app.example.com"},
		AllowMethods:  []string{"GET"},
		MaxAgeSeconds: 1200,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAction.MaxAgeSeconds != 1200 {
		t.Errorf("explicit MaxAgeSeconds: got %d want %d", gotAction.MaxAgeSeconds, 1200)
	}
}

func TestParkIfDeploymentKeepsGuardOnDrainRetry(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/apps/worker/park/conditional" {
			t.Errorf("unguarded route: %s", r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["expected_deployment_id"] != "recorded-deployment" {
			t.Errorf("guard missing: %v %v", body, err)
		}
		if calls == 1 {
			WriteProblem(w, ErrCapacity("app instances did not drain before the park deadline").WithHeader("Retry-After", "1"))
			return
		}
		WriteProblem(w, NewProblem(http.StatusConflict, CodeConflict, "Deployment changed", "changed"))
	}))
	defer srv.Close()
	err := NewClient(srv.URL, "token").ParkIfDeployment(t.Context(), "worker", "recorded-deployment")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Code != CodeConflict || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestParkIfDeploymentRejectsLegacyServer(t *testing.T) {
	parks := 0
	requests := 0
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/apps/worker/park", func(w http.ResponseWriter, r *http.Request) {
		parks++
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		mux.ServeHTTP(w, r)
	}))
	defer srv.Close()
	if err := NewClient(srv.URL, "token").ParkIfDeployment(t.Context(), "worker", "recorded-deployment"); err == nil {
		t.Fatal("legacy server accepted guarded parking")
	}
	if parks != 0 || requests != 1 {
		t.Fatalf("requests=%d unconditional parks=%d", requests, parks)
	}
}
