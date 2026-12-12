package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customeremail"
	"github.com/onebox-faas/faas/pkg/internalmail"
	"github.com/onebox-faas/faas/pkg/state"
)

// Customer email (ADR-20261209094951). apid authenticates the account,
// applies the plan, and calls maild's tenant routes for the account's own
// tenant namespace. maild enforces the monthly allowance at admission.

// customerEmailBodyMaxBytes fits maild's 256 KiB text+HTML limit plus JSON
// framing and headers.
const customerEmailBodyMaxBytes = 600 << 10

func (s *server) registerCustomerEmailRoutes(mux *http.ServeMux) {
	read := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.customerEmail(h))))
	}
	write := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.customerEmail(h)))))
	}
	mux.HandleFunc("GET /v1/email/domains", read(s.listEmailDomains))
	mux.HandleFunc("POST /v1/email/domains", write(s.createEmailDomain))
	mux.HandleFunc("GET /v1/email/domains/{id}", read(s.getEmailDomain))
	mux.HandleFunc("POST /v1/email/domains/{id}/verify", write(s.verifyEmailDomain))
	mux.HandleFunc("DELETE /v1/email/domains/{id}", write(s.disableEmailDomain))
	mux.HandleFunc("POST /v1/email/test-domain", write(s.createEmailTestDomain))
	mux.HandleFunc("POST /v1/email/messages", s.emailWorkloadRoute(write(s.sendEmail), s.sendEmail))
	mux.HandleFunc("GET /v1/email/messages", s.emailWorkloadRoute(read(s.listEmailMessages), s.listEmailMessages))
	mux.HandleFunc("POST /v1/email/batch", s.emailWorkloadRoute(write(s.sendEmailBatch), s.sendEmailBatch))
	mux.HandleFunc("GET /v1/email/suppressions", read(s.listEmailSuppressions))
	mux.HandleFunc("POST /v1/email/suppressions", write(s.addEmailSuppression))
	mux.HandleFunc("POST /v1/email/suppressions/release", write(s.releaseEmailSuppression))
	mux.HandleFunc("GET /v1/email/messages/{id}", s.emailWorkloadRoute(read(s.getEmailMessage), s.getEmailMessage))
	mux.HandleFunc("GET /v1/email/messages/{id}/events", s.emailWorkloadRoute(read(s.listEmailEvents), s.listEmailEvents))
	mux.HandleFunc("GET /v1/email/usage", read(s.getEmailUsage))
	mux.HandleFunc("GET /v1/email/bindings", read(s.listEmailBindings))
	mux.HandleFunc("PUT /v1/email/bindings/{app}/{environment}", write(s.putEmailBinding))
	mux.HandleFunc("DELETE /v1/email/bindings/{app}/{environment}", write(s.deleteEmailBinding))
}

// customerEmail refuses accounts whose plan includes no email and
// installations without customer email. The capability flag has already
// hidden the routes from accounts outside the preview.
func (s *server) customerEmail(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if api.CustomerEmailMonthlyAllowance(acct.Plan) == 0 {
			api.WriteProblem(w, api.ErrPlanFeatureGated("email", acct.Plan))
			return
		}
		if s.customerEmailClient == nil {
			writeCustomerEmailProblem(w, customeremail.ErrUnavailable)
			return
		}
		next(w, r, acct)
	}
}

func writeCustomerEmailProblem(w http.ResponseWriter, err error) {
	api.WriteProblem(w, customerEmailProblem(err))
}

