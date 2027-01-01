// adr: 20261225220552
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPreviewNames(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const domain, name = "preview.theirs.com", "demo.preview.theirs.com"
	sb, next := admitSandbox(t, s, agents.SandboxAdmission{}), admitSandbox(t, s, agents.SandboxAdmission{})
	expose := func(id string, port int, host *string) (agents.SandboxPort, error) {
		return s.ExposeSandboxPort(ctx, account, id, port, agents.SandboxPortPublic, nil, 5, false, agents.WithPortHostname(host))
	}
	demo, none := name, ""
	d, err := s.CreatePreviewDomain(ctx, account, domain, "token-of-the-account", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := expose(sb.ID, 3000, &demo); !errors.Is(err, agents.ErrPreviewDomainUnverified) {
		t.Fatalf("a name on an unverified domain = %v", err)
	}
	if ports, _ := s.SandboxPorts(ctx, account, sb.ID); len(ports) != 0 {
		t.Fatalf("the refused call exposed %+v", ports)
	}
	if err := s.RecordPreviewDomainCheck(ctx, d.ID, agents.PreviewDomainCheck{TXT: true}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p, err := expose(sb.ID, 3000, &demo); err != nil || p.Hostname != name {
		t.Fatalf("claim = %+v, %v", p, err)
	}
	holds := func(id string, port int) {
		t.Helper()
		gotID, gotPort, err := s.PreviewName(ctx, "demo", domain)
		if id == "" {
			if !errors.Is(err, agents.ErrNotFound) {
				t.Fatalf("the name still belongs to %s:%d, %v", gotID, gotPort, err)
			}
			return
		}
		if err != nil || gotID != id || gotPort != port {
			t.Fatalf("the name belongs to %s:%d, %v; want %s:%d", gotID, gotPort, err, id, port)
		}
	}
	holds(sb.ID, 3000)
	if list, err := s.PreviewNameDomains(ctx); err != nil || len(list) != 1 || list[0] != domain {
		t.Fatalf("domains with names = %v, %v", list, err)
	}
	// Exposing again without a name keeps it, and the list shows it.
	if p, err := expose(sb.ID, 3000, nil); err != nil || p.Hostname != name {
		t.Fatalf("kept = %+v, %v", p, err)
	}
	if ports, err := s.SandboxPorts(ctx, account, sb.ID); err != nil || len(ports) != 1 || ports[0].Hostname != name {
		t.Fatalf("list = %+v, %v", ports, err)
	}
	var taken *agents.PreviewNameTakenError
	if _, err := expose(next.ID, 8080, &demo); !errors.As(err, &taken) || taken.SandboxID != sb.ID || taken.Port != 3000 {
		t.Fatalf("a held name = %v", err)
	}
	// Another account cannot name a port on the domain.
	theirs := admitSandbox(t, s, agents.SandboxAdmission{AccountID: other})
	if _, err := s.ExposeSandboxPort(ctx, other, theirs.ID, 80, agents.SandboxPortPublic, nil, 5, false, agents.WithPortHostname(&demo)); !errors.Is(err, agents.ErrPreviewDomainUnverified) {
		t.Fatalf("another account's claim = %v", err)
	}
	// Releasing, closing the port and an ended session all free the name.
	if p, err := expose(sb.ID, 3000, &none); err != nil || p.Hostname != "" {
		t.Fatalf("release = %+v, %v", p, err)
	}
	holds("", 0)
	if _, err := expose(sb.ID, 3000, &demo); err != nil {
		t.Fatal(err)
	}
	if err := s.UnexposeSandboxPort(ctx, account, sb.ID, 3000); err != nil {
		t.Fatal(err)
	}
	holds("", 0)
	if _, err := expose(sb.ID, 3000, &demo); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1::uuid", sb.ID); err != nil {
		t.Fatal(err)
	}
	if p, err := expose(next.ID, 8080, &demo); err != nil || p.Hostname != name {
		t.Fatalf("an ended session's name = %+v, %v", p, err)
	}
	holds(next.ID, 8080)
	if err := s.DeletePreviewDomain(ctx, account, domain); err != nil {
		t.Fatal(err)
	}
	holds("", 0)
}
