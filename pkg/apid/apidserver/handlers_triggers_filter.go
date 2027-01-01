// adr: 20261231100000

package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/triggerinput"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// applyTriggerFilter stores the filter of a just-created, disabled trigger and
// enables it when asked, so no record is delivered before the filter is in
// place. A nil filter changes nothing. A trigger whose filter cannot be stored
// is deleted again.
func (s *server) applyTriggerFilter(ctx context.Context, t sqlc.Trigger, filter []byte, enable bool) (sqlc.Trigger, *api.Problem) {
	if filter == nil {
		return t, nil
	}
	triggerID, appID := uuidFromPgtype(t.ID).String(), uuidFromPgtype(t.AppID).String()
	var enabled *bool
	if enable {
		enabled = &enable
	}
	updated, err := s.store.UpdateTrigger(ctx, triggerID, enabled, nil, nil, nil, nil, nil, nil, &filter, nil)
	if err == nil {
		_ = s.notif.Notify(ctx, db.NotifyTriggerChanged, notifyTriggerChangedJSON("updated", appID, triggerID))
		return updated, nil
	}
	s.log.Warn("trigger filter not stored", "trigger", triggerID, "err", err)
	if delErr := s.store.DeleteTrigger(ctx, triggerID, appID); delErr != nil {
		s.log.Warn("trigger cleanup failed", "trigger", triggerID, "err", delErr)
	}
	_ = s.notif.Notify(ctx, db.NotifyTriggerChanged, notifyTriggerChangedJSON("deleted", appID, triggerID))
	return sqlc.Trigger{}, triggerStoreProblem(err, "could not set trigger filter")
}

// triggerStoreProblem answers a store error: what the request caused by its
// own problem, anything else as a retryable failure.
func triggerStoreProblem(err error, action string) *api.Problem {
	if problem := triggerinput.StoreProblem(err); problem != nil {
		return problem
	}
	return api.ErrCapacity(action)
}
