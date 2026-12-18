package secretgroups

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

// AccessStore is what owner resolution reads.
type AccessStore interface {
	state.OrgAccessStore
	state.AppOwnerReader
	OrgBySlug(context.Context, string) (state.Org, error)
	OrgMemberByAccount(context.Context, string, string) (state.OrgMembership, error)
}

// Access resolves who owns the addressed groups and calls next with that
// owner's account (ADR-20261130214124 §1, §9). Without an {organization} path
// value the owner is the caller's personal account; an API key bound to an
// app, or to an organization other than the caller's personal one, is
// refused. With one, the caller must be a member allowed to read projects
// (reads) or to manage secret groups (writes), and the organization must own
// its resources, so group values seal under the namespace its apps use.
func Access(store AccessStore, audit authz.AuditEmitter, next authmw.AccountHandler) authmw.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, actor state.Account) {
		if store == nil {
			api.WriteProblem(w, api.ErrCapacity("secret groups are unavailable"))
			return
		}
		slug := r.PathValue("organization")
		if slug == "" {
			if problem := personal(r, store, actor); problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			next(w, r, actor)
			return
		}
		owner, member, fence, problem := organization(r, store, audit, actor, slug)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		_, key, _ := authmw.AccountFromContext(r)
		ctx := authmw.WithPrincipal(r.Context(), actor, key, &member)
		r = r.WithContext(authz.WithRequestOnContext(ctx, r.WithContext(ctx)))
		appaccess.ServeFenced(store, next, w, r, owner, fence)
	}
}

func personal(r *http.Request, store AccessStore, actor state.Account) *api.Problem {
	_, key, _ := authmw.AccountFromContext(r)
	if key == nil || key.OrgID == "" && key.AppID == "" {
		return nil
	}
	if key.AppID != "" {
		return notFound()
	}
	org, err := store.OrgByID(r.Context(), key.OrgID)
	if err != nil {
		return lookupProblem(err)
	}
	if !org.Personal || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != actor.ID {
		return api.NewProblem(http.StatusConflict, api.CodeOrgAPIKeyRequiresOrg, "Organization key required",
			"an organization API key manages the organization's groups at /v1/orgs/{organization}/secret-groups")
	}
	return nil
}

func organization(r *http.Request, store AccessStore, audit authz.AuditEmitter, actor state.Account, slug string) (state.Account, state.OrgMembership, state.OrgAccessFence, *api.Problem) {
	var owner state.Account
	var member state.OrgMembership
	var fence state.OrgAccessFence
	_, key, ok := authmw.AccountFromContext(r)
	if !ok {
		return owner, member, fence, api.ErrCapacity("secret groups require an authenticated principal")
	}
	org, err := store.OrgBySlug(r.Context(), slug)
	if err != nil {
		return owner, member, fence, lookupProblem(err)
	}
	if org.Personal || org.DeletedPending || org.Status == state.OrgStatusDeletedPending ||
		key != nil && (key.AppID != "" || key.OrgID != "" && key.OrgID != org.ID && !authmw.LoginKeyActsAsPerson(r.Context(), store, key, actor.ID)) {
		return owner, member, fence, notFound()
	}
	if member, err = store.OrgMemberByAccount(r.Context(), org.ID, actor.ID); err != nil {
		return owner, member, fence, lookupProblem(err)
	}
	snapshot, err := store.OrgAccessSnapshot(r.Context(), org.ID, actor.ID)
	if err != nil {
		return owner, member, fence, lookupProblem(err)
	}
	if member.RemovedAt != nil {
		return owner, member, fence, notFound()
	}
	member.Role = snapshot.Role
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	if problem := authorizeMember(r, actor, key, member, org, read, audit); problem != nil {
		return owner, member, fence, problem
	}
	if !org.ResourceOwnershipEnabled {
		return owner, member, fence, api.NewProblem(http.StatusConflict, api.CodeSecretGroupOwnershipRequired,
			"Organization billing adoption required", "complete organization billing adoption before using organization secret groups")
	}
	if owner, err = state.AppResourceAccount(r.Context(), store, state.App{AccountID: org.ID, OrgID: org.ID}); err != nil {
		return owner, member, fence, lookupProblem(err)
	}
	if !owner.Active() && !read {
		return owner, member, fence, api.ErrAccountSuspended()
	}
	fence = state.OrgAccessFence{OrgID: org.ID, AccountID: actor.ID, Revision: snapshot.Revision}
	if key != nil {
		fence.CredentialID, fence.CredentialOrgID = key.ID, key.OrgID
	}
	return owner, member, fence, nil
}

func authorizeMember(r *http.Request, actor state.Account, key *state.APIKey, member state.OrgMembership, org state.Org, read bool, audit authz.AuditEmitter) *api.Problem {
	ctx := authmw.WithPrincipal(r.Context(), actor, key, &member)
	ctx = authz.WithRequestOnContext(ctx, r.WithContext(ctx))
	action := authz.OrgActionManageSecretGroups
	if read {
		action = authz.OrgActionReadProject
	}
	if !read && org.Status != state.OrgStatusActive && org.Status != state.OrgStatusPastDue {
		return api.ErrOrgRoleForbidden("change secret groups in an inactive organization")
	}
	return authz.AuthorizeOrgAction(ctx, action, audit)
}

// actorID is who acts on the request, for audit: the authenticated principal,
// which differs from the owner account on organization routes.
func actorID(r *http.Request, owner state.Account) string {
	if actor, _, ok := authmw.AccountFromContext(r); ok && actor.ID != "" {
		return actor.ID
	}
	return owner.ID
}

func lookupProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) {
		return notFound()
	}
	return api.ErrCapacity("could not authorize secret groups")
}

func notFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such organization or secret group")
}

// ActorID is who acts on a request behind Access, for audit: the
// authenticated principal, which differs from the owner on organization routes.
func ActorID(r *http.Request, owner state.Account) string { return actorID(r, owner) }
