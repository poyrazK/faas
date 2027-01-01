// adr: 20261218082208
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretsync"
	"github.com/onebox-faas/faas/pkg/state"
)

// Project environment and secret group targets of a secret sync
// (ADR-20261218082208 §2). Writes go through the same store calls, limits
// and audit kinds as `gregale project secrets set|unset` and
// `gregale secret-group set|unset`.

// projectEnvironmentByID is the store read a project environment target
// needs; MemStore and PgStore implement it.
type projectEnvironmentByID interface {
	ProjectEnvironmentByID(ctx context.Context, id string) (state.ProjectEnvironment, error)
}

func (h secretSyncHost) ResolveShared(w http.ResponseWriter, r *http.Request, acct state.Account, target api.SecretSyncTarget) (state.SecretSync, bool) {
	sync := state.SecretSync{AccountID: acct.ID, TargetKind: target.Kind}
	switch target.Kind {
	case api.SecretSyncTargetProjectEnvironment:
		project, env, prob := h.projectEnvironment(r.Context(), acct, target.Project, target.Environment)
		if prob == nil {
			prob = protectedEnvironmentConfigProblem(r.Context(), h.s.store, acct.ID, project.ID, env.Slug)
		}
		if prob != nil {
			api.WriteProblem(w, prob)
			return sync, false
		}
		sync.ProjectEnvironmentID = env.ID
	case api.SecretSyncTargetSecretGroup:
		groups, ok := h.s.store.(state.SecretGroupStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("secret groups are unavailable"))
			return sync, false
		}
		group, err := groups.GetSecretGroup(r.Context(), acct.ID, target.Group)
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Secret group not found", "no secret group named "+target.Group))
			return sync, false
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load the secret group"))
			return sync, false
		}
		sync.SecretGroupID = group.ID
	default:
		api.WriteProblem(w, api.ErrValidation("target.kind must be app, project_environment or secret_group"))
		return sync, false
	}
	return sync, true
}

func (h secretSyncHost) projectEnvironment(ctx context.Context, acct state.Account, projectSlug, envSlug string) (state.Project, state.ProjectEnvironment, *api.Problem) {
	project, err := h.s.store.ProjectBySlug(ctx, acct.ID, projectSlug)
	if errors.Is(err, state.ErrNotFound) {
		return project, state.ProjectEnvironment{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Project not found", "no project exists with slug "+projectSlug)
	}
	if err != nil {
		return project, state.ProjectEnvironment{}, api.ErrCapacity("could not load project")
	}
	env, err := h.s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, envSlug)
	if errors.Is(err, state.ErrNotFound) {
		return project, env, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Project environment not found",
			"no environment "+envSlug+" exists in project "+projectSlug)
	}
	if err != nil {
		return project, env, api.ErrCapacity("could not load project environment")
	}
	return project, env, nil
}

// sharedEnv loads a project environment target, checking its owner.
func (h secretSyncHost) sharedEnv(ctx context.Context, sync state.SecretSync) (state.Project, state.ProjectEnvironment, state.ProjectEnvironmentSecretStore, error) {
	byID, ok := h.s.store.(projectEnvironmentByID)
	secrets, ok2 := h.s.store.(state.ProjectEnvironmentSecretStore)
	if !ok || !ok2 {
		return state.Project{}, state.ProjectEnvironment{}, nil, errors.New("project environment secrets are unavailable")
	}
	env, err := byID.ProjectEnvironmentByID(ctx, sync.ProjectEnvironmentID)
	if err != nil || env.AccountID != sync.AccountID {
		return state.Project{}, env, nil, errors.New("the target project environment is gone")
	}
	project, err := h.s.store.ProjectByID(ctx, env.ProjectID)
	if err != nil || project.AccountID != sync.AccountID {
		return project, env, nil, errors.New("the target project is gone")
	}
	return project, env, secrets, nil
}

