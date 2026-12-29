package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// protectedPromotionAPI is a server where the caller's key may not approve.
// Its review is approved after `pending` polls, or never when negative.
func protectedPromotionAPI(t *testing.T, pending int) (requests *[]string, bodies map[string]string) {
	t.Helper()
	requests, bodies = &[]string{}, map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/v1/projects/shop/environments/production/")
		*requests = append(*requests, path)
		raw, _ := io.ReadAll(r.Body)
		bodies[path] = string(raw)
		w.Header().Set("Content-Type", "application/json")
		answer := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		switch path {
		case "promotion-preview":
			answer(api.ProjectEnvironmentPromotionPreviewResponse{ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", CanPromote: true, ApprovalRequired: true, PromotionToken: "plan"})
		case "approvals":
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "A person must approve this environment", "not an API key"))
		case "approval-requests":
			w.WriteHeader(http.StatusCreated)
			answer(api.BrowserPromotionApprovalResponse{ReviewURL: "https://gregale.dev/cli-auth?approval=x", Ticket: "ticket", ExchangeCode: "code", ExpiresAt: time.Now().Add(300 * time.Millisecond).Format(time.RFC3339Nano)})
		case "approval-requests/exchange":
			if pending != 0 {
				pending--
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeBrowserApprovalPending, "Awaiting human review", "open the link"))
				return
			}
			answer(api.ProjectEnvironmentApprovalResponse{Environment: "production", TokenKind: "promotion", ApprovalToken: "granted"})
		case "promote":
			answer(api.ProjectEnvironmentPromotionResponse{PromotionID: "p1", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", Status: "succeeded"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_APID_URL", server.URL)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "test-token")
	return requests, bodies
}

func runPromotion(t *testing.T, wait bool, extra ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	previousOut, previousErr, previousWait, previousPoll := osStdout, osStderr, approvalWaitEnabled, promotionReviewPoll
	osStdout, osStderr, approvalWaitEnabled, promotionReviewPoll = &out, &errs, wait, 5*time.Millisecond
	defer func() {
		osStdout, osStderr, approvalWaitEnabled, promotionReviewPoll = previousOut, previousErr, previousWait, previousPoll
	}()
	code = cmdProjectsEnvironmentPromote(append([]string{"shop", "--from", "staging", "--to", "production", "--yes"}, extra...))
	return code, out.String(), errs.String()
}

func TestPromoteWaitsForAPersonToApprove(t *testing.T) {
	_, bodies := protectedPromotionAPI(t, 2)
	code, stdout, stderr := runPromotion(t, true, "--approval-timeout", "4h")
	if code != 0 || !strings.Contains(stderr, "https://gregale.dev/cli-auth?approval=x") || strings.Contains(stdout+stderr, "granted") {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	if !strings.Contains(bodies["approval-requests"], `"expires_in_seconds":14400`) || !strings.Contains(bodies["promote"], `"approval_token":"granted"`) {
		t.Fatalf("bodies = %v", bodies)
	}
}

func TestPromoteWithoutWaitingNamesTheWayToAsk(t *testing.T) {
	requests, _ := protectedPromotionAPI(t, 0)
	code, stdout, stderr := runPromotion(t, false)
	if code == 0 || !strings.Contains(stdout+stderr, "--wait-for-approval environment promote") || strings.Contains(strings.Join(*requests, " "), "approval-requests") {
		t.Fatalf("exit %d after %v\n%s%s", code, *requests, stdout, stderr)
	}
}

func TestPromoteStopsWhenNobodyApproves(t *testing.T) {
	requests, _ := protectedPromotionAPI(t, -1)
	code, stdout, stderr := runPromotion(t, true)
	if code == 0 || !strings.Contains(stdout+stderr, "nobody approved") || (*requests)[len(*requests)-1] == "promote" {
		t.Fatalf("exit %d after %v\n%s%s", code, *requests, stdout, stderr)
	}
}

func TestPromoteRejectsAnApprovalTimeoutOutOfRange(t *testing.T) {
	requests, _ := protectedPromotionAPI(t, 0)
	for _, value := range []string{"10s", "25h"} {
		if code, _, _ := runPromotion(t, true, "--approval-timeout", value); code == 0 || len(*requests) != 0 {
			t.Fatalf("%s: exit %d after %v", value, code, *requests)
		}
	}
}

func TestEnvironmentResumeCommand(t *testing.T) {
	f := authedFakeAPI(t, `{"promotion_id":"p1","project_slug":"shop","from_environment":"staging","to_environment":"production","status":"succeeded","updated_at":"2026-12-29T10:00:00Z"}`, http.StatusOK)
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	if code := cmdProjectsEnvironmentPromotionResume([]string{"shop", "p1", "--to", "production"}); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if f.sawMethod != http.MethodPost || !strings.HasSuffix(f.sawPath, "/promotions/p1/resume") || !strings.Contains(out.String(), "Promoted shop: staging -> production") {
		t.Fatalf("%s %s: %s", f.sawMethod, f.sawPath, out.String())
	}
	if code := cmdProjectsEnvironmentPromotionResume([]string{"shop", "p1"}); code == 0 {
		t.Fatal("resume without --to succeeded")
	}
}
