// adr: 20261229180000 — send release notes when a release takes over.
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/releasenotes"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) registerReleaseNotesDeliveryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/apps/{slug}/release-notes-delivery", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseNotesDelivery)))
	mux.HandleFunc("PUT /v1/apps/{slug}/release-notes-delivery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.putReleaseNotesDelivery))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/release-notes-delivery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.deleteReleaseNotesDelivery))))
}

func (s *server) loadReleaseNotesDelivery(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ReleaseNotesDeliveryStore, state.App, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return nil, app, false
	}
	store, ok := optional.As[state.ReleaseNotesDeliveryStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release notes delivery is unavailable"))
	}
	return store, app, ok
}

func (s *server) releaseNotesDeliveryFailure(w http.ResponseWriter, operation string, err error) {
	logCustomerFailure(s.log, operation, err)
	api.WriteProblem(w, api.ErrInternal("Gregale could not read or save where the release notes are sent.").WithHint("Retry in a moment."))
}

// getReleaseNotesDelivery serves GET /v1/apps/{slug}/release-notes-delivery.
func (s *server) getReleaseNotesDelivery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.loadReleaseNotesDelivery(w, r, acct)
	if !ok {
		return
	}
	config, err := store.ReleaseNotesDelivery(r.Context(), app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		s.releaseNotesDeliveryFailure(w, "read release notes delivery", err)
		return
	}
	s.writeReleaseNotesDelivery(w, r, acct, store, app, config)
}

func (s *server) writeReleaseNotesDelivery(w http.ResponseWriter, r *http.Request, acct state.Account, store state.ReleaseNotesDeliveryStore, app state.App, config state.ReleaseNotesDelivery) {
	hooks, err := store.CountReleaseNotesWebhooks(r.Context(), app.ID)
	if err != nil {
		s.releaseNotesDeliveryFailure(w, "count release notes webhooks", err)
		return
	}
	out := api.ReleaseNotesDelivery{App: app.Slug, Webhooks: hooks, NotifyChannels: s.releaseApprovalChannelNames(r.Context(), acct.ID, config.ChannelIDs)}
	if config.AppID != "" {
		out.Enabled, out.EnabledAt, out.UpdatedBy = true, &config.EnabledAt, config.UpdatedBy
	}
	last, err := store.LatestReleaseNotesSend(r.Context(), app.ID)
	switch {
	case err == nil:
		out.Last = &api.ReleaseNotesDeliveryLast{DeploymentID: last.DeploymentID, Revision: last.Revision, State: last.State,
			SentAt: last.FinishedAt, ChannelState: last.ChannelState, ChannelError: last.ChannelError}
		if last.State == state.ReleaseNotesSendPending {
			out.Last.State = api.ReleaseNotesDeliveryWaiting
		}
	case !errors.Is(err, state.ErrNotFound):
		s.releaseNotesDeliveryFailure(w, "read last release notes send", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// putReleaseNotesDelivery serves PUT /v1/apps/{slug}/release-notes-delivery.
func (s *server) putReleaseNotesDelivery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.loadReleaseNotesDelivery(w, r, acct)
	if !ok {
		return
	}
	var req api.SetReleaseNotesDeliveryRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if app.PreviewOfSlug != "" {
		api.WriteProblem(w, api.ErrValidation("release notes are sent for production releases; set this on the app the preview belongs to"))
		return
	}
	channelIDs, problem := s.releaseApprovalChannelIDs(r.Context(), acct.ID, req.NotifyChannels)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	hooks, err := store.CountReleaseNotesWebhooks(r.Context(), app.ID)
	if err != nil {
		s.releaseNotesDeliveryFailure(w, "count release notes webhooks", err)
		return
	}
	if len(channelIDs) == 0 && hooks == 0 {
		api.WriteProblem(w, api.ErrValidation("nobody would get the notes: name a Slack or email channel in notify_channels, or first add a webhook for "+api.ReleaseNotesReadyWebhookEvent).
			WithHint("Create a channel with `gregale alert channel create`, or a webhook with `gregale webhook add --event "+api.ReleaseNotesReadyWebhookEvent+"`."))
		return
	}
	saved, err := store.SetReleaseNotesDelivery(r.Context(), state.ReleaseNotesDelivery{AppID: app.ID, AccountID: app.AccountID,
		ChannelIDs: channelIDs, UpdatedBy: releaseApprovalActorLabel(r, acct)}, time.Now())
	if err != nil {
		s.releaseNotesDeliveryFailure(w, "save release notes delivery", err)
		return
	}
	s.audit.Emit(r.Context(), "release_notes.delivery_set", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "notify_channels": req.NotifyChannels, "actor": saved.UpdatedBy}))
	s.writeReleaseNotesDelivery(w, r, acct, store, app, saved)
}

