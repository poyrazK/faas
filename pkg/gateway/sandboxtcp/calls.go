package sandboxtcp

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RouteStore reads where a session runs.
type RouteStore interface {
	PreviewRoute(ctx context.Context, sandboxID string) (agentstore.SandboxPreviewRoute, error)
}

// NewCalls keeps calls through a move of their session (ADR-20270101150000
// §5), finding it again in store. A call's caller was admitted when it began,
// so only the session's end stops it.
func NewCalls(nodes Nodes, store RouteStore) *sandboxstream.Calls {
	return &sandboxstream.Calls{Nodes: nodes, Locate: func(ctx context.Context, sandboxID string) (nodeID, instanceID string, err error) {
		ctx, cancel := context.WithTimeout(ctx, storeReadTimeout)
		defer cancel()
		r, err := store.PreviewRoute(ctx, sandboxID)
		switch {
		case errors.Is(err, agentstore.ErrNotFound) || err == nil && agentstore.SandboxTerminal(r.State):
			return "", "", sandboxstream.ErrGone
		case err != nil:
			return "", "", err
		case r.State != agentstore.SandboxReady && r.State != agentstore.SandboxFrozen:
			return "", "", nil
		}
		return r.NodeID, r.InstanceID, nil
	}}
}
