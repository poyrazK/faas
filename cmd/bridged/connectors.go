package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// relayHandler sends a request to the relay that owns its path. A nil one is
// switched off.
type relayHandler struct{ dev, connectors http.Handler }

func (h *relayHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	next := h.dev
	if sandboxconnector.Handles(r.URL.Path) {
		next = h.connectors
	}
	if next == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Relay unavailable", "this relay is not switched on"))
		return
	}
	next.ServeHTTP(w, r)
}

// connectorStore reads connectors and tickets for the relay.
type connectorStore struct{ store *agentstore.Store }

func (s connectorStore) ConnectorByToken(ctx context.Context, digest []byte) (sandboxconnector.Connector, error) {
	c, err := s.store.SandboxConnectorByToken(ctx, digest)
	return sandboxconnector.Connector{ID: c.ID, AccountID: c.AccountID}, unauthorized(err)
}

func (s connectorStore) DialByTicket(ctx context.Context, digest []byte) (sandboxconnector.Dial, error) {
	d, err := s.store.SandboxConnectorDialByTicket(ctx, digest)
	return sandboxconnector.Dial{ConnectorID: d.ConnectorID, AccountID: d.AccountID, SandboxID: d.SandboxID, AgentRunID: d.AgentRunID, Service: d.Service,
		ExpiresAt: d.ExpiresAt}, unauthorized(err)
}

func unauthorized(err error) error {
	if errors.Is(err, agentstore.ErrNotFound) {
		return sandboxconnector.ErrUnauthorized
	}
	return err
}