func customerEmailProblem(err error) *api.Problem {
	var refused *customeremail.Error
	switch {
	case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
		return api.NewProblem(http.StatusNotFound, "email_not_found", "Not found", "No such email domain, message or suppressed address in this account")
	case errors.As(err, &refused) && refused.Code == "complaint_suppression_protected":
		return api.NewProblem(http.StatusConflict, "email_suppression_protected", "Complaint suppression kept",
			"This address reported your email as spam; Gregale never sends to it again")
	case errors.As(err, &refused) && refused.Code == "test_domain_recipient":
		return api.NewProblem(http.StatusForbidden, "email_test_recipient", "Test domain recipient refused",
			"The test domain sends only to your account's own verified email address. Add and verify your own domain to send to anyone else")
	case errors.As(err, &refused) && refused.Code == "test_domain_limit":
		return api.NewProblem(http.StatusTooManyRequests, "email_test_limit", "Test domain limit reached",
			fmt.Sprintf("The test domain sends at most %d emails a day; retry tomorrow or send from your own domain", api.CustomerMailTestDomainDailyRecipients))
	case errors.As(err, &refused) && refused.Code == "monthly_limit":
		return api.NewProblem(http.StatusTooManyRequests, "email_allowance_reached", "Monthly email allowance reached",
			"This send would pass the plan's monthly email allowance. Upgrade the plan or wait for the next month")
	case errors.As(err, &refused) && refused.Code == "tenant_paused":
		return api.NewProblem(http.StatusForbidden, "email_paused", "Email sending paused",
			"Sending is paused for this account, after high bounce or complaint rates or an account review. Queued email waits; contact support to have it reviewed. See GET /v1/email/usage for the standing")
	case errors.As(err, &refused) && refused.Code == "ramp_limit":
		return api.NewProblem(http.StatusTooManyRequests, "email_daily_ramp", "New sender daily limit reached",
			"New senders start with a low daily limit that doubles on each sending day while bounce and complaint rates stay low. See daily_limit in GET /v1/email/usage; retry tomorrow")
	case errors.As(err, &refused) && refused.Status == http.StatusTooManyRequests:
		return api.NewProblem(http.StatusTooManyRequests, "email_rate_limited", "Email limit reached",
			"The daily or pending email limit for this account is reached; retry later")
	case errors.As(err, &refused) && refused.Status < http.StatusInternalServerError:
		detail := "The email request was refused"
		if refused.Code != "" {
			detail += ": " + refused.Code
		}
		return api.NewProblem(http.StatusBadRequest, "email_refused", "Email request refused", detail)
	default:
		return api.NewProblem(http.StatusServiceUnavailable, "email_unavailable", "Email unavailable",
			"Email sending is not available right now; retry later")
	}
}

func (s *server) emailNamespace(w http.ResponseWriter, acct state.Account) (string, bool) {
	ns, err := customeremail.Namespace(acct.ID)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return "", false
	}
	return ns, true
}

func emailDomainResponse(d internalmail.DomainResponse) api.EmailDomain {
	out := emailDomain(d.Domain, d.Records)
	out.Test = d.Test
	return out
}

func emailDomain(d internalmail.Domain, records []internalmail.DNSRecord) api.EmailDomain {
	out := api.EmailDomain{ID: d.ID, Name: d.Name, Status: d.Status, AuthorizationState: d.AuthorizationState, CreatedAt: d.CreatedAt, LastVerifiedAt: d.LastVerifiedAt}
	for _, r := range records {
		out.Records = append(out.Records, api.EmailDNSRecord{Name: r.Name, Type: r.Type, Value: r.Value, Optional: r.Optional})
	}
	return out
}

func emailMessage(m internalmail.MessageResponse) api.EmailMessage {
	out := api.EmailMessage{ID: m.ID, DomainID: m.DomainID, CreatedAt: m.CreatedAt, Recipients: []api.EmailRecipient{}}
	for _, r := range m.Recipients {
		out.Recipients = append(out.Recipients, api.EmailRecipient{ID: r.ID, Address: r.Address, Status: r.Status, Code: r.Code, Attempts: r.Attempts, UpdatedAt: r.UpdatedAt})
	}
	return out
}

func (s *server) listEmailDomains(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and 100"))
			return
		}
		limit = n
	}
	page, err := s.customerEmailClient.Domains(r.Context(), ns, r.URL.Query().Get("after"), limit)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	out := api.ListEmailDomainsResponse{Domains: []api.EmailDomain{}, Next: page.Next}
	for _, d := range page.Items {
		out.Domains = append(out.Domains, emailDomain(d, nil))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createEmailDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	var req api.CreateEmailDomainRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	d, err := s.customerEmailClient.CreateDomain(r.Context(), ns, req.Name)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, emailDomainResponse(d))
}

func (s *server) getEmailDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	d, err := s.customerEmailClient.Domain(r.Context(), ns, r.PathValue("id"))
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, emailDomainResponse(d))
}

func (s *server) verifyEmailDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	d, err := s.customerEmailClient.VerifyDomain(r.Context(), ns, r.PathValue("id"))
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, emailDomainResponse(d))
}

// createEmailTestDomain returns the account's Gregale test domain, creating
// it on first use. It sends without DNS work, only to the account's own
// verified address.
func (s *server) createEmailTestDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	d, err := s.customerEmailClient.TestDomain(r.Context(), ns)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, emailDomainResponse(d))
}

func (s *server) disableEmailDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	if err := s.customerEmailClient.DisableDomain(r.Context(), ns, r.PathValue("id")); err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sendEmail admits one message. A caller's Idempotency-Key makes retries
// safe; without one each request is a new message.
func (s *server) sendEmail(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	var req api.SendEmailRequest
	if err := decodeJSONSized(r, &req, customerEmailBodyMaxBytes); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if problem := s.emailHoldProblem(r.Context(), acct, ns); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = uuid.NewString()
	}
	m, err := s.admitEmail(r.Context(), acct, ns, key, req)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, m)
}

