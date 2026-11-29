// adr: 20261128180713 §1 — POST …/live exposes a browser session's live
// port privately and answers a link whose preview token names the mode;
// the live port is not exposed through the ports route; a plan without a
// live view, a session without a browser and an ended session are refused.
package sandboxes_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func liveFixture(t *testing.T) *fixture {
	f := actionsFixture(t)
	f.h.BrowserLive, f.h.PreviewDomain = true, previewDomain
	for i := range f.store.sessions {
		f.store.sessions[i].ExpiresAt = f.now.Add(time.Hour)
	}
	return f
}

func (f *fixture) live(t *testing.T, acct state.Account, id, body string) (int, api.SandboxLive, api.Problem) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/"+id+"/live", strings.NewReader(body))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	f.h.OpenLive(w, r, acct)
	var out api.SandboxLive
	var prob api.Problem
	_ = decode(w.Body.Bytes(), &out)
	_ = decode(w.Body.Bytes(), &prob)
	return w.Code, out, prob
}

func TestOpenLiveNamesTheModeInItsToken(t *testing.T) {
	f := liveFixture(t)
	for _, tc := range []struct {
		body, mode string
	}{{`{}`, sandboxtoken.PreviewModeView}, {`{"control":true}`, sandboxtoken.PreviewModeControl}} {
		code, l, prob := f.live(t, pro(), "sbx-agent", tc.body)
		if code != http.StatusCreated || l.Mode != tc.mode {
			t.Fatalf("%s: live = %d %+v %+v", tc.body, code, l, prob)
		}
		u, err := url.Parse(l.URL)
		if err != nil || u.Host != strconv.Itoa(api.SandboxBrowserLivePort)+"-sbx-agent."+previewDomain {
			t.Fatalf("live url %q", l.URL)
		}
		claims, err := f.signer.VerifyPreview(u.Query().Get(api.SandboxPreviewTokenParam), f.now)
		if err != nil || claims.Port != api.SandboxBrowserLivePort || claims.Mode != tc.mode || !claims.ExpiresAt.Equal(l.ExpiresAt) {
			t.Fatalf("%s: claims %+v, %v", tc.body, claims, err)
		}
	}
	ports := f.store.ports["sbx-agent"]
	if len(ports) != 1 || ports[0].Port != api.SandboxBrowserLivePort || ports[0].Visibility != api.SandboxPortPrivate {
		t.Fatalf("ports %+v; want the live port once, private", ports)
	}
}

// The live port is the session's own: a plan at its exposed ports still
// opens the live view.
func TestOpenLiveTakesNoExposedPort(t *testing.T) {
	f := liveFixture(t)
	for i := range api.SandboxExposedPortsMax[api.PlanPro.PlanIndex()] {
		f.store.ports = map[string][]agentstore.SandboxPort{"sbx-web": append(f.store.ports["sbx-web"],
			agentstore.SandboxPort{Port: 3000 + i, Visibility: api.SandboxPortPrivate})}
	}
	if code, _, prob := f.live(t, pro(), "sbx-web", `{}`); code != http.StatusCreated {
		t.Fatalf("live at the plan's ports = %d %+v", code, prob)
	}
}

func TestOpenLiveRefusals(t *testing.T) {
	f := liveFixture(t)
	f.store.sessions = append(f.store.sessions, agentstore.Sandbox{ID: "sbx-ended", AccountID: account, State: agentstore.SandboxClosed,
		Browser: true, ExpiresAt: f.now.Add(time.Hour)})
	free := state.Account{ID: account, Plan: api.PlanFree}
	for _, tc := range []struct {
		name string
		acct state.Account
		id   string
		want int
		code string
	}{
		{"no browser", pro(), "sbx-plain", http.StatusConflict, api.CodeSandboxNotBrowser},
		{"the Free plan", free, "sbx-web", http.StatusPaymentRequired, api.CodePlanFeatureGated},
		{"an ended session", pro(), "sbx-ended", http.StatusConflict, api.CodeSandboxEnded},
		{"no such session", pro(), "sbx-none", http.StatusNotFound, api.CodeSandboxNotFound},
	} {
		if code, _, prob := f.live(t, tc.acct, tc.id, `{}`); code != tc.want || prob.Code != tc.code {
			t.Errorf("%s = %d %q; want %d %q", tc.name, code, prob.Code, tc.want, tc.code)
		}
	}
	f.h.BrowserLive = false
	if _, _, prob := f.live(t, pro(), "sbx-web", `{}`); prob.Code != api.CodeSandboxUnsupported {
		t.Errorf("switched off = %q", prob.Code)
	}
}

func TestPortsRouteRefusesTheLivePort(t *testing.T) {
	f := liveFixture(t)
	for _, vis := range []string{"private", "public"} {
		body := `{"port":` + strconv.Itoa(api.SandboxBrowserLivePort) + `,"visibility":"` + vis + `"}`
		if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, "sbx-web", "", body, nil); code != http.StatusBadRequest ||
			prob.Code != api.CodeValidation {
			t.Errorf("%s live port = %d %q", vis, code, prob.Code)
		}
	}
}

// The live port's token carries its mode, so only POST …/live mints one:
// reading the port answers none (no control link without the live gates).
func TestGetPortMintsNoLiveToken(t *testing.T) {
	f := liveFixture(t)
	if code, _, prob := f.live(t, pro(), "sbx-web", `{}`); code != http.StatusCreated {
		t.Fatalf("live = %d %+v", code, prob)
	}
	var p api.SandboxPort
	if code, prob := f.port(t, f.h.GetPort, pro(), http.MethodGet, "sbx-web", strconv.Itoa(api.SandboxBrowserLivePort), "", &p); code != http.StatusOK ||
		p.PreviewToken != "" {
		t.Fatalf("get live port = %d %+v %+v; want it without a token", code, p, prob)
	}
}