// sharedGroup loads a secret group target by id, checking its owner.
func (h secretSyncHost) sharedGroup(ctx context.Context, sync state.SecretSync) (state.SecretGroup, state.SecretGroupStore, error) {
	groups, ok := h.s.store.(state.SecretGroupStore)
	if !ok {
		return state.SecretGroup{}, nil, errors.New("secret groups are unavailable")
	}
	list, err := groups.ListSecretGroups(ctx, sync.AccountID)
	if err != nil {
		return state.SecretGroup{}, nil, fmt.Errorf("list secret groups: %w", err)
	}
	for _, g := range list {
		if g.ID == sync.SecretGroupID {
			return g, groups, nil
		}
	}
	return state.SecretGroup{}, nil, errors.New("the target secret group is gone")
}

func (h secretSyncHost) SharedSecrets(ctx context.Context, owner state.Account, sync state.SecretSync) (secretsync.SharedSecrets, error) {
	limits := api.MustLimitsFor(owner.Plan)
	var out secretsync.SharedSecrets
	switch sync.TargetKind {
	case state.SecretSyncTargetProjectEnvironment:
		project, env, secrets, err := h.sharedEnv(ctx, sync)
		if err != nil {
			return out, err
		}
		rows, err := secrets.ListProjectEnvironmentSecrets(ctx, sync.AccountID, project.ID, env.Slug)
		if err != nil {
			return out, err
		}
		for _, row := range rows {
			out.Secrets = append(out.Secrets, secretsync.AppSecret{Key: row.Key, Fingerprint: row.ValueHash})
		}
		out.Max, out.Label = limits.ProjectSecretCountMax, project.Slug+"/"+env.Slug
	case state.SecretSyncTargetSecretGroup:
		group, groups, err := h.sharedGroup(ctx, sync)
		if err != nil {
			return out, err
		}
		rows, err := groups.ListSecretGroupValues(ctx, sync.AccountID, group.Name)
		if err != nil {
			return out, err
		}
		for _, row := range rows {
			out.Secrets = append(out.Secrets, secretsync.AppSecret{Key: row.Key, Fingerprint: row.ValueHash})
		}
		out.Max, out.Label = limits.SecretGroupKeyCountMax, "group "+group.Name
	default:
		return out, fmt.Errorf("unknown target kind %q", sync.TargetKind)
	}
	return out, nil
}

// ApplyShared writes key by key. A key the target refuses (a platform
// identity name) fails the run before anything is written.
func (h secretSyncHost) ApplyShared(ctx context.Context, c secretsync.SharedChange) error {
	for _, p := range c.Writes {
		if api.IsPlatformIdentityEnvKey(p.Key) || strings.ToUpper(p.Key) != p.Key && api.PlatformProvidedEnvKey(strings.ToUpper(p.Key)) {
			return fmt.Errorf("write %s: the name is reserved for the platform", p.Key)
		}
	}
	switch c.Sync.TargetKind {
	case state.SecretSyncTargetProjectEnvironment:
		return h.applyEnv(ctx, c)
	case state.SecretSyncTargetSecretGroup:
		return h.applyGroup(ctx, c)
	}
	return fmt.Errorf("unknown target kind %q", c.Sync.TargetKind)
}

func (h secretSyncHost) applyEnv(ctx context.Context, c secretsync.SharedChange) error {
	project, env, secrets, err := h.sharedEnv(ctx, c.Sync)
	if err != nil {
		return err
	}
	limits := api.MustLimitsFor(c.Owner.Plan)
	audit := func(kind string, data map[string]any) {
		data["project_id"], data["project_slug"] = project.ID, project.Slug
		data["environment_id"], data["environment_slug"], data["actor"] = env.ID, env.Slug, c.Actor
		h.s.audit.Emit(ctx, kind, &c.Owner.ID, data)
	}
	for _, p := range c.Writes {
		ciphertext, kid, hash, prob := h.s.sealSecretValue("project secret", c.Owner.ID, p.Key, p.Value, limits.SecretValueMaxBytes)
		if prob != nil {
			return fmt.Errorf("write %s: %s", p.Key, prob.Detail)
		}
		stored, err := secrets.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: c.Owner.ID, ProjectID: project.ID,
			EnvironmentSlug: env.Slug, Key: p.Key, Ciphertext: ciphertext, Kid: kid, ValueHash: hash}, limits.ProjectSecretCountMax)
		if err != nil {
			return fmt.Errorf("write %s: %w", p.Key, err)
		}
		audit("project.secret.set", map[string]any{"key": p.Key, "version": stored.SecretVersion, "kid": stored.Kid})
	}
	for _, key := range c.Removes {
		err := secrets.DeleteProjectEnvironmentSecret(ctx, c.Owner.ID, project.ID, env.Slug, key)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("remove %s: %w", key, err)
		}
		audit("project.secret.deleted", map[string]any{"key": key})
	}
	return nil
}

