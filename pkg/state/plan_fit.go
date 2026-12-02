package state

import (
	"context"
	"errors"
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
)

// PlanSubjectAppStore is the read surface PlanSubjectApps needs.
type PlanSubjectAppStore interface {
	ListApps(ctx context.Context, accountID string) ([]App, error)
	OrgByPersonalAccount(ctx context.Context, accountID string) (Org, error)
}

// PlanSubjectApps lists the apps a billing subject's plan limits count: an
// organization's apps when the subject is an organization that owns its
// resources, else the account's personal apps (no organization, or its
// personal organization).
func PlanSubjectApps(ctx context.Context, store PlanSubjectAppStore, subject Account) ([]App, error) {
	apps, err := planSubjectApps(ctx, store, subject)
	if err != nil {
		return nil, err
	}
	return markManagedCaches(ctx, store, apps)
}

// markManagedCaches sets ManagedCache on the apps that are managed Redis
// caches, so AppsOverPlan counts them against the plan's caches instead of
// its deployed apps (ADR-20261116192126 amendment 4). A store without
// caches marks none.
func markManagedCaches(ctx context.Context, store PlanSubjectAppStore, apps []App) ([]App, error) {
	caches, ok := store.(ManagedValkeyStore)
	if !ok {
		return apps, nil
	}
	cacheApps := map[string]bool{}
	listed := map[string]bool{}
	for _, app := range apps {
		if listed[app.AccountID] {
			continue
		}
		listed[app.AccountID] = true
		rows, err := caches.ListManagedValkeyCaches(ctx, app.AccountID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			cacheApps[row.AppID] = true
		}
	}
	for i := range apps {
		if cacheApps[apps[i].ID] {
			apps[i].ManagedCache = true
		}
	}
	return apps, nil
}

func planSubjectApps(ctx context.Context, store PlanSubjectAppStore, subject Account) ([]App, error) {
	if subject.ResourceOrgID != "" {
		lister, ok := store.(OrgAppLister)
		if !ok {
			return nil, errors.New("state: store cannot list organization apps")
		}
		return lister.ListAppsByOrg(ctx, subject.ResourceOrgID)
	}
	apps, err := store.ListApps(ctx, subject.ID)
	if err != nil {
		return nil, err
	}
	personalOrg := ""
	if org, err := store.OrgByPersonalAccount(ctx, subject.ID); err == nil {
		personalOrg = org.ID
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	personal := make([]App, 0, len(apps))
	for _, app := range apps {
		if app.OrgID == "" || app.OrgID == personalOrg {
			personal = append(personal, app)
		}
	}
	return personal, nil
}

// PlanOverage says why an app is outside its billing subject's plan.
type PlanOverage struct {
	// RAMMB is set when the app's RAM is above the plan's per-app RAM.
	RAMMB int
	// DeployedApps is set when the app ranks past the plan's deployed-app
	// limit: the subject's deployed-app count.
	DeployedApps int
	// RedisCaches is set when a managed Redis cache ranks past the plan's
	// cache limit: the subject's cache count.
	RedisCaches int
}

// AppsOverPlan returns the subject's apps that are outside limits, keyed by
// app ID (ADR-20261103131742). Apps are checked when written, so a plan that
// ends or shrinks (a lapsed subscription, a provider-side plan change) left
// every app running with the higher plan's entitlements. A deployed app
// (active or parked; developer and pull-request preview apps have their own
// limits) ranks oldest first, and those past limits.DeployedApps are over the
// plan; any app whose RAM is above limits.RAMMB is over the plan until its
// RAM fits. Managed Redis caches (ManagedCache) rank the same way in their
// own pool, past api.ManagedValkeyCachesFor.
func AppsOverPlan(apps []App, limits api.Limits) map[string]PlanOverage {
	deployed := make([]App, 0, len(apps))
	var caches []App
	for _, app := range apps {
		if app.Status != AppActive && app.Status != AppEvictedCold {
			continue
		}
		switch {
		case app.ManagedCache:
			caches = append(caches, app)
		case !IsDeveloperApp(app) && !IsPRPreviewApp(app):
			deployed = append(deployed, app)
		}
	}
	out := map[string]PlanOverage{}
	if limits.DeployedApps > 0 {
		for _, app := range oldestFirst(deployed)[min(limits.DeployedApps, len(deployed)):] {
			out[app.ID] = PlanOverage{DeployedApps: len(deployed)}
		}
	}
	cacheLimit := api.ManagedValkeyCachesFor(limits.Plan)
	for _, app := range oldestFirst(caches)[min(cacheLimit, len(caches)):] {
		out[app.ID] = PlanOverage{RedisCaches: len(caches)}
	}
	for _, app := range apps {
		if (app.Status == AppActive || app.Status == AppEvictedCold) && limits.RAMMB > 0 && app.RAMMB > limits.RAMMB {
			over := out[app.ID]
			over.RAMMB = app.RAMMB
			out[app.ID] = over
		}
	}
	return out
}

func oldestFirst(apps []App) []App {
	sort.SliceStable(apps, func(i, j int) bool {
		if !apps[i].CreatedAt.Equal(apps[j].CreatedAt) {
			return apps[i].CreatedAt.Before(apps[j].CreatedAt)
		}
		return apps[i].ID < apps[j].ID
	})
	return apps
}

// Problem is the wake refusal for an app outside limits: the RAM refusal
// when its RAM is above the plan's, else the deployed-app refusal.
func (o PlanOverage) Problem(limits api.Limits) *api.Problem {
	if o.RAMMB > 0 {
		p := api.ErrPlanLimitRAM(limits, o.RAMMB)
		p.Detail += " Lower the app's RAM (gregale app <slug> --ram) or upgrade to wake it."
		return p
	}
	if o.RedisCaches > 0 {
		limit := api.ManagedValkeyCachesFor(limits.Plan)
		p := api.ErrManagedValkeyLimit(limits.Plan, limit).WithLimit(int64(limit), int64(o.RedisCaches))
		p.Detail += " Only the oldest caches within the plan wake."
		return p
	}
	p := api.ErrPlanLimitApps(limits, o.DeployedApps)
	p.Detail += " Only the oldest deployed apps within the plan wake; delete apps or upgrade."
	return p
}
