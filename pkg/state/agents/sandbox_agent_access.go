package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxInfoDomainsMax bounds the refused hosts SandboxInfo returns.
const SandboxInfoDomainsMax = 20

// SandboxInfo is what a live session may read about itself
// (ADR-20270101160500 §2).
type SandboxInfo struct {
	Kind, Preset, NetworkMode string
	RAMMB, VCPU, VolumeGB     int
	ExpiresAt                 time.Time
	IdleTimeoutSec            int
	Docker, Briefing          bool
	SelfService               []string
	EgressAllow, EgressDeny   []string
	MCPServers                []string
	PrivatePorts, PublicPorts []int32
	// RefusedDomains are hosts the session asked for and was refused, newest
	// first. The session chose the names, so they are untrusted text.
	RefusedDomains []string
}

// SandboxInfo reads the session placed on this node as this instance, and
// ErrNotFound for any other.
func (s *Store) SandboxInfo(ctx context.Context, accountID, sandboxID, nodeID, instance string) (SandboxInfo, error) {
	if !isUUID(accountID) || !isUUID(sandboxID) {
		return SandboxInfo{}, ErrNotFound
	}
	row, err := s.q.ResolveSandboxInfo(ctx, s.pool, sqlc.ResolveSandboxInfoParams{MaxDomains: SandboxInfoDomainsMax,
		SessionID: sandboxID, AccountID: accountID, NodeID: nodeID, InstanceID: instance})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxInfo{}, ErrNotFound
	}
	if err != nil {
		return SandboxInfo{}, fmt.Errorf("resolve sandbox info: %w", err)
	}
	out := SandboxInfo{Kind: row.Kind, Preset: row.Preset, NetworkMode: row.NetworkMode, RAMMB: int(row.RamMb), VCPU: int(row.Vcpu),
		VolumeGB: int(row.VolumeGb), ExpiresAt: row.ExpiresAt.Time, IdleTimeoutSec: int(row.IdleTimeoutSec), Docker: row.Docker,
		Briefing: row.Briefing, SelfService: row.SelfService, EgressAllow: row.EgressAllow, EgressDeny: row.EgressDeny,
		PrivatePorts: row.PrivatePorts, PublicPorts: row.PublicPorts, RefusedDomains: row.RefusedDomains}
	if err := json.Unmarshal(row.McpServers, &out.MCPServers); err != nil {
		return SandboxInfo{}, fmt.Errorf("decode sandbox mcp server names: %w", err)
	}
	return out, nil
}

// insertSandboxAgentAccess stores a new session's briefing and self-service
// choices within the admission's transaction.
func (s *Store) insertSandboxAgentAccess(ctx context.Context, tx pgx.Tx, a SandboxAdmission, id string) error {
	if !a.Briefing && len(a.SelfService) == 0 {
		return nil
	}
	if err := s.q.InsertSandboxAgentAccess(ctx, tx, sqlc.InsertSandboxAgentAccessParams{SessionID: id, Briefing: a.Briefing,
		SelfService: append([]string{}, a.SelfService...), IssuerKeyID: a.SelfServiceIssuerKeyID,
		IssuedByAccountSession: a.SelfServiceIssuerKeyID == ""}); err != nil {
		return fmt.Errorf("store sandbox agent access: %w", err)
	}
	return nil
}

// sandboxAgentAccess reads a session's briefing and self-service choices.
func (s *Store) sandboxAgentAccess(ctx context.Context, db sqlc.DBTX, id string) (bool, []string, error) {
	row, err := s.q.SandboxAgentAccess(ctx, db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("read sandbox agent access: %w", err)
	}
	return row.Briefing, row.SelfService, nil
}

// LiveSandboxSelfService reads what the caller may do to its own session
// now; false when the session is over or moved, was allowed nothing, or the
// key that allowed it no longer may.
func (s *Store) LiveSandboxSelfService(ctx context.Context, c SandboxMCPCaller) ([]string, bool, error) {
	if !isUUID(c.AccountID) || !isUUID(c.SandboxID) || c.InstanceID == "" {
		return nil, false, nil
	}
	actions, err := s.q.LiveSandboxSelfService(ctx, s.pool, sqlc.LiveSandboxSelfServiceParams{SessionID: c.SandboxID,
		AccountID: c.AccountID, InstanceID: c.InstanceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read live sandbox self-service: %w", err)
	}
	return actions, true, nil
}
