// adr: 20261225220552
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPreviewDomains(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	const domain = "preview.theirs.com"
	sb := admitSandbox(t, s, agents.SandboxAdmission{})
	d, err := s.CreatePreviewDomain(ctx, account, domain, "token-of-the-account", 1)
	if err != nil || d.VerifiedAt != nil || d.ChallengeToken != "token-of-the-account" {
		t.Fatalf("create = %+v, %v", d, err)
	}
	var limit *agents.LimitError
	if _, err := s.CreatePreviewDomain(ctx, account, "b.theirs.com", "token-of-the-account", 1); !errors.As(err, &limit) {
		t.Fatalf("past the limit = %v", err)
	}
	if _, err := s.CreatePreviewDomain(ctx, account, domain, "token-of-the-account", 5); !errors.Is(err, agents.ErrPreviewDomainExists) {
		t.Fatalf("twice = %v", err)
	}
	rival, err := s.CreatePreviewDomain(ctx, other, domain, "token-of-the-other", 1)
	if err != nil {
		t.Fatalf("another account may ask for the same name: %v", err)
	}
	route := func() []string {
		t.Helper()
		r, err := s.PreviewRoute(ctx, sb.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r.Domains
	}
	if got := route(); len(got) != 0 {
		t.Fatalf("an unverified domain routes: %v", got)
	}
	long := time.Now().Add(-time.Hour)
	check := func(id string, c agents.PreviewDomainCheck, lapse time.Time) error {
		return s.RecordPreviewDomainCheck(ctx, id, c, lapse)
	}
	if err := check(d.ID, agents.PreviewDomainCheck{TXT: true, Routing: true, Delegation: true}, long); err != nil {
		t.Fatal(err)
	}
	if got := route(); len(got) != 1 || got[0] != domain {
		t.Fatalf("verified domain does not route: %v", got)
	}
	if err := check(rival.ID, agents.PreviewDomainCheck{TXT: true}, long); !errors.Is(err, agents.ErrPreviewDomainHeld) {
		t.Fatalf("two holders: %v", err)
	}
	if r, err := s.PreviewDomain(ctx, other, domain); err != nil || r.VerifiedAt != nil || r.CheckedAt == nil {
		t.Fatalf("the refused check = %+v, %v; want counted and unverified", r, err)
	}

	// A missing record is noted first and ends the hold only when it lapsed.
	if err := check(d.ID, agents.PreviewDomainCheck{Routing: true}, long); err != nil {
		t.Fatal(err)
	}
	got, err := s.PreviewDomain(ctx, account, domain)
	if err != nil || got.VerifiedAt == nil || got.MissingSince == nil {
		t.Fatalf("first miss = %+v, %v", got, err)
	}
	if err := check(d.ID, agents.PreviewDomainCheck{TXTUnknown: true}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.PreviewDomain(ctx, account, domain); got.VerifiedAt == nil {
		t.Fatal("a resolver failure ended the hold")
	}
	if err := check(d.ID, agents.PreviewDomainCheck{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.PreviewDomain(ctx, account, domain); got.VerifiedAt != nil || got.MissingSince != nil {
		t.Fatalf("lapsed = %+v", got)
	}
	if err := check(rival.ID, agents.PreviewDomainCheck{TXT: true}, long); err != nil {
		t.Fatalf("the name is free again: %v", err)
	}

	if err := s.DeletePreviewDomain(ctx, account, domain); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePreviewDomain(ctx, account, domain); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("delete twice = %v", err)
	}
}

func TestSandboxPreviewDomainsDue(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	d, err := s.CreatePreviewDomain(ctx, account, "preview.theirs.com", "token-of-the-account", 1)
	if err != nil {
		t.Fatal(err)
	}
	due := func(in time.Duration) int {
		t.Helper()
		list, err := s.PreviewDomainsDue(ctx, time.Now().Add(in), 24*time.Hour, 5*time.Minute, 7*24*time.Hour, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if due(0) != 1 {
		t.Fatal("a new domain is not due")
	}
	if err := s.RecordPreviewDomainCheck(ctx, d.ID, agents.PreviewDomainCheck{TXT: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if due(0) != 0 || due(10*time.Minute) != 1 {
		t.Fatal("an unfinished domain is checked again after minutes")
	}
	if err := s.RecordPreviewDomainCheck(ctx, d.ID, agents.PreviewDomainCheck{TXT: true, Routing: true, Delegation: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if due(10*time.Minute) != 0 || due(25*time.Hour) != 1 {
		t.Fatal("a finished domain is checked again after a day")
	}
}
