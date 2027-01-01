// adr: 20261230143000 §1–§3 — a policy's revision rises only when its rules
// change; a session records the revision its rules came from, so one behind is
// found until it is brought up to date; a policy a live session uses stays.
package agents_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestNetworkPolicyStore(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	put := func(allow ...string) agents.NetworkPolicyInfo {
		t.Helper()
		p, err := s.PutNetworkPolicy(ctx, account, agents.NetworkPolicy{Name: "ci", Allow: allow}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	behind := func() []string {
		t.Helper()
		list, err := s.SandboxesBehindNetworkPolicy(ctx, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, b := range list {
			if b.AccountID != account {
				t.Fatalf("behind = %+v", b)
			}
			ids = append(ids, b.ID)
		}
		return ids
	}

	first := put("github.com")
	if again := put("github.com"); first.Revision != 1 || again.Revision != 1 || again.ID != first.ID {
		t.Fatalf("saved twice = %+v, then %+v", first, again)
	}
	var limit *agents.LimitError
	if _, err := s.PutNetworkPolicy(ctx, account, agents.NetworkPolicy{Name: "two", Deny: []string{"a.com"}}, 1); !errors.As(err, &limit) {
		t.Fatalf("past the limit = %v", err)
	}
	if _, err := s.NetworkPolicy(ctx, "99999999-9999-9999-9999-999999999999", "ci"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's read = %v", err)
	}

	own := agents.SandboxOwnEgress{Allow: []string{"api.github.com"}, Deny: []string{"gist.github.com"}, Report: true}
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web", EgressAllow: []string{"api.github.com"},
		NetworkPolicy: &first.NetworkPolicy, OwnEgress: own})
	got, err := s.Sandbox(ctx, account, sb.ID)
	if err != nil || got.NetworkPolicy != "ci" || !slices.Equal(got.OwnEgress.Allow, own.Allow) || !slices.Equal(got.OwnEgress.Deny, own.Deny) || !got.OwnEgress.Report {
		t.Fatalf("session = %q %+v, %v", got.NetworkPolicy, got.OwnEgress, err)
	}
	if ids := behind(); len(ids) != 0 {
		t.Fatalf("behind before an edit = %v", ids)
	}

	second := put("api.github.com", "pypi.org")
	if second.Revision != 2 || second.Active != 1 || second.Pending != 1 {
		t.Fatalf("after an edit = %+v", second)
	}
	if ids := behind(); !slices.Equal(ids, []string{sb.ID}) {
		t.Fatalf("behind = %v", ids)
	}
	if err := s.MarkSandboxNetworkPolicy(ctx, account, sb.ID, 7, second.NetworkPolicy); !errors.Is(err, agents.ErrSandboxNetworkConflict) {
		t.Fatalf("mark at another revision = %v", err)
	}
	if err := s.MarkSandboxNetworkPolicy(ctx, account, sb.ID, 0, second.NetworkPolicy); err != nil {
		t.Fatal(err)
	}
	if ids := behind(); len(ids) != 0 {
		t.Fatalf("behind after the mark = %v", ids)
	}

	third := put("pypi.org")
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{EgressAllow: []string{"pypi.org"},
		NetworkPolicy: &third.NetworkPolicy}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.NetworkPolicy != "ci" || !slices.Equal(got.EgressAllow, []string{"pypi.org"}) || len(got.OwnEgress.Allow) != 0 {
		t.Fatalf("updated session = %+v, %v", got, err)
	}
	if ids := behind(); len(ids) != 0 {
		t.Fatalf("behind after an update = %v", ids)
	}

	if err := s.DeleteNetworkPolicy(ctx, account, "ci"); !errors.Is(err, agents.ErrNetworkPolicyInUse) {
		t.Fatalf("delete in use = %v", err)
	}
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNetworkPolicy(ctx, account, "ci"); err != nil {
		t.Fatalf("delete once unused = %v", err)
	}
	if err := s.DeleteNetworkPolicy(ctx, account, "ci"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("delete twice = %v", err)
	}
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 2, NetworkPolicy: &third.NetworkPolicy}); !errors.Is(err, agents.ErrNetworkPolicyGone) {
		t.Fatalf("a deleted policy given to a session = %v", err)
	}
	a := sandboxAdmission(agents.SandboxAdmission{NetworkMode: "web", NetworkPolicy: &third.NetworkPolicy})
	if _, err := s.CreateSandbox(ctx, a); !errors.Is(err, agents.ErrNetworkPolicyGone) {
		t.Fatalf("a session admitted on a deleted policy = %v", err)
	}
}

