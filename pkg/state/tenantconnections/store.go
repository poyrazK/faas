// Package tenantconnections stores a seller's OAuth clients and the grants
// its platform tenants gave them (ADR-20261027090017 amendment 1). apid
// writes intent: clients, sign-ins and revocations. outboundd claims a
// sign-in's code, exchanges it and writes the sealed tokens. No method
// returns a token or a secret except the two outboundd uses.
package tenantconnections

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/tenantconnections/sqlc"
)

// Connection states.
const (
	Pending           = "pending"
	Active            = "active"
	Refreshing        = "refreshing"
	ReconnectRequired = "reconnect_required"
	Revoked           = "revoked"
)

var (
	// ErrNotFound means the account has no such client or connection.
	ErrNotFound = errors.New("tenant connections: not found")
	// ErrTenantNotFound means the account has no such platform tenant.
	ErrTenantNotFound = errors.New("tenant connections: tenant not found")
	// ErrTenantInactive means the tenant is suspended.
	ErrTenantInactive = errors.New("tenant connections: tenant is not active")
	// ErrClientExists means the provider already has a client in that scope.
	ErrClientExists = errors.New("tenant connections: client exists")
	// ErrClientInUse means a live connection uses the client.
	ErrClientInUse = errors.New("tenant connections: client has live connections")
	// ErrNoClient means the account has no client for the provider.
	ErrNoClient = errors.New("tenant connections: no client for the provider")
	// ErrReturnURL means the client does not list the return URL's origin.
	ErrReturnURL = errors.New("tenant connections: return URL origin is not registered")
	// ErrLinkUsed means a sign-in is unknown, used, expired or belongs to
	// another browser. It deliberately does not say which.
	ErrLinkUsed = errors.New("tenant connections: the sign-in is no longer valid")
)

// LimitError reports an account limit.
type LimitError struct {
	Limit         string
	Max, Observed int
}

func (e *LimitError) Error() string { return fmt.Sprintf("%s is %d", e.Limit, e.Max) }

// Store reads and writes the tables.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

// New returns a store on pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

// Digest is how a link, a state or a browser cookie is stored.
func Digest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Client is a seller's OAuth client. Its secret is never read back.
type Client struct {
	ID, TenantID, Provider, DisplayName, ClientID string
	HasSecret                                     bool
	ReturnOrigins                                 []string
	CreatedAt, UpdatedAt                          time.Time
}

// NewClient is a client to register. TenantID empty serves every tenant.
// DisplayName is the seller, as its customers know it.
type NewClient struct {
	TenantID, Provider, DisplayName, ClientID string
	SecretSealed                              []byte
	ReturnOrigins                             []string
}

// CreateClient registers a client, up to limit for the account.
func (s *Store) CreateClient(ctx context.Context, accountID string, in NewClient, limit int) (Client, error) {
	out := Client{TenantID: in.TenantID, Provider: in.Provider, DisplayName: in.DisplayName, ClientID: in.ClientID, HasSecret: len(in.SecretSealed) > 0, ReturnOrigins: in.ReturnOrigins}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lock(ctx, tx, accountID); err != nil {
			return err
		}
		if in.TenantID != "" {
			if _, err := s.tenant(ctx, tx, accountID, in.TenantID); err != nil {
				return err
			}
		}
		n, err := s.q.CountClients(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("count oauth clients: %w", err)
		}
		if int(n) >= limit {
			return &LimitError{Limit: "OAuthClientsPerAccount", Max: limit, Observed: int(n) + 1}
		}
		row, err := s.q.InsertClient(ctx, tx, sqlc.InsertClientParams{AccountID: accountID, TenantID: optional(in.TenantID),
			Provider: in.Provider, DisplayName: in.DisplayName, ClientID: in.ClientID, ClientSecretSealed: in.SecretSealed, ReturnOrigins: in.ReturnOrigins})
		if unique(err) {
			return ErrClientExists
		}
		if err != nil {
			return fmt.Errorf("insert oauth client: %w", err)
		}
		out.ID, out.CreatedAt, out.UpdatedAt = row.ID, row.CreatedAt.Time, row.UpdatedAt.Time
		return nil
	})
	if err != nil {
		return Client{}, err
	}
	return out, nil
}

