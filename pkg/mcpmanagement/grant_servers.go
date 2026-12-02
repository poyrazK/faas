package mcpmanagement

import (
	"errors"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// idleServerTTL is how long an approved connection keeps its MCP server after
// its last request. Its plans are durable and rebuilding takes about a
// millisecond, so memory follows active connections rather than the grant
// bound (ADR-20261026195952).
const idleServerTTL = 10 * time.Minute

// grantOptions are the per-connection server options consent approved.
func (r *remoteServer) grantOptions(g *oauthGrant, apps map[string]string, environments *EnvironmentConsent) Options {
	return Options{AllowPrivateToolInvocation: !g.inspectOnly && r.opts.AllowPrivateToolInvocation && slices.Contains(g.scopes, scopePrivateInvoke), AllowToolPublishing: !g.inspectOnly && r.opts.AllowToolPublishing && slices.Contains(g.scopes, scopePublish) && len(g.projects) == 0, AllowToolInvocation: !g.inspectOnly && r.opts.AllowToolInvocation && slices.Contains(g.scopes, scopeInvoke), Lifecycle: r.opts.Lifecycle, Telemetry: r.opts.Telemetry, auditLogger: r.opts.AuditLogger, accountID: g.accountID, grantID: g.id, AllowedApps: apps, Environments: environments, planStore: r.opts.StateStore, planNamespace: g.id, Profile: "oauth", APIBase: r.opts.APIBase, LogsAPIBase: r.opts.LogsAPIBase, Version: r.opts.Version, Timeout: r.opts.Timeout, Token: g.client.Token(), AllowWrites: !g.inspectOnly && r.opts.AllowWrites && slices.Contains(g.scopes, scopeWrite), Toolsets: effectiveToolsets(g.toolsets, r.opts.Toolsets), MaxListedTools: r.opts.MaxListedTools, HideUnavailableCapabilities: r.opts.HideUnavailableCapabilities, Capabilities: activeGrantCapabilities(g), LocalCLI: r.grantCLI(g.accountID, g.client.Token()), uploads: r.uploads, docs: r.docs, Org: g.org}
}

// serverLocked returns an approved connection's MCP server, building it from
// the consented options and durable plans on first use. Caller holds r.mu.
func (r *remoteServer) serverLocked(g *oauthGrant) (*mcp.Server, error) {
	if g.server == nil {
		server, management, err := newManagementServer(g.client, r.grantOptions(g, g.allowedApps, g.environments))
		if err != nil {
			return nil, err
		}
		g.server, g.management = server, management
		g.serverInspectOnly = g.inspectOnly
	}
	return g.server, nil
}

func activeGrantCapabilities(g *oauthGrant) []string {
	if g.inspectOnly {
		return []string{}
	}
	return g.capabilities
}

var (
	errStaleAccess             = errors.New("access token no longer names this connection")
	errGrantReadOnlyTransition = errors.New("previous agent requests are draining after access was reduced")
)

// observeInspectOnlyLocked only narrows. A slow request carrying an older
// Whoami response must never restore a tool catalog that exposed writes.
func observeInspectOnlyLocked(g *oauthGrant, scopes []string) error {
	if !g.renewable || !slices.Contains(g.scopes, scopeWrite) {
		return nil
	}
	if scopes != nil && !slices.Contains(scopes, api.ScopeDeployWrite) && !slices.Contains(scopes, api.ScopeAdmin) {
		g.inspectOnly = true
	}
	if g.inspectOnly && g.server != nil && !g.serverInspectOnly {
		if g.inflight != 0 {
			return errGrantReadOnlyTransition
		}
		g.server, g.management = nil, nil
	}
	return nil
}

// holdServer re-checks that the access token still names g and holds g's
// server for one request; release lets it be dropped once idle again.
func (r *remoteServer) holdServer(key string, g *oauthGrant, scopes []string) (*mcp.Server, time.Time, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, expiry, valid := r.accessLeaseLocked(key)
	if !valid || current != g {
		return nil, time.Time{}, nil, errStaleAccess
	}
	if err := observeInspectOnlyLocked(g, scopes); err != nil {
		return nil, time.Time{}, nil, err
	}
	server, err := r.serverLocked(g)
	if err != nil {
		return nil, time.Time{}, nil, err
	}
	g.inflight++
	g.lastUsed = time.Now()
	return server, expiry, func() {
		r.mu.Lock()
		g.inflight--
		g.lastUsed = time.Now()
		r.mu.Unlock()
	}, nil
}

// dropIdleServersLocked releases servers whose connection has been idle for
// idleServerTTL. A server serving a request, holding work, or holding a
// secret request (kept only in memory) stays. Caller holds r.mu.
func (r *remoteServer) dropIdleServersLocked(now time.Time) {
	r.dropIdleKeyConnectionsLocked(now, idleServerTTL, "")
	for _, g := range r.grants {
		if g.server != nil && g.inflight == 0 && now.Sub(g.lastUsed) > idleServerTTL && g.management.idle(now) {
			g.server, g.management = nil, nil
		}
	}
}

// idle reports whether dropping this server loses nothing a rebuild cannot
// restore from durable state.
// holdsPlans reports whether the connection keeps a release or environment
// plan only in memory, which dropping it would lose.
func (m *management) holdsPlans() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.plans)+len(m.environmentPlans)+len(m.flagPlans)+len(m.budgetPlans)+len(m.reviewedPlans) > 0
}

// memoryPlansLive reports an unexpired flag, budget or reviewed plan. They are
// kept only in memory, so dropping an idle server lost them while the agent
// waited for a person to agree (10 minutes idle, 15-minute plans). Caller
// holds m.mu.
func (m *management) memoryPlansLive(now time.Time) bool {
	for _, p := range m.flagPlans {
		if now.Before(p.ExpiresAt) {
			return true
		}
	}
	for _, p := range m.budgetPlans {
		if now.Before(p.ExpiresAt) {
			return true
		}
	}
	for _, p := range m.reviewedPlans {
		if now.Before(p.ExpiresAt) {
			return true
		}
	}
	return false
}

func (m *management) idle(now time.Time) bool {
	if m == nil {
		return true
	}
	m.mu.Lock()
	for _, p := range m.toolPublications {
		if p.Status == "planned" && now.Before(p.ExpiresAt) {
			m.mu.Unlock()
			return false
		}
	}
	for _, p := range m.plans {
		if now.Before(p.ExpiresAt) && (m.opts.planStore == nil || temporaryPlan(p) && p.localReceipt == nil) {
			m.mu.Unlock()
			return false
		}
	}
	for _, p := range m.environmentPlans {
		if now.Before(p.ExpiresAt) && m.opts.planStore == nil {
			m.mu.Unlock()
			return false
		}
	}
	for _, req := range m.secretRequests {
		if now.Before(req.expiresAt) {
			m.mu.Unlock()
			return false
		}
	}
	if m.opts.planStore == nil && m.memoryPlansLive(now) {
		m.mu.Unlock()
		return false
	}
	m.mu.Unlock()
	if m.grantLifecycle != nil && m.grantLifecycle.busy() {
		return false
	}
	if m.subscriptions != nil {
		m.subscriptions.mu.Lock()
		listening := len(m.subscriptions.groups) > 0
		m.subscriptions.mu.Unlock()
		if listening {
			return false
		}
	}
	return true
}
