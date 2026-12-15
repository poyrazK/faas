// Tests for the `gregale webhooks <list|add|update|rm|deliveries|retry>`
// subcommands. Mirrors commands_crons_update_test.go's httptest + t.Setenv
// shape — the dispatch placement lives in main_test.go.
package main_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// webhookTestID is the 32-hex id every test uses. Matches the
// webhookIDPattern in commands_webhooks.go.
const webhookTestID = "0123456789abcdef0123456789abcdef"

// ADR-076: only producer-backed webhook events may be selected locally.
func TestWebhookEventVocab_ProducerBackedEvents(t *testing.T) {
	for _, event := range []string{"rollout.completed", "rollout.aborted", "job.finished", "app.health.changed", api.ReleaseEventRoutingHandlerRetryProtectionExpiringWebhook} {
		if !main.ValidAppWebhookEvent(event) {
			t.Errorf("producer-backed event %q rejected by CLI", event)
		}
	}
	if main.ValidAppWebhookEvent("rollout.started") {
		t.Fatal("event without a producer accepted by CLI")
	}
}

// The CLI's --event check is the server's list, not a copy: a hand-kept copy
// refused every issue.* lifecycle event that docs/issues.md tells customers
// to subscribe to (production journey TestIssues/webhook_subscribed).
func TestWebhookEventVocab_MatchesServer(t *testing.T) {
	for _, event := range api.AllowedAppWebhookEvents {
		if !main.ValidAppWebhookEvent(event) {
			t.Errorf("server-accepted event %q rejected by CLI", event)
		}
	}
	for _, event := range []string{"issue.created", "issue.assigned", "issue.resolved", "issue.reopened", "issue.ignored", "issue.regressed"} {
		if !main.ValidAppWebhookEvent(event) {
			t.Errorf("issue lifecycle event %q rejected by CLI", event)
		}
	}
}

func TestCmdWebhooks_Add_HappyPath(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody api.CreateAppWebhookRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			// create then checks whether the target is a key-protected
			// app of the caller's (prod hunt r45); example.com is not.
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotMethod = r.Method
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(api.AppWebhookResponse{
			ID:                        webhookTestID,
			AppID:                     "app-1",
			AccountID:                 "acct-1",
			TargetURL:                 "https://example.com/hook",
			WebhookSecretSealedMasked: api.AppWebhookSecretMasked,
			EventFilter:               []string{"app.parked"},
			RetryPolicy:               "default",
			Enabled:                   true,
		})
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	oldOut, oldJSON := (*main.OsStdout), (*main.JsonOutput)
	var stdout bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &stdout, false
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = oldOut, oldJSON })

	if code := main.CmdWebhooksAdd([]string{
		"--app", "demo",
		"--target-url", "https://example.com/hook",
		"--secret", "shh",
		"--event", "app.parked",
	}); code != 0 {
		t.Errorf("add = %d, want 0", code)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotPath != "/v1/apps/demo/webhooks" {
		t.Errorf("path = %q, want /v1/apps/demo/webhooks", gotPath)
	}
	if gotBody.WebhookSecret != "shh" {
		t.Errorf("body.webhook_secret = %q, want %q", gotBody.WebhookSecret, "shh")
	}
	if gotBody.RetryPolicy != "default" {
		t.Errorf("body.retry_policy = %q, want default", gotBody.RetryPolicy)
	}
	if strings.Contains(stdout.String(), "%!") || !strings.Contains(stdout.String(), webhookTestID) {
		t.Errorf("malformed human output: %q", stdout.String())
	}
}

func TestCmdWebhooks_Add_AutoMintsAndRevealsSecretOnce(t *testing.T) {
	var gotBody api.CreateAppWebhookRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(api.AppWebhookResponse{ID: webhookTestID, TargetURL: "https://example.com/hook"})
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	oldOut, oldJSON := (*main.OsStdout), (*main.JsonOutput)
	var stdout bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &stdout, false
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = oldOut, oldJSON })

	if code := main.CmdWebhooksAdd([]string{"--app", "demo", "--target-url", "https://example.com/hook"}); code != 0 {
		t.Fatalf("add = %d", code)
	}
	if gotBody.WebhookSecret == "" {
		t.Fatal("auto-minted secret was not sent to the API")
	}
	if strings.Count(stdout.String(), gotBody.WebhookSecret) != 1 {
		t.Fatalf("generated secret must be shown exactly once; output=%q", stdout.String())
	}
}

func TestCmdWebhooks_Add_BadRetryPolicyRejected(t *testing.T) {
	// A typo in --retry-policy surfaces locally before the round-trip
	// (mirrors cmdApp's --eviction-priority check, PR #647).
	t.Setenv("FAAS_API", "http://localhost")
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdWebhooksAdd([]string{
		"--app", "demo",
		"--target-url", "https://example.com/hook",
		"--retry-policy", "defaultt",
	}); code == 0 {
		t.Errorf("typo --retry-policy accepted; want non-zero exit")
	}
}

func TestCmdWebhooks_Rm_HappyPath(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdWebhooksRm([]string{"--app", "demo", webhookTestID}); code != 0 {
		t.Errorf("rm = %d, want 0", code)
	}
	if gotMethod != http.MethodDelete {
		t.Errorf("method = %q, want DELETE", gotMethod)
	}
	if gotPath != "/v1/apps/demo/webhooks/"+webhookTestID {
		t.Errorf("path = %q, want /v1/apps/demo/webhooks/<id>", gotPath)
	}
}

