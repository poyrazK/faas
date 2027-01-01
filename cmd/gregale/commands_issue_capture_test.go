package main_test

// adr: 20261223211542

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestIssueCaptureCommand(t *testing.T) {
	var capture *api.IssueAutomaticCapture
	var patched []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/payments/issues":
			_ = json.NewEncoder(w).Encode(api.ListIssuesResponse{Items: []api.Issue{{ID: "one", State: "open", Title: "HTTP 500 on GET /"}}, AutomaticCapture: capture})
		case "PATCH /v1/apps/payments":
			var in api.UpdateAppRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.IssueCapture == nil {
				t.Errorf("patch: %+v %v", in, err)
				return
			}
			patched = append(patched, *in.IssueCapture)
			_ = json.NewEncoder(w).Encode(api.AppResponse{EffectiveLimits: api.AppEffectiveLimits{IssueCapture: *in.IssueCapture}})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	previousOut, previousJSON := (*main.OsStdout), (*main.JsonOutput)
	var out bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &out, false
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = previousOut, previousJSON })
	run := func(want int, args ...string) string {
		t.Helper()
		out.Reset()
		if got := main.CmdIssues(append(args, "--app", "payments")); got != want {
			t.Fatalf("%v: exit %d, want %d: %s", args, got, want, out.String())
		}
		return out.String()
	}

	const hint = "gregale debug issue capture enable --app payments"
	if got := run(0, "list"); strings.Contains(got, hint) {
		t.Fatalf("suggested where capture is not available: %s", got)
	}
	run(1, "capture", "enable")
	if len(patched) != 0 {
		t.Fatalf("enable changed an app that cannot use capture: %v", patched)
	}

	capture = &api.IssueAutomaticCapture{Suggested: true}
	if got := run(0, "list"); !strings.Contains(got, hint) {
		t.Fatalf("no suggestion: %s", got)
	}
	if got := run(0, "capture", "get"); !strings.Contains(got, "is off") {
		t.Fatalf("get: %s", got)
	}
	if got := run(0, "capture", "enable"); !strings.Contains(got, "Deploy the app") {
		t.Fatalf("enable: %s", got)
	}
	(*main.JsonOutput) = true
	if got := run(0, "capture", "disable"); !strings.Contains(got, `"setting": "off"`) && !strings.Contains(got, `"setting":"off"`) {
		t.Fatalf("disable: %s", got)
	}
	if strings.Join(patched, ",") != "auto,off" {
		t.Fatalf("patched %v", patched)
	}
	run(1, "capture", "sometimes")
}