// adr: 20261230143000 §3 — a kept checkpoint holds its source's policy, and
// what starts from another session's memory takes the policy's current rules.
func TestNetworkPolicyOfCheckpointsAndForks(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	src, checkpoint := startSource(t, pool, s)
	put := func(allow ...string) agents.NetworkPolicy {
		t.Helper()
		p, err := s.PutNetworkPolicy(ctx, account, agents.NetworkPolicy{Name: "ci", Allow: allow}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return p.NetworkPolicy
	}
	first := put("evil-example.com", "github.com")
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET network_mode='web', egress_allow='{evil-example.com,github.com}',
		network_policy_id=$2, network_policy_revision=$3 WHERE id=$1`, src.ID, first.ID, first.Revision); err != nil {
		t.Fatal(err)
	}
	rules := func(p agents.NetworkPolicy) *agents.SandboxPolicyRules {
		return &agents.SandboxPolicyRules{Policy: p, EgressAllow: p.Allow, EgressDeny: []string{"gist.github.com"}}
	}
	fork := func(r *agents.SandboxPolicyRules) agents.Sandbox {
		t.Helper()
		out, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: src.ID, Count: 1,
			Kind: agents.SandboxEphemeral, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, Rules: r})
		if err != nil {
			t.Fatal(err)
		}
		return out[0]
	}
	// Rules of the revision the source has leave the copied ones alone.
	if sb := fork(rules(first)); !slices.Equal(sb.EgressAllow, first.Allow) || len(sb.EgressDeny) != 0 {
		t.Fatalf("fork at the source's revision = %v, deny %v", sb.EgressAllow, sb.EgressDeny)
	}
	second := put("github.com")
	started := []agents.Sandbox{fork(rules(second))}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1", src.ID); err != nil {
		t.Fatal(err)
	}
	more, err := s.StartSandboxCheckpoint(ctx, agents.SandboxCheckpointStart{AccountID: account, Ref: checkpoint, Count: 2,
		Kind: agents.SandboxEphemeral, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, Rules: rules(second)})
	if err != nil {
		t.Fatal(err)
	}
	for _, sb := range append(started, more...) {
		if sb.NetworkPolicy != "ci" || !slices.Equal(sb.EgressAllow, second.Allow) || !slices.Equal(sb.EgressDeny, []string{"gist.github.com"}) {
			t.Errorf("started = %q allow %v, deny %v", sb.NetworkPolicy, sb.EgressAllow, sb.EgressDeny)
		}
	}
	behind, err := s.SandboxesBehindNetworkPolicy(ctx, "", 10)
	if err != nil || len(behind) != 1 {
		t.Fatalf("behind = %+v, %v; want the first fork only", behind, err)
	}

	if _, err := pool.Exec(ctx, "UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE state<>'closed'"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNetworkPolicy(ctx, account, "ci"); !errors.Is(err, agents.ErrNetworkPolicyInUse) {
		t.Fatalf("delete with a checkpoint kept = %v", err)
	}
	if err := s.DeleteSandboxCheckpoint(ctx, account, checkpoint); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNetworkPolicy(ctx, account, "ci"); err != nil {
		t.Fatalf("delete once the checkpoint is gone = %v", err)
	}
}
