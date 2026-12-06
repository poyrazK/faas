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

// adr: 20261109120000 — `gregale account email verify LINK|TOKEN` spends the
// mailed link with the CLI's own key, so an agent with only a mailbox
// finishes signup without a browser. The whole link (with or without its
// scheme) or the bare token work, including a token starting with "-"; with
// no argument it still mails a new link.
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

	base := os.Getenv("FAAS_API")
	dashToken := "-" + strings.Repeat("A", 42) // base64url tokens can start with "-"
	for _, args := range [][]string{
		{base + "/v1/auth/verify-email?token=tok_A-1"},
		{strings.TrimPrefix(base, "http://") + "/v1/auth/verify-email?token=tok_C"}, // link shown without its scheme
		{"tok_B-2"},
		{dashToken},
		{"--", "-short"},
	} {
		if code := main.CmdAccount(append([]string{"email", "verify"}, args...)); code != 0 {
			t.Fatalf("verify %q exit = %d", args, code)
		}
	}
	if code := main.CmdAccount([]string{"email", "verify"}); code != 0 {
		t.Fatalf("resend exit = %d", code)
	}
	want := []string{"tok_A-1", "tok_C", "tok_B-2", dashToken, "-short", "resend"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("server saw %q, want %q", got, want)
	}
	if out := stdout.String(); !strings.Contains(out, "agent@example.com verified") || !strings.Contains(out, "Verification link sent") {
		t.Fatalf("stdout = %q", out)
	}

	// Another Gregale's link (prod while the CLI points elsewhere) never
	// leaves the machine, nor do links without a token or flag-like words.
	for _, bad := range []string{"https://api.gregale.dev/v1/auth/verify-email?token=x", base + "/v1/apps?token=x",
		base + "/v1/auth/verify-email", "a b", "-x"} {
		if code := main.CmdAccount([]string{"email", "verify", bad}); code == 0 {
			t.Errorf("verify %q exit = 0, want failure", bad)
		}
	}
	if len(got) != len(want) {
		t.Errorf("bad links reached the server: %q", got[len(want):])
	}
}

// adr: 20261109120000 — mails link to the platform domain while the CLI
// talks to its api. host; both are the same Gregale, as are loopback names
// of a local apid. Other environments (staging subdomains either way) and
// look-alike hosts are not.
func TestSameGregaleVerificationLinkHost(t *testing.T) {
	for _, tc := range []struct {
		link, base string
		want       bool
	}{
		{"gregale.dev", "https://api.gregale.dev", true},
		{"api.gregale.dev", "https://api.gregale.dev", true},
		{"www.gregale.dev", "https://api.gregale.dev", true},
		{"api.staging.gregale.dev", "https://api.gregale.dev", false},
		{"staging.gregale.dev", "https://api.gregale.dev", false},
		{"localhost", "http://127.0.0.1:8080", true},
		{"::1", "http://localhost:8080", true},
		{"10.0.0.5", "http://127.0.0.1:8080", false},
		{"GREGALE.dev", "https://api.gregale.dev", true},
		{"127.0.0.1", "http://127.0.0.1:8080", true},
		{"gregale.dev", "https://api.staging.gregale.dev", false},
		{"evilgregale.dev", "https://api.gregale.dev", false},
		{"gregale.dev.evil.example", "https://api.gregale.dev", false},
		{"gregale.dev", "not a url", false},
	} {
		if got := main.SameGregale(tc.link, tc.base); got != tc.want {
			t.Errorf("SameGregale(%q, %q) = %v, want %v", tc.link, tc.base, got, tc.want)
		}
	}
}
