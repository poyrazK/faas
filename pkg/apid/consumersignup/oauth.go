package consumersignup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// OAuth consumers (ADR-20261124094745): a person who signs in through an
// app's MCP oauth-proxy issuer becomes one of the app's API consumers on its
// free plan. A gateway verifies the token and asks apid, the only writer of
// consumers, through the Auth service's EnrollOAuthConsumer.

// EnrollOAuthConsumer returns the consumer an OAuth caller (in's account,
// app, issuer, subject and email) is, creating it on the app's free plan the
// first time, and reports created. It sets in's times itself.
// state.ErrNotFound when the app is not the account's or the free plan is
// gone, state.ErrAPIConsumerSignupLimit, and state.ErrAPIConsumerOAuthOff
// when API monetization is not released to the account, the app's sign-up
// or OAuth consumers are off, or the store cannot hold identities.
func (s *Service) EnrollOAuthConsumer(ctx context.Context, in state.APIConsumerEnrollment) (state.APIConsumer, bool, error) {
	e, err := s.EnrollOAuthMember(ctx, in)
	return e.Consumer, e.Created, err
}

// OAuthEnrollment is an OAuth caller's consumer and the team member its
// usage is attributed to ("" when the consumer has no team,
// ADR-20261209184216 §3).
type OAuthEnrollment struct {
	Consumer state.APIConsumer
	MemberID string
	Created  bool
}

// EnrollOAuthMember is EnrollOAuthConsumer with the caller's team member.
func (s *Service) EnrollOAuthMember(ctx context.Context, in state.APIConsumerEnrollment) (OAuthEnrollment, error) {
	consumer, identity, created, err := s.enrollOAuth(ctx, in)
	if err != nil {
		return OAuthEnrollment{}, err
	}
	e := OAuthEnrollment{Consumer: consumer, Created: created}
	if team, ok := s.Host.Store().(state.APIConsumerTeamStore); ok {
		// Attribution only: a failed read leaves the usage the owner's
		// (rolled up as no member), never refuses the caller.
		e.MemberID, _ = team.APIConsumerIdentityMemberID(ctx, in.AccountID, consumer.ID, identity.ID)
	}
	return e, nil
}

func (s *Service) enrollOAuth(ctx context.Context, in state.APIConsumerEnrollment) (state.APIConsumer, state.APIConsumerIdentity, bool, error) {
	if !s.Host.Released(in.AccountID) {
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false, state.ErrAPIConsumerOAuthOff
	}
	store, ok := s.Host.Store().(state.APIConsumerIdentityStore)
	if !ok {
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false, state.ErrAPIConsumerOAuthOff
	}
	app, err := s.Host.Store().AppByID(ctx, in.AppID)
	if err != nil {
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false, fmt.Errorf("enroll oauth consumer: app: %w", err)
	}
	if app.AccountID != in.AccountID {
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false, fmt.Errorf("enroll oauth consumer: %w", state.ErrNotFound)
	}
	now := s.now()
	if consumer, identity, joined := s.joinTeamByEmail(ctx, app, in, now); joined {
		return consumer, identity, false, nil
	}
	in.EffectiveFrom, in.DayStart = now.Truncate(time.Minute), now.Truncate(24*time.Hour)
	identity, consumer, created, err := store.EnrollAPIConsumerIdentity(ctx, in)
	if err != nil {
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false, fmt.Errorf("enroll oauth consumer: %w", err)
	}
	if created {
		s.Host.Audit(ctx, "api_consumer.created", app.AccountID, map[string]any{"app_id": app.ID, "consumer_id": consumer.ID,
			"external_ref": consumer.ExternalRef, "identity_id": identity.ID})
		s.Host.Audit(ctx, "api_consumer.oauth_enrolled", app.AccountID, map[string]any{"app_id": app.ID, "consumer_id": consumer.ID,
			"identity_id": identity.ID, "issuer": identity.Issuer})
	}
	return consumer, identity, created, nil
}

