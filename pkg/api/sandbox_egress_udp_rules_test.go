// adr: 20261226104500 §1 — a UDP rule names one public address and one port,
// and never stands in for a TCP rule.
package api

import "testing"

func TestSandboxEgressUDPRule(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7:3478/udp":    "203.0.113.7/32:3478/udp",
		"203.0.113.7/32:3478/udp": "203.0.113.7/32:3478/udp",
		"[2001:db8::7]:3478/udp":  "[2001:db8::7/128]:3478/udp",
		"203.0.113.7:443/udp":     "203.0.113.7/32:443/udp",
	} {
		r, err := ParseSandboxEgressRule(in)
		if err != nil || !r.UDP || !r.Extended() || r.String() != want {
			t.Errorf("%s = %+v %v, want %s", in, r, err, want)
		}
		if again, err := ParseSandboxEgressRule(r.String()); err != nil || again != r {
			t.Errorf("%s does not read back: %+v %v", r, again, err)
		}
	}
	for _, in := range []string{"203.0.113.7/udp", "203.0.113.0/24:3478/udp", "turn.example.com:3478/udp", "turn.example.com/udp", "/udp",
		"203.0.113.7:53/udp", "203.0.113.7:3478/UDP", "203.0.113.7:3478/udp/udp", "203.0.113.7:3478/tcp"} {
		if r, err := ParseSandboxEgressRule(in); err == nil {
			t.Errorf("%s accepted as %+v", in, r)
		}
	}
	if n := SandboxEgressUDPRules([]string{"example.com", "203.0.113.7/32:3478/udp", "203.0.113.7/32:3478"}); n != 1 {
		t.Errorf("counted %d UDP rules", n)
	}
}

func TestSandboxEgressUDPRuleCoverage(t *testing.T) {
	const udp, tcp = "203.0.113.7/32:3478/udp", "203.0.113.7/32:3478"
	if SandboxEgressRuleCovered(udp, []string{tcp, "203.0.113.0/24:3478"}) || SandboxEgressRuleCovered(tcp, []string{udp}) {
		t.Error("a rule of one protocol covers the other")
	}
	if !SandboxEgressRuleCovered(udp, []string{udp}) {
		t.Error("a UDP rule does not cover itself")
	}
	if !SandboxEgressRuleDenied(udp, []string{"203.0.113.0/24"}) {
		t.Error("a deny range leaves UDP open")
	}
	if web, ports := SandboxEgressNamePorts([]string{udp}, nil, "example.com"); web || len(ports) != 0 {
		t.Errorf("a UDP rule opens names: %v %v", web, ports)
	}
}
