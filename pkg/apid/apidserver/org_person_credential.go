package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// requirePersonCredential reports whether the caller acts as a person, and
// otherwise answers 403 org_key_person_required. A key bound to a company
// organization is the organization's automation: its role may be owner, and
// keys skip the lax step-up, so on its own it could turn off the
// organization's two-factor requirement, change its plan or move its billing
// email to another address. Browser sessions, account keys and keys bound to
// a personal organization (the key `gregale login` saves among them) act as
// the person and pass.
func (s *server) requirePersonCredential(w http.ResponseWriter, r *http.Request, what string) bool {
	_, key, ok := authmw.AccountFromContext(r)
	if !ok || key == nil || key.OrgID == "" {
		return true
	}
	org, err := s.store.OrgByID(r.Context(), key.OrgID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not check the credential's organization"))
		return false
	}
	if org.Personal {
		return true
	}
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeOrgKeyPersonRequired,
		"Organization keys cannot do this",
		what+" needs a person: use the Gregale dashboard, or the CLI after `gregale login`. Keys bound to the organization cannot do it."))
	return false
}

// personOnly wraps an organization handler in requirePersonCredential.
func (s *server) personOnly(what string, next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.requirePersonCredential(w, r, what) {
			next(w, r, acct)
		}
	}
}
