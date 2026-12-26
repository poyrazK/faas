package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261021143000 — signup-set resolves plan names and sends the
// settings, signups lists sign-ups, and a missing display name never
// reaches the API.
func TestCmdConsumerSignup(t *testing.T) {
	t.Setenv("FAAS_API_MONETIZATION_ENABLED", "1") // adr: 20261018090210 — exercises released monetization
	var put api.PutConsumerSignupRequest
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/my-api/consumer-plans":
			_ = json.NewEncoder(w).Encode(api.APIConsumerPlanListResponse{Plans: []api.APIConsumerPlanResponse{{ID: "p-pro", Name: "pro"}}})
		case "PUT /v1/apps/my-api/consumer-signup":
			_ = json.NewDecoder(r.Body).Decode(&put)
			_ = json.NewEncoder(w).Encode(api.ConsumerSignupSettingsResponse{App: "my-api", Enabled: *put.Enabled, Provider: "stripe",
				PlanIDs: put.PlanIDs, KeyScopes: []string{"write", "billing"}, DisplayName: put.DisplayName, TrialDays: put.TrialDays,
				DailyLimit: 100, PageURL: "https://gregale.dev/v1/consumer-signup/my-api/page"})
		case "GET /v1/account/billing-connections/stripe":
			_ = json.NewEncoder(w).Encode(api.BillingConnectionResponse{Provider: "stripe", Collection: "charge"})
		case "GET /v1/account/billing-run-schedule":
			_ = json.NewEncoder(w).Encode(api.BillingRunScheduleResponse{Export: "stripe"})
		case "GET /v1/apps/my-api/consumer-signups":
			_ = json.NewEncoder(w).Encode(api.ConsumerSignupListResponse{Signups: []api.ConsumerSignupResponse{{ID: "s1", Email: "ada@example.com",
				Name: "Ada", Status: "completed", ConsumerID: "c1", CreatedAt: time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)}}})
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	if code := main.CmdConsumers([]string{"signup-set", "my-api", "--display-name", "Weather API", "--plans", "pro", "--trial-days", "14"}); code != 0 {
		t.Fatalf("signup-set exit %d", code)
	}
	if put.DisplayName != "Weather API" || len(put.PlanIDs) != 1 || put.PlanIDs[0] != "p-pro" || put.TrialDays != 14 || put.Enabled == nil || !*put.Enabled ||
		!strings.Contains(stdout.String(), "/v1/consumer-signup/my-api/page") {
		t.Fatalf("put = %+v, out = %s", put, stdout)
	}
	if code := main.CmdConsumers([]string{"signups", "my-api"}); code != 0 || !strings.Contains(stdout.String(), "ada@example.com") {
		t.Fatalf("signups exit %d, out = %s", code, stdout)
	}
	if code := main.CmdConsumers([]string{"signup-set", "my-api", "--plans", "pro"}); code == 0 {
		t.Fatal("signup-set without a display name succeeded")
	}
}

// signup-set tells a seller with paid plans when saved cards would never be
// charged, on stderr so --json output stays clean.
func TestCmdConsumerSignupNotesUnpaidSetup(t *testing.T) {
	t.Setenv("FAAS_API_MONETIZATION_ENABLED", "1")
	const drafts, unscheduled = "--collection charge", "billing-run schedule set --export stripe"
	for _, tc := range []struct {
		name       string
		set        api.ConsumerSignupSettingsResponse
		collection string // empty: the connection cannot be read
		export     string // empty: no schedule
		want       []string
	}{
		{name: "drafts and no schedule", set: api.ConsumerSignupSettingsResponse{Enabled: true, PlanIDs: []string{"p-free", "p-pro"}, FreePlanID: "p-free"},
			collection: "none", want: []string{drafts, unscheduled}},
		{name: "schedule without export", set: api.ConsumerSignupSettingsResponse{Enabled: true, PlanIDs: []string{"p-pro"}},
			collection: "send", export: "none", want: []string{unscheduled}},
		{name: "charging every month", set: api.ConsumerSignupSettingsResponse{Enabled: true, PlanIDs: []string{"p-pro"}},
			collection: "charge", export: "stripe"},
		{name: "connection unreadable", set: api.ConsumerSignupSettingsResponse{Enabled: true}, export: "stripe"},
		{name: "free plan only", set: api.ConsumerSignupSettingsResponse{Enabled: true, PlanIDs: []string{"p-free"}, FreePlanID: "p-free"}, collection: "none"},
		{name: "sign-up closed", set: api.ConsumerSignupSettingsResponse{PlanIDs: []string{"p-pro"}}, collection: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPut:
					_ = json.NewEncoder(w).Encode(tc.set)
				case strings.HasSuffix(r.URL.Path, "/billing-connections/stripe") && tc.collection != "":
					_ = json.NewEncoder(w).Encode(api.BillingConnectionResponse{Provider: "stripe", Collection: tc.collection})
				case strings.HasSuffix(r.URL.Path, "/billing-run-schedule") && tc.export != "":
					_ = json.NewEncoder(w).Encode(api.BillingRunScheduleResponse{Export: tc.export})
				default:
					api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "none"))
				}
			})
			oldErr := *main.OsStderr
			var stderr bytes.Buffer
			*main.OsStderr = &stderr
			t.Cleanup(func() { *main.OsStderr = oldErr })
			if code := main.CmdConsumers([]string{"signup-set", "my-api", "--display-name", "Weather API"}); code != 0 {
				t.Fatalf("exit %d: %s", code, &stderr)
			}
			for _, note := range []string{drafts, unscheduled} {
				if got, want := strings.Contains(stderr.String(), note), slices.Contains(tc.want, note); got != want {
					t.Errorf("note %q shown = %v, want %v; stderr: %s", note, got, want, &stderr)
				}
			}
			if strings.Contains(stdout.String(), "Note:") {
				t.Errorf("notes went to stdout: %s", stdout)
			}
		})
	}
}
