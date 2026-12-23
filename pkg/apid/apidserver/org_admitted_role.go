package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// admittedOrgRole is the caller's role in an organization that admits them
// now: an active member whom its two-factor policy does not hold out. Paths
// that check membership without LoadOrg read the role here, not from
// OrgMemberByAccount, so the policy holds there too (org review 2026-12-19):
// a member without two-factor authentication otherwise still connected the
// organization's GitHub, read its member list and usage, and answered support
// access requests. A non-member gets 404; a member held out gets
// org_mfa_required.
func (s *server) admittedOrgRole(ctx context.Context, orgID, accountID string) (state.OrgRole, *api.Problem) {
	member, err := s.store.OrgMemberByAccount(ctx, orgID, accountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && member.RemovedAt != nil {
		return "", api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such organization")
	}
	if err != nil {
		return "", api.ErrCapacity("could not check the organization membership")
	}
	snapshot, err := s.store.OrgAccessSnapshot(ctx, orgID, accountID)
	if errors.Is(err, state.ErrNotFound) {
		return "", api.ErrOrgMFARequired()
	}
	if err != nil {
		return "", api.ErrCapacity("could not check the organization membership")
	}
	return snapshot.Role, nil
}

// writeDashboardOrgRefusal answers a dashboard page admittedOrgRole refused.
func writeDashboardOrgRefusal(w http.ResponseWriter, r *http.Request, problem *api.Problem) {
	switch problem.Status {
	case http.StatusNotFound:
		http.NotFound(w, r)
	case http.StatusForbidden:
		http.Error(w, "This organization requires two-factor authentication. Turn it on in your account settings, then reload this page.", http.StatusForbidden)
	default:
		http.Error(w, "Could not load the organization; try again shortly.", problem.Status)
	}
}
