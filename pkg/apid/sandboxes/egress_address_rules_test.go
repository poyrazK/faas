// adr: 20261211105334 §1–§2 — web-mode rules may name a port or a public
// IPv4 range, only with the switch on, on paid plans, never through a
// customer egress proxy, and inside a non-empty account policy on the same
// port.
package sandboxes_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func free() state.Account { return state.Account{ID: account, Plan: api.PlanFree} }

func createWith(t *testing.T, f *fixture, acct state.Account, body string) (int, api.Problem, api.Sandbox) {
	t.Helper()
	var raw map[string]any
	code := f.call(t, f.h.Create, acct, http.MethodPost, "/v1/sandboxes", body, "", &raw)
	var p api.Problem
	if code >= 300 {
		p.Code, _ = raw["code"].(string)
		p.Detail, _ = raw["detail"].(string)
		return code, p, api.Sandbox{}
	}
	return code, p, api.Sandbox{ID: raw["id"].(string)}
}

func TestAddressRulesNeedTheirSwitch(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy = true, true
	body := `{"preset":"codex","network":{"mode":"web","allow":["db.example.com:5432"]}}`
	if code, p, _ := createWith(t, f, pro(), body); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("switch off = %d %+v", code, p)
	}
	f.h.EgressAddressRules = true
	if code, p, _ := createWith(t, f, pro(), body); code >= 300 {
		t.Fatalf("switch on = %d %+v", code, p)
	}
	if !slices.Equal(f.store.admitted.EgressAllow, []string{"db.example.com:5432"}) {
		t.Fatalf("admitted %+v", f.store.admitted.EgressAllow)
	}
}

func TestAddressRulesCanonicalAndRefused(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.EgressAddressRules = true, true, true
	code, p, _ := createWith(t, f, pro(), `{"preset":"codex","network":{"mode":"web",`+
		`"allow":["203.0.113.7:22","203.0.113.0/24","example.com","example.com:8443"],"deny":["198.51.100.0/24","bad.example.com"]}}`)
	if code >= 300 {
		t.Fatalf("create = %d %+v", code, p)
	}
	if got := f.store.admitted.EgressAllow; !slices.Equal(got, []string{"203.0.113.0/24", "203.0.113.7/32:22", "example.com", "example.com:8443"}) {
		t.Fatalf("allow %v", got)
	}
	if got := f.store.admitted.EgressDeny; !slices.Equal(got, []string{"198.51.100.0/24", "bad.example.com"}) {
		t.Fatalf("deny %v", got)
	}
	for name, body := range map[string]string{
		"private range":     `{"allow":["10.1.0.0/16:5432"]}`,
		"metadata":          `{"allow":["169.254.169.254:80"]}`,
		"loopback":          `{"allow":["127.0.0.1:8080"]}`,
		"cgnat overlap":     `{"allow":["100.0.0.0/9"]}`,
		"too wide":          `{"allow":["203.0.0.0/15:22"]}`,
		"mail port":         `{"allow":["mx.example.com:587"]}`,
		"dns port":          `{"allow":["203.0.113.0/24:53"]}`,
		"deny port":         `{"deny":["example.com:22"]}`,
		"ipv6 range":        `{"allow":["[2001:db8::/48]:22"]}`,
		"host bits":         `{"allow":["203.0.113.5/24"]}`,
		"multicast":         `{"allow":["224.0.0.0/16"]}`,
		"port out of range": `{"allow":["example.com:70000"]}`,
	} {
		body = `{"preset":"codex","network":{"mode":"web",` + strings.TrimPrefix(body, "{")
		if code, p, _ := createWith(t, f, pro(), body); code != http.StatusBadRequest || p.Code != api.CodeValidation {
			t.Errorf("%s = %d %+v", name, code, p)
		}
	}
}

// Free sessions are refused earlier (SandboxMaxLifetimeSec); the account
// policy is where a Free account could write such a rule.
func TestAddressRulesPaidPlansOnly(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.EgressAddressRules = true, true, true
	var prob api.Problem
	if code := f.call(t, f.h.PutEgressPolicy, free(), http.MethodPut, "/v1/sandbox-egress-policy",
		`{"allow":["example.com:5432"]}`, "", &prob); code != http.StatusForbidden || prob.Code != api.CodeAgentLimit ||
		!strings.Contains(prob.Detail, "SandboxEgressAddressRules") {
		t.Fatalf("free account policy = %d %+v", code, prob)
	}
	var p api.SandboxEgressPolicy
	if code := f.call(t, f.h.PutEgressPolicy, free(), http.MethodPut, "/v1/sandbox-egress-policy",
		`{"allow":["example.com"]}`, "", &p); code != http.StatusOK {
		t.Fatalf("free domain policy = %d", code)
	}
	hobby := state.Account{ID: account, Plan: api.PlanHobby}
	if code := f.call(t, f.h.PutEgressPolicy, hobby, http.MethodPut, "/v1/sandbox-egress-policy",
		`{"allow":["example.com:5432"]}`, "", &p); code != http.StatusOK {
		t.Fatalf("hobby = %d", code)
	}
}

