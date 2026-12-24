// adr: 20261027090013 §11 — a live session exposes at most its plan's ports,
// only the owning account changes them, a closing session exposes none, and
// the gateway's route carries the session's placement and every exposed port.
package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPorts(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := s.ExposeSandboxPort(ctx, account, sb.ID, 3000, agents.SandboxPortPrivate, nil, 2, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExposeSandboxPort(ctx, account, sb.ID, 8080, agents.SandboxPortPublic, nil, 2, false); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := s.ExposeSandboxPort(ctx, account, sb.ID, 9000, agents.SandboxPortPrivate, nil, 2, false); !errors.As(err, &limit) || limit.Observed != 2 {
		t.Fatalf("a third port at max 2 = %v", err)
	}
	// Exposing an exposed port again at the limit changes its visibility.
	if p, err := s.ExposeSandboxPort(ctx, account, sb.ID, 3000, agents.SandboxPortPublic, nil, 2, false); err != nil || p.Visibility != agents.SandboxPortPublic {
		t.Fatalf("re-expose = %+v, %v", p, err)
	}
	if _, err := s.ExposeSandboxPort(ctx, other, sb.ID, 4000, agents.SandboxPortPrivate, nil, 2, false); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account exposed a port: %v", err)
	}
	if ports, _ := s.SandboxPorts(ctx, other, sb.ID); len(ports) != 0 {
		t.Fatalf("another account lists %d ports", len(ports))
	}
	route, err := s.PreviewRoute(ctx, sb.ID)
	if err != nil || route.AccountID != account || route.Plan == "" || len(route.Ports) != 2 ||
		route.Ports[3000] != agents.SandboxPortPublic || route.Ports[8080] != agents.SandboxPortPublic {
		t.Fatalf("route = %+v, %v", route, err)
	}
	if err := s.UnexposeSandboxPort(ctx, other, sb.ID, 3000); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account removed a port: %v", err)
	}
	if err := s.UnexposeSandboxPort(ctx, account, sb.ID, 3000); err != nil {
		t.Fatal(err)
	}
	if err := s.UnexposeSandboxPort(ctx, account, sb.ID, 3000); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
	if ports, err := s.SandboxPorts(ctx, account, sb.ID); err != nil || len(ports) != 1 || ports[0].Port != 8080 {
		t.Fatalf("ports = %+v, %v", ports, err)
	}
	if _, err := s.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExposeSandboxPort(ctx, account, sb.ID, 5000, agents.SandboxPortPrivate, nil, 2, false); !errors.Is(err, agents.ErrSandboxNotLive) {
		t.Fatalf("a closing session exposed a port: %v", err)
	}
	if _, err := s.PreviewRoute(ctx, "not-a-uuid"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("bad id route: %v", err)
	}
}

// Ports at create are exposed with the session, in its transaction: a
// refused session leaves no port rows.
// adr: 20261128180713 §1 — the browser's live view port takes none of the
// plan's exposed ports.
func TestLivePortTakesNoExposedPort(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	if _, err := s.ExposeSandboxPort(ctx, account, sb.ID, api.SandboxBrowserLivePort, agents.SandboxPortPrivate, nil, 2, false); err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{3000, 3001} {
		if _, err := s.ExposeSandboxPort(ctx, account, sb.ID, port, agents.SandboxPortPrivate, nil, 2, false); err != nil {
			t.Fatalf("port %d beside the live port at max 2: %v", port, err)
		}
	}
	var limit *agents.LimitError
	if _, err := s.ExposeSandboxPort(ctx, account, sb.ID, 3002, agents.SandboxPortPrivate, nil, 2, false); !errors.As(err, &limit) || limit.Observed != 2 {
		t.Fatalf("a third app port at max 2 = %v", err)
	}
}

func TestCreateSandboxExposesPorts(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Ports: []agents.SandboxPort{
		{Port: 3000, Visibility: agents.SandboxPortPrivate}, {Port: 8080, Visibility: agents.SandboxPortPublic}}})
	ports, err := s.SandboxPorts(ctx, account, sb.ID)
	if err != nil || len(ports) != 2 {
		t.Fatalf("ports = %+v, %v", ports, err)
	}
	route, err := s.PreviewRoute(ctx, sb.ID)
	if err != nil || route.Ports[3000] != agents.SandboxPortPrivate || route.Ports[8080] != agents.SandboxPortPublic {
		t.Fatalf("route = %+v, %v", route, err)
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Ports: []agents.SandboxPort{{Port: 3000, Visibility: "open"}}})); err == nil {
		t.Fatal("a session with an invalid port was created")
	}
	var refused *agents.LimitError
	_, err = s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1, Ports: []agents.SandboxPort{{Port: 4000, Visibility: agents.SandboxPortPrivate}}}))
	if !errors.As(err, &refused) {
		t.Fatalf("a session past the queue cap = %v", err)
	}
	list, err := s.Sandboxes(ctx, account, agents.SandboxFilter{Limit: 10})
	if err != nil || len(list) != 1 {
		t.Fatalf("sessions = %d, %v", len(list), err)
	}
}

