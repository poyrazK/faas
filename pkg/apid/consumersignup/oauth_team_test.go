package consumersignup

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// teamJoinHost answers what OAuth enrollment needs; every other Host
// method is unused here and panics through the nil embedded interface.
type teamJoinHost struct {
	Host
	store  state.Store
	teams  bool
	audits []string
}

func (h *teamJoinHost) Store() state.Store                         { return h.store }
func (h *teamJoinHost) Released(string) bool                       { return true }
func (h *teamJoinHost) TeamsReleased(context.Context, string) bool { return h.teams }
func (h *teamJoinHost) Audit(_ context.Context, event, _ string, _ map[string]any) {
	h.audits = append(h.audits, event)
}

type teamJoinFixture struct {
	ctx            context.Context
	mem            *state.MemStore
	accountID, app string
	paid           string // a plan that is not free
	team           state.APIConsumer
}

func newTeamJoinFixture(t *testing.T) teamJoinFixture {
	t.Helper()
	ctx := context.Background()
	mem := state.NewMemStore()
	acct, err := mem.CreateAccount(ctx, "seller@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "tools", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	plan := func(name string, seats int) string {
		t.Helper()
		p, err := mem.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: acct.ID, AppID: app.ID, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if err := mem.SetAPIConsumerPlanMaxMembers(ctx, acct.ID, p.ID, seats); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	// "pro" has no rate card, so it does not charge nothing: it is paid.
	free, paid, seats := plan("free", 1), plan("pro", 1), plan("team", 3)
	if _, err := mem.PutAPIConsumerSignupSettings(ctx, state.APIConsumerSignupSettings{AccountID: acct.ID, AppID: app.ID, Enabled: true,
		Provider: state.APIConsumerSignupProviderStripe, PlanIDs: []string{free}, KeyScopes: []string{"write"}, DisplayName: "Tools",
		DailyLimit: 10, FreePlanID: free, OAuthConsumers: true}); err != nil {
		t.Fatal(err)
	}
	team, err := mem.CreateAPIConsumer(ctx, acct.ID, app.ID, "acme", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.AssignAPIConsumerPlan(ctx, state.APIConsumerPlanAssignment{AccountID: acct.ID, AppID: app.ID, ConsumerID: team.ID,
		PlanID: seats, EffectiveFrom: time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	return teamJoinFixture{ctx: ctx, mem: mem, accountID: acct.ID, app: app.ID, paid: paid, team: team}
}

func (f teamJoinFixture) invite(t *testing.T, email string) state.APIConsumerMember {
	t.Helper()
	m, err := f.mem.InviteAPIConsumerMember(f.ctx, state.APIConsumerMemberInvite{AccountID: f.accountID, ConsumerID: f.team.ID, Email: email,
		Role: state.APIConsumerMemberMember, TokenHash: []byte(uuid.NewString()), Now: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f teamJoinFixture) enroll(t *testing.T, s *Service, subject, email string, verified bool) OAuthEnrollment {
	t.Helper()
	e, err := s.EnrollOAuthMember(f.ctx, state.APIConsumerEnrollment{AccountID: f.accountID, AppID: f.app, Issuer: "https://login.example",
		Subject: subject, Email: email, EmailVerified: verified})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// adr: 20261209184216 — an OAuth caller joins the team that invited their
// address only when the issuer verified it and teams are released; a free
// consumer of theirs closes, a paid one keeps them out, and every later
// sign-in is attributed to their member.
func TestEnrollOAuthJoinsTeamOnVerifiedEmail(t *testing.T) {
	t.Run("verified email joins", func(t *testing.T) {
		f := newTeamJoinFixture(t)
		host := &teamJoinHost{store: f.mem, teams: true}
		s := &Service{Host: host}
		invite := f.invite(t, "eve@example.com")
		e := f.enroll(t, s, "eve", "EVE@example.com", true)
		if e.Consumer.ID != f.team.ID || e.MemberID != invite.ID || e.Created {
			t.Fatalf("enrollment = %+v; want the team %s as member %s", e, f.team.ID, invite.ID)
		}
		if again := f.enroll(t, s, "eve", "eve@example.com", true); again.Consumer.ID != f.team.ID || again.MemberID != invite.ID {
			t.Fatalf("next sign-in = %+v", again)
		}
		if fmt.Sprint(host.audits) != "[api_consumer.member_joined]" {
			t.Fatalf("audits = %v", host.audits)
		}
	})
	t.Run("a free consumer of the caller closes as linked", func(t *testing.T) {
		f := newTeamJoinFixture(t)
		s := &Service{Host: &teamJoinHost{store: f.mem, teams: true}}
		solo := f.enroll(t, s, "eve", "eve@example.com", true)
		if solo.Consumer.ID == f.team.ID || !solo.Created {
			t.Fatalf("first sign-in = %+v; want her own consumer", solo)
		}
		invite := f.invite(t, "eve@example.com")
		if e := f.enroll(t, s, "eve", "eve@example.com", true); e.Consumer.ID != f.team.ID || e.MemberID != invite.ID {
			t.Fatalf("sign-in after the invite = %+v", e)
		}
		if c, _ := f.mem.GetAPIConsumerByID(f.ctx, f.accountID, solo.Consumer.ID); c.Active() {
			t.Fatal("her own consumer is still active")
		}
	})
	t.Run("a paid consumer keeps the caller out", func(t *testing.T) {
		f := newTeamJoinFixture(t)
		host := &teamJoinHost{store: f.mem, teams: true}
		clock := time.Now().UTC()
		s := &Service{Host: host, Now: func() time.Time { return clock }}
		solo := f.enroll(t, s, "eve", "eve@example.com", true)
		// She upgrades the minute after her free sign-up.
		clock = clock.Add(2 * time.Minute)
		if _, err := f.mem.AssignAPIConsumerPlan(f.ctx, state.APIConsumerPlanAssignment{AccountID: f.accountID, AppID: f.app,
			ConsumerID: solo.Consumer.ID, PlanID: f.paid, EffectiveFrom: clock.Truncate(time.Minute).Add(-time.Minute)}); err != nil {
			t.Fatal(err)
		}
		invite := f.invite(t, "eve@example.com")
		if e := f.enroll(t, s, "eve", "eve@example.com", true); e.Consumer.ID != solo.Consumer.ID || e.MemberID != "" {
			t.Fatalf("paid caller = %+v; want her own consumer", e)
		}
		if got, _ := f.mem.GetAPIConsumerMember(f.ctx, f.accountID, invite.ID); got.Status != state.APIConsumerMemberInvited {
			t.Fatalf("invite after a refused join = %+v", got)
		}
		if fmt.Sprint(host.audits) != "[api_consumer.created api_consumer.oauth_enrolled api_consumer.member_join_refused]" {
			t.Fatalf("audits = %v", host.audits)
		}
	})
	for name, tc := range map[string]struct {
		verified, released bool
	}{
		"unverified email": {false, true},
		"teams off":        {true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTeamJoinFixture(t)
			s := &Service{Host: &teamJoinHost{store: f.mem, teams: tc.released}}
			f.invite(t, "eve@example.com")
			if e := f.enroll(t, s, "eve", "eve@example.com", tc.verified); e.Consumer.ID == f.team.ID || !e.Created {
				t.Fatalf("enrollment = %+v; want her own consumer", e)
			}
		})
	}
}
