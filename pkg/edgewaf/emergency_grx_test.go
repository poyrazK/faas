package edgewaf

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// adr: 20261202210153 — emergency rules run with @rx as the inspector's
// @grx, whose pre-filter and per-app cache must never change a verdict: on
// the library's exploits and benign traffic, the load test's requests and
// hits on every generated rule shape, a check matches the same rules as
// with Coraza's stock @rx. Each sample is checked twice, so the second
// check reads @grx's cache.
func TestEmergencyGrxEquivalence(t *testing.T) {
	set := emergencyLoadSet(t, api.EdgeWAFEmergencyRulesMax)
	grx, err := CompileEmergency(set)
	if err != nil {
		t.Fatal(err)
	}
	stock := *grx
	rules := make([]string, 0, len(set.Rules))
	for _, r := range set.Rules {
		rules = append(rules, r.Rule)
	}
	if stock.waf, err = newEmergencyWAFWith(rules, engineOptions{}); err != nil {
		t.Fatal(err)
	}
	samples := map[string]gateway.WAFSample{}
	for name, a := range emergencyLibraryAttacks() {
		samples["attack "+name] = a.s
	}
	for name, s := range emergencyLibraryBenign() {
		samples["benign "+name] = s
	}
	for name, s := range emergencyLoadSamples() {
		samples["load "+name] = s
	}
	generated := map[string]gateway.WAFSample{
		"regex rule":       emergencySample(nil, "/run?cmd="+url.QueryEscape("CVE-2026-0008 exec(id)"), ""),
		"phrase header":    emergencySample(map[string]string{"X-Probe": "PROBE0009B"}, "/", ""),
		"phrase cookie":    emergencySample(map[string]string{"Cookie": "a=probe0013c"}, "/", ""),
		"argument name":    emergencySample(nil, "/x?__gm0010=1", ""),
		"argument in body": emergencySample(nil, "/x", "x-gm0014=1"),
		"chain":            emergencySample(map[string]string{"User-Agent": "GM-Scanner/2"}, "/gm0007/admin", ""),
	}
	for name, s := range generated {
		samples["generated "+name] = s
	}
	samples["chain, other agent"] = emergencySample(map[string]string{"User-Agent": "curl/8"}, "/gm0007/admin", "")
	ids := func(ms []EmergencyMatch) string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Rule.ID)
		}
		slices.Sort(out)
		return strings.Join(out, ",")
	}
	for name, s := range samples {
		want, err := stock.Check(s, nil)
		if err != nil {
			t.Fatalf("%s: stock: %v", name, err)
		}
		if strings.HasPrefix(name, "generated ") && len(want) == 0 {
			t.Errorf("%s: matched no rule, so the shape is not exercised", name)
		}
		for pass := range 2 {
			got, err := grx.Check(s, nil)
			if err != nil {
				t.Fatalf("%s: grx: %v", name, err)
			}
			if ids(got) != ids(want) {
				t.Errorf("%s (pass %d): @grx matched %q, stock @rx %q", name, pass+1, ids(got), ids(want))
			}
		}
	}
}