func TestCmdWebhooks_Retry_HappyPath(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(api.AppWebhookRetryDeliveryResponse{
			Delivery: api.AppWebhookDeliveryResponse{
				ID:            "deadbeef00000000deadbeef00000000",
				WebhookID:     webhookTestID,
				Event:         "cron.fired",
				Attempt:       0,
				Status:        "pending",
				NextAttemptAt: "2026-08-06T12:00:00Z",
			},
		})
	}))
	defer srv.Close()

	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	if code := main.CmdWebhookRetry([]string{
		"--app", "demo",
		webhookTestID, "deadbeef00000000deadbeef00000000",
	}); code != 0 {
		t.Errorf("retry = %d, want 0", code)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if !strings.HasSuffix(gotPath, "/deliveries/deadbeef00000000deadbeef00000000/retry") {
		t.Errorf("path = %q, want suffix /deliveries/<did>/retry", gotPath)
	}
}

func TestCmdWebhookDeliveries_JSONPreservesCursor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.AppWebhookDeliveryListResponse{
			Deliveries: []api.AppWebhookDeliveryResponse{{ID: "delivery-1", Event: "app.woken", Status: "pending"}},
			NextToken:  "cursor-next",
		})
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	oldOut, oldJSON := (*main.OsStdout), (*main.JsonOutput)
	var stdout bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &stdout, true
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = oldOut, oldJSON })

	if code := main.CmdWebhookDeliveries([]string{"--app", "demo", webhookTestID}); code != 0 {
		t.Fatalf("deliveries = %d, want 0", code)
	}
	var got api.AppWebhookDeliveryListResponse
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("JSON output: %v\n%s", err, stdout.String())
	}
	if got.NextToken != "cursor-next" || len(got.Deliveries) != 1 {
		t.Fatalf("output = %+v, want delivery envelope with cursor", got)
	}
}

func TestCmdWebhookMutations_HonorJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPatch:
			_ = json.NewEncoder(w).Encode(api.AppWebhookResponse{ID: webhookTestID, TargetURL: "https://example.com/hook"})
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/retry"):
			_ = json.NewEncoder(w).Encode(api.AppWebhookRetryDeliveryResponse{Delivery: api.AppWebhookDeliveryResponse{ID: "delivery-1", Status: "pending"}})
		case strings.HasSuffix(r.URL.Path, "/rotate-secret"):
			_ = json.NewEncoder(w).Encode(api.RotateAppWebhookSecretResponse{RotatedAt: "2026-09-10T12:00:00Z", WebhookSecretSealedMasked: "***"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	oldOut, oldJSON := (*main.OsStdout), (*main.JsonOutput)
	var stdout bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &stdout, true
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = oldOut, oldJSON })

	calls := []struct {
		name string
		call func() int
	}{
		{"update", func() int { return main.CmdWebhooksUpdate([]string{"--app", "demo", "--enable", webhookTestID}) }},
		{"remove", func() int { return main.CmdWebhooksRm([]string{"--app", "demo", webhookTestID}) }},
		{"retry", func() int { return main.CmdWebhookRetry([]string{"--app", "demo", webhookTestID, "delivery-1"}) }},
		{"rotate", func() int {
			return main.CmdWebhookRotateSecret([]string{"--app", "demo", "--secret", "replacement", webhookTestID})
		}},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			stdout.Reset()
			if code := tc.call(); code != 0 {
				t.Fatalf("exit = %d, want 0", code)
			}
			var got map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("not JSON: %v\n%s", err, stdout.String())
			}
		})
	}
}

// The update usage line put the id before the flags, but Go's flag parser
// stops at the first positional, so `webhooks update <id> --app x
// --target-url y` printed usage on production-us rc.251. Every positional
// webhooks subcommand accepts flags on either side of its ids.
func TestCmdWebhooks_IDBeforeFlags(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"` + webhookTestID + `"}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	for _, tc := range []struct {
		name string
		run  func() int
		want string
	}{
		{"update", func() int {
			return main.CmdWebhooksUpdate([]string{webhookTestID, "--app", "demo", "--target-url", "https://example.com/hook"})
		}, "PATCH /v1/apps/demo/webhooks/" + webhookTestID},
		{"info", func() int { return main.CmdWebhookInfo([]string{webhookTestID, "--app", "demo"}) }, "GET /v1/apps/demo/webhooks/" + webhookTestID},
		{"rm", func() int { return main.CmdWebhooksRm([]string{webhookTestID, "--app", "demo"}) }, "DELETE /v1/apps/demo/webhooks/" + webhookTestID},
	} {
		got = nil
		if code := tc.run(); code != 0 {
			t.Fatalf("%s with the id first = %d, want 0", tc.name, code)
		}
		if len(got) != 1 || !strings.HasPrefix(got[0], tc.want) {
			t.Fatalf("%s requests = %q, want %s", tc.name, got, tc.want)
		}
		if tc.name == "update" && !strings.Contains(got[0], "https://example.com/hook") {
			t.Fatalf("update dropped --target-url after the id: %q", got[0])
		}
	}
}
