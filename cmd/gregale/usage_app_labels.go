package main

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// appSlugsByID maps the account's app IDs to slugs for usage and custom
// domain tables. Those endpoints return app_id only, and `usage`, `usage
// daily`, `usage storage` and `domains list|show|verify` printed bare UUIDs
// (production-us hunt #4 found the last two). The lookup is best-effort: on
// error the tables fall back to IDs. Callers fetch it before their primary
// request.
func appSlugsByID(client *api.Client) map[string]string {
	return appSlugsByIDContext(context.Background(), client)
}

func appSlugsByIDContext(ctx context.Context, client *api.Client) map[string]string {
	apps, err := client.ListApps(ctx)
	if err != nil {
		return nil
	}
	slugs := make(map[string]string, len(apps))
	for _, app := range apps {
		if app.ID != "" && app.Slug != "" {
			slugs[app.ID] = app.Slug
		}
	}
	return slugs
}

// appLabel is the app's slug when known. A deleted app keeps its usage rows;
// once the app list loaded, an ID it lacks is labelled deleted so the row is
// not mistaken for a live app (H5-4). A failed list leaves the bare ID.
func appLabel(slugs map[string]string, appID string) string {
	if slug, ok := slugs[appID]; ok {
		return slug
	}
	if slugs != nil && appID != "" {
		return "(deleted) " + appID
	}
	return appID
}

// usageAppLabel labels a usage row: a deleted app is named by the slug the
// API kept for it rather than a bare UUID (prod hunt r115).
func usageAppLabel(slugs map[string]string, u api.UsageResponse) string {
	if u.Kind == api.UsageKindSandbox {
		return "sandbox " + u.AppID
	}
	if _, live := slugs[u.AppID]; live || u.AppSlug == "" {
		return appLabel(slugs, u.AppID)
	}
	if slugs == nil {
		return u.AppSlug
	}
	return "(deleted) " + u.AppSlug
}
