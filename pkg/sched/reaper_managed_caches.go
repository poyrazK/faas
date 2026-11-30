package sched

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state"
)

// reaperManagedCaches reads which of apps are managed caches in one query.
// A failed read logs and treats none as caches: their idle timeout then
// falls back to the plan bounds for this tick, as before.
func (l *Loop) reaperManagedCaches(ctx context.Context, store state.Store, apps []state.App) map[string]bool {
	reader, ok := store.(state.ManagedValkeyCacheIDsReader)
	if !ok || len(apps) == 0 {
		return nil
	}
	ids := make([]string, 0, len(apps))
	for _, a := range apps {
		ids = append(ids, a.ID)
	}
	caches, err := reader.ManagedValkeyCacheAppIDs(ctx, ids)
	if err != nil {
		l.log.Warn("reaper: managed cache lookup", "err", err)
		return nil
	}
	return caches
}
