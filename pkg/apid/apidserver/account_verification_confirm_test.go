package apidserver_test

import (
	"net/http"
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