// Clients lists the account's clients.
func (s *Store) Clients(ctx context.Context, accountID string) ([]Client, error) {
	rows, err := s.q.ListClients(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list oauth clients: %w", err)
	}
	out := make([]Client, 0, len(rows))
	for _, r := range rows {
		out = append(out, Client{ID: r.ID, TenantID: r.TenantID, Provider: r.Provider, DisplayName: r.DisplayName, ClientID: r.ClientID, HasSecret: r.HasSecret,
			ReturnOrigins: r.ReturnOrigins, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time})
	}
	return out, nil
}

// DeleteClient removes a client no live connection uses.
func (s *Store) DeleteClient(ctx context.Context, accountID, id string) error {
	if uuid.Validate(id) != nil {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lock(ctx, tx, accountID); err != nil {
			return err
		}
		n, err := s.q.DeleteClientIfIdle(ctx, tx, sqlc.DeleteClientIfIdleParams{ID: id, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("delete oauth client: %w", err)
		}
		if n > 0 {
			return nil
		}
		exists, err := s.q.ClientExists(ctx, tx, sqlc.ClientExistsParams{ID: id, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("read oauth client: %w", err)
		}
		if exists {
			return ErrClientInUse
		}
		return ErrNotFound
	})
}

// Connection is one tenant's grant, without its tokens.
type Connection struct {
	ID, TenantID, Provider, State, Reason string
	Scopes                                []string
	ExpiresAt, ConnectedAt                *time.Time
	CreatedAt, UpdatedAt                  time.Time
}

// Start is a sign-in to open. Link is the secret in its URL.
type Start struct {
	TenantID, Provider, Link string
	ReturnURL, ReturnOrigin  string
	Scopes                   []string
	TTL                      time.Duration
	// HostedPage: the sign-in comes from Gregale's own page and returns to
	// it, so the client need not list the origin.
	HostedPage bool
}

// StartConnection records a pending connection and its single-use link.
func (s *Store) StartConnection(ctx context.Context, accountID string, in Start, limit int) (Connection, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lock(ctx, tx, accountID); err != nil {
			return err
		}
		status, err := s.tenant(ctx, tx, accountID, in.TenantID)
		if err != nil {
			return err
		}
		if status != "active" {
			return ErrTenantInactive
		}
		client, err := s.q.ClientForTenant(ctx, tx, sqlc.ClientForTenantParams{AccountID: accountID, Provider: in.Provider, TenantID: in.TenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoClient
		}
		if err != nil {
			return fmt.Errorf("read oauth client: %w", err)
		}
		if !in.HostedPage && !contains(client.ReturnOrigins, in.ReturnOrigin) {
			return ErrReturnURL
		}
		n, err := s.q.CountConnections(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("count connections: %w", err)
		}
		if int(n) >= limit {
			return &LimitError{Limit: "ConnectionsPerAccount", Max: limit, Observed: int(n) + 1}
		}
		id, err = s.q.InsertConnection(ctx, tx, sqlc.InsertConnectionParams{AccountID: accountID, TenantID: in.TenantID, ClientID: client.ID,
			Provider: in.Provider, Scopes: in.Scopes})
		if err != nil {
			return fmt.Errorf("insert connection: %w", err)
		}
		if err := s.q.InsertAttempt(ctx, tx, sqlc.InsertAttemptParams{ConnectionID: id, AccountID: accountID, LinkSha256: Digest(in.Link),
			ReturnUrl: in.ReturnURL, TtlSec: int32(in.TTL / time.Second)}); err != nil {
			return fmt.Errorf("insert sign-in: %w", err)
		}
		return nil
	})
	if err != nil {
		return Connection{}, err
	}
	return s.Connection(ctx, accountID, id)
}

