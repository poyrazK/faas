package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/consumerteam"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// consumerTeamHost adapts *server to consumerteam.Host (ADR-982,
// ADR-20261209184216).
type consumerTeamHost struct{ s *server }

var _ consumerteam.Host = consumerTeamHost{}

func (h consumerTeamHost) Store() state.Store { return h.s.store }

func (h consumerTeamHost) Released(ctx context.Context, accountID string) bool {
	acct, err := h.s.store.AccountByID(ctx, accountID)
	if err != nil {
		return false
	}
	return h.s.teamsReleased(acct)
}

func (h consumerTeamHost) PublicOrigin() string { return "https://" + h.s.platformHost() }

func (h consumerTeamHost) ClientIP(r *http.Request) string { return middleware.ClientIP(r) }

func (h consumerTeamHost) IssueConsumerKey(ctx context.Context, consumer state.APIConsumer, name string,
	scopes []string) (state.ConsumerKey, string, *api.Problem) {
	acct, err := h.s.store.AccountByID(ctx, consumer.AccountID)
	if err != nil {
		return state.ConsumerKey{}, "", api.ErrInternal("could not read the API's account")
	}
	return h.s.issueConsumerKey(ctx, acct, consumer, name, scopes, nil)
}

func (h consumerTeamHost) Audit(ctx context.Context, event, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, event, &accountID, fields)
}

func (h consumerTeamHost) ConsumerEmailOn(ctx context.Context, app state.App) bool {
	emails, ok := h.s.store.(state.APIConsumerEmailStore)
	if !ok {
		return false
	}
	if on, err := emails.APIConsumerEmailEnabled(ctx, app.AccountID, app.ID); err != nil || !on {
		return false
	}
	released, err := consumerSignupHost(h).ServerStatusReleased(ctx, app.AccountID)
	return err == nil && released
}

func (h consumerTeamHost) SendEmail(ctx context.Context, to, subject, text, messageID string) error {
	if h.s.mailer == nil {
		return errors.New("no mailer configured")
	}
	return h.s.mailer.Send(ctx, Message{To: []string{to}, Subject: subject, TextBody: text, MessageID: messageID})
}

func (h consumerTeamHost) RelayWebhook(ctx context.Context, event state.AppWebhookEvent, sourceID string) {
	if outbox, ok := h.s.store.(state.AppWebhookEventOutboxStore); ok {
		_, _ = outbox.RelayAppWebhookEventOutboxSource(ctx, event, sourceID)
	}
}

// teamsReleased reports whether the api_consumer_teams flag is on for acct.
func (s *server) teamsReleased(acct state.Account) bool {
	return s.platformFlagFor(platformflags.APIConsumerTeams, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
}

// planSeatsProblem validates a requested plan seat count
// (ADR-20261209184216 §2): 1 to api.ConsumerTeamMembersMax, and above 1
// only with the api_consumer_teams flag. nil when n is nil or fits.
func (s *server) planSeatsProblem(acct state.Account, n *int) *api.Problem {
	switch {
	case n == nil:
		return nil
	case *n < 1 || *n > api.ConsumerTeamMembersMax:
		return planProblem(fmt.Sprintf("max_members must be 1 to %d", api.ConsumerTeamMembersMax))
	case *n > 1 && !s.teamsReleased(acct):
		return api.NewProblem(http.StatusForbidden, api.CodeConsumerTeamsNotReleased, "Teams not available",
			"plans with more than one seat are not released to this account")
	}
	return nil
}

// setPlanSeats stores a validated seat count. On false it has written the
// problem.
func (s *server) setPlanSeats(w http.ResponseWriter, r *http.Request, acct state.Account, planID string, n int) bool {
	teams, ok := s.store.(state.APIConsumerTeamStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("consumer teams are unavailable"))
		return false
	}
	if err := teams.SetAPIConsumerPlanMaxMembers(r.Context(), acct.ID, planID, n); err != nil {
		api.WriteProblem(w, api.ErrInternal("could not set the plan's seats"))
		return false
	}
	return true
}

// withPlanSeats adds the plan's seats to its response when above 1.
func (s *server) withPlanSeats(ctx context.Context, accountID string, out api.APIConsumerPlanResponse) api.APIConsumerPlanResponse {
	teams, ok := s.store.(state.APIConsumerTeamStore)
	if !ok {
		return out
	}
	if n, err := teams.APIConsumerPlanMaxMembers(ctx, accountID, out.ID); err == nil && n > 1 {
		out.MaxMembers = n
	}
	return out
}
