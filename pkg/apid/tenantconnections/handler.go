// Package tenantconnections serves a seller's OAuth clients, its tenants'
// connections, and the pages a customer signs in through
// (ADR-20261027090017 amendment 1). It writes intent only: the provider's
// code is sealed for outboundd, which alone exchanges it and holds tokens.
package tenantconnections

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// requestMaxBytes bounds a request body.
const requestMaxBytes = 32 << 10

// Store is what the handler needs of tenantconnections.Store.
type Store interface {
	CreateClient(ctx context.Context, accountID string, in store.NewClient, limit int) (store.Client, error)
	Clients(ctx context.Context, accountID string) ([]store.Client, error)
	DeleteClient(ctx context.Context, accountID, id string) error
	StartConnection(ctx context.Context, accountID string, in store.Start, limit int) (store.Connection, error)
	Connection(ctx context.Context, accountID, id string) (store.Connection, error)
	Connections(ctx context.Context, accountID, tenantID, after string, limit int) ([]store.Connection, error)
	Revoke(ctx context.Context, accountID, id, reason string) (store.Connection, error)
	OpenSignIn(ctx context.Context, link string) (store.SignIn, error)
	BeginSignIn(ctx context.Context, link, state, browser string) error
	ReceiveCode(ctx context.Context, state, browser string, sealed []byte) (store.Returned, error)
	RefuseSignIn(ctx context.Context, state, browser, reason string) (store.Returned, error)
}

// Handler serves the API and the pages. Without a Store the routes do not
// exist.
type Handler struct {
	Store Store
	// Origin is the API's public origin, which serves the pages.
	Origin string
	// Recipients are outboundd's: what is sealed to them, apid cannot open.
	Recipients func() ([]*agekey.Recipient, error)
	Audit      func(ctx context.Context, action, accountID string, fields map[string]any)
	Log        *slog.Logger
	// ReturnWait bounds the wait for the exchange; the limits table's when
	// zero.
	ReturnWait time.Duration
}

func (h *Handler) redirectURI() string { return h.Origin + tenantoauth.CallbackPath }

// CreateClient handles POST /v1/oauth-clients.
func (h *Handler) CreateClient(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var in api.CreateOAuthClientRequest
	if !httpkit.DecodeJSONLimit(w, r, &in, requestMaxBytes) {
		return
	}
	if prob := checkClient(&in); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limit := api.OAuthClientsPerAccount[acct.Plan.PlanIndex()]
	if limit == 0 {
		api.WriteProblem(w, api.ErrTenantConnectionLimit(acct.Plan, "OAuthClientsPerAccount", 0, 1))
		return
	}
	row := store.NewClient{TenantID: in.Tenant, Provider: in.Provider, DisplayName: in.Name, ClientID: in.ClientID, ReturnOrigins: in.ReturnOrigins}
	if in.ClientSecret != "" {
		to, err := h.Recipients()
		if err == nil {
			row.SecretSealed, err = tenantoauth.SealClientSecret(to, in.ClientSecret)
		}
		if err != nil {
			h.fail(w, acct, "seal client secret", err)
			return
		}
	}
	client, err := h.Store.CreateClient(r.Context(), acct.ID, row, limit)
	if err != nil {
		h.problem(w, acct, in.Provider, "create client", err)
		return
	}
	h.Audit(r.Context(), "oauth_client.created", acct.ID, map[string]any{"oauth_client_id": client.ID, "provider": client.Provider, "tenant": client.TenantID})
	httpkit.WriteJSON(w, http.StatusCreated, clientJSON(client))
}

