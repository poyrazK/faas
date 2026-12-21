// adr: 20261117185346 §4 — agentproxyd's flags: the tunnel, its slices,
// the agent addresses, and a registration listener inside the tunnel.
package main

import (
	"strings"
	"testing"
)

func TestParseFlags(t *testing.T) {
	good := []string{"-tunnel-cidr", "10.78.0.0/16", "-addresses", "198.51.100.7, 198.51.100.8", "-registration-listen", "10.78.0.1:8091"}
	cfg, err := parseFlags(good)
	if err != nil || len(cfg.addresses) != 2 || cfg.nodePrefix != 22 || cfg.httpListen != "127.0.0.1:15080" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	for _, tc := range []struct{ name, flag, value string }{
		{"v6 tunnel", "-tunnel-cidr", "fd00::/64"},
		{"prefix", "-node-prefix", "16"},
		{"address", "-addresses", "198.51.100.7,nope"},
		{"registration outside the tunnel", "-registration-listen", "0.0.0.0:8091"},
	} {
		args := append([]string{}, good...)
		args = append(args, tc.flag, tc.value)
		if _, err := parseFlags(args); err == nil || !strings.Contains(err.Error(), "agentproxyd") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// adr: 20261213134629 amendment 2026-12-18 G3 — IPv6 egress addresses and the
// two IPv6 listeners on the gateway's mapped tunnel address.
// The unit passes IPv6 in the environment, so an older agentproxyd, which
// ignores it, still starts after a runtime rollback.
func TestParseFlagsIPv6FromEnvironment(t *testing.T) {
	t.Setenv(envAddresses6, "fd64:fa02::a4f:ff06")
	t.Setenv(envHTTPListen6, "[fd64:fa01::a4e:1]:15080")
	t.Setenv(envTLSListen6, "[fd64:fa01::a4e:1]:15443")
	cfg, err := parseFlags([]string{"-tunnel-cidr", "10.78.0.0/16", "-addresses", "198.51.100.7", "-registration-listen", "10.78.0.1:15081"})
	if err != nil || len(cfg.addresses6) != 1 || cfg.httpListen6 != "[fd64:fa01::a4e:1]:15080" || cfg.tlsListen6 != "[fd64:fa01::a4e:1]:15443" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
}

func TestParseFlagsIPv6(t *testing.T) {
	base := []string{"-tunnel-cidr", "10.78.0.0/16", "-addresses", "198.51.100.7", "-registration-listen", "10.78.0.1:15081"}
	good := append(append([]string{}, base...), "-addresses6", "fd64:fa02::a4f:ff06",
		"-http-listen6", "[fd64:fa01::a4e:1]:15080", "-tls-listen6", "[fd64:fa01::a4e:1]:15443")
	cfg, err := parseFlags(good)
	if err != nil || len(cfg.addresses6) != 1 || cfg.httpListen6 != "[fd64:fa01::a4e:1]:15080" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	if cfg, err := parseFlags(base); err != nil || len(cfg.addresses6) != 0 {
		t.Fatalf("IPv4 only: cfg = %+v, %v", cfg, err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"listeners without addresses", append(append([]string{}, base...), "-http-listen6", "[fd64:fa01::a4e:1]:15080")},
		{"v4 address", append(append([]string{}, good...), "-addresses6", "198.51.100.9")},
		{"listener off the gateway", append(append([]string{}, good...), "-tls-listen6", "[fd64:fa01::a4e:2]:15443")},
		{"listener outside the tunnel", append(append([]string{}, good...), "-http-listen6", "[2001:db8::1]:15080")},
		{"listener missing", append(append([]string{}, base...), "-addresses6", "fd64:fa02::a4f:ff06")},
	} {
		if _, err := parseFlags(tc.args); err == nil || !strings.Contains(err.Error(), "agentproxyd") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
