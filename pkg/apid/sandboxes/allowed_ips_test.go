// adr: 20261224140700 §2, §3, §6 — allowed_ips on a port, at create and on
// the live view: kept when left out, cleared when empty, within the plan's
// SandboxPreviewAllowedIPsMax, and refused until every gateway enforces it.
package sandboxes_test

import (
	"fmt"
	"net/http"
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
