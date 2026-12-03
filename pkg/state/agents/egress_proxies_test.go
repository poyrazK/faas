// adr: 20261202083459 §3 — a proxy a live session names is never deleted,
// and a session never names a proxy deleted after apid resolved its name.
package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestEgressProxyDeleteAndAdmission(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	proxy, err := s.CreateEgressProxy(ctx, agents.NewEgressProxy{ID: uuid.NewString(), AccountID: account, Name: "office",
		Host: "proxy.example.com", Port: 3128, Scheme: "http", SealedURL: []byte("sealed"), AUPAcceptedBy: account, Max: 2})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{NetworkMode: "web", EgressProxyID: proxy.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEgressProxy(ctx, account, "office"); !errors.Is(err, agents.ErrEgressProxyInUse) {
		t.Fatalf("delete while %s is live = %v", sb.ID, err)
	}
	if _, err := s.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEgressProxy(ctx, account, "office"); err != nil {
		t.Fatalf("delete after close = %v", err)
	}
	// apid resolved the name before the delete; admission re-reads it.
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{NetworkMode: "web", EgressProxyID: proxy.ID})); !errors.Is(err, agents.ErrEgressProxyGone) {
		t.Fatalf("admission after delete = %v", err)
	}
}
