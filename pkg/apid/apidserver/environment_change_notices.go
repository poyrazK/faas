// adr: 20261205155648 — the environment's channels hear when a change is
// held, approved, rejected or expires, through the release-approval event
// path meterd delivers; the requester is mailed the outcome (slice 1b).
package apidserver

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envapproval"
	"github.com/onebox-faas/faas/pkg/state"
)

// environmentChangeExpiryBatch bounds how many expired changes one sweep
// announces.
const environmentChangeExpiryBatch = 50

// announceEnvironmentChange tells the environment's channels about a held
// change's event and mails its requester a decision or expiry. Both are
// best effort: the change itself is already recorded.
func (s *server) announceEnvironmentChange(ctx context.Context, c state.EnvironmentChange, view api.EnvironmentChange, event, actor, comment string) {
	s.notifyEnvironmentChannels(ctx, c, view, event, actor, comment)
	s.mailEnvironmentChangeRequester(ctx, c, view, event, actor, comment)
}

func (s *server) notifyEnvironmentChannels(ctx context.Context, c state.EnvironmentChange, view api.EnvironmentChange, event, actor, comment string) {
	changes, ok := s.environmentChanges()
	events, eventsOK := s.store.(state.ReleaseApprovalEventStore)
	if !ok || !eventsOK || c.Release() == "" || c.AppID == "" {
		return
	}
	policy, err := changes.EnvironmentChangePolicy(ctx, c.EnvironmentID)
	if err != nil || len(policy.NotifyChannelIDs) == 0 {
		if err != nil && s.log != nil {
			s.log.Warn("apid: read held change policy for notice", "change", c.ID, "err", err)
		}
		return
	}
	payload, err := json.Marshal(envapproval.Notice(view, event, actor, comment))
	if err != nil {
		return
	}
	if _, err := events.EnqueueReleaseApprovalEvent(ctx, state.ReleaseApprovalEvent{
		AccountID: c.AccountID, AppID: c.AppID, DeploymentID: c.Release(), Event: event,
		ChannelIDs: policy.NotifyChannelIDs, Payload: payload,
	}, time.Now()); err != nil && s.log != nil {
		s.log.Warn("apid: record held change notice", "change", c.ID, "event", event, "err", err)
	}
}

func (s *server) mailEnvironmentChangeRequester(ctx context.Context, c state.EnvironmentChange, view api.EnvironmentChange, event, actor, comment string) {
	subject, body, ok := envapproval.OutcomeMail(view, event, actor, comment)
	if !ok || c.RequestedByAccountID == "" || s.mailer == nil {
		return
	}
	requester, err := s.store.AccountByID(ctx, c.RequestedByAccountID)
	if err != nil || requester.Email == "" {
		return
	}
	if err := s.mailer.Send(ctx, Message{To: []string{requester.Email}, Subject: subject, TextBody: body}); err != nil && s.log != nil {
		s.log.Warn("apid: mail held change outcome", "change", c.ID, "event", event, "err", err)
	}
}

// recordEnvironmentDecision audits and announces a decided change and
// returns its view.
func (s *server) recordEnvironmentDecision(ctx context.Context, acct state.Account, decided state.EnvironmentChange, appSlug string, approve bool) api.EnvironmentChange {
	audit, event := "environment.change_rejected", state.ReleaseApprovalEventEnvironmentChangeRejected
	if approve {
		audit, event = "environment.change_approved", state.ReleaseApprovalEventEnvironmentChangeApproved
	}
	if s.audit != nil {
		s.audit.Emit(ctx, audit, &acct.ID, map[string]any{
			"change": decided.ID, "deployment": decided.Release(), "kind": string(decided.Kind), "environment_id": decided.EnvironmentID,
			"requested_by": decided.RequestedByPrincipal, "actor": decided.DecidedByPrincipal,
		})
	}
	view := s.environmentChangeView(ctx, decided, appSlug)
	s.announceEnvironmentChange(ctx, decided, view, event, decided.DecidedByPrincipal, decided.DecisionComment)
	return view
}

// announceHeldChange tells the environment's channels a change is held.
func (s *server) announceHeldChange(ctx context.Context, app state.App, held state.DeploymentHoldResult) {
	if held.Created.ID == "" {
		return
	}
	view := s.environmentChangeView(ctx, held.Created, app.Slug)
	s.announceEnvironmentChange(ctx, held.Created, view, state.ReleaseApprovalEventEnvironmentChangeRequested, held.Created.RequestedByPrincipal, "")
}

// sweepExpiredEnvironmentChanges announces changes that expired undecided,
// each once. It reports how many it announced.
func (s *server) sweepExpiredEnvironmentChanges(ctx context.Context, now time.Time) int {
	changes, ok := s.environmentChanges()
	if !ok {
		return 0
	}
	expired, err := changes.ClaimExpiredEnvironmentChanges(ctx, now, environmentChangeExpiryBatch)
	if err != nil {
		if s.log != nil {
			s.log.Warn("apid: claim expired held changes", "err", err)
		}
		return 0
	}
	for _, c := range expired {
		appSlug := ""
		if app, err := s.store.AppByID(ctx, c.AppID); err == nil {
			appSlug = app.Slug
		}
		view := s.environmentChangeView(ctx, c, appSlug)
		s.announceEnvironmentChange(ctx, c, view, state.ReleaseApprovalEventEnvironmentChangeExpired, "", "")
		if s.audit != nil {
			s.audit.Emit(ctx, "environment.change_expired", &c.AccountID, map[string]any{
				"change": c.ID, "deployment": c.Release(), "kind": string(c.Kind), "environment_id": c.EnvironmentID,
				"requested_by": c.RequestedByPrincipal,
			})
		}
	}
	return len(expired)
}

// runEnvironmentChangeExpiryWorker announces expired held changes every
// api.ProtectedChangeExpiryCheckInterval. Several apid replicas may run it:
// a claim announces each change once.
func (s *server) runEnvironmentChangeExpiryWorker(ctx context.Context) {
	if _, ok := s.environmentChanges(); !ok {
		return
	}
	ticker := time.NewTicker(api.ProtectedChangeExpiryCheckInterval)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		s.sweepExpiredEnvironmentChanges(bounded, time.Now().UTC())
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
