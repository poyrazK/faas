package api_test

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseSandboxEgressRule(t *testing.T) {
	ok := []struct{ in, canon string }{
		{"example.com", "example.com"},
		{"db.example.com:5432", "db.example.com:5432"},
		{"203.0.113.0/24", "203.0.113.0/24"},
		{"203.0.113.7", "203.0.113.7/32"},
		{"203.0.113.0/24:22", "203.0.113.0/24:22"},
		{"203.0.113.7:22", "203.0.113.7/32:22"},
		{"2001:db8::/48", "2001:db8::/48"},
		{"2001:DB8::7", "2001:db8::7/128"},
		{"[2001:db8::/48]:22", "[2001:db8::/48]:22"},
		{"[2001:db8::7]:8443", "[2001:db8::7/128]:8443"},
	}
	for _, c := range ok {
		r, err := api.ParseSandboxEgressRule(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if r.String() != c.canon {
			t.Errorf("%q: canonical %q, want %q", c.in, r.String(), c.canon)
		}
		if again, err := api.ParseSandboxEgressRule(r.String()); err != nil || again != r {
			t.Errorf("%q: canonical form does not round-trip: %v", c.in, err)
		}
	}
	bad := []string{
		"", " example.com", "Example.com", "example.com:", "example.com:0", "example.com:65536", "example.com:22x",
		"example.com:025", "example.com:25", "example.com:465", "example.com:587", "example.com:2525", "example.com:53", "example.com:853", "203.0.113.0/24:587",
		"203.0.113.5/24", "10.0.0.0/7", "203.0.0.0/15", "2001::/31", "[203.0.113.0/24]:22", "[2001:db8::/48]",
		"2001:db8::/48:22", "*.example.com", "localhost", "a/b", "::ffff:203.0.113.7", "fe80::1%eth0",
	}
	for _, in := range bad {
		if r, err := api.ParseSandboxEgressRule(in); err == nil {
			t.Errorf("%q: accepted as %+v", in, r)
		}
	}
}

func TestSandboxEgressRuleExtendedAndPorts(t *testing.T) {
	for in, want := range map[string]bool{"example.com": false, "example.com:5432": true, "203.0.113.0/24": true} {
		r, err := api.ParseSandboxEgressRule(in)
		if err != nil || r.Extended() != want {
			t.Errorf("%q: Extended %v (%v), want %v", in, r.Extended(), err, want)
		}
	}
	r, _ := api.ParseSandboxEgressRule("203.0.113.0/24")
	if !slices.Equal(r.Ports(), []uint16{80, 443}) {
		t.Fatalf("bare range ports %v", r.Ports())
	}
	if !api.SandboxEgressRulesExtended([]string{"example.com", "example.com:22"}) || api.SandboxEgressRulesExtended([]string{"example.com"}) {
		t.Fatal("SandboxEgressRulesExtended")
	}
}

func TestSandboxEgressNamePorts(t *testing.T) {
	cases := []struct {
		name        string
		allow, deny []string
		host        string
		web         bool
		ports       []uint16
	}{
		{"empty allow", nil, nil, "example.com", true, nil},
		{"port rule only", []string{"db.example.com:5432"}, nil, "db.example.com", false, []uint16{5432}},
		{"port rule below", []string{"example.com:22"}, nil, "git.example.com", false, []uint16{22}},
		{"web and port", []string{"example.com", "example.com:22", "example.com:22"}, nil, "example.com", true, []uint16{22}},
		{"no match", []string{"db.example.com:5432"}, nil, "example.org", false, nil},
		{"denied", []string{"example.com:22"}, []string{"example.com"}, "example.com", false, nil},
		{"range ignored", []string{"203.0.113.0/24:22"}, []string{"198.51.100.0/24"}, "example.com", false, nil},
	}
	for _, c := range cases {
		web, ports := api.SandboxEgressNamePorts(c.allow, c.deny, c.host)
		if web != c.web || !slices.Equal(ports, c.ports) {
			t.Errorf("%s: web %v ports %v, want %v %v", c.name, web, ports, c.web, c.ports)
		}
	}
	if api.SandboxEgressAllows([]string{"db.example.com:5432"}, nil, "db.example.com") {
		t.Fatal("a port rule must not open the web ports")
	}
}

func TestSandboxEgressRuleCoveredPortsAndRanges(t *testing.T) {
	account := []string{"example.com", "example.com:5432", "203.0.113.0/24:22", "2001:db8::/32"}
	cases := map[string]bool{
		"db.example.com":         true,
		"db.example.com:5432":    true,
		"db.example.com:22":      false,
		"203.0.113.128/25:22":    true,
		"203.0.113.7/32:22":      true,
		"203.0.113.0/24":         false,
		"203.0.112.0/23:22":      false,
		"2001:db8:1::/48":        true,
		"[2001:db8:1::/48]:22":   false,
		"198.51.100.0/24:22":     false,
		"example.org":            false,
		"api.example.com:5432":   true,
		"api.example.com:443":    false,
		"[2001:db8::7/128]:5432": false,
	}
	for rule, want := range cases {
		if got := api.SandboxEgressRuleCovered(rule, account); got != want {
			t.Errorf("%q covered %v, want %v", rule, got, want)
		}
	}
}

func TestSandboxEgressRuleDenied(t *testing.T) {
	deny := []string{"example.com", "198.51.100.0/24"}
	for rule, want := range map[string]bool{
		"example.com":         true,
		"db.example.com:5432": true,
		"example.org:5432":    false,
		"198.51.100.7/32:22":  true,
		"198.51.100.0/23":     false,
		"203.0.113.0/24:22":   false,
	} {
		if got := api.SandboxEgressRuleDenied(rule, deny); got != want {
			t.Errorf("%q denied %v, want %v", rule, got, want)
		}
	}
}