// Connection reads one connection.
func (s *Store) Connection(ctx context.Context, accountID, id string) (Connection, error) {
	if uuid.Validate(id) != nil {
		return Connection{}, ErrNotFound
	}
	r, err := s.q.GetConnection(ctx, s.pool, sqlc.GetConnectionParams{ID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, ErrNotFound
	}
	if err != nil {
		return Connection{}, fmt.Errorf("read connection: %w", err)
	}
	return connection(sqlc.ListConnectionsRow(r)), nil
}

// Connections lists connections by ID after a cursor, of one tenant when
// tenantID is set.
func (s *Store) Connections(ctx context.Context, accountID, tenantID, after string, limit int) ([]Connection, error) {
	if after != "" && uuid.Validate(after) != nil || tenantID != "" && uuid.Validate(tenantID) != nil {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListConnections(ctx, s.pool, sqlc.ListConnectionsParams{AccountID: accountID, TenantID: optional(tenantID),
		After: after, PageSize: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	out := make([]Connection, 0, len(rows))
	for _, r := range rows {
		out = append(out, connection(r))
	}
	return out, nil
}

// Revoke ends a connection and wipes its tokens. Revoking twice succeeds.
func (s *Store) Revoke(ctx context.Context, accountID, id, reason string) (Connection, error) {
	if uuid.Validate(id) != nil {
		return Connection{}, ErrNotFound
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.Revoke(ctx, tx, sqlc.RevokeParams{ID: id, AccountID: accountID, Reason: reason})
		if err != nil || n == 0 {
			return err
		}
		return s.q.EndAttempt(ctx, tx, id)
	})
	if err != nil {
		return Connection{}, fmt.Errorf("revoke connection: %w", err)
	}
	return s.Connection(ctx, accountID, id)
}

// TenantConnections are the tenant's current connections, one per provider.
func (s *Store) TenantConnections(ctx context.Context, accountID, tenantID string) ([]Connection, error) {
	rows, err := s.q.LatestByProvider(ctx, s.pool, sqlc.LatestByProviderParams{AccountID: accountID, TenantID: tenantID})
	if err != nil {
		return nil, fmt.Errorf("list the tenant's connections: %w", err)
	}
	out := make([]Connection, 0, len(rows))
	for _, r := range rows {
		out = append(out, connection(sqlc.ListConnectionsRow(r)))
	}
	return out, nil
}

// RevokeAtProvider ends what the tenant has at a provider, or only its
// unfinished sign-ins, and returns how many ended.
func (s *Store) RevokeAtProvider(ctx context.Context, accountID, tenantID, provider, reason string, pendingOnly bool) (int, error) {
	ids, err := s.q.OpenAtProvider(ctx, s.pool, sqlc.OpenAtProviderParams{AccountID: accountID, TenantID: tenantID, Provider: provider, PendingOnly: pendingOnly})
	if err != nil {
		return 0, fmt.Errorf("list the tenant's connections: %w", err)
	}
	for i, id := range ids {
		if _, err := s.Revoke(ctx, accountID, id, reason); err != nil {
			return i, err
		}
	}
	return len(ids), nil
}

// SignIn is what the page behind a link shows and sends to the provider.
type SignIn struct {
	ConnectionID, Provider, SellerName, ClientID, TenantName, ReturnURL string
	Scopes                                                              []string
}

// OpenSignIn reads an unused link without using it up, so that a link
// preview or a mail scanner does not break it.
func (s *Store) OpenSignIn(ctx context.Context, link string) (SignIn, error) {
	r, err := s.q.OpenAttempt(ctx, s.pool, Digest(link))
	if errors.Is(err, pgx.ErrNoRows) {
		return SignIn{}, ErrLinkUsed
	}
	if err != nil {
		return SignIn{}, fmt.Errorf("read sign-in: %w", err)
	}
	return SignIn{ConnectionID: r.ConnectionID, Provider: r.Provider, SellerName: r.DisplayName, ClientID: r.ClientID, TenantName: r.TenantName,
		ReturnURL: r.ReturnUrl, Scopes: r.Scopes}, nil
}

// BeginSignIn uses the link up and binds the sign-in to one browser.
func (s *Store) BeginSignIn(ctx context.Context, link, state, browser string) error {
	n, err := s.q.BeginAuthorize(ctx, s.pool, sqlc.BeginAuthorizeParams{LinkSha256: Digest(link), StateSha256: text(Digest(state)), BrowserSha256: text(Digest(browser))})
	if err != nil {
		return fmt.Errorf("begin sign-in: %w", err)
	}
	if n == 0 {
		return ErrLinkUsed
	}
	return nil
}

// Returned says where a finished browser step goes.
type Returned struct{ ConnectionID, AccountID, ReturnURL string }

// ReceiveCode stores the provider's sealed answer for outboundd. It
// succeeds once, and only for the browser that began.
func (s *Store) ReceiveCode(ctx context.Context, state, browser string, sealed []byte) (Returned, error) {
	r, err := s.q.ReceiveCode(ctx, s.pool, sqlc.ReceiveCodeParams{StateSha256: text(Digest(state)), BrowserSha256: text(Digest(browser)), ExchangeSealed: sealed})
	if errors.Is(err, pgx.ErrNoRows) {
		return Returned{}, ErrLinkUsed
	}
	if err != nil {
		return Returned{}, fmt.Errorf("store sign-in code: %w", err)
	}
	return Returned{ConnectionID: r.ConnectionID, AccountID: r.AccountID, ReturnURL: r.ReturnUrl}, nil
}

// RefuseSignIn ends a sign-in the provider answered with an error.
func (s *Store) RefuseSignIn(ctx context.Context, state, browser, reason string) (Returned, error) {
	var out Returned
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.q.RefuseAttempt(ctx, tx, sqlc.RefuseAttemptParams{StateSha256: text(Digest(state)), BrowserSha256: text(Digest(browser))})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLinkUsed
		}
		if err != nil {
			return fmt.Errorf("refuse sign-in: %w", err)
		}
		out = Returned{ConnectionID: r.ConnectionID, AccountID: r.AccountID, ReturnURL: r.ReturnUrl}
		return s.q.FailPending(ctx, tx, sqlc.FailPendingParams{ID: r.ConnectionID, Reason: reason})
	})
	if err != nil {
		return Returned{}, err
	}
	return out, nil
}

