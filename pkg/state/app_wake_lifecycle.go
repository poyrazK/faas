package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// AppWakeLifecycle is the decision input after a parked app boots. A nil
// InactiveOwner means the resource owner may still run workloads.
type AppWakeLifecycle struct {
	Status        AppStatus
	InactiveOwner *api.Problem
}

// ReadAppWakeLifecycle always rechecks after boot. The admission snapshot
// predates any concurrent park, suspension or abuse hold.
func ReadAppWakeLifecycle(ctx context.Context, store Store, appID string) (AppWakeLifecycle, error) {
	if reader, ok := store.(interface {
		ReadAppWakeLifecycle(context.Context, string) (AppWakeLifecycle, error)
	}); ok {
		return reader.ReadAppWakeLifecycle(ctx, appID)
	}
	app, err := store.AppByID(ctx, appID)
	if err != nil {
		return AppWakeLifecycle{}, fmt.Errorf("verify app lifecycle after boot: %w", err)
	}
	return appWakeLifecycle(ctx, store, app)
}

func appWakeLifecycle(ctx context.Context, reader AppOwnerReader, app App) (AppWakeLifecycle, error) {
	owner, err := AppResourceAccount(ctx, reader, app)
	if err != nil {
		return AppWakeLifecycle{}, fmt.Errorf("verify account lifecycle after boot: %w", err)
	}
	result := AppWakeLifecycle{Status: app.Status}
	if !owner.Active() {
		result.InactiveOwner = owner.InactiveProblem()
	}
	return result, nil
}
