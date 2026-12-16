// Package customeremail is apid's client for customer email on maild
// (ADR-20261209094951). apid is maild's only tenant caller: it derives the
// tenant namespace from the authenticated account and authenticates with the
// tenant token over maild's private Unix socket.
package customeremail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/internalmail"
)

// ErrUnavailable means customer email is not configured on this
// installation, or maild could not be reached.
var ErrUnavailable = errors.New("customer email unavailable")

// Error is a refusal maild returned, with its HTTP status and problem code.
type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string { return fmt.Sprintf("maild refused: %d %s", e.Status, e.Code) }

// Client calls maild's tenant routes.
type Client struct {
	token string
	http  *http.Client
}

// NewFromEnv returns nil without reading credentials unless maild's master
// and tenant gates are both on. With them on, the tenant token is required.
func NewFromEnv(getenv func(string) string) (*Client, error) {
	if !internalmail.TenantsEnabled(getenv) {
		return nil, nil
	}
	token := getenv("FAAS_INTERNAL_MAIL_TENANT_TOKEN")
	if len(token) < api.InternalMailTokenMinBytes {
		return nil, errors.New("customer email requires FAAS_INTERNAL_MAIL_TENANT_TOKEN of at least 32 bytes")
	}
	socket := getenv("FAAS_INTERNAL_MAIL_SOCKET")
	if socket == "" {
		socket = internalmail.DefaultSocket
	}
	if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket {
		return nil, errors.New("customer email requires an absolute clean maild socket path")
	}
	return New(socket, token), nil
}

