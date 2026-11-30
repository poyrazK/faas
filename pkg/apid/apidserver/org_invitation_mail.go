package apidserver

import (
	"net/http"
	"net/url"

	mailpkg "github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/state"
)

// orgInvitationMailKind names invitation mails for the inviter's mail
// throttle (ADR-20261129120000).
const orgInvitationMailKind = "org_invitation"

// mailOrgInvitation mails the invitee a link to the invitation page, through
// sign-in so an invitee without a session (or an account) arrives there after
// signing in or up. It reports whether the mail was queued: an inviter past
// the hourly cap still gets the invitation and its token, unmailed.
func (s *server) mailOrgInvitation(r *http.Request, inviter state.Account, org state.Org, inv state.OrgInvitation, token string) bool {
	if !s.allowSecurityMail(r.Context(), inviter, orgInvitationMailKind) {
		return false
	}
	link := s.passwordResetLinkBase(r) + "/login?next=" + url.QueryEscape("/dashboard/invitations/"+token)
	subject, body := mailpkg.OrgInvitationBody(orgDisplayName(org), s.orgMemberLabel(r.Context(), inviter.ID),
		string(inv.Role), link, inv.ExpiresAt)
	s.sendNoticeInBackground(r.Context(), orgInvitationMailKind, inviter.ID,
		Message{To: []string{inv.Email}, Subject: subject, TextBody: body})
	return true
}
