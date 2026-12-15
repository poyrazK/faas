package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

var confirmVerifyTokenPattern = regexp.MustCompile(`/v1/auth/verify-email\?token=([A-Za-z0-9_-]+)`)

func confirmBody(token string) string { return `{"token":"` + token + `"}` }

// A CLI or agent spends the mailed link with the account's own key, no
// browser (ADR 20261109120000 equivalence). Another account's key cannot
// spend it: the squatter case stays closed and the token stays usable.
func TestConfirmEmailVerificationWithKey(t *testing.T) {
	srv, mailer, store := apidserver.V1AuthTestHarness(t)
	h := srv.Handler()
	const path = "/v1/auth/verify-email/confirm"

	ownerKey := flowSignup(t, h, "agent-owner@example.com", "owner-password-123!")
	srv.WaitPasswordResetMail()
	token := flowLastToken(t, mailer, confirmVerifyTokenPattern)
	otherKey := flowSignup(t, h, "agent-other@example.com", "other-password-123!")
	srv.WaitPasswordResetMail()

	if rec := flowBearer(h, http.MethodPost, path, otherKey, confirmBody(token)); rec.Code != http.StatusForbidden {
		t.Fatalf("other account's key = %d %s, want 403", rec.Code, rec.Body.String())
	}
	if acct, err := store.AccountByEmail(t.Context(), "agent-owner@example.com"); err != nil || acct.EmailVerified() {
		t.Fatalf("owner verified by another account's key (err %v)", err)
	}
	if rec := flowBearer(h, http.MethodPost, path, ownerKey, `{"token":"not-a-token"}`); rec.Code != http.StatusGone ||
		!strings.Contains(rec.Body.String(), api.CodeVerificationLinkInvalid) {
		t.Fatalf("malformed token = %d %s, want 410", rec.Code, rec.Body.String())
	}
	if rec := flowBearer(h, http.MethodPost, path, ownerKey, `not json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body = %d %s, want 400", rec.Code, rec.Body.String())
	}

	rec := flowBearer(h, http.MethodPost, path, ownerKey, confirmBody(token))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"verified"`) {
		t.Fatalf("owner confirm = %d %s, want 200 verified", rec.Code, rec.Body.String())
	}
	if acct, err := store.AccountByEmail(t.Context(), "agent-owner@example.com"); err != nil || !acct.EmailVerified() {
		t.Fatalf("owner not verified (err %v)", err)
	}
	if rec := flowBearer(h, http.MethodPost, path, ownerKey, confirmBody(token)); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "already_verified") {
		t.Fatalf("second confirm = %d %s, want 200 already_verified", rec.Code, rec.Body.String())
	}
}

// Past the 30-day grace the key is restricted, but confirming stays open:
// it is the way out of the restriction.
func TestConfirmEmailVerificationOverdue(t *testing.T) {
	srv, mailer, store := apidserver.V1AuthTestHarness(t)
	h := srv.Handler()
	key := flowSignup(t, h, "agent-late@example.com", "late-password-123!")
	srv.WaitPasswordResetMail()
	token := flowLastToken(t, mailer, confirmVerifyTokenPattern)
	late, err := store.AccountByEmail(t.Context(), "agent-late@example.com")
	if err != nil {
		t.Fatal(err)
	}
	srv.SetVerificationClock(func() time.Time { return apidserver.VerificationDeadline(late).Add(time.Hour) })
	if code := flowBearer(h, http.MethodGet, "/v1/apps", key, "").Code; code != http.StatusForbidden {
		t.Fatalf("overdue /v1/apps = %d, want 403", code)
	}
	if rec := flowBearer(h, http.MethodPost, "/v1/auth/verify-email/confirm", key, confirmBody(token)); rec.Code != http.StatusOK {
		t.Fatalf("overdue confirm = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if code := flowBearer(h, http.MethodGet, "/v1/apps", key, "").Code; code != http.StatusOK {
		t.Errorf("after confirm /v1/apps = %d, want 200", code)
	}
}

// A link mailed by another Gregale (staging while the CLI talks to prod) is
// refused with its own code and stays usable; a link from this server's
// own host goes through.
func TestConfirmEmailVerificationOtherServerLink(t *testing.T) {
	srv, mailer, store := apidserver.V1AuthTestHarness(t)
	h := srv.Handler()
	const path = "/v1/auth/verify-email/confirm"
	key := flowSignup(t, h, "agent-env@example.com", "env-password-123!")
	srv.WaitPasswordResetMail()
	token := flowLastToken(t, mailer, confirmVerifyTokenPattern)

	body := func(host string) string { return `{"token":"` + token + `","link_host":"` + host + `"}` }
	for _, host := range []string{"staging.example.com", "example.com.evil.test", "localhost"} {
		rec := flowBearer(h, http.MethodPost, path, key, body(host))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeVerificationLinkOtherServer) {
			t.Fatalf("link from %s = %d %s, want 409 %s", host, rec.Code, rec.Body.String(), api.CodeVerificationLinkOtherServer)
		}
	}
	if acct, err := store.AccountByEmail(t.Context(), "agent-env@example.com"); err != nil || acct.EmailVerified() {
		t.Fatalf("verified by another server's link (err %v)", err)
	}
	// The mail outbox builds links on its own origin; that host is this
	// server's too.
	srv.SetVerificationLinkOrigin("https://api.example.com")
	if rec := flowBearer(h, http.MethodPost, path, key, body("api.example.com")); rec.Code != http.StatusOK {
		t.Fatalf("outbox origin link host = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// Only token refusals charge the per-IP bucket shared with /v1/auth/login:
// a key without full access (refused by the scope check) retried by a CI
// fleet behind one NAT must not lock that NAT out of signing in, while
// dead tokens still do.
func TestConfirmEmailVerificationLimiterCountsTokenRefusalsOnly(t *testing.T) {
	srv, _, store := apidserver.V1AuthTestHarness(t)
	h := srv.Handler()
	const path = "/v1/auth/verify-email/confirm"
	_, admin := flowAccountKey(t, store, "agent-nat@example.com", true)
	rec := flowBearer(h, http.MethodPost, "/v1/keys", admin, `{"label":"ci","scopes":["deploy:write"]}`)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create key = %d %s", rec.Code, rec.Body.String())
	}
	var minted struct {
		Plaintext string `json:"plaintext"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &minted); err != nil || minted.Plaintext == "" {
		t.Fatalf("minted key %s: %v", rec.Body.String(), err)
	}
	login := func() int {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(`{"email":"nobody@example.com","password":"wrong-password-123!"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "gregale-cli/0.1.0")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req) // same RemoteAddr as flowBearer
		return rec.Code
	}
	for range 15 {
		if code := flowBearer(h, http.MethodPost, path, minted.Plaintext, confirmBody("x")).Code; code != http.StatusForbidden {
			t.Fatalf("deploy-scoped key = %d, want 403 from the scope check", code)
		}
	}
	if code := login(); code == http.StatusTooManyRequests {
		t.Fatal("scope refusals on the confirm route used up the /login bucket")
	}

	// Control: dead tokens are charged and do exhaust it.
	_, unverified := flowAccountKey(t, store, "agent-nat-2@example.com", false)
	for range 15 {
		flowBearer(h, http.MethodPost, path, unverified, confirmBody(strings.Repeat("A", 43)))
	}
	if code := login(); code != http.StatusTooManyRequests {
		t.Fatalf("after 15 dead tokens /login = %d, want 429", code)
	}
}