// New returns a client for the maild socket.
func New(socket, token string) *Client {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	return &Client{token: token, http: &http.Client{Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Namespace is the tenant namespace for an account.
func Namespace(accountID string) (string, error) {
	ns, ok := internalmail.TenantNamespace(accountID)
	if !ok {
		return "", ErrUnavailable
	}
	return ns, nil
}

func (c *Client) do(ctx context.Context, method, ns, path string, header http.Header, in, out any) error {
	if c == nil {
		return ErrUnavailable
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://maild"+internalmail.TenantPath+"/"+ns+path, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ErrUnavailable
	}
	if resp.StatusCode == http.StatusNotFound && len(raw) == 0 {
		return ErrUnavailable
	}
	if resp.StatusCode >= 300 {
		var problem struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(raw, &problem)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode >= 500 {
			return ErrUnavailable
		}
		return &Error{Status: resp.StatusCode, Code: problem.Code}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// CreateDomain adds a sending domain and returns its DNS records.
func (c *Client) CreateDomain(ctx context.Context, ns, name string) (internalmail.DomainResponse, error) {
	var out internalmail.DomainResponse
	err := c.do(ctx, http.MethodPost, ns, "/domains", nil, api.CreateEmailDomainRequest{Name: name}, &out)
	return out, err
}

// Domains lists the tenant's domains.
func (c *Client) Domains(ctx context.Context, ns, after string, limit int) (internalmail.OperatorPage[internalmail.Domain], error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if after != "" {
		q.Set("after", after)
	}
	var out internalmail.OperatorPage[internalmail.Domain]
	err := c.do(ctx, http.MethodGet, ns, "/domains?"+q.Encode(), nil, nil, &out)
	return out, err
}

// Domain returns one domain and its DNS records.
func (c *Client) Domain(ctx context.Context, ns, id string) (internalmail.DomainResponse, error) {
	var out internalmail.DomainResponse
	err := c.do(ctx, http.MethodGet, ns, "/domains/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

// VerifyDomain checks the domain's DNS records.
func (c *Client) VerifyDomain(ctx context.Context, ns, id string) (internalmail.DomainResponse, error) {
	var out internalmail.DomainResponse
	err := c.do(ctx, http.MethodPost, ns, "/domains/"+url.PathEscape(id)+"/verify", nil, nil, &out)
	return out, err
}

// DisableDomain stops sending from a domain.
func (c *Client) DisableDomain(ctx context.Context, ns, id string) error {
	return c.do(ctx, http.MethodPost, ns, "/domains/"+url.PathEscape(id)+"/disable", nil, nil, nil)
}

// TestDomain creates the account's Gregale test domain if needed and
// returns it, verified.
func (c *Client) TestDomain(ctx context.Context, ns string) (internalmail.DomainResponse, error) {
	var out internalmail.DomainResponse
	err := c.do(ctx, http.MethodPost, ns, "/test-domain", nil, nil, &out)
	return out, err
}

// SendOptions is what apid knows about the account on a send.
type SendOptions struct {
	IdempotencyKey string
	// MonthlyLimit is the plan's monthly allowance, checked at admission.
	MonthlyLimit int64
	// OwnAddress is the account's verified address, the only recipient the
	// test domain accepts.
	OwnAddress string
	// AccountCreated feeds the trust rule that picks the sending pool.
	AccountCreated time.Time
	// SenderApp is the app whose workload token sends (a keyless email
	// binding); empty for API-key sends.
	SenderApp string
}

// Send admits a message under the account's monthly limit.
func (c *Client) Send(ctx context.Context, ns string, opts SendOptions, req api.SendEmailRequest) (internalmail.MessageResponse, error) {
	header := http.Header{}
	header.Set("Idempotency-Key", opts.IdempotencyKey)
	header.Set(internalmail.TenantMonthlyLimitHeader, strconv.FormatInt(opts.MonthlyLimit, 10))
	if opts.OwnAddress != "" {
		header.Set(internalmail.TenantTestRecipientHeader, opts.OwnAddress)
	}
	if !opts.AccountCreated.IsZero() {
		header.Set(internalmail.TenantAccountCreatedHeader, opts.AccountCreated.UTC().Format(time.RFC3339))
	}
	if opts.SenderApp != "" {
		header.Set(internalmail.TenantSenderAppHeader, opts.SenderApp)
	}
	send := internalmail.SendRequest{From: req.From, To: req.To, Subject: req.Subject, Text: req.Text, HTML: req.HTML, Headers: req.Headers}
	var out internalmail.MessageResponse
	err := c.do(ctx, http.MethodPost, ns, "/sends", header, send, &out)
	return out, err
}

// Message returns a message and its recipients.
func (c *Client) Message(ctx context.Context, ns, id string) (internalmail.MessageResponse, error) {
	var out internalmail.MessageResponse
	err := c.do(ctx, http.MethodGet, ns, "/messages/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

// Events lists a message's delivery events.
func (c *Client) Events(ctx context.Context, ns, id string) ([]internalmail.Event, error) {
	var out struct {
		Events []internalmail.Event `json:"events"`
	}
	err := c.do(ctx, http.MethodGet, ns, "/messages/"+url.PathEscape(id)+"/events", nil, nil, &out)
	return out.Events, err
}

// Usage returns the tenant's recipient counts.
func (c *Client) Usage(ctx context.Context, ns string) (internalmail.TenantUsage, error) {
	var out internalmail.TenantUsage
	err := c.do(ctx, http.MethodGet, ns, "/usage", nil, nil, &out)
	return out, err
}

// AccountID is the account UUID a tenant namespace was derived from.
func AccountID(ns string) (string, bool) {
	if !internalmail.ValidTenantNamespace(ns) {
		return "", false
	}
	h := strings.TrimPrefix(ns, "t-")
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], true
}

// Hold holds the tenant for an account abuse signal (ADR-20261209094951
// §7): new sends are refused and queued mail waits for an operator.
func (c *Client) Hold(ctx context.Context, ns string) (internalmail.TenantStanding, error) {
	var out internalmail.TenantStanding
	err := c.do(ctx, http.MethodPost, ns, "/hold", nil, struct{}{}, &out)
	return out, err
}

// UnnotifiedStandings lists warned or paused tenants whose owner has not
// been told about the current revision.
func (c *Client) UnnotifiedStandings(ctx context.Context) ([]internalmail.TenantStanding, error) {
	var out struct {
		Items []internalmail.TenantStanding `json:"items"`
	}
	err := c.do(ctx, http.MethodGet, strings.TrimPrefix(internalmail.TenantStandingsPath, internalmail.TenantPath+"/"), "", nil, nil, &out)
	return out.Items, err
}

// MarkNotified records that the owner was told about revision.
func (c *Client) MarkNotified(ctx context.Context, ns string, revision int64) error {
	return c.do(ctx, http.MethodPost, ns, "/standing/notified", nil, map[string]int64{"revision": revision}, nil)
}

// Messages lists the namespace's messages newest first, filtered by a
// recipient status when status is set.
func (c *Client) Messages(ctx context.Context, ns, after, status, senderApp string, limit int) (internalmail.OperatorPage[internalmail.MessageResponse], error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if senderApp != "" {
		q.Set(internalmail.TenantSenderAppQuery, senderApp)
	}
	if after != "" {
		q.Set("after", after)
	}
	if status != "" {
		q.Set("status", status)
	}
	var out internalmail.OperatorPage[internalmail.MessageResponse]
	err := c.do(ctx, http.MethodGet, ns, "/messages?"+q.Encode(), nil, nil, &out)
	return out, err
}

// Suppressions lists the namespace's suppressed addresses in address order.
func (c *Client) Suppressions(ctx context.Context, ns, after string, limit int) (internalmail.OperatorPage[internalmail.Suppression], error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if after != "" {
		q.Set("after", after)
	}
	var out internalmail.OperatorPage[internalmail.Suppression]
	err := c.do(ctx, http.MethodGet, ns, "/suppressions?"+q.Encode(), nil, nil, &out)
	return out, err
}

// AddSuppression suppresses an address; requestID (a UUID) makes a retry
// return the first result.
func (c *Client) AddSuppression(ctx context.Context, ns, address, requestID string) (internalmail.SuppressionStatus, error) {
	var out internalmail.SuppressionStatus
	err := c.do(ctx, http.MethodPost, ns, "/suppressions", nil, internalmail.TenantSuppressionRequest{Address: address, RequestID: requestID}, &out)
	return out, err
}

// ReleaseSuppression lets mail reach an address again. maild refuses a
// complaint suppression (409 complaint_suppression_protected).
func (c *Client) ReleaseSuppression(ctx context.Context, ns, address, requestID string) (internalmail.SuppressionStatus, error) {
	var out internalmail.SuppressionStatus
	err := c.do(ctx, http.MethodPost, ns, "/suppressions/release", nil, internalmail.TenantSuppressionRequest{Address: address, RequestID: requestID}, &out)
	return out, err
}
