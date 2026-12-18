package state_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// checkAPIConsumerTeams runs the ADR-20261209184216 store contract: the
// owner row is created lazily and once, invites count against the current
// plan's seats, a removed member's keys are revoked with them, the owner is
// never updated or removed, ownership moves to an active member, and member
// usage adds up per UTC day.
func checkAPIConsumerTeams(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	teams := st.(state.APIConsumerTeamStore)
	plans := st.(state.APIConsumerPlanStore)
	consumer, err := st.CreateAPIConsumer(ctx, accountID, appID, "team", "Team")
	if err != nil {
		t.Fatal(err)
	}
	hook, err := st.CreateAppWebhook(ctx, state.AppWebhook{AppID: appID, AccountID: accountID, TargetURL: "https://owner.example/team",
		SecretSealed: []byte("sealed"), Enabled: true, EventFilter: []string{api.WebhookEventConsumerMemberJoined, api.WebhookEventConsumerMemberRemoved}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	token := func() []byte { return []byte(uuid.NewString()) }
	seats := func(want int) {
		t.Helper()
		if n, err := teams.APIConsumerTeamSeatsInUse(ctx, accountID, consumer.ID, now); err != nil || n != want {
			t.Fatalf("seats in use = %d, %v; want %d", n, err, want)
		}
	}
	seats(1)
	if _, err := teams.APIConsumerTeamSeatsInUse(ctx, accountID, uuid.NewString(), now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("seats of an unknown consumer: %v", err)
	}
	invite := func(email string, role state.APIConsumerMemberRole, hash []byte) (state.APIConsumerMember, error) {
		return teams.InviteAPIConsumerMember(ctx, state.APIConsumerMemberInvite{AccountID: accountID, ConsumerID: consumer.ID,
			Email: email, Role: role, TokenHash: hash, Now: now})
	}

	owner, err := teams.EnsureAPIConsumerOwner(ctx, accountID, consumer.ID, "own@example.com")
	if err != nil || owner.Role != state.APIConsumerMemberOwner || owner.Status != state.APIConsumerMemberActive || owner.JoinedAt == nil {
		t.Fatalf("owner = %+v, %v", owner, err)
	}
	if again, err := teams.EnsureAPIConsumerOwner(ctx, accountID, consumer.ID, "other@example.com"); err != nil || again.ID != owner.ID {
		t.Fatalf("second ensure = %+v, %v; want %s", again, err, owner.ID)
	}
	if _, err := teams.EnsureAPIConsumerOwner(ctx, uuid.NewString(), consumer.ID, ""); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("ensure on another account: %v", err)
	}

	// Default plan: one seat, held by the owner.
	var capErr *state.APIConsumerTeamCapError
	_, err = invite("a@example.com", state.APIConsumerMemberMember, token())
	if !errors.As(err, &capErr) || capErr.Limit != 1 || capErr.Observed != 1 {
		t.Fatalf("invite on a one-seat plan: %v", err)
	}
	if !errors.Is(err, state.ErrConflict) {
		t.Fatalf("cap error does not unwrap to ErrConflict: %v", err)
	}
	team, err := plans.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: accountID, AppID: appID, Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := teams.APIConsumerPlanMaxMembers(ctx, accountID, team.ID); err != nil || n != 1 {
		t.Fatalf("default max members = %d, %v", n, err)
	}
	for _, bad := range []int{0, api.ConsumerTeamMembersMax + 1} {
		if err := teams.SetAPIConsumerPlanMaxMembers(ctx, accountID, team.ID, bad); !errors.Is(err, state.ErrInvalidArgument) {
			t.Fatalf("max members %d: %v", bad, err)
		}
	}
	if err := teams.SetAPIConsumerPlanMaxMembers(ctx, uuid.NewString(), team.ID, 3); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("max members on another account: %v", err)
	}
	if err := teams.SetAPIConsumerPlanMaxMembers(ctx, accountID, team.ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.AssignAPIConsumerPlan(ctx, state.APIConsumerPlanAssignment{AccountID: accountID, AppID: appID, ConsumerID: consumer.ID,
		PlanID: team.ID, EffectiveFrom: now.Truncate(time.Minute).Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}

	if _, err := invite("not an email", state.APIConsumerMemberMember, token()); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("bad email: %v", err)
	}
	if _, err := invite("b@example.com", state.APIConsumerMemberOwner, token()); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("invite as owner: %v", err)
	}
	aliceToken := token()
	alice, err := invite("alice@example.com", state.APIConsumerMemberAdmin, aliceToken)
	if err != nil || alice.Status != state.APIConsumerMemberInvited || alice.InviteExpiresAt == nil ||
		alice.InviteExpiresAt.Sub(now.Add(api.ConsumerTeamInviteTTL)).Abs() > time.Millisecond {
		t.Fatalf("alice invite = %+v, %v", alice, err)
	}
	if _, err := invite("ALICE@example.com", state.APIConsumerMemberMember, token()); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate email: %v", err)
	}
	bobToken := token()
	if _, err := invite("bob@example.com", state.APIConsumerMemberMember, bobToken); err != nil {
		t.Fatal(err)
	}
	if _, err := invite("cy@example.com", state.APIConsumerMemberMember, token()); !errors.As(err, &capErr) || capErr.Limit != 3 || capErr.Observed != 3 {
		t.Fatalf("invite past three seats: %v", err)
	}
	seats(3)

	if _, err := teams.AcceptAPIConsumerInvite(ctx, aliceToken, "", now.Add(api.ConsumerTeamInviteTTL+time.Second)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("accept an expired invite: %v", err)
	}
	if _, err := teams.AcceptAPIConsumerInvite(ctx, token(), "", now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("accept an unknown token: %v", err)
	}
	if got, err := teams.APIConsumerInviteByToken(ctx, aliceToken, now); err != nil || got.ID != alice.ID {
		t.Fatalf("invite by token = %+v, %v", got, err)
	}
	if _, err := teams.APIConsumerInviteByToken(ctx, aliceToken, now.Add(api.ConsumerTeamInviteTTL+time.Second)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("expired invite by token: %v", err)
	}
	alice, err = teams.AcceptAPIConsumerInvite(ctx, aliceToken, "", now)
	if err != nil || alice.Status != state.APIConsumerMemberActive || alice.JoinedAt == nil || alice.InviteExpiresAt != nil {
		t.Fatalf("accepted = %+v, %v", alice, err)
	}
	if _, err := teams.AcceptAPIConsumerInvite(ctx, aliceToken, "", now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("accept twice: %v", err)
	}
	if _, err := teams.APIConsumerInviteByToken(ctx, aliceToken, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("accepted invite by token: %v", err)
	}

	member := state.APIConsumerMemberMember
	capUnits := int64(500)
	if _, err := teams.UpdateAPIConsumerMember(ctx, accountID, owner.ID, state.APIConsumerMemberUpdate{MonthlyUnitCap: &capUnits}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("update the owner: %v", err)
	}
	ownerRole := state.APIConsumerMemberOwner
	if _, err := teams.UpdateAPIConsumerMember(ctx, accountID, alice.ID, state.APIConsumerMemberUpdate{Role: &ownerRole}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("promote by update: %v", err)
	}
	if got, err := teams.UpdateAPIConsumerMember(ctx, accountID, alice.ID, state.APIConsumerMemberUpdate{Role: &member, MonthlyUnitCap: &capUnits}); err != nil ||
		got.Role != member || got.MonthlyUnitCap != capUnits {
		t.Fatalf("update alice = %+v, %v", got, err)
	}

	key, err := st.CreateConsumerKeyForConsumer(ctx, accountID, consumer.ID, "alice", "ck_alice", bytes.Repeat([]byte{1}, 32), []string{"write"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ownerKey, err := st.CreateConsumerKeyForConsumer(ctx, accountID, consumer.ID, "owner", "ck_owner", bytes.Repeat([]byte{2}, 32), []string{"write"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := teams.SetConsumerKeyMember(ctx, accountID, key.ID, uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("key to an unknown member: %v", err)
	}
	if err := teams.SetConsumerKeyMember(ctx, accountID, key.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if m, err := teams.ConsumerKeyMemberID(ctx, accountID, key.ID); err != nil || m != alice.ID {
		t.Fatalf("alice's key member = %q, %v", m, err)
	}
	if m, err := teams.ConsumerKeyMemberID(ctx, accountID, ownerKey.ID); err != nil || m != "" {
		t.Fatalf("owner's key member = %q, %v", m, err)
	}
	if _, err := teams.ConsumerKeyMemberID(ctx, uuid.NewString(), key.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("key member on another account: %v", err)
	}

	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for _, u := range []state.APIConsumerMemberUsageDay{
		{MemberID: alice.ID, Day: day.Add(3 * time.Hour), Requests: 4, Errors: 1, BillableUnits: 7},
		{MemberID: alice.ID, Day: day.Add(20 * time.Hour), Requests: 2, BillableUnits: 3},
		{MemberID: owner.ID, Day: day.AddDate(0, 0, -1), Requests: 1, BillableUnits: 1},
	} {
		if err := teams.AddAPIConsumerMemberUsage(ctx, accountID, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := teams.AddAPIConsumerMemberUsage(ctx, accountID, state.APIConsumerMemberUsageDay{MemberID: alice.ID, Day: day, Requests: 1, Errors: 2}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("errors over requests: %v", err)
	}
	if err := teams.AddAPIConsumerMemberUsage(ctx, uuid.NewString(), state.APIConsumerMemberUsageDay{MemberID: alice.ID, Day: day, Requests: 1}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("usage on another account: %v", err)
	}
	usage, err := teams.ListAPIConsumerMemberUsage(ctx, accountID, consumer.ID, day.AddDate(0, 0, -1), day)
	if err != nil || len(usage) != 2 {
		t.Fatalf("usage = %+v, %v", usage, err)
	}
	if u := usage[1]; u.MemberID != alice.ID || !u.Day.Equal(day) || u.Requests != 6 || u.Errors != 1 || u.BillableUnits != 10 || u.AppID != appID {
		t.Fatalf("alice day = %+v", u)
	}
	if n, err := teams.DeleteAPIConsumerMemberUsage(ctx, day); err != nil || n != 1 {
		t.Fatalf("prune = %d, %v", n, err)
	}

	if _, _, err := teams.RemoveAPIConsumerMember(ctx, accountID, owner.ID, now); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("remove the owner: %v", err)
	}
	removed, revoked, err := teams.RemoveAPIConsumerMember(ctx, accountID, alice.ID, now)
	if err != nil || revoked != 1 || removed.Status != state.APIConsumerMemberRemoved || removed.RemovedAt == nil {
		t.Fatalf("remove alice = %+v, %d, %v", removed, revoked, err)
	}
	if k, err := st.GetConsumerKeyByID(ctx, accountID, key.ID); err != nil || k.RevokedAt == nil {
		t.Fatalf("alice's key after removal = %+v, %v", k, err)
	}
	if k, err := st.GetConsumerKeyByID(ctx, accountID, ownerKey.ID); err != nil || k.RevokedAt != nil {
		t.Fatalf("owner's key after alice's removal = %+v, %v", k, err)
	}
	if _, n, err := teams.RemoveAPIConsumerMember(ctx, accountID, alice.ID, now); err != nil || n != 0 {
		t.Fatalf("remove twice = %d, %v", n, err)
	}
	seats(2)
	if _, err := teams.UpdateAPIConsumerMember(ctx, accountID, alice.ID, state.APIConsumerMemberUpdate{MonthlyUnitCap: &capUnits}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("update a removed member: %v", err)
	}
	// The freed seat takes a new invite, and alice's address can come back.
	if _, err := invite("alice@example.com", state.APIConsumerMemberMember, token()); err != nil {
		t.Fatalf("re-invite after removal: %v", err)
	}

	bob, err := teams.AcceptAPIConsumerInvite(ctx, bobToken, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := teams.TransferAPIConsumerOwnership(ctx, accountID, consumer.ID, alice.ID); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("transfer to a removed member: %v", err)
	}
	if err := teams.TransferAPIConsumerOwnership(ctx, accountID, consumer.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if m, err := teams.ConsumerKeyMemberID(ctx, accountID, ownerKey.ID); err != nil || m != owner.ID {
		t.Fatalf("old owner's key after transfer = %q, %v; want pinned to %s", m, err, owner.ID)
	}
	members, err := teams.ListAPIConsumerMembers(ctx, accountID, consumer.ID)
	if err != nil || len(members) != 4 {
		t.Fatalf("members = %+v, %v", members, err)
	}
	roles := map[string]state.APIConsumerMemberRole{}
	for _, m := range members {
		roles[m.ID] = m.Role
	}
	if roles[bob.ID] != state.APIConsumerMemberOwner || roles[owner.ID] != state.APIConsumerMemberAdmin {
		t.Fatalf("roles after transfer = %v", roles)
	}
	if got, err := teams.GetAPIConsumerMember(ctx, accountID, bob.ID); err != nil || got.Role != state.APIConsumerMemberOwner {
		t.Fatalf("get bob = %+v, %v", got, err)
	}
	if _, err := teams.GetAPIConsumerMember(ctx, uuid.NewString(), bob.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("get on another account: %v", err)
	}

	// Alice joined and left, Bob joined; pending invites send nothing.
	outbox := st.(state.AppWebhookEventOutboxStore)
	want := map[string]bool{
		api.WebhookEventConsumerMemberJoined + ":" + alice.ID:  true,
		api.WebhookEventConsumerMemberRemoved + ":" + alice.ID: true,
		api.WebhookEventConsumerMemberJoined + ":" + bob.ID:    true,
	}
	for key := range want {
		event, source, _ := strings.Cut(key, ":")
		if _, err := outbox.RelayAppWebhookEventOutboxSource(ctx, state.AppWebhookEvent(event), source); err != nil {
			t.Fatalf("relay %s: %v", key, err)
		}
	}
	deliveries, _, err := st.ListAppWebhookDeliveries(ctx, appID, hook.ID, 10, "")
	if err != nil || len(deliveries) != len(want) {
		t.Fatalf("member deliveries = %+v, %v; want %d", deliveries, err, len(want))
	}
	for _, d := range deliveries {
		var p api.APIConsumerMemberWebhookPayload
		if err := json.Unmarshal(d.Payload, &p); err != nil || !want[string(d.Event)+":"+p.MemberID] || p.ConsumerID != consumer.ID ||
			p.ExternalRef != "team" || p.Email == "" || p.OccurredAt.IsZero() {
			t.Fatalf("%s payload = %s, %v", d.Event, d.Payload, err)
		}
	}
}

// checkAPIConsumerTeamInviteRate fills one team's hourly invite budget.
func checkAPIConsumerTeamInviteRate(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	teams := st.(state.APIConsumerTeamStore)
	plans := st.(state.APIConsumerPlanStore)
	consumer, err := st.CreateAPIConsumer(ctx, accountID, appID, "busy", "Busy")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := plans.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: accountID, AppID: appID, Name: "big"})
	if err != nil {
		t.Fatal(err)
	}
	if err := teams.SetAPIConsumerPlanMaxMembers(ctx, accountID, plan.ID, api.ConsumerTeamMembersMax); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := plans.AssignAPIConsumerPlan(ctx, state.APIConsumerPlanAssignment{AccountID: accountID, AppID: appID, ConsumerID: consumer.ID,
		PlanID: plan.ID, EffectiveFrom: now.Truncate(time.Minute).Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= api.ConsumerTeamInvitesPerHour; i++ {
		_, err := teams.InviteAPIConsumerMember(ctx, state.APIConsumerMemberInvite{AccountID: accountID, ConsumerID: consumer.ID,
			Email: uuid.NewString()[:8] + "@example.com", Role: state.APIConsumerMemberMember, TokenHash: []byte(uuid.NewString()), Now: now})
		var rateErr *state.APIConsumerTeamInviteRateError
		switch {
		case i < api.ConsumerTeamInvitesPerHour && err != nil:
			t.Fatalf("invite %d: %v", i, err)
		case i == api.ConsumerTeamInvitesPerHour && (!errors.As(err, &rateErr) || rateErr.Limit != api.ConsumerTeamInvitesPerHour):
			t.Fatalf("invite past the hourly rate: %v", err)
		}
	}
}

// checkAPIConsumerTeamAttribution runs slice 3's contract: a key lookup
// names the key's member or, for a member-less key, the owner; an OAuth
// identity names its bound member; member usage refuses another consumer's
// member; the plan policy lists active members; and a member's own monthly
// cap denies only that member, consuming nothing.
func checkAPIConsumerTeamAttribution(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	teams := st.(state.APIConsumerTeamStore)
	plans := st.(state.APIConsumerPlanStore)
	consumer, err := st.CreateAPIConsumer(ctx, accountID, appID, "attrib", "Attrib")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateAPIConsumer(ctx, accountID, appID, "attrib-other", "Other")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	soloKey, err := st.CreateConsumerKeyForConsumer(ctx, accountID, consumer.ID, "solo", "ck_attr_solo", bytes.Repeat([]byte{3}, 32), []string{"write"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := st.ConsumerKeyByAppAndPrefix(ctx, accountID, appID, soloKey.Prefix); err != nil || k.MemberID != "" {
		t.Fatalf("key of a consumer without a team = %+v, %v", k, err)
	}
	if m, err := teams.APIConsumerIdentityMemberID(ctx, accountID, consumer.ID, uuid.NewString()); err != nil || m != "" {
		t.Fatalf("identity member without a team = %q, %v", m, err)
	}
	owner, err := teams.EnsureAPIConsumerOwner(ctx, accountID, consumer.ID, "own@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if k, err := st.ConsumerKeyByAppAndPrefix(ctx, accountID, appID, soloKey.Prefix); err != nil || k.MemberID != owner.ID {
		t.Fatalf("member-less key = %+v, %v; want the owner %s", k, err, owner.ID)
	}
	plan, err := plans.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: accountID, AppID: appID, Name: "attrib"})
	if err != nil {
		t.Fatal(err)
	}
	if err := teams.SetAPIConsumerPlanMaxMembers(ctx, accountID, plan.ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.AssignAPIConsumerPlan(ctx, state.APIConsumerPlanAssignment{AccountID: accountID, AppID: appID, ConsumerID: consumer.ID,
		PlanID: plan.ID, EffectiveFrom: now.Truncate(time.Minute).Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	hash, identityID := []byte(uuid.NewString()), uuid.NewString()
	if _, err := teams.InviteAPIConsumerMember(ctx, state.APIConsumerMemberInvite{AccountID: accountID, ConsumerID: consumer.ID,
		Email: "dana@example.com", Role: state.APIConsumerMemberMember, TokenHash: hash, Now: now}); err != nil {
		t.Fatal(err)
	}
	dana, err := teams.AcceptAPIConsumerInvite(ctx, hash, identityID, now)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := teams.APIConsumerIdentityMemberID(ctx, accountID, consumer.ID, identityID); err != nil || m != dana.ID {
		t.Fatalf("bound identity member = %q, %v; want %s", m, err, dana.ID)
	}
	if m, err := teams.APIConsumerIdentityMemberID(ctx, accountID, consumer.ID, uuid.NewString()); err != nil || m != owner.ID {
		t.Fatalf("unbound identity member = %q, %v; want the owner", m, err)
	}
	danaKey, err := st.CreateConsumerKeyForConsumer(ctx, accountID, consumer.ID, "dana", "ck_attr_dana", bytes.Repeat([]byte{4}, 32), []string{"write"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := teams.SetConsumerKeyMember(ctx, accountID, danaKey.ID, dana.ID); err != nil {
		t.Fatal(err)
	}
	if k, err := st.ConsumerKeyByAppAndPrefix(ctx, accountID, appID, danaKey.Prefix); err != nil || k.MemberID != dana.ID {
		t.Fatalf("dana's key = %+v, %v", k, err)
	}
	day := now.Truncate(24 * time.Hour)
	if err := teams.AddAPIConsumerMemberUsage(ctx, accountID, state.APIConsumerMemberUsageDay{ConsumerID: other.ID, MemberID: dana.ID,
		Day: day, Requests: 1}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("usage under another consumer: %v", err)
	}
	if err := teams.AddAPIConsumerMemberUsage(ctx, accountID, state.APIConsumerMemberUsageDay{ConsumerID: consumer.ID, MemberID: dana.ID,
		Day: day, Requests: 1, BillableUnits: 1}); err != nil {
		t.Fatal(err)
	}

	capUnits := int64(2)
	if _, err := teams.UpdateAPIConsumerMember(ctx, accountID, dana.ID, state.APIConsumerMemberUpdate{MonthlyUnitCap: &capUnits}); err != nil {
		t.Fatal(err)
	}
	policy, err := plans.GetAPIConsumerPlanPolicy(ctx, accountID, appID, consumer.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(policy.Members) != 2 || policy.Members[dana.ID].MonthlyUnitCap != capUnits || policy.Members[dana.ID].Manager ||
		!policy.Members[owner.ID].Manager {
		t.Fatalf("policy members = %+v", policy.Members)
	}
	if policy.Limited() {
		t.Fatal("an unlimited plan without a member cap is limited")
	}
	admit := func(memberID string, memberCap int64) state.APIConsumerPlanDecision {
		t.Helper()
		p := policy
		p.MemberID, p.MemberMonthlyUnitCap = memberID, memberCap
		d, err := plans.AdmitAPIConsumerPlanRequest(ctx, accountID, consumer.ID, p, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for i := range 2 {
		if d := admit(dana.ID, capUnits); !d.Allowed {
			t.Fatalf("dana's request %d = %+v", i, d)
		}
	}
	if d := admit(dana.ID, capUnits); d.Allowed || d.Scope != "member_month" || d.Limit != capUnits || d.Observed != capUnits || d.RetryAfterSeconds < 1 {
		t.Fatalf("dana past her cap = %+v", d)
	}
	// A raised cap admits again: the denial consumed nothing.
	if d := admit(dana.ID, capUnits+1); !d.Allowed {
		t.Fatalf("dana under a raised cap = %+v", d)
	}
	if d := admit(owner.ID, 0); !d.Allowed {
		t.Fatalf("the owner beside a capped member = %+v", d)
	}
	// A member gone since the policy was cached is held only to the team's caps.
	if d := admit(uuid.NewString(), 1); !d.Allowed {
		t.Fatalf("an unknown member = %+v", d)
	}
}

// checkAPIConsumerTeamOAuthJoin runs the OAuth join contract: a pending
// invite is found by its case-folded email on the app, and a link that
// names it moves the caller's identity into the team, closes the consumer
// their sign-in enrolled, activates the invite bound to the identity, and
// refuses a used invite without moving anything.
func checkAPIConsumerTeamOAuthJoin(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	teams := st.(state.APIConsumerTeamStore)
	plans := st.(state.APIConsumerPlanStore)
	links := st.(state.APIConsumerIdentityLinkStore)
	free, err := plans.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: accountID, AppID: appID, Name: "join-free"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.(state.APIConsumerSignupStore).PutAPIConsumerSignupSettings(ctx, state.APIConsumerSignupSettings{AccountID: accountID,
		AppID: appID, Enabled: true, Provider: state.APIConsumerSignupProviderStripe, PlanIDs: []string{free.ID}, KeyScopes: []string{"write"},
		DisplayName: "Tools", DailyLimit: 10, FreePlanID: free.ID, OAuthConsumers: true}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	minute := now.Truncate(time.Minute)
	const issuer = "https://login.example"
	_, solo, _, err := st.(state.APIConsumerIdentityStore).EnrollAPIConsumerIdentity(ctx, state.APIConsumerEnrollment{AccountID: accountID,
		AppID: appID, Issuer: issuer, Subject: "eve", EffectiveFrom: minute, DayStart: minute.Truncate(24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	team, err := st.CreateAPIConsumer(ctx, accountID, appID, "join-team", "Join team")
	if err != nil {
		t.Fatal(err)
	}
	seats, err := plans.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: accountID, AppID: appID, Name: "join-seats"})
	if err != nil {
		t.Fatal(err)
	}
	if err := teams.SetAPIConsumerPlanMaxMembers(ctx, accountID, seats.ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.AssignAPIConsumerPlan(ctx, state.APIConsumerPlanAssignment{AccountID: accountID, AppID: appID, ConsumerID: team.ID,
		PlanID: seats.ID, EffectiveFrom: minute.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	invite, err := teams.InviteAPIConsumerMember(ctx, state.APIConsumerMemberInvite{AccountID: accountID, ConsumerID: team.ID,
		Email: "Eve@Example.com", Role: state.APIConsumerMemberMember, TokenHash: []byte(uuid.NewString()), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := teams.APIConsumerInviteByEmail(ctx, accountID, appID, " eve@example.COM ", now); err != nil || got.ID != invite.ID {
		t.Fatalf("invite by email = %+v, %v", got, err)
	}
	for name, lookup := range map[string]func() (state.APIConsumerMember, error){
		"another app": func() (state.APIConsumerMember, error) {
			return teams.APIConsumerInviteByEmail(ctx, accountID, uuid.NewString(), "eve@example.com", now)
		},
		"expired": func() (state.APIConsumerMember, error) {
			return teams.APIConsumerInviteByEmail(ctx, accountID, appID, "eve@example.com", now.Add(api.ConsumerTeamInviteTTL+time.Second))
		},
		"another address": func() (state.APIConsumerMember, error) {
			return teams.APIConsumerInviteByEmail(ctx, accountID, appID, "mallory@example.com", now)
		},
	} {
		if _, err := lookup(); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("invite by email, %s: %v", name, err)
		}
	}
	join := func() (state.APIConsumerIdentity, string, error) {
		return links.LinkAPIConsumerIdentity(ctx, state.APIConsumerIdentityLink{AccountID: accountID, AppID: appID, Issuer: issuer,
			Subject: "eve", Email: "eve@example.com", EmailVerified: true, ConsumerID: team.ID, InviteMemberID: invite.ID})
	}
	identity, closed, err := join()
	if err != nil || identity.ConsumerID != team.ID || closed != solo.ID {
		t.Fatalf("join = %+v %q %v", identity, closed, err)
	}
	if c, _ := st.GetAPIConsumerByID(ctx, accountID, solo.ID); c.Active() {
		t.Fatal("the consumer eve's sign-in enrolled is still active")
	}
	if got, err := teams.GetAPIConsumerMember(ctx, accountID, invite.ID); err != nil || got.Status != state.APIConsumerMemberActive ||
		got.IdentityID != identity.ID || got.JoinedAt == nil {
		t.Fatalf("eve after joining = %+v, %v", got, err)
	}
	if m, err := teams.APIConsumerIdentityMemberID(ctx, accountID, team.ID, identity.ID); err != nil || m != invite.ID {
		t.Fatalf("eve's identity member = %q, %v", m, err)
	}
	if _, _, err := join(); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("join with a used invite: %v", err)
	}
	// A used invite moves nobody: a new sign-in stays out of the team.
	if _, _, err := links.LinkAPIConsumerIdentity(ctx, state.APIConsumerIdentityLink{AccountID: accountID, AppID: appID, Issuer: issuer,
		Subject: "mallory", ConsumerID: team.ID, InviteMemberID: invite.ID}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("a second caller on the used invite: %v", err)
	}
	// Removing eve unlinks her identity, so a sign-in no longer reaches the team.
	if _, _, err := teams.RemoveAPIConsumerMember(ctx, accountID, invite.ID, now); err != nil {
		t.Fatal(err)
	}
	ids, err := links.ListAPIConsumerIdentities(ctx, accountID, appID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if id.Subject == "mallory" || id.Subject == "eve" {
			t.Fatalf("identity left behind: %+v", id)
		}
	}
}

// adr: 20261209184216
func TestMemStoreAPIConsumerTeams(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIConsumerTeams(t, ctx, store, accountID, appID)
	checkAPIConsumerTeamInviteRate(t, ctx, store, accountID, appID)
	checkAPIConsumerTeamAttribution(t, ctx, store, accountID, appID)
	checkAPIConsumerTeamOAuthJoin(t, ctx, store, accountID, appID)
}

// adr: 20261209184216
func TestPgStoreAPIConsumerTeams(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIConsumerTeams(t, ctx, store, accountID, appID)
	checkAPIConsumerTeamInviteRate(t, ctx, store, accountID, appID)
	checkAPIConsumerTeamAttribution(t, ctx, store, accountID, appID)
	checkAPIConsumerTeamOAuthJoin(t, ctx, store, accountID, appID)
}