// deleteReleaseNotesDelivery serves DELETE /v1/apps/{slug}/release-notes-delivery.
func (s *server) deleteReleaseNotesDelivery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.loadReleaseNotesDelivery(w, r, acct)
	if !ok {
		return
	}
	err := store.DeleteReleaseNotesDelivery(r.Context(), app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		s.releaseNotesDeliveryFailure(w, "turn off release notes delivery", err)
		return
	}
	if err == nil {
		s.audit.Emit(r.Context(), "release_notes.delivery_removed", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
			"app": app.Slug, "actor": releaseApprovalActorLabel(r, acct)}))
	}
	w.WriteHeader(http.StatusNoContent)
}

// runReleaseNotesDeliveryWorker announces releases that took over production.
// Concurrent apid processes are safe: a claim is a lease.
func (s *server) runReleaseNotesDeliveryWorker(ctx context.Context) {
	store, ok := optional.As[state.ReleaseNotesDeliveryStore](s.store)
	if !ok {
		return
	}
	ticker := time.NewTicker(api.ReleaseNotesSendIntervalSecs * time.Second)
	defer ticker.Stop()
	for {
		// Shorter than the lease, so no send is still running when it ends.
		bounded, cancel := context.WithTimeout(ctx, api.ReleaseNotesSendLeaseSecs*time.Second/2)
		s.sendDueReleaseNotes(bounded, store, time.Now().UTC())
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) sendDueReleaseNotes(ctx context.Context, store state.ReleaseNotesDeliveryStore, now time.Time) {
	if _, err := store.RecordReleaseNotesSends(ctx, now, now.Add(-api.ReleaseNotesSendLookbackHours*time.Hour), 10*api.ReleaseNotesSendBatch); err != nil {
		logCustomerFailure(s.log, "find releases to announce", err)
	}
	sends, err := store.ClaimReleaseNotesSends(ctx, now, now.Add(api.ReleaseNotesSendLeaseSecs*time.Second), api.ReleaseNotesSendBatch)
	if err != nil {
		logCustomerFailure(s.log, "claim release notes to send", err)
		return
	}
	for _, send := range sends {
		if ctx.Err() != nil {
			return // The lease ends and another pass sends them.
		}
		if err := s.sendReleaseNotes(ctx, store, send, now); err != nil {
			s.releaseNotesSendFailed(ctx, store, send, now, err)
		}
	}
}

// releaseNotesSendFailed tries a send again later, or gives it up when its
// release is gone or it failed too often.
func (s *server) releaseNotesSendFailed(ctx context.Context, store state.ReleaseNotesDeliveryStore, send state.ReleaseNotesSend, now time.Time, err error) {
	// Recorded also when the pass ran out of time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	at, retry := releasenotes.RetryFailedAt(send.Attempts, now)
	gone := errors.Is(err, state.ErrNotFound)
	if !gone {
		logCustomerFailure(s.log, "send release notes of "+send.DeploymentID, err)
	}
	if gone || !retry {
		err = store.SkipReleaseNotesSend(ctx, send, now)
	} else {
		err = store.RetryReleaseNotesSend(ctx, send, at)
	}
	// ErrNotFound: another worker took the send over, or finished it.
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		logCustomerFailure(s.log, "record failed release notes of "+send.DeploymentID, err)
	}
}

// sendReleaseNotes writes one release's notes and queues them. The caller
// records an error.
func (s *server) sendReleaseNotes(ctx context.Context, store state.ReleaseNotesDeliveryStore, send state.ReleaseNotesSend, now time.Time) error {
	app, err := s.store.AppByID(ctx, send.AppID)
	if err != nil {
		return err
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return err
	}
	if app.Status == state.AppDeleted || !s.capabilityEnabledFor("release-notes", acct, app) {
		return store.SkipReleaseNotesSend(ctx, send, now)
	}
	d, err := s.store.DeploymentByID(ctx, send.DeploymentID)
	if err != nil {
		return err
	}
	from, baseline, problem := s.releaseDiffBase(ctx, app, d, "", "")
	if problem != nil {
		return problem
	}
	pair := releaseNotesPair{App: app, From: from, To: d, Baseline: baseline}
	notes := s.releaseNotes(ctx, acct, pair)
	if at, retry := releasenotes.RetryAt(notes, send.Attempts, now); retry {
		return store.RetryReleaseNotesSend(ctx, send, at)
	}
	notes = releasenotes.Final(s.withReleaseNotesSummary(ctx, pair, notes))
	notice, err := json.Marshal(releasenotes.Notice(notes, app, d, s.releasePageURL(app.Slug, d.ID)))
	if err != nil {
		return err
	}
	webhook, err := json.Marshal(releasenotes.WebhookPayload(notes, app, d))
	if err != nil {
		return err
	}
	return store.FinishReleaseNotesSend(ctx, send, notice, webhook, now)
}

// releasePageURL is the release's page on the console host.
func (s *server) releasePageURL(slug, deploymentID string) string {
	base := strings.TrimRight(s.cliAuthURLBase, "/")
	if base == "" {
		return ""
	}
	return base + "/dashboard/apps/" + url.PathEscape(slug) + "/releases/" + url.PathEscape(deploymentID)
}