func (h secretSyncHost) applyGroup(ctx context.Context, c secretsync.SharedChange) error {
	group, groups, err := h.sharedGroup(ctx, c.Sync)
	if err != nil {
		return err
	}
	limits := api.MustLimitsFor(c.Owner.Plan)
	audit := func(kind string, data map[string]any) {
		data["group"], data["actor_account_id"], data["actor"] = group.Name, c.Sync.CreatedBy, c.Actor
		h.s.audit.Emit(ctx, kind, &c.Owner.ID, data)
	}
	for _, p := range c.Writes {
		ciphertext, kid, hash, prob := h.s.sealSecretValue("secret group value", c.Owner.ID, p.Key, p.Value, limits.SecretValueMaxBytes)
		if prob != nil {
			return fmt.Errorf("write %s: %s", p.Key, prob.Detail)
		}
		stored, err := groups.SetSecretGroupValue(ctx, group.Name, state.SecretGroupValue{AccountID: c.Owner.ID, Key: p.Key,
			Ciphertext: ciphertext, Kid: kid, ValueHash: hash}, limits.SecretGroupKeyCountMax)
		if err != nil {
			return fmt.Errorf("write %s: %w", p.Key, err)
		}
		audit("secret_group.value_set", map[string]any{"key": p.Key, "version": stored.SecretVersion, "kid": stored.Kid})
	}
	for _, key := range c.Removes {
		err := groups.DeleteSecretGroupValue(ctx, c.Owner.ID, group.Name, key)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("remove %s: %w", key, err)
		}
		audit("secret_group.value_deleted", map[string]any{"key": key})
	}
	return nil
}

// RestartShared restarts each app scope a group reaches, as
// `env import --secret-group --restart` does. A project environment's
// services read new values at their next boot; create refuses
// restart_on_change for one. An app takes one restart at a time, so scopes with
// nothing to restart are left out, as is default for an app that serves from a
// production release: only pinned old revisions still run there.
func (h secretSyncHost) RestartShared(ctx context.Context, owner state.Account, sync state.SecretSync) error {
	if sync.TargetKind != state.SecretSyncTargetSecretGroup {
		return nil
	}
	group, _, err := h.sharedGroup(ctx, sync)
	if err != nil {
		return err
	}
	links, ok := h.s.store.(state.SecretGroupLinkStore)
	if !ok {
		return errors.New("secret group links are unavailable")
	}
	reach, err := links.SecretGroupReach(ctx, sync.AccountID, group.Name)
	if err != nil {
		return fmt.Errorf("read group reach: %w", err)
	}
	var failed []string
	for _, row := range reach {
		if row.Stale == 0 {
			continue
		}
		app, err := h.s.store.AppByID(ctx, row.AppID)
		if err == nil && row.Scope == state.DefaultEnvScope {
			var released bool
			if released, err = state.AppInProductionRelease(ctx, h.s.store, app); released {
				continue
			}
		}
		if err == nil {
			err = h.RestartApp(ctx, owner, app, row.Scope)
		}
		if err != nil {
			failed = append(failed, row.AppSlug+"/"+row.Scope)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("restart %s", strings.Join(failed, ", "))
	}
	return nil
}

func (h secretSyncHost) SharedLabel(ctx context.Context, sync state.SecretSync) api.SecretSyncTarget {
	out := api.SecretSyncTarget{Kind: sync.TargetKind}
	switch sync.TargetKind {
	case state.SecretSyncTargetProjectEnvironment:
		if project, env, _, err := h.sharedEnv(ctx, sync); err == nil {
			out.Project, out.Environment = project.Slug, env.Slug
		}
	case state.SecretSyncTargetSecretGroup:
		if group, _, err := h.sharedGroup(ctx, sync); err == nil {
			out.Group = group.Name
		}
	}
	return out
}
