package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261109120000 — `gregale account email verify LINK|TOKEN` spends the
// mailed link with the CLI's own key, so an agent with only a mailbox
// finishes signup without a browser. The whole link or the bare token work;
// with no argument it still mails a new link.
func TestCmdAccountEmailVerifyConfirm(t *testing.T) {
	var got []string
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/auth/verify-email/confirm":
			var req api.EmailVerificationConfirmRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			got = append(got, req.Token)
			_ = json.NewEncoder(w).Encode(api.EmailVerificationConfirmResponse{Status: "verified", Email: "agent@example.com"})
		case "POST /v1/auth/verify-email/resend":
			got = append(got, "resend")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.EmailVerificationResendResponse{Status: "sent"})
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})

	for _, arg := range []string{"https://api.gregale.dev/v1/auth/verify-email?token=tok_A-1", "tok_B-2"} {
		if code := main.CmdAccount([]string{"email", "verify", arg}); code != 0 {
			t.Fatalf("verify %q exit = %d", arg, code)
		}
	}
	if code := main.CmdAccount([]string{"email", "verify"}); code != 0 {
		t.Fatalf("resend exit = %d", code)
	}
	if want := []string{"tok_A-1", "tok_B-2", "resend"}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("server saw %q, want %q", got, want)
	}
	if out := stdout.String(); !strings.Contains(out, "agent@example.com verified") || !strings.Contains(out, "Verification link sent") {
		t.Fatalf("stdout = %q", out)
	}

	for _, bad := range []string{"https://api.gregale.dev/v1/apps?token=x", "https://api.gregale.dev/v1/auth/verify-email", "a b"} {
		if code := main.CmdAccount([]string{"email", "verify", bad}); code == 0 {
			t.Errorf("verify %q exit = 0, want failure", bad)
		}
	}
	if len(got) != 3 {
		t.Errorf("bad links reached the server: %q", got[3:])
	}
}
