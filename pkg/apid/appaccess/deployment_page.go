package appaccess

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

// ErrDeploymentScanLimit distinguishes an incomplete search on an older
// adapter from an exhausted history. Never expose a hidden cursor to resume it.
var ErrDeploymentScanLimit = errors.New("deployment visibility scan limit reached")

const maxDeploymentPageReads = 16

// VisibleDeploymentPage selects visible apps before the store applies its
// limit. The caller rechecks visibility before publishing rows or a boundary.
// The history reader may represent a pinned snapshot, so never switch to the
// live reader when it lacks the filtered query.
func VisibleDeploymentPage(ctx context.Context, store state.Store, actor state.Account, accountID string, history state.DeploymentHistoryStore, before cursor.Key, limit int) ([]state.Deployment, bool, error) {
	if limit <= 0 {
		return nil, false, state.ErrInvalidArgument
	}
	apps, err := store.ListApps(ctx, accountID)
	if err != nil {
		return nil, false, err
	}
	apps, err = VisibleAppsContext(ctx, store, actor, apps)
	if err != nil || len(apps) == 0 {
		return nil, false, err
	}
	if scoped, ok := history.(state.VisibleAccountDeploymentHistoryStore); ok {
		ids := make([]string, len(apps))
		for i, app := range apps {
			ids[i] = app.ID
		}
		rows, err := scoped.ListVisibleAccountDeploymentPage(ctx, accountID, ids, before, limit)
		return rows, len(rows) == limit, err
	}

	// Legacy stores can only filter by account. Increase the internal batch
	// after a hidden page, but keep the public boundary on the last item sent.
	allowed := make(map[string]bool, len(apps))
	for _, app := range apps {
		allowed[app.ID] = true
	}
	size := limit
	for range maxDeploymentPageReads {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		var rows []state.Deployment
		switch {
		case history != nil:
			rows, err = history.ListAccountDeploymentPage(ctx, accountID, before, size)
		case !before.CreatedAt.IsZero() && before.ID == "":
			// An explicit timestamp excludes all deployments at that instant.
			rows, err = store.ListDeploymentsForAccount(ctx, accountID, before.CreatedAt, size)
		default:
			// Even older stores support the export keyset. Keep an ID on
			// internal boundaries so hidden rows cannot skip a tied deployment.
			rows, err = store.ListDeploymentsForAccountPage(ctx, accountID, before.CreatedAt, before.ID, size)
		}
		if err != nil {
			return nil, false, err
		}
		visible := make([]state.Deployment, 0, min(limit, len(rows)))
		for _, row := range rows {
			// Account export can include soft-deleted deployments.
			if row.DeletedAt == nil && allowed[row.AppID] {
				if len(visible) == limit {
					return visible, true, nil
				}
				visible = append(visible, row)
			}
		}
		if len(visible) != 0 || len(rows) < size {
			return visible, len(rows) == size, nil
		}
		last := rows[len(rows)-1]
		next := cursor.Key{CreatedAt: last.CreatedAt, ID: last.ID}
		if next.CreatedAt.IsZero() || next.ID == "" {
			return nil, false, errors.New("missing deployment history boundary")
		}
		if !before.CreatedAt.IsZero() && (next.CreatedAt.After(before.CreatedAt) ||
			next.CreatedAt.Equal(before.CreatedAt) && next.ID >= before.ID) {
			return nil, false, errors.New("deployment history cursor did not advance")
		}
		before = next
		size = max(limit, 100)
	}
	return nil, false, ErrDeploymentScanLimit
}
