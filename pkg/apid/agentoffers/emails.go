package agentoffers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Emails when a customer's runs finish (ADR-20261222164500 amendment 8).
//
// An address nobody confirmed gets one message, the confirmation, and every
// later one has a link that stops them. Both links carry their secret in the
// fragment and need a press of a button, so a mail scanner that opens links
// neither confirms nor stops anything.

// Mail is one plain-text email.
type Mail struct {
	To, Subject, Text string
	// ID is the same for every attempt at one email.
	ID string
	// StopURL, when set, is offered to mail programs as the way to stop.
	StopURL string
}

// EmailStore holds the addresses and the runs to write about.
type EmailStore interface {
	CustomerEmail(ctx context.Context, accountID, tenantID string) (agentstore.CustomerEmail, error)
	PutCustomerEmail(ctx context.Context, accountID, tenantID string, in agentstore.NewCustomerEmail) (bool, error)
	RemoveCustomerEmail(ctx context.Context, accountID, tenantID string) error
	ConfirmCustomerEmail(ctx context.Context, secret string) (agentstore.EmailOwner, error)
	StopCustomerEmail(ctx context.Context, token string) (agentstore.EmailOwner, error)
	ClaimRunNotices(ctx context.Context, limit int) ([]agentstore.RunNotice, error)
	TakeCustomerEmail(ctx context.Context, tenantID string, maxPerDay int) (bool, error)
	SettleRunNotice(ctx context.Context, runID string) error
}

const (
	noticeBatch   = 20
	emailMaxBytes = 254
)

// GetSelfEmail handles GET /v1/customer-agents/self/agent-email.
func (s *Service) GetSelfEmail(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if c, ok := s.customer(w, r, acct); ok {
		c.writeEmail(r.Context())
	}
}

func (c customer) writeEmail(ctx context.Context) {
	email, err := c.store.CustomerEmail(ctx, c.acct.ID, c.tenantID)
	if err != nil {
		c.fail(ctx, "customer_email.get", err)
		return
	}
	c.write(http.StatusOK, api.CustomerAgentEmail{Email: email.Email, Runs: email.Runs, Confirmed: email.Confirmed})
}

// PutSelfEmail handles PUT /v1/customer-agents/self/agent-email.
func (s *Service) PutSelfEmail(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	var body api.PutCustomerAgentEmailRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	in, prob := newEmail(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	confirm, err := c.store.PutCustomerEmail(r.Context(), acct.ID, c.tenantID, in)
	if errors.Is(err, agentstore.ErrCustomerShareFull) {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAgentEmailFailed, "Email not sent", "no more confirmations can be sent today; try again tomorrow"))
		return
	}
	if err != nil {
		c.fail(r.Context(), "customer_email.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_email.saved", acct.ID, map[string]any{"tenant_id": c.tenantID, "runs": in.Runs, "confirm": confirm, "by": "tenant"})
	if confirm {
		if err := s.sendConfirmation(r.Context(), acct.ID, in); err != nil {
			s.Host.Log().Warn("agent emails: send confirmation", "account_id", acct.ID, "tenant_id", c.tenantID, "err", err)
			api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeAgentEmailFailed, "Email not sent", "the confirmation could not be sent to this address; check it and save it again"))
			return
		}
	}
	c.writeEmail(r.Context())
}

func newEmail(body api.PutCustomerAgentEmailRequest) (agentstore.NewCustomerEmail, *api.Problem) {
	in := agentstore.NewCustomerEmail{Email: strings.TrimSpace(body.Email), Runs: cmp.Or(body.Runs, agentstore.EmailRunsScheduled),
		ConfirmSecret: pageSecret(), StopToken: pageSecret(), ConfirmTTL: api.AgentCustomerEmailConfirmTTLSec * time.Second,
		TenantPerDay: api.AgentCustomerEmailConfirmsPerDay, AccountPerDay: api.AgentCustomerEmailConfirmsPerSellerDay}
	parsed, err := mail.ParseAddress(in.Email)
	if err != nil || parsed.Address != in.Email || len(in.Email) > emailMaxBytes || strings.ContainsFunc(in.Email, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return in, api.ErrValidation("email must be one email address")
	}
	if in.Runs != agentstore.EmailRunsScheduled && in.Runs != agentstore.EmailRunsAll {
		return in, api.ErrValidation("runs must be scheduled or all")
	}
	return in, nil
}

