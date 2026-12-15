package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// verifyTestToken is a token of the mailed shape (43 base64url characters).
func verifyTestToken(c byte) string { return strings.Repeat(string(c), 43) }

// adr: 20261109120000 — `gregale account email verify LINK|TOKEN` spends the
// mailed link with the CLI's own key, so an agent with only a mailbox
// finishes signup without a browser. The whole link (with or without its
// scheme), its path or the bare token work, including a token starting with
// "-" and one copied out of raw quoted-printable mail. The link's host goes
// to the server, which alone knows which host its mails link to; with no
// argument the command still mails a new link.
func TestCmdAccountEmailVerifyConfirm(t *testing.T) {
	var got []string
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/auth/verify-email/confirm":
			var req api.EmailVerificationConfirmRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			got = append(got, req.Token[:1]+"@"+req.LinkHost)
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

	base := os.Getenv("FAAS_API")
	dashToken := "-" + strings.Repeat("D", 42)
	for _, args := range [][]string{
		{base + "/v1/auth/verify-email?token=" + verifyTestToken('A')},
		{strings.TrimPrefix(base, "http://") + "/v1/auth/verify-email?token=" + verifyTestToken('C')}, // shown without its scheme
		{"/v1/auth/verify-email?token=" + verifyTestToken('P')},                                       // just the path
		{"https://gregale.dev/v1/auth/verify-email?token=3D" + verifyTestToken('Q')},                  // raw quoted-printable copy
		{verifyTestToken('B')},
		{dashToken},
		{"--", dashToken},
	} {
		if code := main.CmdAccount(append([]string{"email", "verify"}, args...)); code != 0 {
			t.Fatalf("verify %q exit = %d", args, code)
		}
	}
	if code := main.CmdAccount([]string{"email", "verify"}); code != 0 {
		t.Fatalf("resend exit = %d", code)
	}
	want := []string{"A@127.0.0.1", "C@127.0.0.1", "P@", "Q@gregale.dev", "B@", "-@", "-@", "resend"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("server saw %q, want %q", got, want)
	}
	if out := stdout.String(); !strings.Contains(out, "agent@example.com verified") || !strings.Contains(out, "Verification link sent") {
		t.Fatalf("stdout = %q", out)
	}

	// Links without a host or token, mangled tokens and flag-like words
	// never reach the server.
	for _, bad := range []string{
		"https:///v1/auth/verify-email?token=" + verifyTestToken('A'),
		base + "/v1/apps?token=" + verifyTestToken('A'),
		base + "/v1/auth/verify-email",
		base + "/v1/auth/verify-email?token=" + verifyTestToken('A')[:40],
		"tok_short", "a b", "-x", "--", "-short",
	} {
		if code := main.CmdAccount([]string{"email", "verify", bad}); code == 0 {
			t.Errorf("verify %q exit = 0, want failure", bad)
		}
	}
	if len(got) != len(want) {
		t.Errorf("bad links reached the server: %q", got[len(want):])
	}
	for _, help := range []string{"-h", "--help"} {
		if code := main.CmdAccount([]string{"email", "verify", help}); code != 0 {
			t.Errorf("verify %s exit = %d, want 0 (help)", help, code)
		}
	}
}
