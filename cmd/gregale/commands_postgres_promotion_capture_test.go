package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresPromotionCapturePolicyCommand(t *testing.T) {
	const binding = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const webhook = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/orgs/acme/projects/shop/environments/production/postgres-query-capture" {
			t.Errorf("unexpected capture path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		policy := api.PostgresPromotionQueryCapturePolicy{EnvironmentID: "production-id"}
		if r.Method == http.MethodPut {
			var request api.SetPostgresPromotionQueryCapturePolicyRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.BindingID == nil {
				t.Errorf("missing explicit binding selection")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			policy.BindingID = *request.BindingID
			if request.RegressionAlert != nil {
				target, problem := request.RegressionAlert.Policy()
				if problem != nil {
					t.Errorf("invalid alert request: %v", problem)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if target.WebhookID != "" {
					policy.RegressionAlert = &target
				}
			}
			if policy.BindingID != "" {
				now := time.Now().UTC()
				policy.EnabledAt = &now
			}
		} else if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode(policy)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	for _, test := range []struct {
		action  string
		options []string
		alert   bool
	}{
		{action: "set"},
		{action: "set", options: []string{"--webhook", webhook, "--min-slowdown-percent", "40"}, alert: true},
		{action: "set", options: []string{"--disable-webhook"}},
		{action: "status"},
		{action: "disable"},
	} {
		action := test.action
		args := []string{"--org", "acme", "--json", "postgres", "promotion-capture", action, "--project", "shop", "--scope", "production"}
		if action == "set" {
			args = append(args, "--binding", binding)
			args = append(args, test.options...)
		}
		out.Reset()
		if code := run(args); code != 0 {
			t.Fatalf("%s exited %d: %s", action, code, out.String())
		}
		var got api.PostgresPromotionQueryCapturePolicy
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.EnvironmentID != "production-id" ||
			(action == "set" && got.BindingID != binding) || (action != "set" && got.BindingID != "") {
			t.Fatalf("%s returned %s: %v", action, out.String(), err)
		}
		if test.alert {
			if got.RegressionAlert == nil || got.RegressionAlert.WebhookID != webhook ||
				got.RegressionAlert.MinLatencyIncreasePercent != 40 || got.RegressionAlert.MinAddedExecutionMSPerMinute != 1000 {
				t.Fatalf("unexpected alert policy: %s", out.String())
			}
		} else if got.RegressionAlert != nil {
			t.Fatalf("unexpected alert policy: %s", out.String())
		}
	}
}

func TestPostgresPromotionCaptureCheckCommand(t *testing.T) {
	for _, status := range []string{"ready", "blocked", "waiting_for_samples"} {
		t.Run(status, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/acme/projects/shop/environments/production/postgres-query-capture" ||
					r.URL.Query().Get("check") != "true" {
					t.Errorf("unexpected readiness request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(api.PostgresPromotionQueryCapturePolicy{
					EnvironmentID: "production-id",
					Readiness:     &api.PostgresPromotionCaptureReadiness{Status: status},
				})
			}))
			t.Cleanup(server.Close)
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var out bytes.Buffer
			previous := osStdout
			osStdout = &out
			t.Cleanup(func() { osStdout = previous })
			exit := run([]string{"--org", "acme", "--json", "postgres", "promotion-capture", "check", "--project", "shop", "--scope", "production"})
			if (exit == 0) != (status == "ready") {
				t.Fatalf("status %s returned exit %d", status, exit)
			}
			var got api.PostgresPromotionQueryCapturePolicy
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Readiness == nil || got.Readiness.Status != status {
				t.Fatalf("readiness response %s: %v", out.String(), err)
			}
		})
	}
}