// Exchange is a claimed sign-in. Its sealed fields open only in outboundd.
type Exchange struct {
	ConnectionID, LeaseID, AccountID, Provider, ClientID string
	Scopes                                               []string
	ClientSecretSealed, CodeSealed                       []byte
}

// ClaimExchange takes the next received code. Each is claimed once: when
// its outcome is lost the code may be spent, so ExpireSignIns ends it.
func (s *Store) ClaimExchange(ctx context.Context, lease time.Duration) (Exchange, bool, error) {
	id := uuid.NewString()
	r, err := s.q.ClaimExchange(ctx, s.pool, sqlc.ClaimExchangeParams{LeaseID: id, LeaseSec: int32(lease / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Exchange{}, false, nil
	}
	if err != nil {
		return Exchange{}, false, fmt.Errorf("claim sign-in: %w", err)
	}
	return Exchange{ConnectionID: r.ConnectionID, LeaseID: id, AccountID: r.AccountID, Provider: r.Provider, ClientID: r.ClientID,
		Scopes: r.Scopes, ClientSecretSealed: r.ClientSecretSealed, CodeSealed: r.ExchangeSealed}, true, nil
}

// FinishExchange stores the sealed tokens and makes the connection the
// tenant's live one, or, when reason is set, ends it. ErrLinkUsed means the
// connection was revoked or the lease lapsed: the tokens are not stored.
func (s *Store) FinishExchange(ctx context.Context, e Exchange, tokens []byte, expiresAt *time.Time, refreshable bool, reason string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockConnectionTenant(ctx, tx, e.ConnectionID); err != nil {
			return fmt.Errorf("lock tenant: %w", err)
		}
		n, err := s.q.FinishAttempt(ctx, tx, sqlc.FinishAttemptParams{ID: e.ConnectionID, LeaseID: e.LeaseID})
		if err != nil {
			return fmt.Errorf("finish sign-in: %w", err)
		}
		if n == 0 {
			return ErrLinkUsed
		}
		if reason != "" {
			return s.q.FailPending(ctx, tx, sqlc.FailPendingParams{ID: e.ConnectionID, Reason: reason})
		}
		if err := s.q.ReplaceLive(ctx, tx, e.ConnectionID); err != nil {
			return fmt.Errorf("replace connection: %w", err)
		}
		if n, err = s.q.Activate(ctx, tx, sqlc.ActivateParams{ID: e.ConnectionID, TokensSealed: tokens, ExpiresAt: timestamp(expiresAt), Refreshable: refreshable}); err != nil {
			return fmt.Errorf("activate connection: %w", err)
		}
		if n == 0 {
			return ErrLinkUsed
		}
		return nil
	})
}