func checkClient(in *api.CreateOAuthClientRequest) *api.Problem {
	provider, ok := tenantoauth.ByID(in.Provider)
	switch {
	case !ok:
		return unknownProvider(in.Provider)
	case in.Tenant != "" && uuid.Validate(in.Tenant) != nil:
		return api.ErrValidation("tenant must be a platform tenant ID")
	case !label(in.Name, api.TenantOAuthClientNameMaxChars):
		return api.ErrValidation(fmt.Sprintf("name must be 1 to %d printable characters; your customers read it when they connect", api.TenantOAuthClientNameMaxChars))
	case !visible(in.ClientID) || len(in.ClientID) > api.TenantOAuthClientIDMaxBytes:
		return api.ErrValidation(fmt.Sprintf("client_id must be 1 to %d characters without spaces", api.TenantOAuthClientIDMaxBytes))
	case in.ClientSecret == "" && provider.SecretRequired:
		return api.ErrValidation(fmt.Sprintf("%s needs a client_secret", provider.Name))
	case in.ClientSecret != "" && (!visible(in.ClientSecret) || len(in.ClientSecret) > api.TenantOAuthClientSecretMaxBytes):
		return api.ErrValidation(fmt.Sprintf("client_secret must be at most %d characters without spaces", api.TenantOAuthClientSecretMaxBytes))
	case len(in.ReturnOrigins) == 0 || len(in.ReturnOrigins) > api.TenantOAuthClientOriginsMax:
		return api.ErrValidation(fmt.Sprintf("return_origins must list 1 to %d origins your customers come back to", api.TenantOAuthClientOriginsMax))
	}
	for i, raw := range in.ReturnOrigins {
		u, err := returnURL(raw)
		if err != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" {
			return api.ErrValidation(fmt.Sprintf("return_origins[%d] must be an https origin such as https://app.example.com", i))
		}
		in.ReturnOrigins[i] = origin(u)
		if slices.Contains(in.ReturnOrigins[:i], in.ReturnOrigins[i]) {
			return api.ErrValidation(fmt.Sprintf("return_origins[%d] is listed twice", i))
		}
	}
	return nil
}

// ListClients handles GET /v1/oauth-clients.
func (h *Handler) ListClients(w http.ResponseWriter, r *http.Request, acct state.Account) {
	list, err := h.Store.Clients(r.Context(), acct.ID)
	if err != nil {
		h.fail(w, acct, "list clients", err)
		return
	}
	out := api.OAuthClientList{Items: make([]api.OAuthClient, 0, len(list)), RedirectURI: h.redirectURI()}
	for _, c := range list {
		out.Items = append(out.Items, clientJSON(c))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteClient handles DELETE /v1/oauth-clients/{id}.
func (h *Handler) DeleteClient(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	if err := h.Store.DeleteClient(r.Context(), acct.ID, id); err != nil {
		h.problem(w, acct, "", "delete client", err)
		return
	}
	h.Audit(r.Context(), "oauth_client.deleted", acct.ID, map[string]any{"oauth_client_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// Start handles POST /v1/tenant-connections.
func (h *Handler) Start(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var in api.StartTenantConnectionRequest
	if !httpkit.DecodeJSONLimit(w, r, &in, requestMaxBytes) {
		return
	}
	provider, ok := tenantoauth.ByID(in.Provider)
	if !ok {
		api.WriteProblem(w, unknownProvider(in.Provider))
		return
	}
	if err := provider.CheckScopes(in.Scopes); err != nil {
		api.WriteProblem(w, api.ErrValidation("scopes: "+err.Error()))
		return
	}
	back, err := returnURL(in.ReturnURL)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("return_url "+err.Error()))
		return
	}
	limit := api.ConnectionsPerAccount[acct.Plan.PlanIndex()]
	if limit == 0 {
		api.WriteProblem(w, api.ErrTenantConnectionLimit(acct.Plan, "ConnectionsPerAccount", 0, 1))
		return
	}
	link, ttl := secret(), api.TenantConnectionStartTTLSec*time.Second
	expires := time.Now().Add(ttl)
	c, err := h.Store.StartConnection(r.Context(), acct.ID, store.Start{TenantID: in.Tenant, Provider: provider.ID, Link: link,
		ReturnURL: back.String(), ReturnOrigin: origin(back), Scopes: in.Scopes, TTL: ttl}, limit)
	if err != nil {
		h.problem(w, acct, provider.ID, "start connection", err)
		return
	}
	h.Audit(r.Context(), "tenant_connection.started", acct.ID, map[string]any{"connection_id": c.ID, "tenant": c.TenantID, "provider": c.Provider, "scopes": c.Scopes})
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.StartedTenantConnection{Connection: connectionJSON(c),
		URL: h.Origin + ConnectPath + "?" + url.Values{"link": {link}}.Encode(), ExpiresAt: expires.UTC().Truncate(time.Second)})
}

// List handles GET /v1/tenant-connections.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	q, limit := r.URL.Query(), 50
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.TenantConnectionPageMax {
			api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", api.TenantConnectionPageMax)))
			return
		}
		limit = n
	}
	for _, name := range []string{"tenant", "after"} {
		if v := q.Get(name); v != "" && uuid.Validate(v) != nil {
			api.WriteProblem(w, api.ErrValidation(name+" must be an ID"))
			return
		}
	}
	list, err := h.Store.Connections(r.Context(), acct.ID, q.Get("tenant"), q.Get("after"), limit+1)
	if err != nil {
		h.fail(w, acct, "list connections", err)
		return
	}
	out := api.TenantConnectionList{Items: make([]api.TenantConnection, 0, len(list))}
	for i, c := range list {
		if i == limit {
			out.NextAfter = list[i-1].ID
			break
		}
		out.Items = append(out.Items, connectionJSON(c))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Get handles GET /v1/tenant-connections/{id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, err := h.Store.Connection(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		h.problem(w, acct, "", "read connection", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, connectionJSON(c))
}

// Revoke handles DELETE /v1/tenant-connections/{id}.
func (h *Handler) Revoke(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, err := h.Store.Revoke(r.Context(), acct.ID, r.PathValue("id"), "seller")
	if err != nil {
		h.problem(w, acct, "", "revoke connection", err)
		return
	}
	h.Audit(r.Context(), "tenant_connection.revoked", acct.ID, map[string]any{"connection_id": c.ID, "tenant": c.TenantID, "provider": c.Provider})
	httpkit.WriteJSON(w, http.StatusOK, connectionJSON(c))
}

func (h *Handler) problem(w http.ResponseWriter, acct state.Account, provider, what string, err error) {
	var limit *store.LimitError
	switch {
	case errors.As(err, &limit):
		api.WriteProblem(w, api.ErrTenantConnectionLimit(acct.Plan, limit.Limit, limit.Max, limit.Observed))
	case errors.Is(err, store.ErrNotFound):
		httpkit.NotFound(w, "no such resource")
	case errors.Is(err, store.ErrTenantNotFound):
		httpkit.NotFound(w, "no such platform tenant")
	case errors.Is(err, store.ErrTenantInactive):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "The tenant is not active", "A suspended tenant cannot connect an account."))
	case errors.Is(err, store.ErrClientExists):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "The OAuth client exists",
			fmt.Sprintf("%s already has a client for these customers. Delete it to register another.", provider)))
	case errors.Is(err, store.ErrClientInUse):
		api.WriteProblem(w, api.ErrOAuthClientInUse())
	case errors.Is(err, store.ErrNoClient):
		api.WriteProblem(w, api.ErrOAuthClientMissing(provider))
	case errors.Is(err, store.ErrReturnURL):
		api.WriteProblem(w, api.ErrValidation("return_url must be on one of the OAuth client's return_origins"))
	default:
		h.fail(w, acct, what, err)
	}
}

