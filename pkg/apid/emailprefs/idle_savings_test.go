package emailprefs_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/emailprefs"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	subject = "5b0f2a8e-1c3d-4e5f-8a9b-0c1d2e3f4a5b"
	token   = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
)

func serve(t *testing.T, h http.HandlerFunc, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// The email's link asks first, a one-click POST stops it, and the page
// after offers it back.
func TestIdleSavingsUnsubscribe(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	week := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	if err := mem.RecordIdleSavingDigest(ctx, subject, week, state.IdleSavingDigest{AppCount: 1, UnsubscribeTokenSHA256: state.IdleSavingDigestTokenHash(token)}); err != nil {
		t.Fatal(err)
	}
	h := &emailprefs.IdleSavings{Store: mem}
	link := emailprefs.UnsubscribePath + "?token=" + token

	w := serve(t, h.Confirm, http.MethodGet, link, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `action="/v1/email/idle-savings/unsubscribe?token=`+token+`"`) {
		t.Fatalf("confirm = %d %s", w.Code, w.Body)
	}
	if off, _ := mem.IdleSavingDigestOptedOut(ctx, subject); off {
		t.Fatal("GET opted out; scanners open links")
	}
	if w.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("headers = %v", w.Header())
	}

	w = serve(t, h.Unsubscribe, http.MethodPost, link, "List-Unsubscribe=One-Click")
	if off, _ := mem.IdleSavingDigestOptedOut(ctx, subject); w.Code != http.StatusOK || !off {
		t.Fatalf("one-click = %d, opted out %v", w.Code, off)
	}
	if !strings.Contains(w.Body.String(), emailprefs.ResubscribePath) {
		t.Fatalf("stopped page offers no way back: %s", w.Body)
	}

	w = serve(t, h.Resubscribe, http.MethodPost, emailprefs.ResubscribePath+"?token="+token, "")
	if off, _ := mem.IdleSavingDigestOptedOut(ctx, subject); w.Code != http.StatusOK || off {
		t.Fatalf("resubscribe = %d, opted out %v", w.Code, off)
	}
}

func TestIdleSavingsUnsubscribeRefusesUnknownTokens(t *testing.T) {
	h := &emailprefs.IdleSavings{Store: state.NewMemStore()}
	for _, target := range []string{
		emailprefs.UnsubscribePath,
		emailprefs.UnsubscribePath + "?token=short",
		emailprefs.UnsubscribePath + "?token=" + token + "&token=" + token,
		emailprefs.UnsubscribePath + "?token=" + token, // well formed, never sent
	} {
		if w := serve(t, h.Unsubscribe, http.MethodPost, target, ""); w.Code != http.StatusNotFound {
			t.Fatalf("POST %s = %d, want 404", target, w.Code)
		}
	}
	if w := serve(t, h.Confirm, http.MethodGet, emailprefs.UnsubscribePath+"?token=<script>", ""); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "<script>") {
		t.Fatalf("bad token page = %d %s", w.Code, w.Body)
	}
}
