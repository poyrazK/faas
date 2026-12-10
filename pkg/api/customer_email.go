package api

import "time"

// Customer email (ADR-20261209094951): transactional email sent by Gregale's
// one sending service from the customer's verified domain.

// CustomerEmailMonthlyAllowance is how many emails a plan includes each UTC
// month; one recipient is one email. Free includes none and cannot send.
func CustomerEmailMonthlyAllowance(plan Plan) int64 {
	switch plan {
	case PlanHobby:
		return 5_000
	case PlanPro:
		return 50_000
	case PlanScale:
		return 250_000
	default:
		return 0
	}
}

// EmailDNSRecord is a DNS record the customer publishes for a domain.
type EmailDNSRecord struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	// Optional records are recommended but not checked by verification.
	Optional bool `json:"optional,omitempty"`
}

// EmailDomain is a sending domain. Status is pending until verified, then
// verified or disabled.
type EmailDomain struct {
	ID                 string           `json:"id"`
	Name               string           `json:"name"`
	Status             string           `json:"status"`
	AuthorizationState string           `json:"authorization_state,omitempty"`
	CreatedAt          time.Time        `json:"created_at"`
	LastVerifiedAt     *time.Time       `json:"last_verified_at,omitempty"`
	Records            []EmailDNSRecord `json:"records,omitempty"`
	// Test marks the account's Gregale test domain. It needs no DNS records
	// and sends only to the account's own verified address.
	Test bool `json:"test,omitempty"`
}

// CreateEmailDomainRequest adds a sending domain.
type CreateEmailDomainRequest struct {
	Name string `json:"name"`
}

// ListEmailDomainsResponse is one page of domains.
type ListEmailDomainsResponse struct {
	Domains []EmailDomain `json:"domains"`
	Next    string        `json:"next,omitempty"`
}

// SendEmailRequest is one message to up to 10 recipients. From must be an
// address on a verified domain. Text is required; HTML is optional.
type SendEmailRequest struct {
	From    string            `json:"from"`
	To      []string          `json:"to"`
	Subject string            `json:"subject"`
	Text    string            `json:"text"`
	HTML    string            `json:"html,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// EmailRecipient is one recipient's delivery state as maild records it, for
// example queued, submitted, deferred, suppressed, failed or expired.
type EmailRecipient struct {
	ID        string    `json:"id"`
	Address   string    `json:"address"`
	Status    string    `json:"status"`
	Code      string    `json:"code,omitempty"`
	Attempts  int32     `json:"attempts"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EmailMessage is a sent message and its recipients.
type EmailMessage struct {
	ID         string           `json:"id"`
	DomainID   string           `json:"domain_id"`
	CreatedAt  time.Time        `json:"created_at"`
	Recipients []EmailRecipient `json:"recipients"`
}

// EmailEvent is one delivery event for a recipient.
type EmailEvent struct {
	ID          string    `json:"id"`
	RecipientID string    `json:"recipient_id"`
	Kind        string    `json:"kind"`
	Code        string    `json:"code,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// ListEmailEventsResponse lists a message's events.
type ListEmailEventsResponse struct {
	Events []EmailEvent `json:"events"`
}

// EmailUsage is the account's email use this UTC month against its plan.
type EmailUsage struct {
	Plan      Plan  `json:"plan"`
	Allowance int64 `json:"allowance"`
	Month     int64 `json:"month"`
	Today     int64 `json:"today"`
	Pending   int64 `json:"pending"`
	// DailyLimit is today's send cap: a new sender's ramp, or the account
	// daily limit once the ramp has reached it.
	DailyLimit int64         `json:"daily_limit"`
	Standing   EmailStanding `json:"standing"`
}

// EmailStanding is the account's sending standing (ADR-20261209094951 §7).
// State is ok, warned (bounce or complaint rate past the warn level),
// paused (past the pause level), suspended (by Gregale) or held (account
// review). Paused, suspended and held accounts cannot send until Gregale
// reviews them. Samples, Bounces and Complaints are the recent sends the
// rates were judged on.
type EmailStanding struct {
	State      string `json:"state"`
	Reason     string `json:"reason,omitempty"`
	Samples    int64  `json:"samples,omitempty"`
	Bounces    int64  `json:"bounces,omitempty"`
	Complaints int64  `json:"complaints,omitempty"`
}

// ListEmailMessagesResponse is one page of the message log, newest first.
type ListEmailMessagesResponse struct {
	Messages []EmailMessage `json:"messages"`
	Next     string         `json:"next,omitempty"`
}

// SendEmailBatchItem is one message of a batch. IdempotencyKey is required,
// so a retried batch sends nothing twice.
type SendEmailBatchItem struct {
	IdempotencyKey string `json:"idempotency_key"`
	SendEmailRequest
}

// SendEmailBatchRequest sends up to CustomerMailBatchMaxMessages messages.
type SendEmailBatchRequest struct {
	Messages []SendEmailBatchItem `json:"messages"`
}

// SendEmailBatchResult is one message's outcome, in request order: the
// admitted message, or the problem that refused it.
type SendEmailBatchResult struct {
	Message *EmailMessage `json:"message,omitempty"`
	Error   *Problem      `json:"error,omitempty"`
}

// SendEmailBatchResponse lists each message's outcome in request order.
type SendEmailBatchResponse struct {
	Results []SendEmailBatchResult `json:"results"`
}

// EmailSuppression is an address the account's email skips: reason is
// bounced (a hard bounce), complained (a spam complaint; never released) or
// manual (added by the account or Gregale).
type EmailSuppression struct {
	Address   string    `json:"address"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// ListEmailSuppressionsResponse is one page of suppressions in address order.
type ListEmailSuppressionsResponse struct {
	Suppressions []EmailSuppression `json:"suppressions"`
	Next         string             `json:"next,omitempty"`
}

// EmailSuppressionRequest adds or releases one address.
type EmailSuppressionRequest struct {
	Address string `json:"address"`
}

// EmailSuppressionStatus is an address's suppression after a change.
type EmailSuppressionStatus struct {
	Address    string `json:"address"`
	Suppressed bool   `json:"suppressed"`
	Reason     string `json:"reason,omitempty"`
}

// CustomerEmailURLEnv names the customer email API base URL in a bound
// app's environment (ADR-20261209094951 §6). The app authenticates with a
// gregale:email workload token from FAAS_WORKLOAD_IDENTITY_ENDPOINT.
const CustomerEmailURLEnv = "GREGALE_EMAIL_URL"

// EmailBinding lets an app's instances in one environment send email with a
// workload token instead of an API key.
type EmailBinding struct {
	App         string    `json:"app"`
	Environment string    `json:"environment"`
	CreatedAt   time.Time `json:"created_at"`
}

// ListEmailBindingsResponse is GET /v1/email/bindings?app=SLUG.
type ListEmailBindingsResponse struct {
	Bindings []EmailBinding `json:"bindings"`
}
