// adr: 20261230143000 §2 — the common part of two allow lists opens only what
// both do; nothing in common is never the empty list, which opens everything.
package api_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxEgressIntersect(t *testing.T) {
	nothing := []string{api.SandboxEgressNothing}
	for name, tc := range map[string]struct{ narrow, wide, want []string }{
		"both open everything":     {nil, nil, nil},
		"only the wide list":       {nil, []string{"b.com", "a.com"}, []string{"a.com", "b.com"}},
		"only the narrow list":     {[]string{"b.com", "a.com"}, nil, []string{"a.com", "b.com"}},
		"narrower names stay":      {[]string{"docs.a.com"}, []string{"a.com", "b.com"}, []string{"docs.a.com"}},
		"wider names are cut":      {[]string{"a.com"}, []string{"docs.a.com", "b.com"}, []string{"docs.a.com"}},
		"a covered rule goes":      {[]string{"a.com"}, []string{"a.com", "docs.a.com"}, []string{"a.com"}},
		"nothing in common":        {[]string{"a.com"}, []string{"b.com"}, nothing},
		"nothing stays nothing":    {[]string{"a.com"}, nothing, nothing},
		"ports are kept apart":     {[]string{"a.com:5432"}, []string{"a.com"}, nothing},
		"ranges nest":              {[]string{"203.0.113.0/24:22"}, []string{"203.0.113.8/32:22"}, []string{"203.0.113.8/32:22"}},
		"a lookalike is not under": {[]string{"nota.com"}, []string{"a.com"}, nothing},
	} {
		if got := api.SandboxEgressIntersect(tc.narrow, tc.wide); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v ∩ %v = %v, want %v", name, tc.narrow, tc.wide, got, tc.want)
		}
	}
}

// The placeholder must pass the checks of a node, or it ends the session.
func TestSandboxEgressNothingIsARule(t *testing.T) {
	r, err := api.ParseSandboxEgressRule(api.SandboxEgressNothing)
	if err != nil || r.String() != api.SandboxEgressNothing || r.Extended() {
		t.Fatalf("parsed = %+v, %v", r, err)
	}
}

func TestSandboxEgressIntersectStaysWithinANodesLimits(t *testing.T) {
	var narrow, wide []string
	for i := range 60 {
		narrow = append(narrow, fmt.Sprintf("n%d.example.com", i), fmt.Sprintf("w%d.example.org", i))
		wide = append(wide, fmt.Sprintf("a.w%d.example.org", i), fmt.Sprintf("b.w%d.example.org", i))
	}
	wide = append(wide, "example.com")
	if n := len(api.SandboxEgressIntersect(narrow, wide)); n != api.SandboxEgressRulesMax {
		t.Fatalf("rules = %d, want %d", n, api.SandboxEgressRulesMax)
	}
	var udp []string
	for i := range api.SandboxEgressUDPRulesMax + 5 {
		udp = append(udp, fmt.Sprintf("203.0.113.%d/32:3478/udp", i+1))
	}
	if n := api.SandboxEgressUDPRules(api.SandboxEgressBounded(append(udp, "a.com"))); n != api.SandboxEgressUDPRulesMax {
		t.Fatalf("UDP rules = %d, want %d", n, api.SandboxEgressUDPRulesMax)
	}
}

func TestValidSandboxNetworkPolicyName(t *testing.T) {
	for name, want := range map[string]bool{"ci": true, "agent-2": true, "none": false, "": false, "CI": false, "a_b": false, "-a": false} {
		if got := api.ValidSandboxNetworkPolicyName(name); got != want {
			t.Errorf("%q = %v, want %v", name, got, want)
		}
	}
}