// ExpireSignIns ends links nobody finished and exchanges whose outcome was
// lost, and returns how many of each.
func (s *Store) ExpireSignIns(ctx context.Context) (abandoned, uncertain int, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := s.q.ExpireAttempts(ctx, tx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			reason := "sign_in_expired"
			if r.Uncertain {
				reason = "exchange_uncertain"
				uncertain++
			} else {
				abandoned++
			}
			if err := s.q.FailPending(ctx, tx, sqlc.FailPendingParams{ID: r.ConnectionID, Reason: reason}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("expire sign-ins: %w", err)
	}
	return abandoned, uncertain, nil
}

// Live is the grant a run may use, with its sealed tokens.
type Live struct {
	ID           string
	Refreshing   bool
	Scopes       []string
	TokensSealed []byte
	Generation   int64
	ExpiresAt    *time.Time
}

// LiveConnection finds the tenant's grant at provider while the tenant and
// the account are active.
func (s *Store) LiveConnection(ctx context.Context, accountID, tenantID, provider string) (Live, bool, error) {
	if tenantID == "" {
		return Live{}, false, nil
	}
	r, err := s.q.LiveConnection(ctx, s.pool, sqlc.LiveConnectionParams{AccountID: accountID, TenantID: tenantID, Provider: provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return Live{}, false, nil
	}
	if err != nil {
		return Live{}, false, fmt.Errorf("read tenant connection: %w", err)
	}
	return Live{ID: r.ID, Refreshing: r.State == Refreshing, Scopes: r.Scopes, TokensSealed: r.TokensSealed, Generation: r.Generation,
		ExpiresAt: optionalTime(r.ExpiresAt)}, true, nil
}

func (s *Store) lock(ctx context.Context, tx pgx.Tx, accountID string) error {
	if _, err := s.q.LockAccount(ctx, tx, accountID); err != nil {
		return fmt.Errorf("lock account: %w", err)
	}
	return nil
}

func (s *Store) tenant(ctx context.Context, tx pgx.Tx, accountID, tenantID string) (string, error) {
	if uuid.Validate(tenantID) != nil {
		return "", ErrTenantNotFound
	}
	status, err := s.q.TenantStatus(ctx, tx, sqlc.TenantStatusParams{TenantID: tenantID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrTenantNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read tenant: %w", err)
	}
	return status, nil
}

func connection(r sqlc.ListConnectionsRow) Connection {
	return Connection{ID: r.ID, TenantID: r.TenantID, Provider: r.Provider, State: r.State, Reason: r.Reason, Scopes: r.Scopes,
		ExpiresAt: optionalTime(r.ExpiresAt), ConnectedAt: optionalTime(r.ConnectedAt), CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}
}

func contains(origins []string, origin string) bool {
	for _, o := range origins {
		if o == origin {
			return true
		}
	}
	return false
}

func unique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

func optional(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func timestamp(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func optionalTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}