func (h *Handler) fail(w http.ResponseWriter, acct state.Account, what string, err error) {
	h.Log.Error("tenant connections: "+what, "account_id", acct.ID, "err", err)
	api.WriteProblem(w, api.ErrCapacity("connections are unavailable; try again"))
}

func unknownProvider(id string) *api.Problem {
	return api.ErrValidation(fmt.Sprintf("provider %q is not one of: %s", id, strings.Join(tenantoauth.IDs(), ", ")))
}

// returnURL accepts https, and http on the seller's own machine.
func returnURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > api.TenantConnectionReturnURLMaxBytes || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		u.Fragment != "" || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' || r == '\\' }) {
		return nil, errors.New("must be an absolute https URL without a fragment")
	}
	local := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return nil, errors.New("must use https, or http on localhost")
	}
	return u, nil
}

// origin is u's origin as a browser writes it.
func origin(u *url.URL) string {
	host, port := strings.ToLower(u.Host), u.Port()
	if u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		host = strings.TrimSuffix(host, ":"+port)
	}
	return u.Scheme + "://" + strings.TrimSuffix(host, ":")
}

func visible(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x21 || r > 0x7e })
}

// label accepts a name to show. Format characters could reorder or hide
// what the customer reads.
func label(s string, max int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) == s && s != "" && utf8.RuneCountInString(s) <= max &&
		!strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// secret is 256 random bits, as a PKCE verifier may be written.
func secret() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails since Go 1.24
	return base64.RawURLEncoding.EncodeToString(raw)
}

func clientJSON(c store.Client) api.OAuthClient {
	return api.OAuthClient{ID: c.ID, Provider: c.Provider, Tenant: c.TenantID, Name: c.DisplayName, ClientID: c.ClientID, HasSecret: c.HasSecret,
		ReturnOrigins: c.ReturnOrigins, CreatedAt: c.CreatedAt}
}

func connectionJSON(c store.Connection) api.TenantConnection {
	return api.TenantConnection{ID: c.ID, Tenant: c.TenantID, Provider: c.Provider, Scopes: c.Scopes, State: c.State, Reason: c.Reason,
		CreatedAt: c.CreatedAt, ConnectedAt: c.ConnectedAt}
}
