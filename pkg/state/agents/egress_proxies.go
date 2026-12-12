package agents

// Customer egress proxies (ADR-20261202083459 §1): a paid account's own
// HTTP(S) proxies that web sandbox sessions may leave through. apid writes
// them; the URL is sealed before it reaches the store, which keeps only its
// host in clear.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrEgressProxyExists refuses a second proxy of the same name.
var ErrEgressProxyExists = errors.New("agents: an egress proxy of that name exists")

// ErrEgressProxyInUse refuses deleting a proxy a session not yet ended
// names.
var ErrEgressProxyInUse = errors.New("agents: a session that has not ended uses this egress proxy")

// ErrEgressProxyGone refuses admitting a session whose proxy was deleted
// after apid resolved its name.
var ErrEgressProxyGone = errors.New("agents: the session's egress proxy was deleted")

// EgressProxy is a registered proxy, without its URL.
type EgressProxy struct {
	ID            string
	Name          string
	Host          string
	Port          int
	Scheme        string
	AUPAcceptedBy string
	AUPAcceptedAt time.Time
	CreatedAt     time.Time
	// Country is the ISO 3166-1 country the proxy exits in, or empty
	// (ADR-20261204171327 §2).
	Country string
}

// EgressProxyRef is what admission reads of a named proxy.
type EgressProxyRef struct {
	ID      string
	Country string
}

// NewEgressProxy is a proxy to register: its URL already sealed, bound to
// ID.
type NewEgressProxy struct {
	ID            string
	AccountID     string
	Name          string
	Host          string
	Port          int
	Scheme        string
	SealedURL     []byte
	AUPAcceptedBy string
	// Country is the country the proxy exits in, or empty.
	Country string
	// Max is the plan's SandboxEgressProxiesMax.
	Max int
}

// CreateEgressProxy registers a proxy within the plan's count.
func (s *Store) CreateEgressProxy(ctx context.Context, p NewEgressProxy) (EgressProxy, error) {
	var out EgressProxy
	err := s.locked(ctx, p.AccountID, func(tx pgx.Tx) error {
		n, err := s.q.CountSandboxEgressProxies(ctx, tx, p.AccountID)
		if err != nil {
			return fmt.Errorf("count egress proxies: %w", err)
		}
		if int(n) >= p.Max {
			return &LimitError{Limit: "SandboxEgressProxiesMax", Max: p.Max, Observed: int(n)}
		}
		row, err := s.q.CreateSandboxEgressProxy(ctx, tx, sqlc.CreateSandboxEgressProxyParams{ID: p.ID, AccountID: p.AccountID,
			Name: p.Name, Host: p.Host, Port: int32(p.Port), Scheme: p.Scheme, SealedUrl: p.SealedURL, AupAcceptedBy: p.AUPAcceptedBy,
			Country: optText(p.Country)})
		if isUniqueViolation(err) {
			return ErrEgressProxyExists
		}
		if err != nil {
			return fmt.Errorf("create egress proxy: %w", err)
		}
		out = EgressProxy{ID: row.ID, Name: row.Name, Host: row.Host, Port: int(row.Port), Scheme: row.Scheme,
			AUPAcceptedBy: row.AupAcceptedBy, AUPAcceptedAt: row.AupAcceptedAt.Time.UTC(), CreatedAt: row.CreatedAt.Time.UTC(),
			Country: row.Country}
		return nil
	})
	return out, err
}

// EgressProxies lists an account's proxies by name.
func (s *Store) EgressProxies(ctx context.Context, accountID string) ([]EgressProxy, error) {
	rows, err := s.q.ListSandboxEgressProxies(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list egress proxies: %w", err)
	}
	out := make([]EgressProxy, 0, len(rows))
	for _, r := range rows {
		out = append(out, EgressProxy{ID: r.ID, Name: r.Name, Host: r.Host, Port: int(r.Port), Scheme: r.Scheme,
			AUPAcceptedBy: r.AupAcceptedBy, AUPAcceptedAt: r.AupAcceptedAt.Time.UTC(), CreatedAt: r.CreatedAt.Time.UTC(),
			Country: r.Country})
	}
	return out, nil
}

// EgressProxyRef is the id and country of the account's proxy called name.
func (s *Store) EgressProxyRef(ctx context.Context, accountID, name string) (EgressProxyRef, error) {
	row, err := s.q.SandboxEgressProxyIDByName(ctx, s.pool, sqlc.SandboxEgressProxyIDByNameParams{AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return EgressProxyRef{}, ErrNotFound
	}
	if err != nil {
		return EgressProxyRef{}, fmt.Errorf("find egress proxy: %w", err)
	}
	return EgressProxyRef{ID: row.ID, Country: row.Country}, nil
}

// DeleteEgressProxy removes a proxy no live session names.
func (s *Store) DeleteEgressProxy(ctx context.Context, accountID, name string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.DeleteSandboxEgressProxy(ctx, tx, sqlc.DeleteSandboxEgressProxyParams{AccountID: accountID, Name: name})
		if err != nil {
			return fmt.Errorf("delete egress proxy: %w", err)
		}
		if n == 1 {
			return nil
		}
		inUse, err := s.q.SandboxEgressProxyInUse(ctx, tx, sqlc.SandboxEgressProxyInUseParams{AccountID: accountID, Name: name})
		if err != nil {
			return fmt.Errorf("check egress proxy: %w", err)
		}
		if inUse {
			return ErrEgressProxyInUse
		}
		return ErrNotFound
	})
}
