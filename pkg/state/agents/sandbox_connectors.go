package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxConnectorExists refuses a second connector of the same name.
var ErrSandboxConnectorExists = errors.New("agents: a sandbox connector of that name exists")

// SandboxConnectorError is a connector a session may not name.
type SandboxConnectorError struct{ Connector string }

func (e *SandboxConnectorError) Error() string {
	return fmt.Sprintf("there is no sandbox connector %q", e.Connector)
}

// SandboxConnector is a registered connector (ADR-20261226073706).
type SandboxConnector struct {
	ID, AccountID, Name string
	CreatedAt           time.Time
}

// CreateSandboxConnector registers a connector within the plan's count.
func (s *Store) CreateSandboxConnector(ctx context.Context, accountID, name string, tokenSHA256 []byte, limit int) (SandboxConnector, error) {
	var out SandboxConnector
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.CountSandboxConnectors(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("count sandbox connectors: %w", err)
		}
		if int(n) >= limit {
			return &LimitError{Limit: "SandboxConnectorsMax", Max: limit, Observed: int(n)}
		}
		row, err := s.q.CreateSandboxConnector(ctx, tx, sqlc.CreateSandboxConnectorParams{AccountID: accountID, Name: name, TokenSha256: tokenSHA256})
		if isUniqueViolation(err) {
			return ErrSandboxConnectorExists
		}
		if err != nil {
			return fmt.Errorf("create sandbox connector: %w", err)
		}
		out = SandboxConnector{ID: row.ID, AccountID: accountID, Name: row.Name, CreatedAt: row.CreatedAt.Time.UTC()}
		return nil
	})
	return out, err
}

// SandboxConnectors lists an account's connectors by name.
func (s *Store) SandboxConnectors(ctx context.Context, accountID string) ([]SandboxConnector, error) {
	rows, err := s.q.ListSandboxConnectors(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list sandbox connectors: %w", err)
	}
	out := make([]SandboxConnector, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxConnector{ID: r.ID, AccountID: accountID, Name: r.Name, CreatedAt: r.CreatedAt.Time.UTC()})
	}
	return out, nil
}

// DeleteSandboxConnector removes a connector and every session's access to it.
func (s *Store) DeleteSandboxConnector(ctx context.Context, accountID, name string) error {
	n, err := s.q.DeleteSandboxConnector(ctx, s.pool, sqlc.DeleteSandboxConnectorParams{AccountID: accountID, Name: name})
	if err != nil {
		return fmt.Errorf("delete sandbox connector: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SandboxConnectorByToken is the connector a token's digest opens, while its
// account may use it.
func (s *Store) SandboxConnectorByToken(ctx context.Context, tokenSHA256 []byte) (SandboxConnector, error) {
	row, err := s.q.SandboxConnectorByToken(ctx, s.pool, tokenSHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxConnector{}, ErrNotFound
	}
	if err != nil {
		return SandboxConnector{}, fmt.Errorf("read sandbox connector: %w", err)
	}
	return SandboxConnector{ID: row.ID, AccountID: row.AccountID}, nil
}

// insertSandboxServices stores the connectors' services a new session may
// reach, within the account's lock.
func (s *Store) insertSandboxServices(ctx context.Context, tx pgx.Tx, a SandboxAdmission, id string) error {
	for _, c := range a.Private.Connectors {
		for _, service := range c.Services {
			n, err := s.q.InsertSandboxPrivateService(ctx, tx, sqlc.InsertSandboxPrivateServiceParams{SessionID: id, Service: service,
				IssuerKeyID: a.CLIAppIssuerKeyID, IssuedByAccountSession: a.CLIAppIssuerKeyID == "", AccountID: a.AccountID, Connector: c.Connector})
			if err != nil {
				return fmt.Errorf("grant sandbox connector service: %w", err)
			}
			if n == 0 {
				return &SandboxConnectorError{Connector: c.Connector}
			}
		}
	}
	return nil
}

// sandboxServices reads the connectors' services a session may reach.
func (s *Store) sandboxServices(ctx context.Context, db sqlc.DBTX, id string) ([]api.SandboxPrivateConnector, error) {
	rows, err := s.q.SandboxPrivateServices(ctx, db, id)
	if err != nil {
		return nil, fmt.Errorf("read sandbox connector services: %w", err)
	}
	var out []api.SandboxPrivateConnector
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].Connector != r.Connector {
			out = append(out, api.SandboxPrivateConnector{Connector: r.Connector})
		}
		last := &out[len(out)-1]
		last.Services = append(last.Services, r.Service)
		last.Hosts = append(last.Hosts, api.SandboxConnectorHost(r.Service, r.Connector))
	}
	return out, nil
}

// AuthorizeSandboxConnectorDial writes a ticket for one connection of d's
// session to d's service. ErrNotFound means the session may not make it.
func (s *Store) AuthorizeSandboxConnectorDial(ctx context.Context, d SandboxPrivateDial, ticketSHA256 []byte) error {
	if !isUUID(d.SandboxID) || !isUUID(d.AccountID) {
		return ErrNotFound
	}
	if err := s.q.PruneSandboxConnectorDials(ctx, s.pool); err != nil {
		return fmt.Errorf("prune sandbox connector tickets: %w", err)
	}
	n, err := s.q.AuthorizeSandboxConnectorDial(ctx, s.pool, sqlc.AuthorizeSandboxConnectorDialParams{TicketSha256: ticketSHA256,
		TtlSec: api.SandboxConnectorTicketTTLSec, Connector: d.Connector, Service: d.Service, SessionID: d.SandboxID, AccountID: d.AccountID,
		NodeID: d.NodeID, InstanceID: d.Instance})
	if err != nil {
		return fmt.Errorf("authorize sandbox connector dial: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SandboxConnectorDial is what an unexpired ticket allows: one connection of a
// session, or of a hosted agent run.
type SandboxConnectorDial struct {
	ConnectorID, AccountID, SandboxID, AgentRunID, Service string
	ExpiresAt                                              time.Time
}

// SandboxConnectorDialByTicket reads a ticket that has not expired.
func (s *Store) SandboxConnectorDialByTicket(ctx context.Context, ticketSHA256 []byte) (SandboxConnectorDial, error) {
	row, err := s.q.SandboxConnectorDialByTicket(ctx, s.pool, ticketSHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxConnectorDial{}, ErrNotFound
	}
	if err != nil {
		return SandboxConnectorDial{}, fmt.Errorf("read sandbox connector ticket: %w", err)
	}
	return SandboxConnectorDial{ConnectorID: row.ConnectorID, AccountID: row.AccountID, SandboxID: row.SandboxID, AgentRunID: row.AgentRunID, Service: row.Service,
		ExpiresAt: row.ExpiresAt.Time}, nil
}
