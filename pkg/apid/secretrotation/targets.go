// adr: 20261205144951
package secretrotation

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// resolve turns a slug target into a policy in owner's namespace. Exactly one
// of default, app, group or project+environment names the target. A clear
// (clearing true) also finds an app in its delete grace period, so a policy
// it left behind can be removed.
func (s Service) resolve(ctx context.Context, owner string, t api.SecretRotationTarget, clearing bool) (state.SecretRotationPolicy, *api.Problem) {
	p := state.SecretRotationPolicy{AccountID: owner, Key: t.Key}
	named := 0
	for _, set := range []bool{t.Default, t.App != "", t.Group != "", t.Project != "" || t.Environment != ""} {
		if set {
			named++
		}
	}
	if named != 1 {
		return p, api.ErrValidation("name exactly one target: default, app (with an optional scope), group, or project and environment")
	}
	if t.Default {
		if t.Key != "" || t.Scope != "" {
			return p, api.ErrValidation("the owner default covers every key: give no key or scope")
		}
		p.TargetKind = state.SecretRotationTargetDefault
		return p, nil
	}
	if problem := api.ValidateSecretKey(t.Key); problem != nil {
		return p, problem
	}
	store := s.Host.Store()
	switch {
	case t.App != "":
		app, err := store.AppBySlug(ctx, t.App)
		if clearing && (errors.Is(err, state.ErrNotFound) || err == nil && app.AccountID != owner) {
			app, err = store.AppBySlugIncludingDeleted(ctx, t.App)
		}
		if err != nil || app.AccountID != owner {
			return p, targetNotFound(err, "no app named "+t.App+" belongs to this owner")
		}
		p.TargetKind, p.TargetID, p.Scope = state.SecretRotationTargetApp, app.ID, state.SecretGroupAppScope(t.Scope)
	case t.Group != "":
		if t.Scope != "" {
			return p, api.ErrValidation("scope applies to an app target only")
		}
		groups, ok := store.(state.SecretGroupStore)
		if !ok {
			return p, api.ErrCapacity("secret groups are unavailable")
		}
		group, err := groups.GetSecretGroup(ctx, owner, t.Group)
		if err != nil {
			return p, targetNotFound(err, "no secret group named "+t.Group+" belongs to this owner")
		}
		p.TargetKind, p.TargetID = state.SecretRotationTargetGroup, group.ID
	default:
		if t.Project == "" || t.Environment == "" || t.Scope != "" {
			return p, api.ErrValidation("a project target needs both project and environment, and no scope")
		}
		project, err := store.ProjectBySlug(ctx, owner, t.Project)
		if err != nil {
			return p, targetNotFound(err, "no project named "+t.Project+" belongs to this owner")
		}
		p.TargetKind, p.TargetID, p.Scope = state.SecretRotationTargetProjectEnvironment, project.ID, t.Environment
	}
	return p, nil
}

func targetNotFound(err error, detail string) *api.Problem {
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("could not resolve the rotation policy target")
	}
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Rotation policy target not found", detail)
}

// names resolves target ids back to slugs for a listing; groups and projects
// are listed once per request, apps looked up as met.
type names struct {
	groups, projects map[string]string
	apps             map[string]string
}

func (s Service) names(ctx context.Context, owner string) *names {
	n := &names{groups: map[string]string{}, projects: map[string]string{}, apps: map[string]string{}}
	if groups, ok := s.Host.Store().(state.SecretGroupStore); ok {
		if list, err := groups.ListSecretGroups(ctx, owner); err == nil {
			for _, g := range list {
				n.groups[g.ID] = g.Name
			}
		}
	}
	if list, err := s.Host.Store().ListProjectsForAccount(ctx, owner); err == nil {
		for _, p := range list {
			n.projects[p.ID] = p.Slug
		}
	}
	return n
}

func (n *names) target(ctx context.Context, store state.Store, p state.SecretRotationPolicy) (api.SecretRotationTarget, bool) {
	t := api.SecretRotationTarget{Key: p.Key}
	switch p.TargetKind {
	case state.SecretRotationTargetDefault:
		t.Default = true
	case state.SecretRotationTargetGroup:
		t.Group = n.groups[p.TargetID]
		return t, t.Group != ""
	case state.SecretRotationTargetProjectEnvironment:
		t.Project, t.Environment = n.projects[p.TargetID], p.Scope
		return t, t.Project != ""
	case state.SecretRotationTargetApp:
		slug, ok := n.apps[p.TargetID]
		if !ok {
			if app, err := store.AppByID(ctx, p.TargetID); err == nil {
				slug = app.Slug
			}
			n.apps[p.TargetID] = slug
		}
		t.App, t.Scope = slug, p.Scope
		return t, slug != ""
	}
	return t, true
}
