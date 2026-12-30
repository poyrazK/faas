package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// CustomerOutreachResponse is how the account mails its customers
// (ADR-20261224150000): each trigger, and the Auth apps that can send.
type CustomerOutreachResponse struct {
	// Triggers is in the order in which one is picked when several fire.
	Triggers []CustomerOutreachTrigger `json:"triggers"`
	// Keys lists the Auth apps with a stored admin key. Without one no
	// customer can be mailed. A key is never read back.
	Keys []CustomerOutreachKey `json:"keys"`
}

// CustomerOutreachTrigger is one reason to mail a customer.
type CustomerOutreachTrigger struct {
	Trigger string `json:"trigger"`
	Mode    string `json:"mode"`
	// Available is false while the account lacks the capability the trigger
	// reads; it then never fires.
	Available bool `json:"available"`
	// Title and Body are the owner's text, empty for the built-in one.
	Title        string `json:"title"`
	Body         string `json:"body"`
	DefaultTitle string `json:"default_title"`
	DefaultBody  string `json:"default_body"`
	// Variables may be used in the text as {{name}}.
	Variables []string   `json:"variables"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// CustomerOutreachTriggerRequest replaces a trigger's setting. An empty Mode
// is draft; an empty Title or Body uses the built-in one.
type CustomerOutreachTriggerRequest struct {
	Mode  string `json:"mode,omitempty"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
}

type CustomerOutreachKey struct {
	AppID     string    `json:"app_id"`
	App       string    `json:"app"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CustomerOutreachKeyRequest stores an admin key of the Auth app. It needs
// the scope members:notify and should have no other.
type CustomerOutreachKeyRequest struct {
	Key string `json:"key"`
}

// CustomerOutreachMessage is one email to a customer and its outcome.
type CustomerOutreachMessage struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`
	// Customer is the customer's name, empty when it is no longer linked.
	Customer string `json:"customer,omitempty"`
	Trigger  string `json:"trigger"`
	Status   string `json:"status"`
	// Reason says why it failed or was canceled.
	Reason string `json:"reason,omitempty"`
	// CauseAt is when the trial ends or the statement was due.
	CauseAt   *time.Time `json:"cause_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	Attempts  int        `json:"attempts"`
	// ContactedAt is when it was sent, or may have been.
	ContactedAt *time.Time `json:"contacted_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

type CustomerOutreachMessageList struct {
	Messages []CustomerOutreachMessage `json:"messages"`
	// NextBefore continues the list; empty on the last page.
	NextBefore string `json:"next_before,omitempty"`
}

// CustomerOutreachMessageDetail adds the text of a message not yet tried.
type CustomerOutreachMessageDetail struct {
	CustomerOutreachMessage
	// Preview is the text as it would be sent now, with its links left out.
	Preview *CustomerOutreachPreview `json:"preview,omitempty"`
	// Blocked says why it would not be sent now: cause_gone, no_organization
	// or no_key.
	Blocked string `json:"blocked,omitempty"`
}

type CustomerOutreachPreview struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Customer360Outreach is what the customer was mailed and whether it can be
// (ADR-20261224150000).
type Customer360Outreach struct {
	// Blocked says why the customer cannot be mailed: no_organization or
	// no_key; empty when it can.
	Blocked string `json:"blocked,omitempty"`
	// StoppedBy is customer or owner when the emails are stopped.
	StoppedBy string     `json:"stopped_by,omitempty"`
	StoppedAt *time.Time `json:"stopped_at,omitempty"`
	// Messages are the newest Customer360OutreachMessages.
	Messages []CustomerOutreachMessage `json:"messages"`
}

const customerOutreachPath = "/v1/account/customer-outreach"

func (c *Client) GetCustomerOutreach(ctx context.Context) (CustomerOutreachResponse, error) {
	var out CustomerOutreachResponse
	return out, c.do(ctx, http.MethodGet, customerOutreachPath, nil, &out)
}

// PutCustomerOutreachTrigger replaces the trigger's mode and text.
func (c *Client) PutCustomerOutreachTrigger(ctx context.Context, trigger string, req CustomerOutreachTriggerRequest) (CustomerOutreachTrigger, error) {
	var out CustomerOutreachTrigger
	return out, c.do(ctx, http.MethodPut, customerOutreachPath+"/triggers/"+url.PathEscape(trigger), req, &out)
}

// PutCustomerOutreachKey stores or replaces the Auth app's admin key.
func (c *Client) PutCustomerOutreachKey(ctx context.Context, app string, req CustomerOutreachKeyRequest) error {
	return c.do(ctx, http.MethodPut, customerOutreachPath+"/keys/"+url.PathEscape(app), req, nil)
}

func (c *Client) DeleteCustomerOutreachKey(ctx context.Context, app string) error {
	return c.do(ctx, http.MethodDelete, customerOutreachPath+"/keys/"+url.PathEscape(app), nil, nil)
}

// ListCustomerOutreachMessages reads a page, newest first. Empty filters
// match everything; limit 0 is the server's default.
func (c *Client) ListCustomerOutreachMessages(ctx context.Context, tenantID, status, before string, limit int) (CustomerOutreachMessageList, error) {
	q := url.Values{}
	for name, value := range map[string]string{"tenant_id": tenantID, "status": status, "before": before} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := customerOutreachPath + "/messages"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out CustomerOutreachMessageList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) GetCustomerOutreachMessage(ctx context.Context, id string) (CustomerOutreachMessageDetail, error) {
	var out CustomerOutreachMessageDetail
	return out, c.do(ctx, http.MethodGet, customerOutreachPath+"/messages/"+url.PathEscape(id), nil, &out)
}

// ApproveCustomerOutreachMessage queues a draft to be sent.
func (c *Client) ApproveCustomerOutreachMessage(ctx context.Context, id string) (CustomerOutreachMessage, error) {
	var out CustomerOutreachMessage
	return out, c.do(ctx, http.MethodPost, customerOutreachPath+"/messages/"+url.PathEscape(id)+"/approve", nil, &out)
}

// DismissCustomerOutreachMessage drops a draft.
func (c *Client) DismissCustomerOutreachMessage(ctx context.Context, id string) (CustomerOutreachMessage, error) {
	var out CustomerOutreachMessage
	return out, c.do(ctx, http.MethodPost, customerOutreachPath+"/messages/"+url.PathEscape(id)+"/dismiss", nil, &out)
}

// SetCustomerOutreachStop stops or allows one customer's outreach emails.
func (c *Client) SetCustomerOutreachStop(ctx context.Context, tenantID string, stopped bool) error {
	method := http.MethodDelete
	if stopped {
		method = http.MethodPut
	}
	return c.do(ctx, method, "/v1/account/platform-tenants/"+url.PathEscape(tenantID)+"/outreach-stop", nil, nil)
}
