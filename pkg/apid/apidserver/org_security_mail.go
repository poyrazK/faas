package apidserver

import (
	"context"
	"strings"
	"time"

	mailpkg "github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/state"
)

// mailOrgSecurityEvent mails the organization's owners and the members in
// also that change happened (ADR 20261111130000). Ownership transfers,
// removals, role changes and admin invitations were recorded only in the
// activity feed, so a compromised admin or owner session could reshape an
// organization unnoticed. kind names the event for the per-account mail
// throttle, so one event does not swallow another's notice. Sends run off
// the request path; failures log.
func (s *server) mailOrgSecurityEvent(ctx context.Context, kind, orgID, change string, also ...string) {
	ctx = state.WithoutOrgAccessFence(ctx)
	org, err := s.store.OrgByID(ctx, orgID)
	if err != nil {
		s.log.Warn("org_security_mail.org", "org", orgID, "err", err)
		return
	}
	s.sendOrgSecurityEvent(ctx, kind, org, change, s.orgSecurityRecipients(ctx, orgID, also...))
}

// mailOrgSecurityEventTo mails change to exactly these accounts, those with
// a mail address, for a caller that already chose who hears about it.
func (s *server) mailOrgSecurityEventTo(ctx context.Context, kind, orgID, change string, accountIDs []string) {
	ctx = state.WithoutOrgAccessFence(ctx)
	org, err := s.store.OrgByID(ctx, orgID)
	if err != nil {
		s.log.Warn("org_security_mail.org", "org", orgID, "err", err)
		return
	}
	var to []state.Account
	for _, id := range accountIDs {
		if acct, err := s.store.AccountByID(ctx, id); err == nil && acct.Email != "" {
			to = append(to, acct)
		}
	}
	s.sendOrgSecurityEvent(ctx, kind, org, change, to)
}

func (s *server) sendOrgSecurityEvent(ctx context.Context, kind string, org state.Org, change string, to []state.Account) {
	now := time.Now()
	for _, acct := range to {
		subject, body := mailpkg.OrgSecurityEventBody(acct.Email, orgDisplayName(org), change, now)
		s.sendSecurityNotice(ctx, acct, kind, subject, body)
	}
}

// orgOwnerIDs lists the organization's current owners.
func (s *server) orgOwnerIDs(ctx context.Context, orgID string) []string {
	members, err := s.store.ListOrgMembers(state.WithoutOrgAccessFence(ctx), orgID)
	if err != nil {
		s.log.Warn("org_security_mail.members", "org", orgID, "err", err)
		return nil
	}
	var out []string
	for _, m := range members {
		if m.Role == state.OrgRoleOwner && m.RemovedAt == nil {
			out = append(out, m.AccountID)
		}
	}
	return out
}

// orgSecurityRecipients is the organization's owners plus also, each once,
// with a mail address.
func (s *server) orgSecurityRecipients(ctx context.Context, orgID string, also ...string) []state.Account {
	recipients := map[string]bool{}
	for _, id := range also {
		if id != "" {
			recipients[id] = true
		}
	}
	members, err := s.store.ListOrgMembers(ctx, orgID)
	if err != nil {
		s.log.Warn("org_security_mail.members", "org", orgID, "err", err)
	}
	for _, m := range members {
		if m.Role == state.OrgRoleOwner && m.RemovedAt == nil {
			recipients[m.AccountID] = true
		}
	}
	var out []state.Account
	for id := range recipients {
		acct, err := s.store.AccountByID(ctx, id)
		if err != nil || acct.Email == "" {
			continue
		}
		out = append(out, acct)
	}
	return out
}

// mailOrgBillingEmailChanged tells the previous billing address and the
// owners that invoices and billing sign-in links now go to newEmail: the
// change was audit-only, so a member who can change billing could redirect
// the portal sign-in silently (ADR 20261111130000).
func (s *server) mailOrgBillingEmailChanged(ctx context.Context, orgID, oldEmail, newEmail string) {
	ctx = state.WithoutOrgAccessFence(ctx)
	org, err := s.store.OrgByID(ctx, orgID)
	if err != nil {
		s.log.Warn("org_billing_mail.org", "org", orgID, "err", err)
		return
	}
	now := time.Now()
	sent := map[string]bool{strings.ToLower(newEmail): true}
	if oldEmail != "" && !sent[strings.ToLower(oldEmail)] {
		sent[strings.ToLower(oldEmail)] = true
		subject, body := mailpkg.OrgBillingEmailChangedBody(oldEmail, orgDisplayName(org), newEmail, now)
		s.sendNoticeInBackground(ctx, "org_billing_email_changed", orgID, Message{To: []string{oldEmail}, Subject: subject, TextBody: body})
	}
	members, err := s.store.ListOrgMembers(ctx, orgID)
	if err != nil {
		s.log.Warn("org_billing_mail.members", "org", orgID, "err", err)
		return
	}
	for _, m := range members {
		if m.Role != state.OrgRoleOwner || m.RemovedAt != nil {
			continue
		}
		owner, err := s.store.AccountByID(ctx, m.AccountID)
		if err != nil || owner.Email == "" || sent[strings.ToLower(owner.Email)] {
			continue
		}
		sent[strings.ToLower(owner.Email)] = true
		subject, body := mailpkg.OrgBillingEmailChangedBody(owner.Email, orgDisplayName(org), newEmail, now)
		s.sendSecurityNotice(ctx, owner, "org_billing_email_changed", subject, body)
	}
}

// orgMemberLabel is a member's masked email for a change description, or
// "a member" when the account cannot be read.
func (s *server) orgMemberLabel(ctx context.Context, accountID string) string {
	acct, err := s.store.AccountByID(state.WithoutOrgAccessFence(ctx), accountID)
	if err != nil || acct.Email == "" {
		return "a member"
	}
	return mailpkg.MaskEmail(acct.Email)
}

func orgDisplayName(org state.Org) string {
	if name := strings.TrimSpace(org.Name); name != "" {
		return name
	}
	return org.Slug
}