// emailHoldProblem refuses an account an abuse signal holds, and holds its
// namespace in maild so queued mail waits too.
func (s *server) emailHoldProblem(ctx context.Context, acct state.Account, ns string) *api.Problem {
	held, err := s.emailAbuseHeld(ctx, acct)
	if err == nil && held {
		_, err = s.customerEmailClient.Hold(ctx, ns)
	}
	if err != nil {
		return customerEmailProblem(err)
	}
	if !held {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, "email_held", "Email sending held",
		"Sending is held while this account is under abuse review. Queued email waits until Gregale reviews the account; contact support")
}

func (s *server) admitEmail(ctx context.Context, acct state.Account, ns, key string, req api.SendEmailRequest) (api.EmailMessage, error) {
	sender := senderAppID(ctx)
	if sender != "" {
		key = bindingIdempotencyKey(sender, key)
	}
	m, err := s.customerEmailClient.Send(ctx, ns, customeremail.SendOptions{IdempotencyKey: key,
		MonthlyLimit: api.CustomerEmailMonthlyAllowance(acct.Plan), OwnAddress: acct.Email, AccountCreated: acct.CreatedAt, SenderApp: sender}, req)
	if err != nil {
		return api.EmailMessage{}, err
	}
	return emailMessage(m), nil
}

// runCustomerEmailNotices emails account owners whose customer email
// standing maild warned or paused (ADR-20261209094951 §7).
func (s *server) runCustomerEmailNotices(ctx context.Context) {
	if s.customerEmailClient == nil || s.mailer == nil {
		return
	}
	n := customeremail.Notifier{
		Client: s.customerEmailClient,
		OwnerEmail: func(ctx context.Context, accountID string) (string, error) {
			acct, err := s.store.AccountByID(ctx, accountID)
			if errors.Is(err, state.ErrNotFound) {
				return "", nil
			}
			return acct.Email, err
		},
		Send: func(ctx context.Context, to, subject, body, key string) error {
			return s.mailer.Send(ctx, Message{To: []string{to}, Subject: subject, TextBody: body, MessageID: key})
		},
	}
	tick := time.NewTicker(customeremail.NoticeInterval)
	defer tick.Stop()
	for {
		if _, err := n.RunOnce(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, customeremail.ErrUnavailable) {
			s.log.Warn("customer_email.standing_notice", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// emailAbuseHeld reports whether an account abuse signal holds the
// account's email (ADR-20261209094951 §7): an abuse hold, or any abuse
// strike inside the strike window.
func (s *server) emailAbuseHeld(ctx context.Context, acct state.Account) (bool, error) {
	if acct.AbuseHeld() {
		return true, nil
	}
	risk, ok := s.store.(state.AccountRiskStore)
	if !ok {
		return false, nil
	}
	strikes, err := risk.AccountAbuseStrikes(ctx, acct.ID, time.Now().Add(-accountRiskStrikeWindow))
	if err != nil {
		return false, err
	}
	return len(strikes) > 0, nil
}

func (s *server) getEmailMessage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	m, err := s.customerEmailClient.Message(r.Context(), ns, r.PathValue("id"))
	if err == nil {
		err = ownEmailMessage(r.Context(), m.SenderApp)
	}
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, emailMessage(m))
}

func (s *server) listEmailEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	if _, ok := emailSenderFrom(r.Context()); ok {
		m, err := s.customerEmailClient.Message(r.Context(), ns, r.PathValue("id"))
		if err == nil {
			err = ownEmailMessage(r.Context(), m.SenderApp)
		}
		if err != nil {
			writeCustomerEmailProblem(w, err)
			return
		}
	}
	events, err := s.customerEmailClient.Events(r.Context(), ns, r.PathValue("id"))
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	out := api.ListEmailEventsResponse{Events: []api.EmailEvent{}}
	for _, e := range events {
		out.Events = append(out.Events, api.EmailEvent{ID: e.ID, RecipientID: e.RecipientID, Kind: e.Kind, Code: e.Code, CreatedAt: e.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getEmailUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ns, ok := s.emailNamespace(w, acct)
	if !ok {
		return
	}
	usage, err := s.customerEmailClient.Usage(r.Context(), ns)
	if err != nil {
		writeCustomerEmailProblem(w, err)
		return
	}
	st := usage.Standing
	writeJSON(w, http.StatusOK, api.EmailUsage{Plan: acct.Plan, Allowance: api.CustomerEmailMonthlyAllowance(acct.Plan), Month: usage.Month, Today: usage.Today, Pending: usage.Pending,
		DailyLimit: usage.DailyLimit, Standing: api.EmailStanding{State: st.State, Reason: st.Reason, Samples: st.Samples, Bounces: st.Bounces, Complaints: st.Complaints}})
}
