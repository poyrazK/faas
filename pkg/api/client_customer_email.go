package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Customer email (ADR-20261209094951).

// EmailPage selects one page of a list: Limit (1–100, 0 for the server
// default) and After, the previous page's Next.
type EmailPage struct {
	Limit int
	After string
}

func (p EmailPage) query(extra url.Values) string {
	q := url.Values{}
	for k, v := range extra {
		q[k] = v
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	if p.After != "" {
		q.Set("after", p.After)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// ListEmailDomains lists the account's sending domains.
func (c *Client) ListEmailDomains(ctx context.Context, page EmailPage) (ListEmailDomainsResponse, error) {
	var out ListEmailDomainsResponse
	err := c.do(ctx, http.MethodGet, "/v1/email/domains"+page.query(nil), nil, &out)
	return out, err
}

// CreateEmailDomain adds a sending domain and returns the DNS records to
// publish.
func (c *Client) CreateEmailDomain(ctx context.Context, name string) (EmailDomain, error) {
	var out EmailDomain
	err := c.do(ctx, http.MethodPost, "/v1/email/domains", CreateEmailDomainRequest{Name: name}, &out)
	return out, err
}

// CreateEmailTestDomain returns the account's Gregale test domain, creating
// it on first use.
func (c *Client) CreateEmailTestDomain(ctx context.Context) (EmailDomain, error) {
	var out EmailDomain
	err := c.do(ctx, http.MethodPost, "/v1/email/test-domain", nil, &out)
	return out, err
}

// GetEmailDomain reads one domain and its DNS records.
func (c *Client) GetEmailDomain(ctx context.Context, id string) (EmailDomain, error) {
	var out EmailDomain
	err := c.do(ctx, http.MethodGet, "/v1/email/domains/"+url.PathEscape(id), nil, &out)
	return out, err
}

// VerifyEmailDomain checks a domain's DNS records now.
func (c *Client) VerifyEmailDomain(ctx context.Context, id string) (EmailDomain, error) {
	var out EmailDomain
	err := c.do(ctx, http.MethodPost, "/v1/email/domains/"+url.PathEscape(id)+"/verify", nil, &out)
	return out, err
}

// DeleteEmailDomain stops sending from a domain.
func (c *Client) DeleteEmailDomain(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/email/domains/"+url.PathEscape(id), nil, nil)
}

// SendEmail sends one message. A non-empty idempotencyKey makes a retry
// return the first message instead of sending again.
func (c *Client) SendEmail(ctx context.Context, request SendEmailRequest, idempotencyKey string) (EmailMessage, error) {
	var out EmailMessage
	err := c.doWithIdempotencyKey(ctx, http.MethodPost, "/v1/email/messages", request, &out, idempotencyKey)
	return out, err
}

// SendEmailBatch sends up to CustomerMailBatchMaxMessages messages and
// returns each one's outcome in request order.
func (c *Client) SendEmailBatch(ctx context.Context, request SendEmailBatchRequest) (SendEmailBatchResponse, error) {
	var out SendEmailBatchResponse
	err := c.do(ctx, http.MethodPost, "/v1/email/batch", request, &out)
	return out, err
}

// ListEmailMessages pages the message log newest first. A non-empty status
// keeps messages with a recipient in that status.
func (c *Client) ListEmailMessages(ctx context.Context, status string, page EmailPage) (ListEmailMessagesResponse, error) {
	var extra url.Values
	if status != "" {
		extra = url.Values{"status": {status}}
	}
	var out ListEmailMessagesResponse
	err := c.do(ctx, http.MethodGet, "/v1/email/messages"+page.query(extra), nil, &out)
	return out, err
}

// GetEmailMessage reads one message and its recipients.
func (c *Client) GetEmailMessage(ctx context.Context, id string) (EmailMessage, error) {
	var out EmailMessage
	err := c.do(ctx, http.MethodGet, "/v1/email/messages/"+url.PathEscape(id), nil, &out)
	return out, err
}

// ListEmailEvents lists a message's delivery events.
func (c *Client) ListEmailEvents(ctx context.Context, id string) (ListEmailEventsResponse, error) {
	var out ListEmailEventsResponse
	err := c.do(ctx, http.MethodGet, "/v1/email/messages/"+url.PathEscape(id)+"/events", nil, &out)
	return out, err
}

// GetEmailUsage reads this month's email use, the daily limit and the
// sending standing.
func (c *Client) GetEmailUsage(ctx context.Context) (EmailUsage, error) {
	var out EmailUsage
	err := c.do(ctx, http.MethodGet, "/v1/email/usage", nil, &out)
	return out, err
}

// ListEmailSuppressions pages the suppressed addresses in address order.
func (c *Client) ListEmailSuppressions(ctx context.Context, page EmailPage) (ListEmailSuppressionsResponse, error) {
	var out ListEmailSuppressionsResponse
	err := c.do(ctx, http.MethodGet, "/v1/email/suppressions"+page.query(nil), nil, &out)
	return out, err
}

// AddEmailSuppression stops email to an address.
func (c *Client) AddEmailSuppression(ctx context.Context, address string) (EmailSuppressionStatus, error) {
	var out EmailSuppressionStatus
	err := c.do(ctx, http.MethodPost, "/v1/email/suppressions", EmailSuppressionRequest{Address: address}, &out)
	return out, err
}

// ReleaseEmailSuppression lets email reach an address again. A spam
// complaint is never released (409 email_suppression_protected).
func (c *Client) ReleaseEmailSuppression(ctx context.Context, address string) (EmailSuppressionStatus, error) {
	var out EmailSuppressionStatus
	err := c.do(ctx, http.MethodPost, "/v1/email/suppressions/release", EmailSuppressionRequest{Address: address}, &out)
	return out, err
}

// ListEmailBindings lists an app's keyless email bindings.
func (c *Client) ListEmailBindings(ctx context.Context, app string) (ListEmailBindingsResponse, error) {
	var out ListEmailBindingsResponse
	err := c.do(ctx, http.MethodGet, "/v1/email/bindings?app="+url.QueryEscape(app), nil, &out)
	return out, err
}

// BindEmail lets app's instances in environment send email keyless.
func (c *Client) BindEmail(ctx context.Context, app, environment string) (EmailBinding, error) {
	var out EmailBinding
	err := c.do(ctx, http.MethodPut, "/v1/email/bindings/"+url.PathEscape(app)+"/"+url.PathEscape(environment), nil, &out)
	return out, err
}

// UnbindEmail removes app's keyless email binding in environment.
func (c *Client) UnbindEmail(ctx context.Context, app, environment string) error {
	return c.do(ctx, http.MethodDelete, "/v1/email/bindings/"+url.PathEscape(app)+"/"+url.PathEscape(environment), nil, nil)
}
