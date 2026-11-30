package orgseats_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgseats"
	"github.com/onebox-faas/faas/pkg/state"
)

// seatStore is an organization with members, pending invitations and the
// accounts behind them.
type seatStore struct {
	members     int
	pending     int
	invitations []state.OrgInvitation
	accounts    map[string]state.Account       // by email
	memberships map[string]state.OrgMembership // by account ID
}

func (s seatStore) CountActiveOrgMembers(context.Context, string) (int, error) { return s.members, nil }

func (s seatStore) CountPendingOrgInvitations(context.Context, string) (int, error) {
	return s.pending, nil
}

func (s seatStore) ListOrgInvitationsForOrg(context.Context, string) ([]state.OrgInvitation, error) {
	return s.invitations, nil
}

func (s seatStore) AccountByEmail(_ context.Context, email string) (state.Account, error) {
	if acct, ok := s.accounts[email]; ok {
		return acct, nil
	}
	return state.Account{}, state.ErrNotFound
}

func (s seatStore) OrgMemberByAccount(_ context.Context, _, accountID string) (state.OrgMembership, error) {
	if mem, ok := s.memberships[accountID]; ok {
		return mem, nil
	}
	return state.OrgMembership{}, state.ErrNotFound
}

// TestInviteProblem pins ADR-20261128120000: an invitation that could never be
// accepted is refused when it is made.
func TestInviteProblem(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	removed := now.Add(-time.Hour)
	hobby := state.Org{ID: "org-1", Slug: "acme", Plan: api.PlanHobby} // 10 seats
	for _, tc := range []struct {
		name   string
		store  seatStore
		email  string
		status int
		code   string
	}{
		{name: "room", store: seatStore{members: 3, pending: 2}, email: "new@x.dev"},
		{
			name:  "member",
			store: seatStore{members: 3, accounts: map[string]state.Account{"bob@x.dev": {ID: "a-bob"}}, memberships: map[string]state.OrgMembership{"a-bob": {Role: state.OrgRoleDeveloper}}},
			email: "bob@x.dev", status: http.StatusConflict, code: api.CodeOrgAlreadyMember,
		},
		{
			name:  "removed member may be invited again",
			store: seatStore{members: 3, accounts: map[string]state.Account{"bob@x.dev": {ID: "a-bob"}}, memberships: map[string]state.OrgMembership{"a-bob": {Role: state.OrgRoleDeveloper, RemovedAt: &removed}}},
			email: "bob@x.dev",
		},
		{
			name:  "pending for the same email",
			store: seatStore{members: 3, pending: 1, invitations: []state.OrgInvitation{{Email: "New@X.dev", ExpiresAt: now.Add(time.Hour)}}},
			email: "new@x.dev", status: http.StatusConflict, code: api.CodeConflict,
		},
		{
			name:  "expired invitation for the same email",
			store: seatStore{members: 3, invitations: []state.OrgInvitation{{Email: "new@x.dev", ExpiresAt: now.Add(-time.Hour)}}},
			email: "new@x.dev",
		},
		{
			name:  "seats promised",
			store: seatStore{members: 7, pending: 3},
			email: "new@x.dev", status: http.StatusForbidden, code: api.CodeOrgInvitationCapExceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problem := orgseats.InviteProblem(t.Context(), tc.store, hobby, tc.email, now)
			if tc.status == 0 {
				if problem != nil {
					t.Fatalf("refused: %+v", problem)
				}
				return
			}
			if problem == nil || problem.Status != tc.status || problem.Code != tc.code {
				t.Fatalf("problem = %+v, want %d %s", problem, tc.status, tc.code)
			}
		})
	}
}

// TestDowngradeProblem: a plan change that would leave members or pending
// invitations over the target plan is refused; the owner always keeps a seat.
func TestDowngradeProblem(t *testing.T) {
	org := state.Org{ID: "org-1", Slug: "acme", Plan: api.PlanPro}
	for _, tc := range []struct {
		name    string
		store   seatStore
		target  api.Plan
		refused bool
	}{
		{name: "fits hobby", store: seatStore{members: 10, pending: 5}, target: api.PlanHobby},
		{name: "too many members for hobby", store: seatStore{members: 11}, target: api.PlanHobby, refused: true},
		{name: "too many invitations for hobby", store: seatStore{members: 2, pending: 6}, target: api.PlanHobby, refused: true},
		{name: "owner alone fits free", store: seatStore{members: 1}, target: api.PlanFree},
		{name: "a member does not fit free", store: seatStore{members: 2}, target: api.PlanFree, refused: true},
		{name: "a pending invitation does not fit free", store: seatStore{members: 1, pending: 1}, target: api.PlanFree, refused: true},
		{name: "upgrade", store: seatStore{members: 40, pending: 20}, target: api.PlanScale},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problem := orgseats.DowngradeProblem(t.Context(), tc.store, org, tc.target)
			if (problem != nil) != tc.refused {
				t.Fatalf("problem = %+v, refused want %v", problem, tc.refused)
			}
			if problem != nil && (problem.Status != http.StatusConflict || problem.Fix != "gregale org members list --org acme") {
				t.Fatalf("problem = %+v", problem)
			}
		})
	}
	if problem := orgseats.DowngradeProblem(t.Context(), seatStore{members: 1, pending: 0}, state.Org{Personal: true}, api.PlanFree); problem != nil {
		t.Fatalf("personal org refused: %+v", problem)
	}
}