func TestAddressRulesBoundedByTheAccount(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.EgressAddressRules = true, true, true
	var p api.SandboxEgressPolicy
	if code := f.call(t, f.h.PutEgressPolicy, pro(), http.MethodPut, "/v1/sandbox-egress-policy",
		`{"allow":["example.com","example.com:5432","203.0.113.0/24:22"]}`, "", &p); code != http.StatusOK {
		t.Fatalf("put = %d", code)
	}
	for body, ok := range map[string]bool{
		`["db.example.com:5432"]`: true,
		`["203.0.113.128/25:22"]`: true,
		`["db.example.com:3306"]`: false,
		`["203.0.113.0/24"]`:      false,
		`["198.51.100.0/24:22"]`:  false,
		`["docs.example.com"]`:    true,
	} {
		code, prob, _ := createWith(t, f, pro(), `{"preset":"codex","network":{"mode":"web","allow":`+body+`}}`)
		if (code < 300) != ok {
			t.Errorf("%s = %d %+v", body, code, prob)
		}
	}
}

func TestAddressRulesRefusedWithAnEgressProxy(t *testing.T) {
	f, _ := proxyFixture(t)
	f.h.EgressPolicy, f.h.EgressAddressRules = true, true
	if code := f.call(t, f.h.CreateEgressProxy, pro(), http.MethodPost, "/v1/sandbox-egress-proxies",
		`{"name":"office","url":"http://proxy.example.com:3128","accept_aup":true}`, "", nil); code != http.StatusCreated {
		t.Fatalf("create proxy = %d", code)
	}
	code, p, _ := createWith(t, f, pro(), `{"preset":"codex","network":{"mode":"web","egress_proxy":"office","allow":["203.0.113.0/24:22"]}}`)
	if code != http.StatusBadRequest || !strings.Contains(p.Detail, "egress_proxy") {
		t.Fatalf("proxy with a range rule = %d %+v", code, p)
	}
	if code, p, _ := createWith(t, f, pro(), `{"preset":"codex","network":{"mode":"web","egress_proxy":"office","deny":["198.51.100.0/24"]}}`); code >= 300 {
		t.Fatalf("proxy with a deny range = %d %+v", code, p)
	}
}

func TestUpdateNetworkAddressRules(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	f.store.networkApplies = true
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["db.example.com:5432"]}}`, &p); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("switch off = %d %+v", code, p)
	}
	f.h.EgressAddressRules = true
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com","203.0.113.7:22"]}}`, &got); code != http.StatusOK ||
		!slices.Equal(got.Network.Allow, []string{"203.0.113.7/32:22", "github.com"}) {
		t.Fatalf("patch = %d %+v", code, got)
	}
	f.store.mu.Lock()
	f.store.netState(sb.ID).EgressProxied = true
	f.store.mu.Unlock()
	p = api.Problem{}
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["203.0.113.7:22"]}}`, &p); code != http.StatusBadRequest ||
		!strings.Contains(p.Detail, "egress_proxy") {
		t.Fatalf("proxied patch = %d %+v", code, p)
	}
}

// adr: 20261213134629 §7 — IPv6 ranges need FAAS_SANDBOX_EGRESS_IPV6 and
// stay inside global unicast space.
func TestAddressRulesIPv6NeedsItsSwitch(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.EgressAddressRules = true, true, true
	body := `{"preset":"codex","network":{"mode":"web","allow":["[2a00:1450:4001::/48]:22"],"deny":["2a00:1450:4001:800::/56"]}}`
	if code, p, _ := createWith(t, f, pro(), body); code != http.StatusBadRequest || p.Code != api.CodeValidation {
		t.Fatalf("switch off = %d %+v", code, p)
	}
	f.h.EgressIPv6 = true
	if code, p, _ := createWith(t, f, pro(), body); code >= 300 {
		t.Fatalf("switch on = %d %+v", code, p)
	}
	if got := f.store.admitted.EgressAllow; !slices.Equal(got, []string{"[2a00:1450:4001::/48]:22"}) {
		t.Fatalf("allow %v", got)
	}
	for name, rule := range map[string]string{
		"ula":        `"fd00::/48"`,
		"link-local": `"fe80::/64"`,
		"multicast":  `"ff02::/64"`,
		"nat64":      `"64:ff9b::/96"`,
		"6to4":       `"2002::/24"`,
		"too wide":   `"2a00::/12"`,
	} {
		body := `{"preset":"codex","network":{"mode":"web","allow":[` + rule + `]}}`
		if code, p, _ := createWith(t, f, pro(), body); code != http.StatusBadRequest || p.Code != api.CodeValidation {
			t.Errorf("%s = %d %+v", name, code, p)
		}
	}
}
