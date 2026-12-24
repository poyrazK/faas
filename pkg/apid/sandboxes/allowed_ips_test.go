// adr: 20261224140700 §2, §3, §6 — allowed_ips on a port, at create and on
// the live view: kept when left out, cleared when empty, within the plan's
// SandboxPreviewAllowedIPsMax, and refused until every gateway enforces it.
package sandboxes_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPortAllowedIPs(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	var p api.SandboxPort
	expose := func(acct state.Account, body string) (int, api.Problem) {
		return f.port(t, f.h.ExposePort, acct, http.MethodPost, sb.ID, "", body, &p)
	}
	if code, prob := expose(pro(), `{"port":3000,"allowed_ips":["203.0.113.7"]}`); code == http.StatusCreated || prob.Code != api.CodeSandboxUnsupported {
		t.Fatalf("while off = %d %+v", code, prob)
	}
	if code, prob := expose(pro(), `{"port":3000,"allowed_ips":[]}`); code != http.StatusCreated {
		t.Fatalf("clearing while off = %d %+v", code, prob)
	}
	f.h.PreviewAllowlist = true
	want := []string{"198.51.100.7/32", "203.0.113.0/24"}
	if code, prob := expose(pro(), `{"port":3000,"allowed_ips":["203.0.113.9/24","198.51.100.7"]}`); code != http.StatusCreated ||
		!slices.Equal(p.AllowedIPs, want) || p.PreviewToken == "" {
		t.Fatalf("expose = %d %+v %+v", code, p, prob)
	}
	// An SDK helper exposing the port again must not open it.
	if code, _ := expose(pro(), `{"port":3000,"visibility":"public"}`); code != http.StatusCreated || !slices.Equal(p.AllowedIPs, want) {
		t.Fatalf("exposed again = %d %+v; want the list kept", code, p)
	}
	var list api.SandboxPortList
	if code, _ := f.port(t, f.h.ListPorts, pro(), http.MethodGet, sb.ID, "", "", &list); code != http.StatusOK || len(list.Items) != 1 ||
		!slices.Equal(list.Items[0].AllowedIPs, want) {
		t.Fatalf("list = %d %+v", code, list)
	}
	for _, bad := range []string{`"0.0.0.0/0"`, `"office"`, `""`} {
		if code, _ := expose(pro(), `{"port":3000,"allowed_ips":[`+bad+`]}`); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", bad, code)
		}
	}
	max := api.SandboxPreviewAllowedIPsMax[api.PlanPro.PlanIndex()]
	ips := make([]string, 0, max+1)
	for i := range max + 1 {
		ips = append(ips, fmt.Sprintf(`"203.0.113.%d"`, i))
	}
	if code, prob := expose(pro(), `{"port":3000,"allowed_ips":[`+strings.Join(ips, ",")+`]}`); code == http.StatusCreated || prob.Code != api.CodeAgentLimit {
		t.Fatalf("past the plan's ranges = %d %+v", code, prob)
	}
	if code, _ := expose(pro(), `{"port":3000,"allowed_ips":[]}`); code != http.StatusCreated || len(p.AllowedIPs) != 0 {
		t.Fatalf("clear = %d %+v", code, p)
	}
}

func TestCreateWithPortAllowedIPs(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain, f.h.PreviewAllowlist = previewDomain, true
	if _, code := f.create(t, pro(), `{"preset":"codex","ports":[{"port":3000,"allowed_ips":["203.0.113.7"]}]}`); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	ports := f.store.admitted.Ports
	if len(ports) != 1 || !slices.Equal(ports[0].AllowedIPs, []string{"203.0.113.7/32"}) {
		t.Fatalf("admitted ports %+v", ports)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","ports":[{"port":3000,"allowed_ips":["office"]}]}`); code != http.StatusBadRequest {
		t.Fatalf("a bad range at create = %d, want 400", code)
	}
}

func TestLiveViewAllowedIPs(t *testing.T) {
	f := liveFixture(t)
	f.h.PreviewAllowlist = true
	if code, _, prob := f.live(t, pro(), "sbx-agent", `{"allowed_ips":["203.0.113.7"]}`); code != http.StatusCreated {
		t.Fatalf("live = %d %+v", code, prob)
	}
	// A second link without a list keeps the first one's.
	if code, _, prob := f.live(t, pro(), "sbx-agent", `{"control":true}`); code != http.StatusCreated {
		t.Fatalf("live again = %d %+v", code, prob)
	}
	if ports := f.store.ports["sbx-agent"]; len(ports) != 1 || !slices.Equal(ports[0].AllowedIPs, []string{"203.0.113.7/32"}) {
		t.Fatalf("ports %+v", ports)
	}
}

// policyStore is fakeStore with the account policies' store.
type policyStore struct {
	*fakeStore
	list []string
	puts int
}

func (s *policyStore) SandboxPreviewPolicy(context.Context, string) ([]string, error) {
	return s.list, nil
}

func (s *policyStore) PutSandboxPreviewPolicy(_ context.Context, _ string, list []string) ([]string, error) {
	s.list, s.puts = list, s.puts+1
	return list, nil
}

func TestPreviewPolicy(t *testing.T) {
	f := newFixture(t)
	store := &policyStore{fakeStore: f.store}
	f.h.Store, f.h.PreviewDomain = store, previewDomain
	put := func(acct state.Account, body string) (int, string) {
		w := httptest.NewRecorder()
		f.h.PutPreviewPolicy(w, httptest.NewRequest(http.MethodPut, "/v1/sandbox-preview-policy", strings.NewReader(body)), acct)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	if code, body := put(pro(), `{"allowed_ips":["203.0.113.7"]}`); code == http.StatusOK || !strings.Contains(body, api.CodeSandboxUnsupported) {
		t.Fatalf("while off = %d %s", code, body)
	}
	f.h.PreviewAllowlist = true
	if code, body := put(pro(), `{"allowed_ips":["203.0.113.9/24"]}`); code != http.StatusOK || body != `{"allowed_ips":["203.0.113.0/24"]}` {
		t.Fatalf("put = %d %s", code, body)
	}
	for _, bad := range []string{`{}`, `{"allowed_ips":null}`, `{"allowed_ips":["0.0.0.0/0"]}`} {
		if code, body := put(pro(), bad); code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", bad, code, body)
		}
	}
	w := httptest.NewRecorder()
	f.h.GetPreviewPolicy(w, httptest.NewRequest(http.MethodGet, "/v1/sandbox-preview-policy", nil), pro())
	if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != `{"allowed_ips":["203.0.113.0/24"]}` || store.puts != 1 {
		t.Fatalf("get = %d %s after %d puts", w.Code, got, store.puts)
	}
	// An account that moved to Free may still clear its list, not set one.
	free := pro()
	free.Plan = api.PlanFree
	if code, body := put(free, `{"allowed_ips":["203.0.113.7"]}`); code == http.StatusOK || !strings.Contains(body, api.CodeAgentLimit) {
		t.Fatalf("Free put = %d %s", code, body)
	}
	if code, body := put(free, `{"allowed_ips":[]}`); code != http.StatusOK || body != `{"allowed_ips":[]}` {
		t.Fatalf("Free clear = %d %s", code, body)
	}
}
