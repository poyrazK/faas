// adr: 20261128180713 §2 amendment 1 — one email per owner names each
// profile and its date; an organization's owners and admins get it; a
// failed send keeps the claim; a profile used since is dropped.
package sandboxprofilenotify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fake struct {
	due       []agentstore.ProfileExpiryNotice
	finished  map[string]bool
	accounts  map[string]state.Account
	members   []state.OrgMembership
	mails     []sent
	failMails bool
}

type sent struct{ to, subject, body, key string }

func (f *fake) ClaimProfileExpiryNotices(context.Context, int, time.Duration, time.Duration) ([]agentstore.ProfileExpiryNotice, error) {
	return f.due, nil
}

func (f *fake) FinishProfileExpiryNotices(_ context.Context, ids []string, sent bool) error {
	for _, id := range ids {
		f.finished[id] = sent
	}
	return nil
}

func (f *fake) AccountByID(_ context.Context, id string) (state.Account, error) {
	a, ok := f.accounts[id]
	if !ok {
		return state.Account{}, state.ErrNotFound
	}
	return a, nil
}

func (f *fake) OrgByID(_ context.Context, id string) (state.Org, error) {
	if id != "org" {
		return state.Org{}, state.ErrNotFound
	}
	return state.Org{ID: id, Slug: "acme"}, nil
}

func (f *fake) ListOrgMembers(context.Context, string) ([]state.OrgMembership, error) {
	return f.members, nil
}

func (f *fake) SendEmail(_ context.Context, to, subject, body, key string) error {
	if f.failMails {
		return errors.New("mail down")
	}
	f.mails = append(f.mails, sent{to, subject, body, key})
	return nil
}

func verified(id string) state.Account {
	now := time.Now()
	return state.Account{ID: id, Email: id + "@example.com", EmailVerifiedAt: &now}
}

func notice(id, owner, name string, expires time.Time) agentstore.ProfileExpiryNotice {
	return agentstore.ProfileExpiryNotice{ID: id, OwnerID: owner, OwnerPlan: "pro", Name: name, Kind: agentstore.ProfileKindBrowser,
		LastUsedAt: expires.AddDate(0, 0, -90), NoticeAt: expires.AddDate(0, 0, -7), ExpiresAt: expires, Current: true}
}

func run(t *testing.T, f *fake) (outcomes []string, err error) {
	t.Helper()
	f.finished = map[string]bool{}
	n := &Notifier{Notices: f, People: f, Mail: f, Outcome: func(o string) { outcomes = append(outcomes, o) }}
	err = n.RunOnce(context.Background())
	return outcomes, err
}

func TestOneEmailPerOwner(t *testing.T) {
	day := time.Date(2027, 1, 10, 9, 30, 0, 0, time.UTC)
	used := notice("p3", "ann", "used-again", day)
	used.Current = false
	desktop := notice("p4", "ann", "work", day.AddDate(0, 0, 2))
	desktop.Kind = agentstore.ProfileKindDesktop
	f := &fake{accounts: map[string]state.Account{"ann": verified("ann"), "bob": {ID: "bob", Email: "bob@example.com"}},
		due: []agentstore.ProfileExpiryNotice{notice("p2", "ann", "shop", day.AddDate(0, 0, 1)), notice("p1", "ann", "bank", day), used, desktop,
			notice("p5", "bob", "x", day), notice("p6", "gone", "y", day)}}
	outcomes, err := run(t, f)
	if err != nil || !slices.Equal(outcomes, []string{OutcomeSent, OutcomeSkipped, OutcomeSkipped}) {
		t.Fatalf("outcomes %v, %v", outcomes, err)
	}
	if len(f.mails) != 1 || f.mails[0].to != "ann@example.com" || f.mails[0].subject != "3 saved sandbox profiles will be deleted soon" {
		t.Fatalf("mails %+v", f.mails)
	}
	body := f.mails[0].body
	bank, shop := strings.Index(body, "bank (browser): last used 2026-10-12, deleted after 2027-01-10 09:30 UTC"), strings.Index(body, "shop (browser)")
	if bank < 0 || shop < bank || strings.Contains(body, "used-again") || !strings.Contains(body, "--browser --profile bank\n") ||
		!strings.Contains(body, `"desktop_profile": {"name": "work"}`) || strings.Contains(body, "--org") {
		t.Fatalf("body:\n%s", body)
	}
	for id, wantSent := range map[string]bool{"p1": true, "p2": true, "p3": false, "p4": true, "p5": false, "p6": false} {
		if got, ok := f.finished[id]; !ok || got != wantSent {
			t.Fatalf("%s finished %v, %v; want sent %v", id, ok, got, wantSent)
		}
	}
}

func TestOrganizationOwnersAndAdminsAreEmailed(t *testing.T) {
	removed := time.Now()
	p := notice("p1", "org", "crm", time.Now().AddDate(0, 0, 7))
	p.OrgOwned = true
	f := &fake{due: []agentstore.ProfileExpiryNotice{p},
		accounts: map[string]state.Account{"o": verified("o"), "a": verified("a"), "d": verified("d"), "x": verified("x")},
		members: []state.OrgMembership{{AccountID: "o", Role: state.OrgRoleOwner}, {AccountID: "a", Role: state.OrgRoleAdmin},
			{AccountID: "d", Role: state.OrgRoleDeveloper}, {AccountID: "x", Role: state.OrgRoleAdmin, RemovedAt: &removed}}}
	if _, err := run(t, f); err != nil {
		t.Fatal(err)
	}
	if len(f.mails) != 2 || f.mails[0].to != "o@example.com" || f.mails[1].to != "a@example.com" || f.mails[0].key == f.mails[1].key {
		t.Fatalf("mails %+v", f.mails)
	}
	if b := f.mails[0].body; !strings.Contains(b, "organization acme") || !strings.Contains(b, "--profile crm --profile-org acme\n") ||
		!strings.Contains(b, "profiles list --org acme\n") {
		t.Fatalf("body:\n%s", b)
	}
}

func TestAFailedEmailIsTriedAgainWithTheSameKey(t *testing.T) {
	f := &fake{due: []agentstore.ProfileExpiryNotice{notice("p1", "ann", "shop", time.Now())}, failMails: true,
		accounts: map[string]state.Account{"ann": verified("ann")}}
	outcomes, err := run(t, f)
	if err == nil || !slices.Equal(outcomes, []string{OutcomeFailed}) || len(f.finished) != 0 {
		t.Fatalf("outcomes %v, finished %v, %v", outcomes, f.finished, err)
	}
	if a, b := idempotencyKey(f.due, "ann"), idempotencyKey(f.due, "ann"); a != b {
		t.Fatalf("keys %s and %s", a, b)
	}
}

func TestMessageForAPlanWithoutProfiles(t *testing.T) {
	p := notice("p1", "ann", "shop", time.Now())
	p.OwnerPlan = "free"
	subject, body := Message([]agentstore.ProfileExpiryNotice{p}, "")
	if subject != "A saved sandbox profile will be deleted soon" || !strings.Contains(body, "upgrade the plan") || strings.Contains(body, "session create") {
		t.Fatalf("%s\n%s", subject, body)
	}
}
