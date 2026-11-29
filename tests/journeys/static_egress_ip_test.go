package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestStaticEgressIP pins one of the account's static egress addresses on an
// app, restarts it onto the address's node, checks its outbound traffic leaves
// from that address, then clears the pin and checks it no longer does
// (ADR-20261128090000). It needs a Scale account with the static_egress_ip
// flag on and an address an operator assigned with
// `gregalectl static-egress-ips set`; without them it skips.
func TestStaticEgressIP(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	if plan := strings.ToLower(str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "plan")); plan != "scale" {
		t.Skipf("static egress IPs need a Scale plan; the account is on %q", plan)
	}

	slug := tg.app(t, "static-egress")
	tg.deploy(t, slug, "--path", probeSource(t, "v1"))
	base := tg.appURL(slug)

	show := tg.run(t, time.Minute, "app", slug, "static-egress-ip", "show")
	if show.problemCode() == "static_egress_ip_not_enabled" {
		t.Skip("static egress IPs are not enabled for this account (static_egress_ip flag)")
	}
	if show.exit != 0 {
		t.Fatalf("static-egress-ip show: exit %d, %s", show.exit, show.problem())
	}
	state := object(t, show.stdout)
	available, _ := field(state, "available_ips").([]any)
	if len(available) == 0 {
		t.Skip("no static egress address is assigned to the account; an operator assigns one with gregalectl static-egress-ips set")
	}
	pinned, _ := available[0].(string)
	if field(state, "active") == true {
		t.Fatalf("a fresh app shows an active pin: %s", compact(state))
	}

	s := newStory(t)
	s.step("shared_egress_first", func(t *testing.T) {
		if ip := outboundIP(t, base); ip == pinned {
			t.Fatalf("the unpinned app already leaves from %s, so the journey cannot tell the pin works", pinned)
		}
	})
	s.step("pin", func(t *testing.T) {
		res := tg.run(t, time.Minute, "app", slug, "static-egress-ip", "set", pinned)
		if res.problemCode() == "plan_static_egress_ip_quota" {
			t.Skipf("%s is pinned by another app on the account: %s", pinned, res.problem())
		}
		if res.exit != 0 {
			t.Fatalf("static-egress-ip set %s: exit %d, %s", pinned, res.exit, res.problem())
		}
		got := object(t, tg.ok(t, time.Minute, "app", slug, "static-egress-ip", "show").stdout)
		if str(got, "ip") != pinned || field(got, "active") != true {
			t.Fatalf("after set, show answered %s", compact(got))
		}
	})
	s.step("restart_onto_the_address_node", func(t *testing.T) {
		tg.ok(t, 12*time.Minute, "app", slug, "restart", "--fresh", "--wait", "--timeout", "10m")
	})
	s.step("leaves_from_the_pinned_address", func(t *testing.T) {
		eventually(t, "outbound traffic leaves from "+pinned, 2*time.Minute, 5*time.Second, func() (bool, string) {
			ip := outboundIP(t, base)
			return ip == pinned, "source " + ip
		})
	})
	s.step("clear", func(t *testing.T) {
		tg.ok(t, time.Minute, "app", slug, "static-egress-ip", "clear")
		got := object(t, tg.ok(t, time.Minute, "app", slug, "static-egress-ip", "show").stdout)
		if field(got, "ip") != nil || field(got, "active") == true {
			t.Fatalf("after clear, show answered %s", compact(got))
		}
		eventually(t, "outbound traffic stops leaving from "+pinned, 2*time.Minute, 5*time.Second, func() (bool, string) {
			ip := outboundIP(t, base)
			return ip != "" && ip != pinned, "source " + ip
		})
	})
}

// outboundIP asks the probe which public address its outbound traffic leaves
// from; it answers "" when the probe could not tell.
func outboundIP(t *testing.T, base string) string {
	t.Helper()
	r := get(base + "/source-ip")
	if r.status != http.StatusOK {
		t.Logf("GET /source-ip: %s", r)
		return ""
	}
	return str(jsonBody(t, r), "ip")
}
