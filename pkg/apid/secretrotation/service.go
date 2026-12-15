// Package secretrotation is apid's surface for secret rotation policies
// (ADR-20261205144951 §2): "rotate this key every N days" for an app scope
// key, a secret group key or a project environment key, plus an owner
// default for every key without its own policy. Policies only report; they
// never rotate or block anything.
//
// adr: 20261205144951
package secretrotation

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/secretgroups"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what the rotation policy surface needs from apid.
type Host interface {
	Store() state.Store
	EmitAudit(ctx context.Context, kind string, accountID *string, data map[string]any)
}

// Service is the rotation policy surface. Its handlers run behind
// secretgroups.Access, so acct is the owner the request acts on: the caller,
// or the organization's resource account.
type Service struct{ Host Host }

const maxBodyBytes = 8 << 10

func (s Service) Set(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.SetSecretRotationPolicyRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBodyBytes) {
		return
	}
	s.set(w, r, acct, req)
}

// AppSet serves PUT /v1/apps/{slug}/secrets/{key}/rotation?scope=: the policy
// of one app key, set by anyone who may manage the app's secrets. The app
// route resolves an organization app through the usual app access check, so
// the owner is the app's account rather than the caller (ADR-20261205144951).
// The caller has loaded app.
func (s Service) AppSet(w http.ResponseWriter, r *http.Request, app state.App) {
	var req api.SetSecretRotationPolicyRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBodyBytes) {
		return
	}
	req.SecretRotationTarget = api.SecretRotationTarget{App: app.Slug, Scope: r.URL.Query().Get("scope"), Key: r.PathValue("key")}
	s.set(w, r, state.Account{ID: app.AccountID}, req)
}

// AppDelete serves DELETE /v1/apps/{slug}/secrets/{key}/rotation?scope=.
func (s Service) AppDelete(w http.ResponseWriter, r *http.Request, app state.App) {
	s.clear(w, r, state.Account{ID: app.AccountID}, api.SecretRotationTarget{App: app.Slug, Scope: r.URL.Query().Get("scope"), Key: r.PathValue("key")})
}

func (s Service) set(w http.ResponseWriter, r *http.Request, acct state.Account, req api.SetSecretRotationPolicyRequest) {
	if req.EveryDays < api.SecretRotationEveryMinDays || req.EveryDays > api.SecretRotationEveryMaxDays {
		api.WriteProblem(w, api.ErrValidation("every_days must be 1 to 3650"))
		return
	}
	policies, ok := s.store(w)
	if !ok {
		return
	}
	policy, problem := s.resolve(r.Context(), acct.ID, req.SecretRotationTarget, false)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	policy.EveryDays, policy.CreatedBy = req.EveryDays, secretgroups.ActorID(r, acct)
	stored, err := policies.SetSecretRotationPolicy(r.Context(), policy, api.SecretRotationPolicyCountMax)
	switch {
	case errors.Is(err, state.ErrSecretRotationPolicyLimit):
		observed := api.SecretRotationPolicyCountMax
		if list, err := policies.ListSecretRotationPolicies(r.Context(), acct.ID); err == nil {
			observed = len(list)
		}
		api.WriteProblem(w, api.ErrSecretRotationPolicyLimitReached(observed))
		return
	case errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.ErrValidation("the rotation policy target is not valid"))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not store the rotation policy"))
		return
	}
	s.audit(r, acct, "secret_rotation_policy.set", req.SecretRotationTarget, stored.EveryDays)
	httpkit.WriteJSON(w, http.StatusOK, toAPI(stored, req.SecretRotationTarget))
}

func (s Service) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.clear(w, r, acct, api.SecretRotationTargetFromQuery(r.URL.Query()))
}

func (s Service) clear(w http.ResponseWriter, r *http.Request, acct state.Account, target api.SecretRotationTarget) {
	policies, ok := s.store(w)
	if !ok {
		return
	}
	policy, problem := s.resolve(r.Context(), acct.ID, target, true)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	err := policies.DeleteSecretRotationPolicy(r.Context(), policy)
	switch {
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Rotation policy not found", "no rotation policy is set for "+describe(target)))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not clear the rotation policy"))
		return
	}
	s.audit(r, acct, "secret_rotation_policy.cleared", target, 0)
	w.WriteHeader(http.StatusNoContent)
}

func (s Service) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	policies, ok := s.store(w)
	if !ok {
		return
	}
	rows, err := policies.ListSecretRotationPolicies(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list rotation policies"))
		return
	}
	names := s.names(r.Context(), acct.ID)
	out := api.SecretRotationPoliciesResponse{Policies: make([]api.SecretRotationPolicy, 0, len(rows)), Limit: api.SecretRotationPolicyCountMax}
	for _, row := range rows {
		target, ok := names.target(r.Context(), s.Host.Store(), row)
		if !ok {
			continue // the target went away between the list and the lookup
		}
		if row.TargetKind == state.SecretRotationTargetDefault {
			out.DefaultDays = row.EveryDays
		}
		out.Policies = append(out.Policies, toAPI(row, target))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s Service) store(w http.ResponseWriter) (state.SecretRotationPolicyStore, bool) {
	policies, ok := s.Host.Store().(state.SecretRotationPolicyStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret rotation policies are unavailable"))
	}
	return policies, ok
}

func (s Service) audit(r *http.Request, acct state.Account, kind string, target api.SecretRotationTarget, every int) {
	data := map[string]any{"target": describe(target), "actor_account_id": secretgroups.ActorID(r, acct)}
	if every > 0 {
		data["every_days"] = every
	}
	s.Host.EmitAudit(r.Context(), kind, &acct.ID, data)
}

func toAPI(p state.SecretRotationPolicy, target api.SecretRotationTarget) api.SecretRotationPolicy {
	return api.SecretRotationPolicy{
		Kind: p.TargetKind, SecretRotationTarget: target, EveryDays: p.EveryDays,
		UpdatedAt: p.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// describe names a target for messages and audit.
func describe(t api.SecretRotationTarget) string {
	switch {
	case t.Default:
		return "the owner default"
	case t.Group != "":
		return "key " + t.Key + " of secret group " + t.Group
	case t.Project != "":
		return "key " + t.Key + " of " + t.Project + "/" + t.Environment
	}
	scope := t.Scope
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	return "key " + t.Key + " of app " + t.App + " (" + scope + ")"
}