// joinTeamByEmail moves an OAuth caller into the team that invited their
// address (ADR-20261209184216 §4): only with api_consumer_teams released,
// only when the issuer vouched for the email, and only into a pending,
// unexpired invite on this app. A caller whose own consumer is on a paid
// plan stays there until they cancel it, so no one pays twice. A free
// consumer of theirs closes as linked. It reports false whenever the
// caller should be enrolled as usual; a failed lookup never fails sign-in.
func (s *Service) joinTeamByEmail(ctx context.Context, app state.App, in state.APIConsumerEnrollment,
	now time.Time) (state.APIConsumer, state.APIConsumerIdentity, bool) {
	if !in.EmailVerified || strings.TrimSpace(in.Email) == "" || !s.Host.TeamsReleased(ctx, in.AccountID) {
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false
	}
	teams, ok := s.Host.Store().(state.APIConsumerTeamStore)
	links, linksOK := s.Host.Store().(state.APIConsumerIdentityLinkStore)
	if !ok || !linksOK {
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false
	}
	invite, err := teams.APIConsumerInviteByEmail(ctx, in.AccountID, in.AppID, in.Email, now)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			slog.WarnContext(ctx, "consumer team invite lookup failed; enrolling the caller as usual", "err", err, "app_id", app.ID)
		}
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false
	}
	if paid := s.callerPaidConsumer(ctx, app, links, in, invite.ConsumerID, now); paid != "" {
		s.Host.Audit(ctx, "api_consumer.member_join_refused", app.AccountID, map[string]any{"app_id": app.ID,
			"consumer_id": invite.ConsumerID, "member_id": invite.ID, "reason": "has_subscription", "own_consumer_id": paid})
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false
	}
	identity, closed, err := links.LinkAPIConsumerIdentity(ctx, state.APIConsumerIdentityLink{AccountID: in.AccountID, AppID: in.AppID,
		Issuer: in.Issuer, Subject: in.Subject, Email: in.Email, EmailVerified: true, ConsumerID: invite.ConsumerID, InviteMemberID: invite.ID})
	if err != nil {
		// ErrNotFound: the invite went or the team closed meanwhile.
		// ErrConflict: the identity is linked to a key's consumer.
		if !errors.Is(err, state.ErrNotFound) && !errors.Is(err, state.ErrConflict) {
			slog.WarnContext(ctx, "consumer team join failed; enrolling the caller as usual", "err", err, "app_id", app.ID)
		}
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false
	}
	consumer, err := s.Host.Store().GetAPIConsumerByID(ctx, in.AccountID, invite.ConsumerID)
	if err != nil {
		slog.WarnContext(ctx, "consumer team join: read the team", "err", err, "app_id", app.ID)
		return state.APIConsumer{}, state.APIConsumerIdentity{}, false
	}
	fields := map[string]any{"app_id": app.ID, "consumer_id": consumer.ID, "member_id": invite.ID, "identity_id": identity.ID, "via": "oauth"}
	if closed != "" {
		fields["closed_consumer_id"] = closed
	}
	s.Host.Audit(ctx, "api_consumer.member_joined", app.AccountID, fields)
	if outbox, ok := s.Host.Store().(state.AppWebhookEventOutboxStore); ok {
		_, _ = outbox.RelayAppWebhookEventOutboxSource(ctx, state.AppWebhookEventConsumerMemberJoined, invite.ID)
	}
	return consumer, identity, true
}

// callerPaidConsumer returns the ID of the caller's own active consumer
// when its current plan charges anything; "" otherwise.
func (s *Service) callerPaidConsumer(ctx context.Context, app state.App, links state.APIConsumerIdentityLinkStore,
	in state.APIConsumerEnrollment, teamConsumerID string, now time.Time) string {
	ids, err := links.ListAPIConsumerIdentities(ctx, in.AccountID, in.AppID)
	if err != nil {
		return ""
	}
	for _, id := range ids {
		if id.Issuer != in.Issuer || id.Subject != in.Subject || id.ConsumerID == teamConsumerID {
			continue
		}
		own, err := s.Host.Store().GetAPIConsumerByID(ctx, in.AccountID, id.ConsumerID)
		if err != nil || !own.Active() {
			return ""
		}
		plans, ok := s.Host.Store().(state.APIConsumerPlanStore)
		if !ok {
			return ""
		}
		policy, err := plans.GetAPIConsumerPlanPolicy(ctx, in.AccountID, in.AppID, own.ID, now)
		if err != nil {
			// Unknown is treated as paid: a wrong "free" could bill twice.
			return own.ID
		}
		if policy.PlanID == "" || policy.PlanID == s.freePlanID(ctx, app) || PlanChargesNothingIn(ctx, s.Host.Store(), app, policy.PlanID, now) {
			return ""
		}
		return own.ID
	}
	return ""
}

// freePlanID is the app's sign-up free plan; "" when it has none or the
// settings cannot be read.
func (s *Service) freePlanID(ctx context.Context, app state.App) string {
	signups, ok := s.Host.Store().(state.APIConsumerSignupStore)
	if !ok {
		return ""
	}
	set, err := signups.GetAPIConsumerSignupSettings(ctx, app.AccountID, app.ID)
	if err != nil {
		return ""
	}
	return set.FreePlanID
}
