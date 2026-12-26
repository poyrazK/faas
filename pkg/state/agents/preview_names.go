package agents

// Chosen names of exposed ports on a customer's preview domain
// (ADR-20261225220552 §6), such as demo.preview.example.com. A name goes with
// its port; one an ended session still has is free for the next claim.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrPreviewDomainUnverified: the account holds no such verified domain.
var ErrPreviewDomainUnverified = errors.New("agents: no such verified sandbox preview domain")

// PreviewNameTakenError names the live port that has a chosen name.
type PreviewNameTakenError struct {
	Hostname, SandboxID string
	Port                int
}

func (e *PreviewNameTakenError) Error() string {
	return fmt.Sprintf("agents: %s belongs to port %d of sandbox %s", e.Hostname, e.Port, e.SandboxID)
}

// setPortHostname applies WithPortHostname and returns the name the port has.
func (s *Store) setPortHostname(ctx context.Context, tx pgx.Tx, accountID, sandboxID string, port int, host *string) (string, error) {
	current, err := s.q.GetSandboxPortPreviewName(ctx, tx, sqlc.GetSandboxPortPreviewNameParams{SandboxID: sandboxID, Port: int32(port)})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("read sandbox preview name: %w", err)
	}
	if host == nil || (*host == current && current == "") {
		return current, nil
	}
	if err := s.q.ReleaseSandboxPreviewName(ctx, tx, sqlc.ReleaseSandboxPreviewNameParams{SandboxID: sandboxID, Port: int32(port)}); err != nil {
		return "", fmt.Errorf("release sandbox preview name: %w", err)
	}
	if *host == "" {
		return "", nil
	}
	label, domain, _ := strings.Cut(*host, ".")
	n, err := s.q.ClaimSandboxPreviewName(ctx, tx, sqlc.ClaimSandboxPreviewNameParams{Label: label, SandboxID: sandboxID, Port: int32(port),
		AccountID: accountID, Domain: domain})
	if err != nil {
		return "", fmt.Errorf("claim sandbox preview name: %w", err)
	}
	if n == 1 {
		return *host, nil
	}
	holder, err := s.q.GetSandboxPreviewNameHolder(ctx, tx, sqlc.GetSandboxPreviewNameHolderParams{AccountID: accountID, Domain: domain, Label: label})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrPreviewDomainUnverified
	}
	if err != nil {
		return "", fmt.Errorf("read sandbox preview name holder: %w", err)
	}
	return "", &PreviewNameTakenError{Hostname: *host, SandboxID: holder.SandboxID, Port: int(holder.Port)}
}

// PreviewNameDomains lists every verified domain that has chosen names, for
// gateways: only a host right under one of them can be a chosen name.
func (s *Store) PreviewNameDomains(ctx context.Context) ([]string, error) {
	list, err := s.q.ListSandboxPreviewNameDomains(ctx, s.pool)
	if err != nil {
		return nil, fmt.Errorf("list sandbox preview name domains: %w", err)
	}
	return list, nil
}

// PreviewName reads which port a chosen name on a verified domain belongs to.
// ErrNotFound: none.
func (s *Store) PreviewName(ctx context.Context, label, domain string) (sandboxID string, port int, err error) {
	row, err := s.q.GetSandboxPreviewName(ctx, s.pool, sqlc.GetSandboxPreviewNameParams{Domain: domain, Label: label})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	if err != nil {
		return "", 0, fmt.Errorf("read sandbox preview name: %w", err)
	}
	return row.SandboxID, int(row.Port), nil
}
