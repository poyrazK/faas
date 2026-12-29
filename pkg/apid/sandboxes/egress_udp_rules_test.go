// adr: 20261226104500 — apid admits UDP rules behind their switch, on paid
// plans, within the cap and the account's policy.
package sandboxes_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestUDPRules(t *testing.T) {
	body := func(allow ...string) string {
		return `{"preset":"codex","network":{"mode":"web","allow":["` + strings.Join(allow, `","`) + `"]}}`
	}
	fixture := func() *fixture {
		f := newFixture(t)
		f.h.WebNetwork, f.h.EgressPolicy, f.h.EgressAddressRules, f.h.EgressUDPRules = true, true, true, true
		return f
	}
	const rule = "203.0.113.7:3478/udp"
	f := fixture()
	if code, p, _ := createWith(t, f, pro(), body("example.com", rule)); code != http.StatusCreated ||
		!slices.Equal(f.store.admitted.EgressAllow, []string{"203.0.113.7/32:3478/udp", "example.com"}) {
		t.Fatalf("create = %d %+v %v", code, p, f.store.admitted.EgressAllow)
	}
	f = fixture()
	f.h.EgressUDPRules = false
	if code, p, _ := createWith(t, f, pro(), body(rule)); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Errorf("switch off = %d %+v", code, p)
	}
	if code, p, _ := createWith(t, f, pro(), body("203.0.113.7:3478")); code != http.StatusCreated {
		t.Errorf("the UDP switch closes TCP rules: %d %+v", code, p)
	}
	free := pro()
	free.Plan = api.PlanFree
	if code, _, _ := createWith(t, fixture(), free, body(rule)); code < 400 {
		t.Errorf("Free plan = %d", code)
	}
	var many []string
	for i := range api.SandboxEgressUDPRulesMax + 1 {
		many = append(many, fmt.Sprintf("203.0.113.7:%d/udp", 4000+i))
	}
	if code, _, _ := createWith(t, fixture(), pro(), body(many...)); code != http.StatusBadRequest {
		t.Errorf("over the cap = %d", code)
	}
	if code, _, _ := createWith(t, fixture(), pro(), body(many[1:]...)); code != http.StatusCreated {
		t.Errorf("at the cap = %d", code)
	}
	for _, bad := range []string{"10.0.0.7:3478/udp", "turn.example.com:3478/udp", "203.0.113.0/24:3478/udp"} {
		if code, _, _ := createWith(t, fixture(), pro(), body(bad)); code != http.StatusBadRequest {
			t.Errorf("%s = %d", bad, code)
		}
	}
	f = fixture()
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"203.0.113.7/32:3478"}}
	if code, _, _ := createWith(t, f, pro(), body(rule)); code < 400 {
		t.Errorf("a UDP rule under the account's TCP rule = %d", code)
	}
}
