// adr: 20261205144951
package secretrotation

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// appSecretPage is how many app secrets Evaluate reads a page; appSecretPages
// bounds the walk at api.SecretRotationReportAppSecretsMax.
const (
	appSecretPage  = 100
	appSecretPages = api.SecretRotationReportAppSecretsMax / appSecretPage
)

// AppSecretFilter drops the app secrets a caller may not see.
type AppSecretFilter func([]state.AccountAppSecret) ([]state.AccountAppSecret, error)

// Evaluate lists every sealed key of owner covered by a rotation policy, the
// key's own or the owner default, with when it is due (ADR-20261205144951 §3),
// most overdue first. Platform-managed credentials are left out. visible,
// when set, filters the app secrets. truncated reports that the owner has
// more app secrets than a report reads, so keys past the bound are missing.
func Evaluate(ctx context.Context, store state.Store, owner string, now time.Time, visible AppSecretFilter) (items []api.SecretRotationItem, truncated bool, err error) {
	policyStore, ok := store.(state.SecretRotationPolicyStore)
	if !ok {
		return nil, false, nil
	}
	policies, err := policyStore.ListSecretRotationPolicies(ctx, owner)
	if err != nil || len(policies) == 0 {
		return nil, false, err
	}
	e := newEvaluation(policies, now)
	if err := e.appSecrets(ctx, store, owner, visible); err != nil {
		return nil, false, err
	}
	if err := e.groupValues(ctx, store, owner); err != nil {
		return nil, false, err
	}
	if err := e.environmentSecrets(ctx, store, owner); err != nil {
		return nil, false, err
	}
	sort.SliceStable(e.items, func(i, j int) bool { return e.items[i].DueAt < e.items[j].DueAt })
	return e.items, e.truncated, nil
}

type evaluation struct {
	now         time.Time
	defaultDays int
	keyDays     map[string]int
	targets     map[string]bool // kind+id with a key policy
	items       []api.SecretRotationItem
	truncated   bool // appSecrets stopped at its page bound
}

func newEvaluation(policies []state.SecretRotationPolicy, now time.Time) *evaluation {
	e := &evaluation{now: now, keyDays: map[string]int{}, targets: map[string]bool{}}
	for _, p := range policies {
		if p.TargetKind == state.SecretRotationTargetDefault {
			e.defaultDays = p.EveryDays
			continue
		}
		e.keyDays[policyKey(p.TargetKind, p.TargetID, p.Scope, p.Key)] = p.EveryDays
		e.targets[p.TargetKind+"\x00"+p.TargetID] = true
	}
	return e
}

func policyKey(kind, id, scope, key string) string {
	return kind + "\x00" + id + "\x00" + scope + "\x00" + key
}

// covers reports whether any key of the target may have a policy.
func (e *evaluation) covers(kind, id string) bool {
	return e.defaultDays > 0 || e.targets[kind+"\x00"+id]
}

func (e *evaluation) add(kind, id, scope string, target api.SecretRotationTarget, changed, updated time.Time) {
	days, source := e.keyDays[policyKey(kind, id, scope, target.Key)], "key"
	if days == 0 {
		days, source = e.defaultDays, "default"
	}
	if days == 0 {
		return
	}
	if changed.IsZero() {
		changed = updated
	}
	due := changed.Add(time.Duration(days) * 24 * time.Hour)
	item := api.SecretRotationItem{
		Kind: kind, SecretRotationTarget: target, ValueChangedAt: changed.UTC().Format(time.RFC3339),
		EveryDays: days, PolicySource: source, DueAt: due.UTC().Format(time.RFC3339), Status: api.SecretRotationStatusOK,
	}
	switch {
	case !e.now.Before(due):
		item.Status, item.OverdueDays = api.SecretRotationStatusOverdue, int(e.now.Sub(due).Hours()/24)
	case due.Sub(e.now) <= api.SecretRotationDueSoonDays*24*time.Hour:
		item.Status = api.SecretRotationStatusDueSoon
	}
	e.items = append(e.items, item)
}

