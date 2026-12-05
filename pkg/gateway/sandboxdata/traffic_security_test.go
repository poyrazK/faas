package sandboxdata_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
)

// admitRecorder is a Handler.Admit that records its calls, stamps a marker
// header and, when refuse is set, answers 503 instead.
type admitRecorder struct {
	mu       sync.Mutex
	accounts []string
	released int
	refuse   bool
}

func (a *admitRecorder) admit(ctx context.Context, w http.ResponseWriter, _ *http.Request, accountID string) (context.Context, func(), bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.accounts = append(a.accounts, accountID)
	if a.refuse {
		w.WriteHeader(http.StatusServiceUnavailable)
		return nil, nil, false
	}
	w.Header().Set("X-Faas-Traffic-Security", "v1;test-"+accountID)
	return ctx, func() {
		a.mu.Lock()
		a.released++
		a.mu.Unlock()
	}, true
}

// ADR-570: the public hop refuses a successful compute-owned answer without
// a security snapshot, so a verified call is enrolled under its session's
// account once, its answer stamped, and the enrollment released after it.
func TestVerifiedCallIsEnrolledUnderItsAccount(t *testing.T) {
	rec := &admitRecorder{}
	f := newFixture(t, func(h *sandboxdata.Handler) { h.Admit = rec.admit })
	res := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, placed()), strings.NewReader(`{"cmd":"echo hi"}`))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", res.Code, res.Body)
	}
	if got := res.Header().Get("X-Faas-Traffic-Security"); got != "v1;test-acct-1" {
		t.Fatalf("security snapshot header = %q", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.accounts) != 1 || rec.accounts[0] != "acct-1" || rec.released != 1 {
		t.Fatalf("admit calls = %v, releases = %d", rec.accounts, rec.released)
	}
}

// A refused enrollment answers before the call reaches the node.
func TestRefusedEnrollmentStopsTheCall(t *testing.T) {
	rec := &admitRecorder{refuse: true}
	f := newFixture(t, func(h *sandboxdata.Handler) { h.Admit = rec.admit })
	res := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, placed()), strings.NewReader(`{"cmd":"echo hi"}`))
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body %s", res.Code, res.Body)
	}
	if n := len(f.vmmd.requests()); n != 0 {
		t.Fatalf("a refused call reached the node %d times", n)
	}
}

// Calls that fail verification are never enrolled: their 404 passes the
// public hop unstamped.
func TestUnverifiedCallIsNotEnrolled(t *testing.T) {
	rec := &admitRecorder{}
	f := newFixture(t, func(h *sandboxdata.Handler) { h.Admit = rec.admit })
	if res := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-2/files:stat?path=a", f.token(t, placed()), nil); res.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body %s", res.Code, res.Body)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.accounts) != 0 {
		t.Fatalf("admit calls = %v", rec.accounts)
	}
}

// Revoking the account ends the call: the context Admit returns is the one
// the request runs on.
func TestRevocationEndsTheRequestContext(t *testing.T) {
	revoked := errors.New("account revoked")
	var seen context.Context
	f := newFixture(t, func(h *sandboxdata.Handler) {
		h.Admit = func(ctx context.Context, _ http.ResponseWriter, r *http.Request, _ string) (context.Context, func(), bool) {
			actx, cancel := context.WithCancelCause(ctx)
			cancel(revoked)
			seen = r.Context()
			return actx, func() {}, true
		}
	})
	_ = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, placed()), strings.NewReader(`{"cmd":"echo hi"}`))
	if seen == nil || !errors.Is(context.Cause(seen), revoked) {
		t.Fatalf("request context cause = %v, want the revocation", context.Cause(seen))
	}
}
