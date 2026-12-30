// adr: 20261230143000 §1–§3 — a policy's revision rises only when its rules
// change; a session records the revision its rules came from, so one behind is
// found until it is brought up to date; a policy a live session uses stays.
package agents_test

import (
	"context"
	"errors"
	"slices"
	"testing"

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
