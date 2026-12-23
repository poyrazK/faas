package secretgroups

import (
	"context"
	"errors"
	"net/http"
	"strings"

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
	return AccessFor(GroupResource, store, audit, next)
}

// Resource names what an Access-guarded route family manages, for its
// problems. Writes need the manage-secret-groups role either way.
type Resource struct {
	Noun          string // plural, as in "secret groups"
	OrgPath       string // the organization collection route
	OwnershipCode string // the code when the organization doesn't own its resources yet
}

// GroupResource is secret groups' own route family.
var GroupResource = Resource{Noun: "secret groups", OrgPath: "/v1/orgs/{organization}/secret-groups",
	OwnershipCode: api.CodeSecretGroupOwnershipRequired}

// AccessFor is Access for another route family owned the same way, such as
// secret syncs (ADR-20261218082208).
func AccessFor(res Resource, store AccessStore, audit authz.AuditEmitter, next authmw.AccountHandler) authmw.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, actor state.Account) {
		if store == nil {
			api.WriteProblem(w, api.ErrCapacity(res.Noun+" are unavailable"))
			return
		}
		slug := r.PathValue("organization")
		if slug == "" {
			if problem := personal(r, res, store, actor); problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			next(w, r, actor)
			return
		}
		owner, member, fence, problem := organization(r, res, store, audit, actor, slug)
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

func personal(r *http.Request, res Resource, store AccessStore, actor state.Account) *api.Problem {
	_, key, _ := authmw.AccountFromContext(r)
	if key == nil || key.OrgID == "" && key.AppID == "" {
		return nil
	}
	if key.AppID != "" {
		return notFound(res)
	}
	org, err := store.OrgByID(r.Context(), key.OrgID)
	if err != nil {
		return lookupProblem(res, err)
	}
	if !org.Personal || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != actor.ID {
		return api.NewProblem(http.StatusConflict, api.CodeOrgAPIKeyRequiresOrg, "Organization key required",
			"an organization API key manages the organization's "+res.Noun+" at "+res.OrgPath)
	}
	return nil
}

func organization(r *http.Request, res Resource, store AccessStore, audit authz.AuditEmitter, actor state.Account, slug string) (state.Account, state.OrgMembership, state.OrgAccessFence, *api.Problem) {
	var owner state.Account
	var member state.OrgMembership
	var fence state.OrgAccessFence
	_, key, ok := authmw.AccountFromContext(r)
	if !ok {
		return owner, member, fence, api.ErrCapacity(res.Noun + " require an authenticated principal")
	}
	org, err := store.OrgBySlug(r.Context(), slug)
	if err != nil {
		return owner, member, fence, lookupProblem(res, err)
	}
	if org.Personal || org.DeletedPending || org.Status == state.OrgStatusDeletedPending ||
		key != nil && (key.AppID != "" || key.OrgID != "" && key.OrgID != org.ID && !authmw.LoginKeyActsAsPerson(r.Context(), store, key, actor.ID)) {
		return owner, member, fence, notFound(res)
	}
	if member, err = store.OrgMemberByAccount(r.Context(), org.ID, actor.ID); err != nil {
		return owner, member, fence, lookupProblem(res, err)
	}
	snapshot, err := store.OrgAccessSnapshot(r.Context(), org.ID, actor.ID)
	if err != nil {
		return owner, member, fence, lookupProblem(res, err)
	}
	if member.RemovedAt != nil {
		return owner, member, fence, notFound(res)
	}
	member.Role = snapshot.Role
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	if problem := authorizeMember(r, res, actor, key, member, org, read, audit); problem != nil {
		return owner, member, fence, problem
	}
	if !org.ResourceOwnershipEnabled {
		return owner, member, fence, api.NewProblem(http.StatusConflict, res.OwnershipCode,
			"Organization billing adoption required", "complete organization billing adoption before using organization "+res.Noun)
	}
	if owner, err = state.AppResourceAccount(r.Context(), store, state.App{AccountID: org.ID, OrgID: org.ID}); err != nil {
		return owner, member, fence, lookupProblem(res, err)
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

func authorizeMember(r *http.Request, res Resource, actor state.Account, key *state.APIKey, member state.OrgMembership, org state.Org, read bool, audit authz.AuditEmitter) *api.Problem {
	ctx := authmw.WithPrincipal(r.Context(), actor, key, &member)
	ctx = authz.WithRequestOnContext(ctx, r.WithContext(ctx))
	action := authz.OrgActionManageSecretGroups
	if read {
		action = authz.OrgActionReadProject
	}
	if !read && org.Status != state.OrgStatusActive && org.Status != state.OrgStatusPastDue {
		return api.ErrOrgRoleForbidden("change " + res.Noun + " in an inactive organization")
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

func lookupProblem(res Resource, err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) {
		return notFound(res)
	}
	return api.ErrCapacity("could not authorize " + res.Noun)
}

func notFound(res Resource) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such organization or "+strings.TrimSuffix(res.Noun, "s"))
}

// ActorID is who acts on a request behind Access, for audit: the
// authenticated principal, which differs from the owner on organization routes.
func ActorID(r *http.Request, owner state.Account) string { return actorID(r, owner) }