func (s *Service) sendConfirmation(ctx context.Context, accountID string, in agentstore.NewCustomerEmail) error {
	look := s.look(ctx, accountID)
	name := sellerName(look)
	return s.Host.SendMail(ctx, Mail{To: in.Email, Subject: "Confirm your email for agents from " + name, ID: "agent-email-confirm:" + in.StopToken,
		Text: fmt.Sprintf("Someone asked to get an email at this address when their agents from %s finish a run.\n\nConfirm the address:\n%s\n\n"+
			"The link works for 24 hours. If this was not you, ignore this email: nothing else will be sent.\n\nSent by Gregale for %s.\n",
			name, s.lookURL(look)+"#"+url.Values{"confirm": {in.ConfirmSecret}}.Encode(), name)})
}

// DeleteSelfEmail handles DELETE /v1/customer-agents/self/agent-email.
func (s *Service) DeleteSelfEmail(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	if err := c.store.RemoveCustomerEmail(r.Context(), acct.ID, c.tenantID); err != nil {
		c.fail(r.Context(), "customer_email.delete", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_email.removed", acct.ID, map[string]any{"tenant_id": c.tenantID, "by": "tenant"})
	w.WriteHeader(http.StatusNoContent)
}

// EmailLink handles POST /v1/customer-agents/email: the button behind a link
// from an email. Who holds the link needs no session.
func (s *Service) EmailLink(w http.ResponseWriter, r *http.Request) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return
	}
	if !s.pages.opens.allow(s.Host.ClientIP(r), api.AgentCustomerPageOpensPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	var body api.AgentEmailLinkRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if _, ok := s.hostOwner(w, r); !ok {
		return
	}
	owner, event, err := agentstore.EmailOwner{}, "agent_email.confirmed", agentstore.ErrEmailLink
	switch {
	case body.Confirm != "" && body.Stop != "":
	case validPageSecret(body.Confirm):
		owner, err = store.ConfirmCustomerEmail(r.Context(), body.Confirm)
	case validPageSecret(body.Stop):
		event = "agent_email.stopped"
		owner, err = store.StopCustomerEmail(r.Context(), body.Stop)
	}
	if errors.Is(err, agentstore.ErrEmailLink) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentEmailLink, "Link not valid", "this link was already used, was replaced by a newer one, or has expired"))
		return
	}
	if err != nil {
		s.pageFailed(w, "agent_page.email", err)
		return
	}
	s.Host.Audit(r.Context(), event, owner.AccountID, map[string]any{"tenant_id": owner.TenantID, "by": "tenant"})
	w.WriteHeader(http.StatusNoContent)
}

// SendRunNotices writes to the customers whose runs finished, and returns how
// many runs it handled. Any number of hosts may call it at once.
func (s *Service) SendRunNotices(ctx context.Context) int {
	store := s.Host.Offers()
	if store == nil {
		return 0
	}
	handled := 0
	for ctx.Err() == nil {
		notices, err := store.ClaimRunNotices(ctx, noticeBatch)
		if err != nil {
			s.Host.Log().Warn("agent emails: claim", "err", err)
			break
		}
		for _, n := range notices {
			if s.sendRunNotice(ctx, store, n) {
				if err := store.SettleRunNotice(ctx, n.RunID); err != nil {
					s.Host.Log().Warn("agent emails: settle", "run_id", n.RunID, "err", err)
				}
			}
		}
		handled += len(notices)
		if len(notices) < noticeBatch {
			break
		}
	}
	return handled
}

