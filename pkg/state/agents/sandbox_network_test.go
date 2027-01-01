// adr: 20261210094342 §1–§3 — a live session's network change bumps its
// revision; a ready session on a node without live updates, or an ended
// one, is refused with nothing changed; agentd reads the policy and records
// the revision its VM runs only under its lease, and that record never
// goes backwards.
package agents_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxNetworkRevisions(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web", EgressAllow: []string{"github.com"}})

	// Queued: recorded for the start.
	rev, st, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{EgressAllow: []string{"pypi.org"}})
	if err != nil || rev != 1 || st != agents.SandboxQueued {
		t.Fatalf("queued update = %d %q %v", rev, st, err)
	}
	if _, _, err := s.UpdateSandboxNetwork(ctx, "99999999-9999-9999-9999-999999999999", sb.ID, agents.SandboxNetworkChange{}); !errors.Is(err, agents.ErrSandboxNetworkRefused) {
		t.Fatalf("another account's update = %v", err)
	}

	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || claim.NetworkRevision != 1 || !slices.Equal(claim.EgressAllow, []string{"pypi.org"}) {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	// Starting on a node not yet known to apply live updates: refused.
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 1}); !errors.Is(err, agents.ErrSandboxNetworkRefused) {
		t.Fatalf("update while starting = %v", err)
	}
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok", "node-1", "inst-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSandboxNetworkApplied(ctx, sb.ID, "tok", 1); err != nil {
		t.Fatal(err)
	}

	// Ready on a node that does not apply live updates: refused.
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 1, EgressAllow: []string{"npmjs.org"}}); !errors.Is(err, agents.ErrSandboxNetworkRefused) {
		t.Fatalf("update on an old node = %v", err)
	}
	if n, err := s.SandboxNetworkState(ctx, account, sb.ID); err != nil || n.Revision != 1 || n.AppliedRevision != 1 || n.LiveUpdate {
		t.Fatalf("state after a refusal = %+v, %v", n, err)
	}

	if err := s.SetSandboxNetworkLive(ctx, sb.ID, "other", agents.SandboxNetworkBoot{Live: true, Credentials: true}); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("live under another lease = %v", err)
	}
	if err := s.SetSandboxNetworkLive(ctx, sb.ID, "tok", agents.SandboxNetworkBoot{Live: true, IPv6: true}); err != nil {
		t.Fatal(err)
	}
	const set = "44444444-4444-4444-4444-444444444444"
	change := agents.SandboxNetworkChange{ExpectedRevision: 1,
		EgressAllow: []string{"npmjs.org"}, EgressDeny: []string{"evil.npmjs.org"}, ReplaceCredentials: true,
		CredentialsSealed: []byte("sealed"), CredentialsSet: set,
		Credentials: []api.SandboxCredentialView{{Env: "T", Hosts: []string{"npmjs.org"}, Source: "value"}}}
	// A running VM that cannot broker credentials is not given any.
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, change); !errors.Is(err, agents.ErrSandboxNetworkRefused) {
		t.Fatalf("credentials to a VM without a broker = %v", err)
	}
	if n, err := s.SandboxNetworkState(ctx, account, sb.ID); err != nil || !n.LiveUpdate || n.CredentialsUpdate || !n.IPv6 {
		t.Fatalf("state = %+v, %v", n, err)
	}
	if err := s.SetSandboxNetworkLive(ctx, sb.ID, "tok", agents.SandboxNetworkBoot{Live: true, Credentials: true}); err != nil {
		t.Fatal(err)
	}
	rev, st, err = s.UpdateSandboxNetwork(ctx, account, sb.ID, change)
	if err != nil || rev != 2 || st != agents.SandboxReady {
		t.Fatalf("live update = %d %q %v", rev, st, err)
	}
	if _, err := s.SandboxNetworkPolicy(ctx, sb.ID, "other"); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("policy under another lease = %v", err)
	}
	p, err := s.SandboxNetworkPolicy(ctx, sb.ID, "tok")
	if err != nil || p.Revision != 2 || !slices.Equal(p.EgressAllow, []string{"npmjs.org"}) || !slices.Equal(p.EgressDeny, []string{"evil.npmjs.org"}) ||
		string(p.CredentialsSealed) != "sealed" || p.CredentialsSet != set {
		t.Fatalf("policy = %+v, %v", p, err)
	}
	if lease, err := s.RenewSandbox(ctx, sb.ID, "tok", ttl, claim.CreatedAt); err != nil || lease.NetworkRevision != 2 {
		t.Fatalf("renew = %+v, %v", lease, err)
	}

	// A change built from an older revision is refused and changes nothing.
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 1, EgressAllow: []string{"evil.com"}}); !errors.Is(err, agents.ErrSandboxNetworkConflict) {
		t.Fatalf("stale update = %v", err)
	}
	// Kept credentials stay when only rules change.
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 2, EgressAllow: []string{"npmjs.org", "pypi.org"}}); err != nil {
		t.Fatal(err)
	}
	if p, err := s.SandboxNetworkPolicy(ctx, sb.ID, "tok"); err != nil || p.Revision != 3 || string(p.CredentialsSealed) != "sealed" {
		t.Fatalf("policy after a rules-only change = %+v, %v", p, err)
	}
	// Removing them clears the sealed set.
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 3, EgressAllow: []string{"npmjs.org"}, ReplaceCredentials: true}); err != nil {
		t.Fatal(err)
	}
	if p, err := s.SandboxNetworkPolicy(ctx, sb.ID, "tok"); err != nil || p.Revision != 4 || len(p.CredentialsSealed) != 0 || p.CredentialsSet != "" {
		t.Fatalf("policy after removing credentials = %+v, %v", p, err)
	}

	if err := s.MarkSandboxNetworkApplied(ctx, sb.ID, "other", 4); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("applied under another lease = %v", err)
	}
	if err := s.MarkSandboxNetworkApplied(ctx, sb.ID, "tok", 4); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSandboxNetworkApplied(ctx, sb.ID, "tok", 2); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSandboxNetworkApplied(ctx, sb.ID, "tok", 9); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SandboxNetworkState(ctx, account, sb.ID); err != nil || n.Revision != 4 || n.AppliedRevision != 4 || !n.LiveUpdate {
		t.Fatalf("applied revision = %+v, %v (want 4: never backwards, never past the row)", n, err)
	}

	if err := s.FinishSandbox(ctx, sb.ID, "tok", agents.SandboxClosed, "closed", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 4}); !errors.Is(err, agents.ErrSandboxNetworkRefused) {
		t.Fatalf("update of an ended session = %v", err)
	}
	if _, err := s.SandboxNetworkState(ctx, account, "88888888-8888-8888-8888-888888888888"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("state of a missing session = %v", err)
	}
}

