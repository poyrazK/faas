// adr: 20261225075804 §1 — an app's connection reaches the session at the
// address it dialled, on the ports sandboxes serve.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"testing"

	"github.com/miekg/dns"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestServiceTCPProxySandboxes(t *testing.T) {
	h := newTCPTestHarness(t)
	h.targets[netip.MustParseAddr("198.19.200.9")] = ServiceTCPTarget{AppID: "old", AccountID: "acct", Plan: api.PlanPro, TCPPorts: []int{5432}}
	h.provider.set("old", ServiceEndpoint{InstanceID: "i-old", NodeID: "node-a", Port: 8080})
	var reached []SandboxSessionTarget
	var ports []int
	var refused []string
	var forwardErr error
	h.proxy.cfg.Sandboxes = &ServiceTCPSandboxes{
		Resolve: func(_ context.Context, app, deployment string, address netip.Addr) (SandboxSessionTarget, bool, error) {
			if app != "api" || deployment != "api-dep" {
				t.Errorf("resolved for %s %s", app, deployment)
			}
			switch address.String() {
			case "198.19.128.1":
				return SandboxSessionTarget{SandboxID: "sbx", AccountID: "acct", NodeID: "node-b", InstanceID: "vm",
					CallerAccountID: "acct", CallerPlan: api.PlanPro}, true, nil
			case "198.19.128.2":
				return SandboxSessionTarget{SandboxID: "asleep"}, false, ErrServiceTCPTargetUnavailable
			case "198.19.128.3":
				return SandboxSessionTarget{}, false, errors.New("database down")
			case "198.19.0.7":
				t.Error("an app's address was looked up as a session's")
			}
			return SandboxSessionTarget{}, false, nil
		},
		Forward: func(_ context.Context, _ net.Conn, target SandboxSessionTarget, port int) error {
			reached, ports = append(reached, target), append(ports, port)
			return forwardErr
		},
		Refused: func(target SandboxSessionTarget, port int, reason string) {
			refused = append(refused, fmt.Sprintf("%s:%d %s", target.SandboxID, port, reason))
		},
	}
	for _, tc := range []struct{ dst, outcome, reason string }{
		{"198.19.128.1:5432", "success", ""},
		{"198.19.128.1:80", "success", ""},
		{"198.19.128.1:25", "", "reserved_port"},
		{"198.19.128.1:53", "", "reserved_port"},
		{"198.19.128.1:443", "", "reserved_port"},
		{"198.19.128.2:5432", "", "target_unavailable"},
		{"198.19.128.3:5432", "", "registry_unavailable"},
		{"198.19.128.4:5432", "", "unknown_service"},
		{"198.19.200.9:22", "", "undeclared_port"}, // an app from before the split
		{"198.19.0.7:22", "", "undeclared_port"},
	} {
		if outcome, reason := h.serve(t, "caller", tc.dst); outcome != tc.outcome || reason != tc.reason {
			t.Errorf("%s: %q %q, want %q %q", tc.dst, outcome, reason, tc.outcome, tc.reason)
		}
	}
	if len(reached) != 2 || reached[0].SandboxID != "sbx" || reached[0].NodeID != "node-b" || reached[0].InstanceID != "vm" || ports[0] != 5432 {
		t.Fatalf("reached %+v on %v", reached, ports)
	}
	if want := []string{"sbx:25 port", "sbx:53 port", "sbx:443 port", "asleep:5432 not_running"}; !slices.Equal(refused, want) {
		t.Fatalf("refused %q, want %q", refused, want)
	}
	forwardErr = errors.New("port closed")
	if outcome, _ := h.serve(t, "caller", "198.19.128.1:1"); outcome != "error" {
		t.Errorf("a failed connection ended as %q", outcome)
	}
	if _, reason := h.serve(t, "stranger", "198.19.128.1:80"); reason != "unknown_caller" {
		t.Errorf("an unknown caller: %q", reason)
	}
}

// An app's connections to sessions count toward its account's private TCP
// limit as well as its own, whichever account the session is in.
func TestServiceTCPProxySandboxesCountTowardTheCallersAccount(t *testing.T) {
	h := newTCPTestHarness(t)
	h.proxy.cfg.SessionsPerAccount = func(plan api.Plan) int {
		if plan != api.PlanPro {
			t.Errorf("limit of plan %q", plan)
		}
		return 1
	}
	target := SandboxSessionTarget{SandboxID: "sbx", AccountID: "member", NodeID: "node", InstanceID: "vm", CallerAccountID: "founder", CallerPlan: api.PlanPro}
	inner := ""
	h.proxy.cfg.Sandboxes = &ServiceTCPSandboxes{
		Resolve: func(context.Context, string, string, netip.Addr) (SandboxSessionTarget, bool, error) {
			return target, true, nil
		},
		Forward: func(context.Context, net.Conn, SandboxSessionTarget, int) error {
			if inner == "" {
				inner = "open"
				_, inner = h.serve(t, "caller", "198.19.128.1:80") //nolint:contextcheck // the harness dials with the test's own context.
			}
			return nil
		},
	}
	if outcome, reason := h.serve(t, "caller", "198.19.128.1:80"); outcome != "success" || inner != "account_limit" {
		t.Fatalf("first %q %q, second refused with %q", outcome, reason, inner)
	}
	if outcome, reason := h.serve(t, "caller", "198.19.128.1:80"); outcome != "success" {
		t.Fatalf("after they closed: %q %q", outcome, reason)
	}
}

func TestServiceDiscoveryDNSSandboxSessions(t *testing.T) {
	const session = "6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0001"
	const broken = "6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0002"
	h, err := NewServiceDiscoveryDNSHandler(netip.MustParseAddr("10.100.0.1"), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.WithSandboxSessionAddresses(func(_ context.Context, _, id string) (netip.Addr, bool, error) {
		if id == broken {
			return netip.Addr{}, false, errors.New("database down")
		}
		return netip.MustParseAddr("198.19.128.1"), id == session, nil
	})
	for _, tc := range []struct {
		name    string
		qtype   uint16
		rcode   int
		address string
	}{
		{session, dns.TypeA, dns.RcodeSuccess, "198.19.128.1"},
		{"6F3C0E0E-3F0A-4A51-9A63-4A8B4B6F0001", dns.TypeA, dns.RcodeSuccess, "198.19.128.1"},
		{session, dns.TypeAAAA, dns.RcodeSuccess, ""},
		{"6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0009", dns.TypeA, dns.RcodeNameError, ""},
		{"6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0009", dns.TypeAAAA, dns.RcodeNameError, ""},
		{broken, dns.TypeA, dns.RcodeServerFailure, ""},
		{"db", dns.TypeA, dns.RcodeNameError, ""},
		{"a." + session, dns.TypeA, dns.RcodeNameError, ""},
	} {
		req, w := new(dns.Msg), &serviceDiscoveryResponseWriter{}
		req.SetQuestion(tc.name+".sandbox.internal.", tc.qtype)
		h.ServeDNS(w, req)
		if w.msg == nil || w.msg.Rcode != tc.rcode || (len(w.msg.Answer) == 1) != (tc.address != "") {
			t.Fatalf("%s type %d: %v", tc.name, tc.qtype, w.msg)
		}
		if tc.address != "" && w.msg.Answer[0].(*dns.A).A.String() != tc.address {
			t.Errorf("%s: %v", tc.name, w.msg.Answer[0])
		}
	}
}
