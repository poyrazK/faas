// adr: 20261206083500 §3, §4 — capture_bodies goes with a browser session on
// a plan with a body budget and is shown on reads; the capture reads record
// their own fields, and other kinds take none of them.
package sandboxes_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreateStoresCaptureBodies(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	sb, code := f.create(t, pro(), `{"preset":"codex","browser":true,"capture_bodies":true}`)
	if code != http.StatusCreated || !f.store.admitted.CaptureBodies || !sb.CaptureBodies {
		t.Fatalf("create = %d admitted %v view %v", code, f.store.admitted.CaptureBodies, sb.CaptureBodies)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || f.store.admitted.CaptureBodies {
		t.Fatalf("unset = %d admitted %v", code, f.store.admitted.CaptureBodies)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","capture_bodies":true}`); code != http.StatusBadRequest {
		t.Fatalf("capture_bodies without a browser = %d", code)
	}
	free := state.Account{ID: account, Plan: api.PlanFree}
	if _, code := f.create(t, free, `{"preset":"codex","browser":true,"capture_bodies":true}`); code == http.StatusCreated {
		t.Fatalf("capture_bodies on a plan without a body budget = %d", code)
	}
}

func TestCreateActionRecordsCaptureReads(t *testing.T) {
	f := actionsFixture(t)
	w, a := f.act(t, "sbx-web", `{"kind":"network","limit":20,"after":4,"url_contains":"api/","errors_only":true}`, "")
	if w.Code != http.StatusAccepted || a.Kind != "network" {
		t.Fatalf("network = %d %s", w.Code, w.Body)
	}
	got := f.store.apiActions[0].args.SandboxBrowserCapture
	if got != (api.SandboxBrowserCapture{Limit: 20, After: 4, URLContains: "api/", ErrorsOnly: true}) {
		t.Fatalf("recorded %+v", got)
	}
	if w, _ := f.act(t, "sbx-web", `{"kind":"har","path":"/workspace/a.har"}`, ""); w.Code != http.StatusAccepted ||
		f.store.apiActions[1].args.Path != "/workspace/a.har" {
		t.Fatalf("har = %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct{ name, body, detail string }{
		{"a capture field on another kind", `{"kind":"snapshot","limit":5}`, "network"},
		{"a screenshot of a read", `{"kind":"console","screenshot":true}`, "takes no screenshot"},
		{"a body without its entry", `{"kind":"network_body"}`, "needs the entry"},
		{"a har outside the workspace", `{"kind":"har","path":"/tmp/a.har"}`, "path must be"},
		{"a level not in the set", `{"kind":"console","level":"verbose"}`, "level must be"},
	} {
		w, _ := f.act(t, "sbx-web", tc.body, "")
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.detail) {
			t.Errorf("%s = %d %s, want 400 naming %q", tc.name, w.Code, w.Body, tc.detail)
		}
	}
}

// adr: 20261206083500 amendment 1 — a capture read refused at its own cap
// names SandboxBrowserCaptureReadsMax and the plan's number of them.
func TestCreateActionPastCaptureReadsNamesThem(t *testing.T) {
	f := actionsFixture(t)
	limit := api.SandboxBrowserCaptureReadsMax[api.PlanPro.PlanIndex()]
	f.store.actionErr = &agentstore.SandboxActionsFullError{Limit: limit, CaptureReads: true}
	w, _ := f.act(t, "sbx-web", `{"kind":"network"}`, "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "SandboxBrowserCaptureReadsMax") ||
		!strings.Contains(w.Body.String(), fmt.Sprintf(`"limit":%d`, limit)) {
		t.Fatalf("a capture read past its cap = %d %s", w.Code, w.Body.String())
	}
}

// adr: 20261208072512 §3 — a pdf action past its own cap names
// SandboxBrowserPDFsPerSessionMax and its number.
func TestCreateActionPastPDFsNamesThem(t *testing.T) {
	f := actionsFixture(t)
	limit := api.SandboxBrowserPDFsPerSessionMax
	f.store.actionErr = &agentstore.SandboxActionsFullError{Limit: limit, PDFs: true}
	w, _ := f.act(t, "sbx-web", `{"kind":"pdf"}`, "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "SandboxBrowserPDFsPerSessionMax") ||
		!strings.Contains(w.Body.String(), fmt.Sprintf(`"limit":%d`, limit)) {
		t.Fatalf("a pdf past its cap = %d %s", w.Code, w.Body.String())
	}
}

// adr: 20261128180713 §4 — allow_payment_frames goes with a browser session
// and is shown on reads.
func TestCreateStoresAllowPaymentFrames(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	sb, code := f.create(t, pro(), `{"preset":"codex","browser":true,"allow_payment_frames":true}`)
	if code != http.StatusCreated || !f.store.admitted.PaymentFrames || !sb.AllowPaymentFrames {
		t.Fatalf("create = %d admitted %v view %v", code, f.store.admitted.PaymentFrames, sb.AllowPaymentFrames)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || f.store.admitted.PaymentFrames {
		t.Fatalf("unset = %d admitted %v", code, f.store.admitted.PaymentFrames)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","allow_payment_frames":true}`); code != http.StatusBadRequest {
		t.Fatalf("allow_payment_frames without a browser = %d", code)
	}
}

// adr: 20261226130000 — signed_requests goes with a browser session on a paid
// plan, is shown on reads, and is refused while signing is switched off.
func TestCreateStoresSignedRequests(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	const body = `{"preset":"codex","browser":true,"signed_requests":true}`
	if _, code := f.create(t, pro(), body); code != http.StatusServiceUnavailable {
		t.Fatalf("switched off = %d", code)
	}
	f.h.BrowserSigning = true
	sb, code := f.create(t, pro(), body)
	if code != http.StatusCreated || !f.store.admitted.SignedRequests || !sb.SignedRequests {
		t.Fatalf("create = %d admitted %v view %v", code, f.store.admitted.SignedRequests, sb.SignedRequests)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || f.store.admitted.SignedRequests {
		t.Fatalf("unset = %d admitted %v", code, f.store.admitted.SignedRequests)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","signed_requests":true}`); code != http.StatusBadRequest {
		t.Fatalf("signed_requests without a browser = %d", code)
	}
	free := pro()
	free.Plan = api.PlanFree
	if _, code := f.create(t, free, body); code != http.StatusForbidden {
		t.Fatalf("on Free = %d", code)
	}
}
