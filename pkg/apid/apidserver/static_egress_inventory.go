package apidserver

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/apid/staticegress"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// staticEgressInventoryStore joins the main store with its optional static
// egress inventory surface (ADR-20261128090000).
type staticEgressInventoryStore struct {
	state.Store
	state.StaticEgressAddressStore
}

// staticEgressInventory returns nil when the store keeps no inventory; the
// inventory routes then answer 503 and pins fall back to the legacy grants.
func staticEgressInventory(store state.Store) staticegress.Store {
	inventory, ok := store.(state.StaticEgressAddressStore)
	if !ok {
		return nil
	}
	return staticEgressInventoryStore{Store: store, StaticEgressAddressStore: inventory}
}

// restartAppForStaticEgressMove queues the same restart `gregale app restart`
// asks for, for an app whose static egress address an operator moved to
// another node. It answers false when the app is not active or a restart is
// already in progress: either way the next wake lands on the new node.
func (s *server) restartAppForStaticEgressMove(ctx context.Context, appID string) (bool, error) {
	app, err := s.store.AppByID(ctx, appID)
	if err != nil {
		return false, fmt.Errorf("read app: %w", err)
	}
	if app.Status != state.AppActive {
		return false, nil
	}
	claimed, err := claimAppRestart(ctx, s.store, app.ID)
	if err != nil || !claimed {
		return false, err
	}
	wakeID := uuid.NewString()
	payload := fmt.Sprintf(`{"kind":"restart","slug":"%s","app_id":"%s","wake_id":"%s"}`, app.Slug, app.ID, wakeID)
	if err := s.notif.Notify(ctx, db.NotifyAppChanged, payload); err != nil {
		// As for a customer restart, the notify is a hint: the app stays parked
		// and its next wake lands on the address's new node.
		s.log.Warn("static egress move: notify schedd failed", "app", app.ID, "err", err)
	}
	s.audit.Emit(ctx, "app.restart_requested", &app.AccountID, map[string]any{
		"app_id": app.ID, "slug": app.Slug, "wake_id": wakeID, "reason": "static_egress_address_moved",
	})
	return true, nil
}
