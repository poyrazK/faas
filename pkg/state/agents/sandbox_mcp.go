package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxMCPIntegrationError: a session's mcp names an integration its
// gateway cannot call for the account.
type SandboxMCPIntegrationError struct{ Server, Integration string }

func (e *SandboxMCPIntegrationError) Error() string {
	return "sandbox mcp server " + e.Server + " names an unusable integration"
}

// SandboxMCPCaller is the session a gateway connection is from, as vmmd
// signed it (ADR-20261231093237).
type SandboxMCPCaller struct{ AccountID, SandboxID, InstanceID string }

// SandboxMCPGrant is what a live session may call.
type SandboxMCPGrant struct {
	MCP      api.SandboxMCP
	Plan     api.Plan
	TenantID string
}

// insertSandboxMCP stores a new session's MCP servers within the admission's
// transaction.
func (s *Store) insertSandboxMCP(ctx context.Context, tx pgx.Tx, a SandboxAdmission, id string) error {
	if a.MCP == nil {
		return nil
	}
	for _, server := range a.MCP.Servers {
		row, err := s.q.AgentConnectionIntegration(ctx, tx, sqlc.AgentConnectionIntegrationParams{ID: server.Integration, AccountID: a.AccountID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("check sandbox mcp integration: %w", err)
		}
		route := routepolicy.Policy{AllowedMethods: row.AllowedMethods, AllowedPathPrefixes: row.AllowedPathPrefixes}
		if err != nil || !route.AllowsRequest(http.MethodPost, server.Path) {
			return &SandboxMCPIntegrationError{Server: server.Name, Integration: server.Integration}
		}
	}
	servers, err := json.Marshal(a.MCP.Servers)
	if err != nil {
		return fmt.Errorf("encode sandbox mcp servers: %w", err)
	}
	if err := s.q.InsertSandboxMCPGrant(ctx, tx, sqlc.InsertSandboxMCPGrantParams{SessionID: id, Servers: servers,
		CallsPerDay: int32(a.MCP.CallsPerDay), IssuerKeyID: a.CLIAppIssuerKeyID, IssuedByAccountSession: a.CLIAppIssuerKeyID == ""}); err != nil {
		return fmt.Errorf("grant sandbox mcp servers: %w", err)
	}
	return nil
}

// sandboxMCP reads a session's MCP servers, nil for none.
func (s *Store) sandboxMCP(ctx context.Context, db sqlc.DBTX, id string) (*api.SandboxMCP, error) {
	row, err := s.q.SandboxMCPGrant(ctx, db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sandbox mcp servers: %w", err)
	}
	out, err := sandboxMCPFrom(row.Servers, row.CallsPerDay)
	return &out, err
}

func sandboxMCPFrom(servers []byte, callsPerDay int32) (api.SandboxMCP, error) {
	out := api.SandboxMCP{CallsPerDay: int(callsPerDay)}
	if err := json.Unmarshal(servers, &out.Servers); err != nil {
		return api.SandboxMCP{}, fmt.Errorf("decode sandbox mcp servers: %w", err)
	}
	return out, nil
}

// LiveSandboxMCP reads what the caller may call now; false when the session
// is over or moved, or the key that allowed it no longer may.
func (s *Store) LiveSandboxMCP(ctx context.Context, c SandboxMCPCaller) (SandboxMCPGrant, bool, error) {
	if !isUUID(c.AccountID) || !isUUID(c.SandboxID) || c.InstanceID == "" {
		return SandboxMCPGrant{}, false, nil
	}
	row, err := s.q.LiveSandboxMCPGrant(ctx, s.pool, sqlc.LiveSandboxMCPGrantParams{SessionID: c.SandboxID, AccountID: c.AccountID, InstanceID: c.InstanceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxMCPGrant{}, false, nil
	}
	if err != nil {
		return SandboxMCPGrant{}, false, fmt.Errorf("read live sandbox mcp servers: %w", err)
	}
	mcp, err := sandboxMCPFrom(row.Servers, row.CallsPerDay)
	if err != nil {
		return SandboxMCPGrant{}, false, err
	}
	return SandboxMCPGrant{MCP: mcp, Plan: api.Plan(row.Plan), TenantID: row.TenantID}, true, nil
}

// ReserveSandboxMCPCall counts one call unless the session already made
// budget calls in this UTC day.
func (s *Store) ReserveSandboxMCPCall(ctx context.Context, sandboxID string, budget int) (bool, error) {
	if !isUUID(sandboxID) || budget < 1 {
		return false, nil
	}
	n, err := s.q.ReserveSandboxMCPCall(ctx, s.pool, sqlc.ReserveSandboxMCPCallParams{SessionID: sandboxID, Budget: int32(budget)})
	if err != nil {
		return false, fmt.Errorf("reserve sandbox mcp call: %w", err)
	}
	return n == 1, nil
}

// CountRefusedSandboxMCPCall counts a call the gateway refused.
func (s *Store) CountRefusedSandboxMCPCall(ctx context.Context, sandboxID string) error {
	if !isUUID(sandboxID) {
		return nil
	}
	if err := s.q.CountRefusedSandboxMCPCall(ctx, s.pool, sandboxID); err != nil {
		return fmt.Errorf("count refused sandbox mcp call: %w", err)
	}
	return nil
}
