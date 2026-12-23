package consumerteam

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// inviteSendTimeout bounds the invite email inside the invite request.
const inviteSendTimeout = 10 * time.Second

// sendInvite mails the join link to an invited address when the seller
// turned consumer email on (ADR-20261209184217 §5) and reports whether it
// went out. A failed send never fails the invite: the response carries the
// link for the admin to share.
func (s *Service) sendInvite(ctx context.Context, c caller, m state.APIConsumerMember, joinURL string) bool {
	if !s.Host.ConsumerEmailOn(ctx, c.app) {
		return false
	}
	name := c.app.Slug
	if signups, ok := s.Host.Store().(state.APIConsumerSignupStore); ok {
		if set, err := signups.GetAPIConsumerSignupSettings(ctx, c.app.AccountID, c.app.ID); err == nil && set.DisplayName != "" {
			name = set.DisplayName
		}
	}
	sendCtx, cancel := context.WithTimeout(ctx, inviteSendTimeout)
	defer cancel()
	// The member ID keys the message, so a retried send is deduplicated.
	err := s.Host.SendEmail(sendCtx, m.Email, "Join your team on "+name, inviteText(name, c.member.Email, joinURL),
		"consumer-team-invite-"+m.ID)
	if err != nil {
		slog.WarnContext(ctx, "consumer team invite email not sent", "err", err, "app_id", c.app.ID)
		return false
	}
	return true
}

// inviteText is the plain-text invite: who invited, where to join, and how
// long the link works. It carries no unsubscribe link: a person asked for
// this one email, and the address is on no list until it joins.
func inviteText(name, inviter, joinURL string) string {
	var b strings.Builder
	if inviter = strings.TrimSpace(inviter); inviter != "" {
		fmt.Fprintf(&b, "%s invited you to share their team's %s account.\n\n", inviter, name)
	} else {
		fmt.Fprintf(&b, "You are invited to share a team's %s account.\n\n", name)
	}
	fmt.Fprintf(&b, "Join: %s\n\n", joinURL)
	fmt.Fprintf(&b, "The link works for %d days. If you did not expect this email, ignore it: nothing happens until you join.\n",
		int(api.ConsumerTeamInviteTTL/(24*time.Hour)))
	return b.String()
}
