package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxpreview"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// newSandboxDataHandler serves sandbox session data-plane calls
// (ADR-20261027090013 §4), verifying session tokens with apid's public keys.
// Nil without a verifier or node cache. Until the first keys arrive every
// token is refused like an absent route.
func newSandboxDataHandler(deps runDeps, tokens *sandboxtoken.Verifier, log *slog.Logger) http.Handler {
	if deps.nodeCache == nil || tokens == nil {
		return nil
	}
	h := &sandboxdata.Handler{Tokens: tokens, Nodes: deps.nodeCache.cache, Log: log}
	if deps.pool != nil {
		h.Sessions = sandboxSessions{store: agentstore.New(deps.pool)}
	}
	mux := http.NewServeMux()
	h.Routes(mux)
	return mux
}

// sandboxSessions reads a session's placement and asks for its resume, for
// the implicit resume of a paused session (ADR-20261122132055 §1). Calls
// read it only when their token does not reach a running VM.
type sandboxSessions struct{ store *agentstore.Store }

func (s sandboxSessions) SandboxPlacement(ctx context.Context, accountID, sandboxID string) (sandboxdata.Placement, error) {
	sb, err := s.store.Sandbox(ctx, accountID, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return sandboxdata.Placement{}, sandboxdata.ErrSessionNotFound
	}
	if err != nil {
		return sandboxdata.Placement{}, err
	}
	return sandboxdata.Placement{State: sb.State, NodeID: sb.NodeID, InstanceID: sb.InstanceID}, nil
}

func (s sandboxSessions) ResumeSandbox(ctx context.Context, accountID, sandboxID string) error {
	_, err := s.store.ResumeSandbox(ctx, accountID, sandboxID)
	switch {
	case errors.Is(err, agentstore.ErrNotFound), errors.Is(err, agentstore.ErrSandboxNotPausable):
		return sandboxdata.ErrSessionNotFound
	case errors.Is(err, agentstore.ErrSandboxPlanNoPersistent):
		// The session stays paused with its capture, so an upgrade resumes it.
		return api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached",
			"the account's plan has no persistent sandbox sessions; upgrade to resume this one").WithLimit(0, 1)
	}
	return err
}

// sandboxDataCarveOut routes sandbox data-plane paths to their handler ahead
// of the apid loopback proxy.
type sandboxDataCarveOut struct {
	sandbox http.Handler
	next    http.Handler
}

func (c sandboxDataCarveOut) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.sandbox != nil && api.IsSandboxDataPath(r.URL.Path) {
		c.sandbox.ServeHTTP(w, r)
		return
	}
	c.next.ServeHTTP(w, r)
}

// newSandboxPreviewHandler serves sandbox preview hosts (ADR-20261027090013
// §11). Nil without a preview domain, a database, a verifier or a node
// cache: previews stay off and their hosts route like any other.
func newSandboxPreviewHandler(deps runDeps, log *slog.Logger) *sandboxpreview.Handler {
	if deps.sandboxPreviewDomain == "" || deps.pool == nil || deps.sandboxTokens == nil || deps.nodeCache == nil {
		return nil
	}
	log.Info("gatewayd-internal: sandbox previews on", "domain", deps.sandboxPreviewDomain)
	return &sandboxpreview.Handler{Domain: deps.sandboxPreviewDomain, Routes: previewRoutes{store: agentstore.New(deps.pool)},
		Tokens: deps.sandboxTokens, Nodes: deps.nodeCache.cache, Log: log}
}

// previewRoutes reads preview routes from the agents store; the handler
// caches them.
type previewRoutes struct{ store *agentstore.Store }

func (p previewRoutes) PreviewRoute(ctx context.Context, sandboxID string) (sandboxpreview.Route, error) {
	r, err := p.store.PreviewRoute(ctx, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return sandboxpreview.Route{}, sandboxpreview.ErrNoRoute
	}
	if err != nil {
		return sandboxpreview.Route{}, err
	}
	return sandboxpreview.Route{AccountID: r.AccountID, Plan: api.Plan(r.Plan), Live: !agentstore.SandboxTerminal(r.State),
		NodeID: r.NodeID, InstanceID: r.InstanceID, Ports: r.Ports}, nil
}

// sandboxPreviewCarveOut routes preview hosts to their handler ahead of
// everything else on the node.
type sandboxPreviewCarveOut struct {
	preview *sandboxpreview.Handler
	next    http.Handler
}

func (c sandboxPreviewCarveOut) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.preview.Match(r.Host) {
		c.preview.ServeHTTP(w, r)
		return
	}
	c.next.ServeHTTP(w, r)
}
