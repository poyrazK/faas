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
	// The session read names the proxy (ADR-20261202083459 §1).
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.EgressProxy != "office" {
		t.Fatalf("read = %q, %v; want the proxy's name", got.EgressProxy, err)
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

// adr: 20261202083459 §3 — an account binds only its own channels to its
// CAPTCHA alerts; a challenge records when it went to them.
func TestBrowserChallengeChannels(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	mine, theirs := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO notification_channels VALUES ($1, $2), ($3, $4)`, mine, account, theirs, other); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSandboxBrowserChallengeChannels(ctx, account, []string{mine, theirs}); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.SandboxBrowserChallengeChannelIDs(ctx, account); err != nil || len(ids) != 1 || ids[0] != mine {
		t.Fatalf("bound %v, %v; want only the account's own channel", ids, err)
	}
	if err := s.SetSandboxBrowserChallengeChannels(ctx, account, nil); err != nil {
		t.Fatal(err)
	}
	if ids, _ := s.SandboxBrowserChallengeChannelIDs(ctx, account); len(ids) != 0 {
		t.Fatalf("cleared, still bound %v", ids)
	}
}
