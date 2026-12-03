package apidserver_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// addOrgMembers adds n developers to org.
func addOrgMembers(t *testing.T, store *state.MemStore, org state.Org, n int) {
	t.Helper()
	ctx := context.Background()
	for i := range n {
		member, err := store.CreateAccount(ctx, fmt.Sprintf("member-%d@%s.test", i, org.Slug), api.PlanFree)
		if err != nil {
			t.Fatalf("CreateAccount %d: %v", i, err)
		}
		if err := store.AddOrgMember(ctx, org.ID, member.ID, state.OrgRoleDeveloper, nil); err != nil {
			t.Fatalf("AddOrgMember %d: %v", i, err)
		}
	}
}

func inviteMember(t *testing.T, e apidserver.TestEnv, slug, email string) (int, api.Problem) {
	t.Helper()
	rec := e.Do(t, http.MethodPost, "/v1/orgs/"+slug+"/members", api.InviteMemberRequest{
		Email: email, Role: string(state.OrgRoleDeveloper),
	}, nil)
	if rec.Code == http.StatusCreated {
		return rec.Code, api.Problem{}
	}
	return rec.Code, decodeProblem(t, rec.Body.Bytes())
}

// TestInviteRefusesWhatCouldNeverBeAccepted pins ADR-20261128120000: a full
// organization, a second invitation to the same email and an invitation to a
// member are refused when they are made, not at accept.
func TestInviteRefusesWhatCouldNeverBeAccepted(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	org := apidserver.SeedSharedOrgWithOwner(t, e, "round2-seats", "Round2 Seats", api.PlanHobby)

	if code, problem := inviteMember(t, e, org.Slug, "ada@example.com"); code != http.StatusCreated {
		t.Fatalf("first invite: %d %+v", code, problem)
	}
	if code, problem := inviteMember(t, e, org.Slug, "ADA@example.com"); code != http.StatusConflict || !strings.Contains(problem.Title, "pending") {
		t.Fatalf("second invite to the same email: %d %+v", code, problem)
	}
	if code, problem := inviteMember(t, e, org.Slug, e.Acct().Email); code != http.StatusConflict || problem.Code != api.CodeOrgAlreadyMember {
		t.Fatalf("invite to a member: %d %+v", code, problem)
	}
	// The owner, eight members and Ada's pending invitation fill Hobby's 10 seats.
	addOrgMembers(t, store, org, api.PlanHobby.OrgMembersMax()-2)
	code, problem := inviteMember(t, e, org.Slug, "grace@example.com")
	if code != http.StatusForbidden || problem.Code != api.CodeOrgInvitationCapExceeded || !strings.Contains(problem.Detail, "pending invitations") {
		t.Fatalf("invite past the seats: %d %+v", code, problem)
	}
}

// TestAcceptWithAnotherEmailNamesTheAccount: accepting a live invitation made
// for another email says which account to use instead of "unknown, consumed
// or revoked".
func TestAcceptWithAnotherEmailNamesTheAccount(t *testing.T) {
	e, cookie := apidserver.SetupWithSessionFreshStepUpForTest(t)
	store := *e.Store()
	org := apidserver.SeedSharedOrgWithOutsideOwner(t, e, "round2-mismatch", "Round2 Mismatch", api.PlanHobby)
	wireToken, _ := apidserver.SeedInvitationForPrincipal(t, store, &org, e.Acct().ID, "someone-else@example.com", state.OrgRoleDeveloper)
	rec := e.DoWithCookie(t, http.MethodPost, "/v1/invitations/"+wireToken+"/accept", cookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("accept with another email: status=%d body=%s", rec.Code, rec.Body.String())
	}
	problem := decodeProblem(t, rec.Body.Bytes())
	if problem.Code != api.CodeOrgInvitationEmailMismatch || !strings.Contains(problem.Detail, e.Acct().Email) ||
		strings.Contains(problem.Detail, "someone-else@example.com") {
		t.Fatalf("problem = %+v, want the signed-in email named and the invited one masked", problem)
	}
}

// TestOrgDowngradeMustFitTheTeam: a plan change that would leave members over
// the target plan's seats is refused with how many to remove.
func TestOrgDowngradeMustFitTheTeam(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	org := apidserver.SeedSharedOrgWithOwner(t, e, "round2-downgrade", "Round2 Downgrade", api.PlanPro)
	addOrgMembers(t, store, org, 2)
	rec := e.Do(t, http.MethodPatch, "/v1/orgs/"+org.Slug+"/plan", map[string]string{"plan": "free"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("downgrade to Free with members: status=%d body=%s", rec.Code, rec.Body.String())
	}
	problem := decodeProblem(t, rec.Body.Bytes())
	if !strings.Contains(problem.Detail, "remove 2 member(s)") {
		t.Fatalf("problem = %+v, want how many members to remove", problem)
	}
	got, err := store.OrgByID(context.Background(), org.ID)
	if err != nil || got.Plan != api.PlanPro {
		t.Fatalf("plan after refusal = %q, %v; want pro", got.Plan, err)
	}
}
