package agents

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SandboxTCPEdgeStore is the two reads gatewayd-public makes to serve
// sandbox sessions' public TCP ports (ADR-20261027090013 item 17), and
// nothing else. It wraps a Store without exposing it: the edge daemon
// converts only this type to an interface, so the linker keeps only these
// methods, and an unrelated agents-store change does not change the edge
// binary (docs/adr/20261021092138-edge-store-blast-radius.md).
type SandboxTCPEdgeStore struct {
	store *Store
}

// NewSandboxTCPEdgeStore returns the edge reads over pool.
func NewSandboxTCPEdgeStore(pool *pgxpool.Pool) *SandboxTCPEdgeStore {
	return &SandboxTCPEdgeStore{store: New(pool)}
}

// SandboxTCPListeners lists live sessions' public TCP ports.
func (s *SandboxTCPEdgeStore) SandboxTCPListeners(ctx context.Context) ([]SandboxTCPListener, error) {
	return s.store.SandboxTCPListeners(ctx)
}

// PreviewRoute reads a session's route. ErrNotFound: no such session.
func (s *SandboxTCPEdgeStore) PreviewRoute(ctx context.Context, sandboxID string) (SandboxPreviewRoute, error) {
	return s.store.PreviewRoute(ctx, sandboxID)
}