// sendRunNotice reports whether the notice is done with: sent, not wanted
// any more, or given up.
func (s *Service) sendRunNotice(ctx context.Context, store Store, n agentstore.RunNotice) bool {
	last := n.Attempts >= api.AgentCustomerEmailAttemptsMax
	acct, err := s.Host.AccountByID(ctx, n.AccountID)
	if err != nil {
		s.Host.Log().Warn("agent emails: read account", "account_id", n.AccountID, "err", err)
		return last
	}
	if !n.TenantActive || !acct.Active() || !s.Host.OffersOn(acct) {
		return true
	}
	words := noticeWords(agentstore.CustomerRunState(n.State, n.OutcomeCode))
	sent, err := s.emailCustomer(ctx, store, n.AccountID, n.TenantID, func(page string, look state.AgentSellerPage) Mail {
		where := page + "#" + url.Values{"run": {n.RunID}}.Encode()
		if look.HomeURL != "" {
			where += "\n\nIf the page asks you to sign in, open it from " + look.HomeURL
		}
		return Mail{ID: "agent-run-notice:" + n.RunID, Subject: oneLine(n.Title) + ": " + words,
			Text: fmt.Sprintf("%s: %s, %s.\n\nSee the run:\n%s\n", n.Title, words, n.FinishedAt.UTC().Format("2 Jan 2006 15:04 UTC"), where)}
	})
	if err != nil {
		s.Host.Log().Warn("agent emails: send", "run_id", n.RunID, "attempt", n.Attempts, "err", err)
		return last
	}
	if !sent {
		s.Host.Log().Info("agent emails: not sent; no confirmed address, or the day's limit", "run_id", n.RunID, "tenant_id", n.TenantID)
	}
	return true
}

// oneLine keeps a title inside a subject: an offer saved before titles had to
// be one line can hold a line break.
func oneLine(title string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title)
}

func noticeWords(runState string) string {
	switch runState {
	case api.CustomerRunSucceeded:
		return "done"
	case api.CustomerRunTimedOut:
		return "timed out"
	case api.CustomerRunCancelled:
		return "cancelled"
	}
	return "failed"
}

// emailCustomer sends a confirmed address one email with a way to stop. It
// reports false when there is no such address or its day's emails are used.
func (s *Service) emailCustomer(ctx context.Context, store Store, accountID, tenantID string, compose func(page string, look state.AgentSellerPage) Mail) (bool, error) {
	email, err := store.CustomerEmail(ctx, accountID, tenantID)
	if errors.Is(err, agentstore.ErrEmailNotFound) || err == nil && !email.Confirmed {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ok, err := store.TakeCustomerEmail(ctx, tenantID, api.AgentCustomerEmailsPerDay); err != nil || !ok {
		return false, err
	}
	look := s.look(ctx, accountID)
	page := s.lookURL(look)
	m := compose(page, look)
	m.To, m.StopURL = email.Email, page+"#"+url.Values{"stop": {email.StopToken}}.Encode()
	m.Text += fmt.Sprintf("\nSent by Gregale for %s. Stop these emails:\n%s\n", sellerName(look), m.StopURL)
	return true, s.Host.SendMail(ctx, m)
}

// schedulePausedEmail tells the customer its schedule stopped, once: the
// page shows it too.
func (s *Service) schedulePausedEmail(ctx context.Context, store Store, d agentstore.DueSchedule, reason string) {
	why := fmt.Sprintf("it could not start %d times in a row", api.AgentCustomerScheduleRefusalsMax)
	if reason == agentstore.SchedulePausedFailing {
		why = fmt.Sprintf("its last %d runs failed", api.AgentCustomerScheduleFailuresMax)
	}
	_, err := s.emailCustomer(ctx, store, d.AccountID, d.TenantID, func(page string, look state.AgentSellerPage) Mail {
		return Mail{ID: fmt.Sprintf("agent-schedule-paused:%s:%d", d.ID, d.DueAt.Unix()), Subject: "Your scheduled agent was paused",
			Text: fmt.Sprintf("A schedule of yours was paused because %s.\n\nSee why and resume it:\n%s\n", why, cmp.Or(look.HomeURL, page))}
	})
	if err != nil {
		s.Host.Log().Warn("agent emails: schedule paused", "schedule_id", d.ID, "err", err)
	}
}