func (e *evaluation) appSecrets(ctx context.Context, store state.Store, owner string, visible AppSecretFilter) error {
	if e.defaultDays == 0 && !e.anyTarget(state.SecretRotationTargetApp) {
		return nil
	}
	cursor := ""
	for page := 0; page < appSecretPages; page++ {
		rows, err := store.ListAppSecretsForAccount(ctx, owner, appSecretPage, cursor)
		if err != nil {
			return fmt.Errorf("secret rotation: list app secrets: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		last, full := rows[len(rows)-1], len(rows) == appSecretPage
		cursor = last.AppSlug + "|" + last.Scope + "|" + last.Key
		if visible != nil {
			if rows, err = visible(rows); err != nil {
				return fmt.Errorf("secret rotation: filter app secrets: %w", err)
			}
		}
		for _, row := range rows {
			if row.Managed || row.AppDeleted || !e.covers(state.SecretRotationTargetApp, row.AppID) {
				continue
			}
			e.add(state.SecretRotationTargetApp, row.AppID, state.SecretGroupAppScope(row.Scope),
				api.SecretRotationTarget{App: row.AppSlug, Scope: row.Scope, Key: row.Key}, row.ValueChangedAt, row.UpdatedAt)
		}
		if !full {
			return nil
		}
	}
	e.truncated = true
	return nil
}

func (e *evaluation) anyTarget(kind string) bool {
	for target := range e.targets {
		if len(target) > len(kind) && target[:len(kind)+1] == kind+"\x00" {
			return true
		}
	}
	return false
}

func (e *evaluation) groupValues(ctx context.Context, store state.Store, owner string) error {
	groups, ok := store.(state.SecretGroupStore)
	if !ok || e.defaultDays == 0 && !e.anyTarget(state.SecretRotationTargetGroup) {
		return nil
	}
	list, err := groups.ListSecretGroups(ctx, owner)
	if err != nil {
		return fmt.Errorf("secret rotation: list secret groups: %w", err)
	}
	for _, group := range list {
		if !e.covers(state.SecretRotationTargetGroup, group.ID) {
			continue
		}
		values, err := groups.ListSecretGroupValues(ctx, owner, group.Name)
		if err != nil {
			return fmt.Errorf("secret rotation: list group %s: %w", group.Name, err)
		}
		for _, v := range values {
			e.add(state.SecretRotationTargetGroup, group.ID, "", api.SecretRotationTarget{Group: group.Name, Key: v.Key}, v.ValueChangedAt, v.UpdatedAt)
		}
	}
	return nil
}

func (e *evaluation) environmentSecrets(ctx context.Context, store state.Store, owner string) error {
	secrets, ok := store.(state.ProjectEnvironmentSecretStore)
	if !ok || e.defaultDays == 0 && !e.anyTarget(state.SecretRotationTargetProjectEnvironment) {
		return nil
	}
	projects, err := store.ListProjectsForAccount(ctx, owner)
	if err != nil {
		return fmt.Errorf("secret rotation: list projects: %w", err)
	}
	for _, project := range projects {
		if !e.covers(state.SecretRotationTargetProjectEnvironment, project.ID) {
			continue
		}
		environments, err := store.ListProjectEnvironments(ctx, owner, project.ID)
		if err != nil {
			return fmt.Errorf("secret rotation: list environments of %s: %w", project.Slug, err)
		}
		for _, env := range environments {
			rows, err := secrets.ListProjectEnvironmentSecrets(ctx, owner, project.ID, env.Slug)
			if err != nil {
				return fmt.Errorf("secret rotation: list secrets of %s/%s: %w", project.Slug, env.Slug, err)
			}
			for _, row := range rows {
				e.add(state.SecretRotationTargetProjectEnvironment, project.ID, env.Slug,
					api.SecretRotationTarget{Project: project.Slug, Environment: env.Slug, Key: row.Key}, row.ValueChangedAt, row.UpdatedAt)
			}
		}
	}
	return nil
}

// Report serves GET /v1/secrets/rotation: the owner's keys with a policy,
// filterable by ?status=. Only app rows are filtered by the caller's access:
// group and project environment keys follow the secret groups' read rule
// (secretgroups.Access: the owner, or a member allowed to read projects),
// app-bound keys are refused there, and project-limited keys never reach this
// route (middleware.projectLimitedOpenRoutes does not list it).
func (s Service) Report(w http.ResponseWriter, r *http.Request, acct state.Account) {
	status := r.URL.Query().Get("status")
	switch status {
	case "", api.SecretRotationStatusOK, api.SecretRotationStatusDueSoon, api.SecretRotationStatusOverdue:
	default:
		api.WriteProblem(w, api.ErrValidation("status must be ok, due_soon or overdue"))
		return
	}
	store := s.Host.Store()
	actor := acct
	if a, _, ok := authmw.AccountFromContext(r); ok && a.ID != "" {
		actor = a
	}
	visible := func(rows []state.AccountAppSecret) ([]state.AccountAppSecret, error) {
		return appaccess.VisibleResources(r, store, actor, rows, func(row state.AccountAppSecret) string { return row.AppID })
	}
	items, truncated, err := Evaluate(r.Context(), store, acct.ID, time.Now().UTC(), visible)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not build the rotation report"))
		return
	}
	out := api.SecretRotationReportResponse{Items: make([]api.SecretRotationItem, 0, len(items)), Truncated: truncated}
	for _, item := range items {
		switch item.Status {
		case api.SecretRotationStatusOverdue:
			out.Overdue++
		case api.SecretRotationStatusDueSoon:
			out.DueSoon++
		}
		if status == "" || item.Status == status {
			out.Items = append(out.Items, item)
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
