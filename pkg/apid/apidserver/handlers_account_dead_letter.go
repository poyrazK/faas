package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

// accountDeadLetterAppSlugs resolves the optional app identity carried by an
// account-wide event. Account-owned job runs intentionally have no app_id, so
// those rows simply retain an empty app_slug in the wire response.
func (s *server) accountDeadLetterAppSlugs(r *http.Request, acct state.Account) (map[string]string, error) {
	apps, err := s.store.ListApps(r.Context(), acct.ID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(apps))
	for _, app := range apps {
		out[app.ID] = app.Slug
	}
	return out, nil
}

func accountDeadLetterEventResponse(ev state.DeadLetterEvent, appSlugs map[string]string) api.DeadLetterEvent {
	out := deadLetterEventResponse(ev)
	if ev.AppID != "" {
		out.AppSlug = appSlugs[ev.AppID]
	}
	return out
}

func accountDeadLetterNotFound(id string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound,
		"Dead-letter event not found", "no dead-letter event with id "+strconv.Quote(id)+" belongs to this account.")
}

// deadLetterAccess decides, once per app and request, whether the account
// view may show an app's dead letters. Rows are keyed by the creating
// account, so it applies the account inventories' rule (appaccess.VisibleApps):
// a company app is hidden from a creator who left the company and from a key
// bound to another one. Account-owned job events carry no app, and an app
// whose row is gone keeps the account scope it had. A write access (replay,
// purge) also needs the role to deploy the app: a viewer, or a creator
// demoted to one, sees a company app's dead letters but may not act on them.
type deadLetterAccess struct {
	s     *server
	acct  state.Account
	actor state.Account
	seen  map[string]bool
	write bool
}

func (s *server) deadLetterAccess(r *http.Request, acct state.Account) *deadLetterAccess {
	return &deadLetterAccess{s: s, acct: acct, actor: actorAccount(r, acct), seen: map[string]bool{"": true}}
}

// deadLetterWriteAccess is deadLetterAccess for replay and purge.
func (s *server) deadLetterWriteAccess(r *http.Request, acct state.Account) *deadLetterAccess {
	access := s.deadLetterAccess(r, acct)
	access.write = true
	return access
}

// deadLetterWritable reports whether actor may replay or purge an app's dead
// letters: the role that deploys the app, not only one that sees it.
func (s *server) deadLetterWritable(ctx context.Context, actor state.Account, app state.App) (bool, error) {
	return appaccess.Standing(ctx, s.store, actor.ID, app, authz.OrgActionDeployApp)
}

// visible takes the request's context, which carries the principal whose
// key binding appaccess checks.
func (a *deadLetterAccess) visible(ctx context.Context, appID string) (bool, error) {
	if v, ok := a.seen[appID]; ok {
		return v, nil
	}
	app, err := a.s.store.AppByID(ctx, appID)
	if errors.Is(err, state.ErrNotFound) {
		a.seen[appID] = true
		return true, nil
	}
	if err != nil {
		return false, err
	}
	shown, err := appaccess.VisibleAppsContext(ctx, a.s.store, a.actor, []state.App{app})
	if err != nil {
		return false, err
	}
	visible := len(shown) == 1
	if visible && a.write {
		if visible, err = a.s.deadLetterWritable(ctx, a.actor, app); err != nil {
			return false, err
		}
	}
	a.seen[appID] = visible
	return visible, nil
}

// visibleEvent reads one account event and refuses one this principal may not
// see with ErrNotFound, the same answer as another account's event.
func (a *deadLetterAccess) visibleEvent(ctx context.Context, eventID string) (state.DeadLetterEvent, error) {
	ev, err := a.s.store.DeadLetterEventByAccountID(ctx, a.acct.ID, eventID)
	if err != nil {
		if deadLetterMissing(err) {
			err = state.ErrNotFound
		}
		return state.DeadLetterEvent{}, err
	}
	if ok, err := a.visible(ctx, ev.AppID); err != nil || !ok {
		if err == nil {
			err = state.ErrNotFound
		}
		return state.DeadLetterEvent{}, err
	}
	return ev, nil
}

// eachVisibleEvent pages the account's dead letters and calls fn with each
// one this principal may see (only ones replay can redrive when replayable is
// set) until fn returns false or an error, or the scan ends.
func (a *deadLetterAccess) eachVisibleEvent(ctx context.Context, replayable bool, fn func(state.DeadLetterEvent) (bool, error)) error {
	before := ""
	for range deadLetterAccountScanPages {
		page, err := a.s.store.ListDeadLetterEventsForAccount(ctx, a.acct.ID, deadLetterEventsMaxLimit, before)
		if err != nil {
			return err
		}
		for _, ev := range page {
			if replayable && (ev.ReplayedAt != nil || !state.DeadLetterReplayable(ev.Source)) {
				continue
			}
			ok, err := a.visible(ctx, ev.AppID)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if more, err := fn(ev); err != nil || !more {
				return err
			}
		}
		if len(page) < deadLetterEventsMaxLimit {
			return nil
		}
		before = page[len(page)-1].ID
	}
	return nil
}

