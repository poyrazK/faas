package sandboxpreview_test

import (
	"context"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// admitRecorder is a fake Admit: it stamps a snapshot, records the account
// and counts releases, or refuses with 503 when refuse is set.
type admitRecorder struct {
	refuse   bool
	accounts []string
	released atomic.Int32
}

func (a *admitRecorder) admit(ctx context.Context, w http.ResponseWriter, _ *http.Request, accountID string) (context.Context, func(), bool) {
	a.accounts = append(a.accounts, accountID)
	if a.refuse {
		http.Error(w, "traffic_revocation_unavailable", http.StatusServiceUnavailable)
		return nil, nil, false
	}
	w.Header().Set(gateway.TrafficSecurityHeader, "snapshot")
	return ctx, func() { a.released.Add(1) }, true
}

// adr: 570 — a preview answer is enrolled under the session's account and
// carries the gateway's snapshot, never the guest's copy, and the enrollment
// is released once the response is complete.
func TestPreviewAnswersCarryTheAccountsSnapshot(t *testing.T) {
	f := newFixture(t)
	rec := &admitRecorder{}
	f.h.Admit = rec.admit
	resp := f.do(t, host(8080, sandboxID), "/hi")
	if resp.Code != http.StatusOK || resp.Body.String() != "hello /hi" {
		t.Fatalf("public = %d %q", resp.Code, resp.Body.String())
	}
	<-f.seen
	if v := resp.Header().Values(gateway.TrafficSecurityHeader); len(v) != 1 || v[0] != "snapshot" {
		t.Fatalf("snapshot header = %q, want only the gateway's", v)
	}
	if len(rec.accounts) != 1 || rec.accounts[0] != account {
		t.Fatalf("admitted accounts = %v, want [%s]", rec.accounts, account)
	}
	if rec.released.Load() != 1 {
		t.Fatalf("releases = %d, want 1", rec.released.Load())
	}
}

// adr: 570 — the private port's token redirect is a successful answer too,
// so it is enrolled before it is written.
func TestPreviewTokenRedirectIsAdmitted(t *testing.T) {
	f := newFixture(t)
	rec := &admitRecorder{}
	f.h.Admit = rec.admit
	resp := f.do(t, host(3000, sandboxID), "/?"+url.Values{api.SandboxPreviewTokenParam: {f.token(t, sandboxID, 3000)}}.Encode())
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("redirect = %d %q", resp.Code, resp.Body.String())
	}
	if resp.Header().Get(gateway.TrafficSecurityHeader) != "snapshot" || len(rec.accounts) != 1 {
		t.Fatalf("redirect not admitted: header %q, accounts %v", resp.Header().Get(gateway.TrafficSecurityHeader), rec.accounts)
	}
}

// adr: 570 — a refused enrollment answers the refusal and never reaches the
// guest.
func TestPreviewRefusedAdmissionStopsTheRequest(t *testing.T) {
	f := newFixture(t)
	rec := &admitRecorder{refuse: true}
	f.h.Admit = rec.admit
	resp := f.do(t, host(8080, sandboxID), "/hi")
	if resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("refused = %d %q", resp.Code, resp.Body.String())
	}
	select {
	case r := <-f.seen:
		t.Fatalf("the guest saw %s", r.URL)
	default:
	}
}

// adr: 570 — an absent route or unexposed port is not enrolled: there is no
// session whose account it could be charged to.
func TestPreviewUnroutedHostsAreNotAdmitted(t *testing.T) {
	f := newFixture(t)
	rec := &admitRecorder{}
	f.h.Admit = rec.admit
	if resp := f.do(t, host(8080, otherID), "/"); resp.Code != http.StatusNotFound {
		t.Fatalf("absent = %d", resp.Code)
	}
	if resp := f.do(t, host(4000, sandboxID), "/"); resp.Code != http.StatusNotFound {
		t.Fatalf("unexposed = %d", resp.Code)
	}
	if len(rec.accounts) != 0 {
		t.Fatalf("admitted %v for unrouted hosts", rec.accounts)
	}
}

// adr: 570 — without Admit (tests, previews off) a guest's copy of the
// snapshot header is still dropped.
func TestPreviewDropsTheGuestsSnapshotHeader(t *testing.T) {
	f := newFixture(t)
	resp := f.do(t, host(8080, sandboxID), "/")
	if resp.Code != http.StatusOK || len(resp.Header().Values(gateway.TrafficSecurityHeader)) != 0 {
		t.Fatalf("= %d, snapshot header %q", resp.Code, resp.Header().Values(gateway.TrafficSecurityHeader))
	}
}