func TestSandboxRoutesAndQuotaIgnoreLegacyPublicControls(t *testing.T) {
	for _, tc := range []struct {
		name      string
		admission agents.SandboxAdmission
		control   int
	}{
		{"desktop", agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, DesktopResolution: "1024x768"}, api.SandboxDesktopViewPort},
		{"browser", agents.SandboxAdmission{Browser: true}, api.SandboxBrowserCDPPort},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, s := agentdFixture(t)
			ctx := t.Context()
			sb := admitSandbox(t, s, tc.admission)
			if _, err := pool.Exec(ctx, `INSERT INTO sandbox_ports (sandbox_id, account_id, port, visibility, tcp_public_port)
				VALUES ($1, $2, $3, 'public', 50000), ($1, $2, 8080, 'public', 50001)`, sb.ID, account, tc.control); err != nil {
				t.Fatal(err)
			}
			route, err := s.PreviewRoute(ctx, sb.ID)
			if err != nil || route.Ports[tc.control] != agents.SandboxPortPrivate ||
				route.TCPPorts[tc.control] != 0 || route.Ports[8080] != agents.SandboxPortPublic || route.TCPPorts[8080] != 50001 {
				t.Fatalf("preview route = %+v, %v", route, err)
			}
			listeners, err := s.SandboxTCPListeners(ctx)
			if err != nil || len(listeners) != 1 || listeners[0].PublicPort != 50001 {
				t.Fatalf("public listeners = %+v, %v", listeners, err)
			}
			ports, err := s.SandboxPorts(ctx, account, sb.ID)
			if err != nil || len(ports) != 2 {
				t.Fatalf("exposed ports = %+v, %v", ports, err)
			}
			for _, port := range ports {
				if port.Port == tc.control && (port.Visibility != agents.SandboxPortPrivate || port.TCPPublicPort != 0) {
					t.Fatalf("control port = %+v", port)
				}
			}
			// A running session at its apparent TCP quota can still allocate the reclaimed slot.
			if port, err := s.ExposeSandboxTCPPort(ctx, account, sb.ID, 3000, agents.SandboxPortPublic, nil, 4, 2); err != nil || port.TCPPublicPort == 0 {
				t.Fatalf("allocate after reclaim = %+v, %v", port, err)
			}
			var reclaimed bool
			if err := pool.QueryRow(ctx, `SELECT tcp_public_port IS NULL FROM sandbox_ports WHERE sandbox_id=$1 AND port=$2`, sb.ID, tc.control).Scan(&reclaimed); err != nil || !reclaimed {
				t.Fatalf("control port allocation reclaimed = %t, %v", reclaimed, err)
			}
		})
	}
}

// adr: 20261224140700 §2 — a port keeps its allowlist when it is exposed
// again without one, an empty list clears it, and the gateways' route names
// only the restricted ports.
func TestSandboxPortAllowedIPs(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Ports: []agents.SandboxPort{
		{Port: 3000, Visibility: agents.SandboxPortPrivate, AllowedIPs: []string{"203.0.113.0/24", "2001:db8::/32"}},
		{Port: 8080, Visibility: agents.SandboxPortPrivate}}})
	p, err := s.ExposeSandboxPort(ctx, account, sb.ID, 3000, agents.SandboxPortPublic, nil, 5, false)
	if err != nil || len(p.AllowedIPs) != 2 {
		t.Fatalf("exposed again = %+v, %v; want its list kept", p, err)
	}
	if p, err = s.ExposeSandboxTCPPort(ctx, account, sb.ID, 5432, agents.SandboxPortPrivate, &[]string{"198.51.100.7/32"}, 5, 2); err != nil ||
		len(p.AllowedIPs) != 1 || p.TCPPublicPort == 0 {
		t.Fatalf("TCP port = %+v, %v", p, err)
	}
	route, err := s.PreviewRoute(ctx, sb.ID)
	if err != nil || route.AllowedIPs.Account != nil || len(route.AllowedIPs.Ports) != 2 || len(route.AllowedIPs.Ports[3000]) != 2 ||
		len(route.AllowedIPs.Ports[5432]) != 1 || route.AllowedIPs.Ports[5432][0].String() != "198.51.100.7/32" {
		t.Fatalf("route allowlists = %+v, %v", route.AllowedIPs, err)
	}
	if p, err = s.ExposeSandboxPort(ctx, account, sb.ID, 3000, agents.SandboxPortPublic, &[]string{}, 5, false); err != nil || len(p.AllowedIPs) != 0 {
		t.Fatalf("cleared = %+v, %v", p, err)
	}
	ports, err := s.SandboxPorts(ctx, account, sb.ID)
	if err != nil || len(ports) != 3 || len(ports[0].AllowedIPs) != 0 || len(ports[1].AllowedIPs) != 1 {
		t.Fatalf("ports = %+v, %v", ports, err)
	}
}

// adr: 20261224140700 §2 — the account's list reaches live sessions' routes
// at once, only that account's, and an empty one clears it.
func TestSandboxPreviewPolicy(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{})
	if got, err := s.SandboxPreviewPolicy(ctx, account); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("no policy = %v, %v", got, err)
	}
	if got, err := s.PutSandboxPreviewPolicy(ctx, other, []string{"192.0.2.0/24"}); err != nil || len(got) != 1 {
		t.Fatalf("another account's put = %v, %v", got, err)
	}
	if route, err := s.PreviewRoute(ctx, sb.ID); err != nil || route.AllowedIPs.Account != nil {
		t.Fatalf("route took another account's list: %+v, %v", route.AllowedIPs, err)
	}
	if _, err := s.PutSandboxPreviewPolicy(ctx, account, []string{"203.0.113.0/24"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SandboxPreviewPolicy(ctx, account); err != nil || len(got) != 1 || got[0] != "203.0.113.0/24" {
		t.Fatalf("policy = %v, %v", got, err)
	}
	if route, err := s.PreviewRoute(ctx, sb.ID); err != nil || len(route.AllowedIPs.Account) != 1 {
		t.Fatalf("route = %+v, %v", route.AllowedIPs, err)
	}
	if _, err := s.PutSandboxPreviewPolicy(ctx, account, nil); err != nil {
		t.Fatal(err)
	}
	if route, err := s.PreviewRoute(ctx, sb.ID); err != nil || route.AllowedIPs.Account != nil {
		t.Fatalf("route after clear = %+v, %v", route.AllowedIPs, err)
	}
}
