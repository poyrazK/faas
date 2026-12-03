// Package orgowners holds the problems apid answers when an owner adds
// another owner to an organization (ADR-20261201201442). Owners are equal;
// the last one cannot step down, leave or be removed.
package orgowners

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// NotAvailable is the 404 while org_multiple_owners is off for the
// organization, so the route looks absent.
func NotAvailable() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found",
		"adding organization owners is not available")
}

// InvalidAccountID is the 400 for a body without a member's account ID.
func InvalidAccountID() *api.Problem {
	return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid account_id",
		"account_id must be the member's user ID; list them with gregale org members list --org SLUG")
}

// Problem maps AddOrgOwnerWithActivity's errors to the answer.
func Problem(err error) *api.Problem {
	var limit *state.OrgFreeLimitError
	switch {
	case errors.As(err, &limit):
		return api.ErrOrgFreeTransferLimitExceeded(api.FreeOrganizationsOwnedMax, limit.Owned)
	case errors.Is(err, state.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Member not found", "the account is not an active member of this organization; invite them first")
	case errors.Is(err, state.ErrOrgAlreadyOwner):
		return api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Already an owner", "the member is already an owner of this organization")
	case errors.Is(err, state.ErrOrgOwnerInactive):
		return api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Member's account is not active",
			"the member's account is suspended or pending deletion; choose an active member")
	default:
		return api.ErrCapacity("could not add the owner; try again")
	}
}
