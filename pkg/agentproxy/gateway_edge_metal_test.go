//go:build metal

// adr: 20261230090000 — an agent VM's calls to an app on the platform's own
// edge pass agentproxyd, on this node's entry address and on a peer's, so
// request rules hold there; each VM arrives from an address of its own; no
// other address of the host is a way round.
package agentproxy_test

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

func TestMetalAgentEgressGatewayLocalEdge(t *testing.T) {
	gwRequire(t)
	const own, peer = "45.1.0.1", "45.1.0.2"
	certDir := t.TempDir()
	upstreamCA, leaf, key := brokerUpstreamCert(t, certDir)
	t.Setenv("SSL_CERT_FILE", upstreamCA)
	g := newGatewayTopoWith(t, 1)

	// The node-placed gateway's uplink into the node, which holds the entry
	// address and serves the edge on every address, as gatewayd-public does.
	gwRun(t, "ip", "link", "add", "agwup-h", "netns", g.node, "type", "veth", "peer", "name", "agwup-g", "netns", g.gw)
	gwRun(t, "ip", "-n", g.node, "addr", "add", "10.79.255.5/30", "dev", "agwup-h")
	gwRun(t, "ip", "-n", g.gw, "addr", "add", "10.79.255.6/30", "dev", "agwup-g")
	gwRun(t, "ip", "-n", g.node, "link", "set", "agwup-h", "up")
	gwRun(t, "ip", "-n", g.gw, "link", "set", "agwup-g", "up")
	gwRun(t, "ip", "-n", g.node, "addr", "add", own+"/32", "dev", "lo")
	for _, a := range []string{own, peer, "192.88.99.1"} {
		gwRun(t, "ip", "-n", g.gw, "route", "add", a+"/32", "via", "10.79.255.5")
	}
	for _, a := range gwAddresses {
		gwRun(t, "ip", "-n", g.node, "route", "add", a.String()+"/32", "via", "10.79.255.6")
	}
	// The routes vmmd adds (fcvm.SyncAgentEdgeSources).
	bindable := []string{"ip", "-n", g.gw, "route", "replace", "local", agentproxy.EdgeSources.String(), "dev", "lo"}
	gwRun(t, "ip", "-n", g.node, "route", "replace", agentproxy.EdgeSources.String(), "via", "10.79.255.6", "dev", "agwup-h")
	gwRun(t, bindable...)
	g.serveTLS(g.node, "0.0.0.0", usesUpstream, leaf, key)

	caPEM, caKeyPEM, err := agentproxy.NewSessionCA(gwSandbox, []string{edgeAppHost}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sessionCA := filepath.Join(certDir, "session-ca.pem")
	if err := os.WriteFile(sessionCA, []byte(caPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	edge := func(vm netip.Addr) *agentproxy.EdgeRoute {
		return &agentproxy.EdgeRoute{Source: agentproxy.EdgeSourceFor(vm), Addrs: []netip.Addr{
			netip.MustParseAddr(own), netip.MustParseAddr(peer), netip.MustParseAddr("192.88.99.1")}}
	}
	neighbor := g.extra[0]
	register := func(vm netip.Addr, req agentproxy.RegistrationRequest) {
		t.Helper()
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		reg := "http://" + g.gwAddr.String() + ":15081/v1/registrations/" + vm.String()
		if got := strings.TrimSpace(g.in(g.node, "python3", g.script("register_edge.py", brokerRegister), reg, g.script("edge.json", string(body)))); !strings.HasPrefix(got, "200 ") {
			t.Fatalf("registration = %q", got)
		}
	}
	register(neighbor.AgentIP, agentproxy.RegistrationRequest{AccountID: neighbor.AccountID, SandboxID: neighbor.SandboxID, Edge: edge(neighbor.AgentIP)})
	register(g.agentIP, agentproxy.RegistrationRequest{AccountID: gwAccount, SandboxID: gwSandbox, Edge: edge(g.agentIP),
		Broker: &agentproxy.BrokerSpec{CACertPEM: caPEM, CAKeyPEM: caKeyPEM, Credentials: []agentproxy.BrokerCredential{
			agentproxy.RequestRulesMarker(),
			{Placeholder: "gregale_ph_metaledgeabcdefghijklmnopqrstuvw", Name: "rules", Use: api.SandboxCredentialUseRules, Hosts: []string{edgeAppHost},
				Allow: []api.SandboxCredentialRule{{Methods: []string{"POST"}}}}}}})

	type answer struct {
		Status      int
		Body, Error string
		seen        usesSeen
	}
	client := g.script("edge_client.py", usesClient)
	call := func(vm, ca, method, ip string, from ...string) answer {
		t.Helper()
		out := g.in(vm, append([]string{"python3", client, ip, ca, method, edgeAppHost, "/orders", "", ""}, from...)...)
		var a answer
		if err := json.Unmarshal([]byte(out), &a); err != nil {
			t.Fatalf("%s %s: %s", method, ip, out)
		}
		_ = json.Unmarshal([]byte(a.Body), &a.seen)
		return a
	}
	ownSource, neighborSource := agentproxy.EdgeSourceFor(g.agentIP).String(), agentproxy.EdgeSourceFor(neighbor.AgentIP).String()
	fromGateway := func(a answer) bool {
		return slices.ContainsFunc(gwAddresses, func(e netip.Addr) bool { return e.String() == a.seen.Peer })
	}

	for name, peers := range map[string][]netip.Addr{"with a peer": {netip.MustParseAddr(peer)}, "one compute node": nil} {
		t.Run(name, func(t *testing.T) {
			p := g.hostPolicy()
			p.PublicEntryAddrs, p.PeerEntryAddrs = []netip.Addr{netip.MustParseAddr(own)}, peers
			p.AgentGatewayUplink = &netns.LocalUplink{Iface: "agwup-h", Prefix: netip.MustParsePrefix("10.79.255.5/30")}
			g.in(g.node, "nft", "-f", g.script("edge.nft", p.Render()))

			for _, ip := range append([]string{own}, func() (out []string) {
				for _, a := range peers {
					out = append(out, a.String())
				}
				return out
			}()...) {
				if a := call(g.vm1, sessionCA, "GET", ip); a.Status != 403 || !strings.Contains(a.Body, agentproxy.CodeRequestNotAllowed) {
					t.Errorf("GET %s, which no rule allows = %+v", ip, a)
				}
				if a := call(g.vm1, sessionCA, "POST", ip); a.Status != 200 || a.seen.Peer != ownSource {
					t.Errorf("POST %s = %+v; want it served, from %s", ip, a, ownSource)
				}
				// Another sandbox has an address of its own, so the edge's
				// per-address limits count the two apart.
				if a := call(g.vm1, upstreamCA, "GET", ip, neighbor.PerVMHostIP.String()); a.Status != 200 || a.seen.Peer != neighborSource {
					t.Errorf("another sandbox's GET %s = %+v; want it served, from %s", ip, a, neighborSource)
				}
				// An app's own calls keep their direct path to the local edge.
				if a := call(g.vm2, upstreamCA, "GET", ip); a.Status != 200 || a.seen.Peer != gwTenantVM {
					t.Errorf("an app VM's GET %s = %+v; want it served, from the VM", ip, a)
				}
			}
			// A rebuilt namespace lacks the route until vmmd's next renewal:
			// calls go on from the gateway's shared address.
			gwRun(t, "ip", "-n", g.gw, "route", "del", "local", agentproxy.EdgeSources.String(), "dev", "lo")
			if a := call(g.vm1, sessionCA, "POST", own); a.Status != 200 || !fromGateway(a) {
				t.Errorf("without the edge route, POST = %+v; want it served, from the gateway", a)
			}
			gwRun(t, bindable...)
			// So do they when only the host lost its route back.
			gwRun(t, "ip", "-n", g.node, "route", "del", agentproxy.EdgeSources.String())
			if a := call(g.vm1, sessionCA, "POST", own); a.Status != 200 || !fromGateway(a) {
				t.Errorf("without the host's route, POST = %+v; want it served, from the gateway", a)
			}
			gwRun(t, "ip", "-n", g.node, "route", "replace", agentproxy.EdgeSources.String(), "via", "10.79.255.6", "dev", "agwup-h")
			// The edge listens on every address of the node.
			for _, ip := range []string{"10.200.0.2", "10.100.0.1"} {
				if a := call(g.vm1, upstreamCA, "GET", ip, "", "4"); a.Error == "" {
					t.Errorf("the agent VM reached the edge at %s, past its rules: %+v", ip, a)
				}
			}
		})
	}
}
