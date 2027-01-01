// adr: 20261027090013 item 17 — an exposed sandbox port may take a public
// TCP port from 50000-59999, within the account's SandboxTCPPublicPortsMax,
// whatever its preview's visibility; it keeps it when exposed again with
// TCP, gives it up when exposed again without, and an ended
// session's ports leave the listener list and are reclaimed.
package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxTCPPublicPorts(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{})
	p, err := s.ExposeSandboxTCPPort(ctx, account, sb.ID, 5432, agents.SandboxPortPublic, nil, 5, 2)
	if err != nil || p.Visibility != agents.SandboxPortPublic || p.TCPPublicPort < agents.SandboxTCPPublicPortMin ||
		p.TCPPublicPort > agents.SandboxTCPPublicPortMax {
		t.Fatalf("expose = %+v, %v", p, err)
	}
	again, err := s.ExposeSandboxTCPPort(ctx, account, sb.ID, 5432, agents.SandboxPortPublic, nil, 5, 2)
	if err != nil || again.TCPPublicPort != p.TCPPublicPort {
		t.Fatalf("exposed again = %+v, %v; want port %d kept", again, err, p.TCPPublicPort)
	}
	q, err := s.ExposeSandboxTCPPort(ctx, account, sb.ID, 6379, agents.SandboxPortPrivate, nil, 5, 2)
	if err != nil || q.Visibility != agents.SandboxPortPrivate || q.TCPPublicPort == 0 || q.TCPPublicPort == p.TCPPublicPort {
		t.Fatalf("second = %+v, %v", q, err)
	}
	var limit *agents.LimitError
	if _, err := s.ExposeSandboxTCPPort(ctx, account, sb.ID, 22, agents.SandboxPortPublic, nil, 5, 2); !errors.As(err, &limit) || limit.Limit != "SandboxTCPPublicPortsMax" || limit.Observed != 2 {
		t.Fatalf("a third at max 2 = %v", err)
	}
	if _, err := s.ExposeSandboxTCPPort(ctx, other, sb.ID, 22, agents.SandboxPortPublic, nil, 5, 2); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account exposed a TCP port: %v", err)
	}
	listeners, err := s.SandboxTCPListeners(ctx)
	if err != nil || len(listeners) != 2 {
		t.Fatalf("listeners = %+v, %v", listeners, err)
	}
	// Exposed again to change its visibility, the port keeps its TCP port;
	// only an explicit release gives it up.
	kept, err := s.ExposeSandboxPort(ctx, account, sb.ID, 6379, agents.SandboxPortPrivate, nil, 5, false)
	if err != nil || kept.TCPPublicPort == 0 {
		t.Fatalf("exposed again = %+v, %v; want its TCP port kept", kept, err)
	}
	if plain, err := s.ExposeSandboxPort(ctx, account, sb.ID, 6379, agents.SandboxPortPublic, nil, 5, true); err != nil || plain.TCPPublicPort != 0 {
		t.Fatalf("exposed releasing TCP = %+v, %v", plain, err)
	}
	ports, err := s.SandboxPorts(ctx, account, sb.ID)
	if err != nil || len(ports) != 2 {
		t.Fatalf("ports = %+v, %v", ports, err)
	}
	for _, port := range ports {
		if (port.Port == 5432) != (port.TCPPublicPort == p.TCPPublicPort) || (port.Port == 6379 && port.TCPPublicPort != 0) {
			t.Fatalf("port %+v", port)
		}
	}
	// The gateway's route names which port holds which public port.
	route, err := s.PreviewRoute(ctx, sb.ID)
	if err != nil || len(route.TCPPorts) != 1 || route.TCPPorts[5432] != p.TCPPublicPort {
		t.Fatalf("route TCP ports = %+v, %v; want only 5432 -> %d", route.TCPPorts, err, p.TCPPublicPort)
	}
	// An ended session leaves the list; its port is reclaimed on the next
	// allocation.
	if _, err := s.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	if listeners, err := s.SandboxTCPListeners(ctx); err != nil || len(listeners) != 0 {
		t.Fatalf("listeners after close = %+v, %v", listeners, err)
	}
	next := admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := s.ExposeSandboxTCPPort(ctx, account, next.ID, 5432, agents.SandboxPortPublic, nil, 5, 1); err != nil {
		t.Fatalf("an ended session's port still counted: %v", err)
	}
	ports, _ = s.SandboxPorts(ctx, account, sb.ID)
	for _, port := range ports {
		if port.TCPPublicPort != 0 {
			t.Fatalf("an ended session kept TCP port %+v", port)
		}
	}
}