// adr: 20261210094342 §3 — a VM's live-update flags hold only under the
// lease that recorded them, and a pausing VM on a node without live updates
// is refused like a running one.
func TestSandboxNetworkFlagsFollowTheirLease(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web", EgressAllow: []string{"github.com"}})
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if err := s.SetSandboxNetworkLive(ctx, sb.ID, "tok", agents.SandboxNetworkBoot{Live: true, Credentials: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok", "node-1", "inst-1"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SandboxNetworkState(ctx, account, sb.ID); err != nil || !n.LiveUpdate || !n.CredentialsUpdate {
		t.Fatalf("state under the recording lease = %+v, %v", n, err)
	}
	// Another agentd takes the session over without recording the flags.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET lease_token='other' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SandboxNetworkState(ctx, account, sb.ID); err != nil || n.LiveUpdate || n.CredentialsUpdate {
		t.Fatalf("state under a lease that did not record them = %+v, %v", n, err)
	}
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{EgressAllow: []string{"pypi.org"}}); !errors.Is(err, agents.ErrSandboxNetworkRefused) {
		t.Fatalf("update under a lease that did not record the flags = %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='pausing', lease_token='tok' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSandboxNetworkLive(ctx, sb.ID, "tok", agents.SandboxNetworkBoot{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{EgressAllow: []string{"pypi.org"}}); !errors.Is(err, agents.ErrSandboxNetworkRefused) {
		t.Fatalf("update of a pausing session without live updates = %v", err)
	}
}

// A start's ready write also records what its VM's network can do and runs,
// so a change made as soon as the session is ready is accepted. Under
// another lease it changes nothing.
func TestMarkSandboxReadyWithNetwork(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web"})
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{EgressAllow: []string{"pypi.org"}}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	boot := agents.SandboxNetworkBoot{Live: true, IPv6: true}
	if err := s.MarkSandboxReadyWithNetwork(ctx, sb.ID, "other", "node-1", "inst-1", boot, 1); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("ready under another lease = %v", err)
	}
	if n, err := s.SandboxNetworkState(ctx, account, sb.ID); err != nil || n.LiveUpdate || n.AppliedRevision != 0 {
		t.Fatalf("state after a lost lease = %+v, %v", n, err)
	}
	// A revision newer than the row's is never recorded as applied.
	if err := s.MarkSandboxReadyWithNetwork(ctx, sb.ID, "tok", "node-1", "inst-1", boot, 9); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SandboxNetworkState(ctx, account, sb.ID); err != nil || !n.LiveUpdate || n.CredentialsUpdate || !n.IPv6 || n.AppliedRevision != 1 {
		t.Fatalf("state = %+v, %v", n, err)
	}
	if rev, st, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 1, EgressAllow: []string{"npmjs.org"}}); err != nil || rev != 2 || st != agents.SandboxReady {
		t.Fatalf("update once ready = %d %q %v", rev, st, err)
	}
}