// visibleEvents returns up to limit dead letters this principal may see.
// Collecting before acting keeps the keyset cursor on rows a purge has not
// removed.
func (a *deadLetterAccess) visibleEvents(ctx context.Context, limit int) ([]state.DeadLetterEvent, error) {
	var out []state.DeadLetterEvent
	err := a.eachVisibleEvent(ctx, false, func(ev state.DeadLetterEvent) (bool, error) {
		out = append(out, ev)
		return len(out) < limit, nil
	})
	return out, err
}

// deadLetterAccountScanPages bounds how far a batch looks past events it may
// not touch.
const deadLetterAccountScanPages = 50

func parseAccountDeadLetterLimit(w http.ResponseWriter, r *http.Request, operation string) (int, bool) {
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > deadLetterEventsMaxLimit {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest,
				api.CodeBadRequest, "Invalid dead-letter "+operation+" limit",
				"limit must be between 1 and 200"))
			return 0, false
		}
		limit = n
	}
	return limit, true
}

func (s *server) listAccountDeadLetterEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, ok := parseAccountDeadLetterLimit(w, r, "list")
	if !ok {
		return
	}
	before, problem := deadLetterCursor(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	events, err := s.store.ListDeadLetterEventsForAccount(r.Context(), acct.ID, limit, before)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("account dead-letter events"))
		return
	}
	if problem := deadLetterCursorGone(r.Context(), before, len(events), func(ctx context.Context) error {
		_, err := s.store.DeadLetterEventByAccountID(ctx, acct.ID, before)
		return err
	}); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	appSlugs, err := s.accountDeadLetterAppSlugs(r, acct)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("account dead-letter apps"))
		return
	}
	access := s.deadLetterAccess(r, acct)
	out := api.AccountDeadLetterEventsResponse{Events: make([]api.DeadLetterEvent, 0, len(events))}
	for _, ev := range events {
		if ok, err := access.visible(r.Context(), ev.AppID); err != nil {
			api.WriteProblem(w, api.ErrInternal("account dead-letter app access"))
			return
		} else if ok {
			out.Events = append(out.Events, accountDeadLetterEventResponse(ev, appSlugs))
		}
	}
	// The cursor follows the page read, so hidden rows never end paging.
	if len(events) == limit && len(events) > 0 {
		out.NextBefore = events[len(events)-1].ID
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getAccountDeadLetterEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	eventID := r.PathValue("id")
	ev, err := s.deadLetterAccess(r, acct).visibleEvent(r.Context(), eventID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, accountDeadLetterNotFound(eventID))
			return
		}
		api.WriteProblem(w, api.ErrInternal("account dead-letter event"))
		return
	}
	appSlugs, err := s.accountDeadLetterAppSlugs(r, acct)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("account dead-letter apps"))
		return
	}
	out := accountDeadLetterEventResponse(ev, appSlugs)
	s.addDeadLetterReplayHistory(r, ev, &out)
	writeJSON(w, http.StatusOK, out)
}

func (s *server) replayAccountDeadLetterEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	eventID := r.PathValue("id")
	_, err := s.deadLetterWriteAccess(r, acct).visibleEvent(r.Context(), eventID)
	var ev state.DeadLetterEvent
	if err == nil {
		ev, err = s.store.ReplayDeadLetterEventForAccount(r.Context(), acct.ID, eventID)
	}
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.ops.ObserveDLQReplay("account", "not_found")
			api.WriteProblem(w, accountDeadLetterNotFound(eventID))
			return
		}
		s.ops.ObserveDLQReplay("account", deadLetterReplayFailure(err))
		api.WriteProblem(w, appevents.EventDeliveryReplayProblem(err, "account dead-letter replay"))
		return
	}
	s.ops.ObserveDLQReplay("account", "success")
	s.audit.Emit(r.Context(), "account.dlq.event_replayed", &acct.ID, map[string]any{
		"event_id": ev.ID, "source": ev.Source, "source_id": ev.SourceID,
		"app_id": ev.AppID, "account_scope": true,
	})
	appSlugs, _ := s.accountDeadLetterAppSlugs(r, acct)
	writeJSON(w, http.StatusAccepted, accountDeadLetterEventResponse(ev, appSlugs))
}

func (s *server) replayAllAccountDeadLetterEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, ok := parseAccountDeadLetterLimit(w, r, "replay")
	if !ok {
		return
	}
	replayed, err := s.replayVisibleAccountDeadLetters(r, acct, limit)
	if err != nil {
		s.ops.ObserveDLQReplay("account", "error")
		api.WriteProblem(w, appevents.EventDeliveryReplayProblem(err, "account dead-letter replay"))
		return
	}
	for i := 0; i < replayed; i++ {
		s.ops.ObserveDLQReplay("account", "success")
	}
	if replayed > 0 {
		s.audit.Emit(r.Context(), "account.dlq.event_replayed", &acct.ID, map[string]any{
			"count": replayed, "operation": "batch", "account_scope": true,
		})
	}
	writeJSON(w, http.StatusAccepted, api.AccountDeadLetterReplayAllResponse{Replayed: replayed})
}

func (s *server) deleteAccountDeadLetterEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	eventID := r.PathValue("id")
	_, err := s.deadLetterWriteAccess(r, acct).visibleEvent(r.Context(), eventID)
	if err == nil {
		err = s.store.DeleteDeadLetterEventForAccount(r.Context(), acct.ID, eventID)
	}
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.ops.ObserveDLQPurge("account", "not_found")
			api.WriteProblem(w, accountDeadLetterNotFound(eventID))
			return
		}
		s.ops.ObserveDLQPurge("account", "error")
		api.WriteProblem(w, api.ErrInternal("account dead-letter purge"))
		return
	}
	s.ops.ObserveDLQPurge("account", "success")
	s.audit.Emit(r.Context(), "account.dlq.purged", &acct.ID, map[string]any{
		"event_id": eventID, "count": 1, "account_scope": true,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) purgeAccountDeadLetterEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, ok := parseAccountDeadLetterLimit(w, r, "purge")
	if !ok {
		return
	}
	purged, err := s.purgeVisibleAccountDeadLetters(r, acct, limit)
	if err != nil {
		s.ops.ObserveDLQPurge("account", "error")
		api.WriteProblem(w, api.ErrInternal("account dead-letter purge"))
		return
	}
	for i := 0; i < purged; i++ {
		s.ops.ObserveDLQPurge("account", "success")
	}
	if purged > 0 {
		s.audit.Emit(r.Context(), "account.dlq.purged", &acct.ID, map[string]any{
			"count": purged, "operation": "batch", "account_scope": true,
		})
	}
	writeJSON(w, http.StatusOK, api.AccountDeadLetterPurgeResponse{Purged: purged})
}

// replayVisibleAccountDeadLetters replays up to limit unreplayed events this
// principal may see, one at a time, paging past the ones replay skips (a
// first page of them returned 0 on every call): keyed work past its pending
// deadline, which the store's replay-all leaves out as well, a row another
// request replayed or purged meanwhile, and a queue message its app or
// account has no room for (ADR-20261101093812). It stops after limit such
// refusals, and when nothing replayed it returns the first refusal.
func (s *server) replayVisibleAccountDeadLetters(r *http.Request, acct state.Account, limit int) (int, error) {
	ctx := r.Context()
	replayed, refused := 0, 0
	var capped error
	err := s.deadLetterWriteAccess(r, acct).eachVisibleEvent(ctx, true, func(ev state.DeadLetterEvent) (bool, error) {
		if s.deadLetterKeyedReplayExpired(ctx, ev) {
			return true, nil
		}
		_, err := s.store.ReplayDeadLetterEventForAccount(ctx, acct.ID, ev.ID)
		switch {
		case err == nil:
			replayed++
			return replayed < limit, nil
		case errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrKeyedReplayExpired),
			errors.Is(err, state.ErrQueueBindingRetired): // revived with its binding (ADR-20261113180000)
			return true, nil
		case state.IsQueueCapError(err):
			if capped == nil {
				capped = err
			}
			refused++
			return refused < limit, nil
		}
		return false, err
	})
	if err != nil {
		return replayed, err
	}
	if replayed == 0 && capped != nil {
		return 0, capped
	}
	return replayed, nil
}

// deadLetterKeyedReplayExpired reports whether ev redrives keyed work past its
// pending deadline, which replay refuses (ADR-20261031101000), without a
// replay transaction per such event.
func (s *server) deadLetterKeyedReplayExpired(ctx context.Context, ev state.DeadLetterEvent) bool {
	if ev.Source != "invocation" {
		return false
	}
	inv, err := s.store.InvocationByID(ctx, ev.SourceID)
	return err == nil && state.KeyedReplayExpired(inv, time.Now())
}

// purgeVisibleAccountDeadLetters purges up to limit events this principal may
// see, one at a time.
func (s *server) purgeVisibleAccountDeadLetters(r *http.Request, acct state.Account, limit int) (int, error) {
	events, err := s.deadLetterWriteAccess(r, acct).visibleEvents(r.Context(), limit)
	if err != nil {
		return 0, err
	}
	purged := 0
	for _, ev := range events {
		if err := s.store.DeleteDeadLetterEventForAccount(r.Context(), acct.ID, ev.ID); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				continue
			}
			return purged, err
		}
		purged++
	}
	return purged, nil
}
