package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// packagesJSON is a session's package rules as stored: NULL for none.
func packagesJSON(p *api.SandboxPackages) ([]byte, error) {
	if p == nil {
		return nil, nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode sandbox package rules: %w", err)
	}
	return b, nil
}

// SandboxPackagePolicy reads the account's package rules
// (ADR-20270101150000); an account without any has the empty ones.
func (s *Store) SandboxPackagePolicy(ctx context.Context, accountID string) (api.SandboxPackages, error) {
	var p api.SandboxPackages
	b, err := s.q.GetSandboxPackagePolicy(ctx, s.pool, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, fmt.Errorf("read sandbox package policy: %w", err)
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("decode sandbox package policy: %w", err)
	}
	return p, nil
}

// PutSandboxPackagePolicy replaces the account's package rules. Sessions
// already admitted keep theirs.
func (s *Store) PutSandboxPackagePolicy(ctx context.Context, accountID string, p api.SandboxPackages) error {
	b, err := packagesJSON(&p)
	if err != nil {
		return err
	}
	if err := s.q.PutSandboxPackagePolicy(ctx, s.pool, sqlc.PutSandboxPackagePolicyParams{AccountID: accountID, Policy: b}); err != nil {
		return fmt.Errorf("put sandbox package policy: %w", err)
	}
	return nil
}
