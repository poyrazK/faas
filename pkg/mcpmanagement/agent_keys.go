package mcpmanagement

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// A headless agent opens the hosted server with an API key that carries the
// agent scope, sent as its bearer token (ADR-20261029085359). The key's scopes
// pick its tools, as consent does for an OAuth grant. App-agent tokens pin
// one immutable app; account keys retain account-wide reach. Every request re-verifies the key
// with apid, so a revoked or expired key stops at its next request. A key
// connection journals completed receipts when the bridge has a state store.
type keyConnection struct {
	// id names the connection's uploads and audit lines; it is derived from
	// the key's hash, never the key.
	id                string
	planNamespace     string
	allowedApps       map[string]string
	publishingLimited bool
	accountID         string
	scopes            []string
	client            *api.Client
	server            *mcp.Server
	management        *management
	inflight          int
	lastUsed          time.Time
}

var errKeyConnectionCapacity = errors.New("agent key connection capacity reached")

// errKeyConnectionsPerAccount refuses an account's connection past its
// share (bug hunt H101).
var errKeyConnectionsPerAccount = errors.New("this account's agent key connections are at their limit")

// agentKeyBearer reports whether a bearer token has the shape of a Gregale API
// key rather than one of this bridge's OAuth tokens.
func agentKeyBearer(token string) bool {
	return strings.HasPrefix(token, "fp_") && !strings.HasPrefix(token, "gmcp_")
}

// agentKeyScopesUsable reports whether a key may open the server: an agent key,
// never an admin one, that can inspect.
func agentKeyScopesUsable(scopes []string) bool {
	return slices.Contains(scopes, api.ScopeAgent) && !slices.Contains(scopes, api.ScopeAdmin) && slices.Contains(scopes, api.ScopeAppsRead)
}

// serveAgentKey authenticates a request by its agent key and serves it with
// the key's connection.
func (r *remoteServer) serveAgentKey(w http.ResponseWriter, req *http.Request, next http.Handler, token string) {
	client := r.apiClient(token)
	verifyCtx, stopVerify := context.WithTimeout(req.Context(), r.opts.Timeout)
	account, err := client.Whoami(verifyCtx)
	stopVerify()
	if err != nil || account.ID == "" {
		r.challenge(w)
		return
	}
	logsOnly := api.IsAppLogsOnlyScope(account.KeyScopes)
	if logsOnly && (account.KeyApp == nil || !api.ValidDeployTokenFormat(token)) {
		r.challenge(w)
		return
	}
	if !logsOnly && !agentKeyScopesUsable(account.KeyScopes) {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="agent apps:read"`)
		oauthError(w, http.StatusForbidden, "insufficient_scope", "This API key is not an agent key. Create one for your agent with `gregale key create <name> --scopes agent,deploy:write` (add secrets:request, storage:manage or postgres:manage,postgres:read as needed), or `--scopes agent,sandboxes:write` for an agent that only uses sandboxes, or connect with OAuth.")
		return
	}
	if account.KeyApp != nil && (validateSegment(account.KeyApp.ID, "app_id") != nil || validateSegment(account.KeyApp.Slug, "app") != nil) {
		r.challenge(w)
		return
	}
	if r.opts.AgentKeyToolsetSelection && !logsOnly {
		values := req.Header.Values(agentKeyToolsetsHeader)
		if len(values) > 1 || len(values) == 1 && (len(values[0]) > 256 || strings.TrimSpace(values[0]) == "") {
			oauthError(w, http.StatusBadRequest, "invalid_request", "Provide one non-empty Gregale-MCP-Toolsets header")
			return
		}
		spec := ""
		if len(values) == 1 {
			spec = values[0]
		}
		selection, err := connectionToolsets(spec, r.opts.Toolsets)
		if err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_request", "Selected toolsets are invalid or unavailable on this server")
			return
		}
		req = req.WithContext(context.WithValue(req.Context(), agentKeyToolsetsContextKey{}, selection))
	}
	server, release, err := r.holdKeyConnection(tokenHash(token), account.ID, account.KeyScopes, client, account.KeyOrg != nil || len(account.KeyProjects) != 0, account.KeyApp)
	if errors.Is(err, errKeyConnectionsPerAccount) {
		w.Header().Set("Retry-After", "60")
		oauthError(w, http.StatusTooManyRequests, "too_many_requests",
			fmt.Sprintf("This account already has %d agent key connections in use; reuse a key or retry once one is idle", hostedKeyConnsPerAccount))
		return
	}
	if err != nil {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Agent connection capacity reached; retry shortly")
		return
	}
	defer release()
	next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), grantServerKey{}, server)))
}

// holdKeyConnection returns the key's connection server, building it on first
// use, and holds it for one request.
func (r *remoteServer) holdKeyConnection(hash, accountID string, scopes []string, client *api.Client, publishingLimited bool, bindings ...*api.AppAgentBinding) (*mcp.Server, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var apps map[string]string
	if len(bindings) > 0 && bindings[0] != nil {
		apps = map[string]string{bindings[0].Slug: bindings[0].ID}
	}
	c := r.keyConns[hash]
	if c != nil && (c.accountID != accountID || !slices.Equal(c.scopes, scopes) || !maps.Equal(c.allowedApps, apps) || c.publishingLimited != publishingLimited) {
		// A request already holding the old server keeps its own reference.
		c = nil
	}
	if c == nil {
		now := time.Now()
		if r.opts.Hosted && r.accountKeyConnectionsLocked(accountID, hash) >= hostedKeyConnsPerAccount {
			r.dropIdleKeyConnectionsLocked(now, keyConnIdleFloor, accountID)
			if r.accountKeyConnectionsLocked(accountID, hash) >= hostedKeyConnsPerAccount {
				return nil, nil, errKeyConnectionsPerAccount
			}
		}
		if len(r.keyConns) >= r.capacity() {
			r.dropIdleKeyConnectionsLocked(now, keyConnIdleFloor, "")
		}
		if len(r.keyConns) >= r.capacity() {
			return nil, nil, errKeyConnectionCapacity
		}
		c = &keyConnection{id: "gmcp_key_" + hash[:24], planNamespace: "agent-key/" + accountID + "/" + hash, accountID: accountID, scopes: slices.Clone(scopes), client: client, allowedApps: apps, publishingLimited: publishingLimited}
		r.keyConns[hash] = c
	}
	if c.server == nil {
		var server *mcp.Server
		var management *management
		var err error
		if api.IsAppLogsOnlyScope(c.scopes) {
			server, err = newLogsOnlyServer(c.client, r.keyOptions(c))
		} else {
			server, management, err = newManagementServer(c.client, r.keyOptions(c))
		}
		if err != nil {
			delete(r.keyConns, hash)
			return nil, nil, err
		}
		c.server, c.management = server, management
		if r.opts.AuditLogger != nil {
			r.opts.AuditLogger.Info("management MCP authorization", "event", "mcp.agent_key.connected", "grant_id", c.id, "account_id", c.accountID)
		}
	}
	c.inflight++
	c.lastUsed = time.Now()
	return c.server, func() {
		r.mu.Lock()
		c.inflight--
		c.lastUsed = time.Now()
		r.mu.Unlock()
	}, nil
}

// keyOptions are a key connection's server options: the key's scopes stand in
// for consent; journals are isolated by the account and full credential hash.
func (r *remoteServer) keyOptions(c *keyConnection) Options {
	var capabilities []string
	toolsets := r.opts.Toolsets
	if r.opts.AgentKeyToolsetSelection && toolsets == nil {
		toolsets = []string{ToolsetAll}
	}
	for _, scope := range []string{api.ScopeSecretsRequest, api.ScopeStorageManage, api.ScopeManagedPostgresManage, api.ScopeManagedPostgresRead, api.ScopeEnvWrite, api.ScopeUsageRead, api.ScopeDataRead, api.ScopePreviewsRequest, api.ScopeGithubManage} {
		if slices.Contains(c.scopes, scope) {
			capabilities = append(capabilities, scope)
		}
	}
	return Options{AllowTaskInspection: r.opts.AllowTaskInspection && !c.publishingLimited && c.allowedApps == nil && slices.Contains(c.scopes, api.ScopeDeployWrite), AllowPrivateToolInvocation: r.opts.AllowPrivateToolInvocation && r.opts.AllowToolInvocation && c.allowedApps == nil, AllowToolPublishing: r.opts.AllowToolPublishing && !c.publishingLimited, AllowToolInvocation: r.opts.AllowToolInvocation && c.allowedApps == nil, Lifecycle: r.opts.Lifecycle, Telemetry: r.opts.Telemetry, auditLogger: r.opts.AuditLogger, accountID: c.accountID, grantID: c.id, Profile: "agent-key", APIBase: r.opts.APIBase, LogsAPIBase: r.opts.LogsAPIBase, Version: r.opts.Version, Timeout: r.opts.Timeout, Token: c.client.Token(), AllowWrites: r.opts.AllowWrites && slices.Contains(c.scopes, api.ScopeDeployWrite), SandboxWrites: r.opts.AllowWrites && slices.Contains(c.scopes, api.ScopeSandboxesWrite), Toolsets: toolsets, HideUnavailableCapabilities: r.opts.HideUnavailableCapabilities, Capabilities: capabilities, LocalCLI: r.grantCLI(c.accountID, c.client.Token()), uploads: r.uploads, docs: r.docs, agentKey: true, agentKeyToolsetSelection: r.opts.AgentKeyToolsetSelection, planStore: r.opts.StateStore, planNamespace: c.planNamespace, AllowedApps: c.allowedApps}
}

// dropIdleKeyConnectionsLocked forgets key connections (of accountID, or
// all when it is empty) unused for idle with nothing in flight and nothing a
// rebuild would lose; one holding a plan waits at least keyConnPlanIdle.
// Caller holds r.mu.
func (r *remoteServer) dropIdleKeyConnectionsLocked(now time.Time, idle time.Duration, accountID string) {
	for hash, c := range r.keyConns {
		if accountID != "" && c.accountID != accountID {
			continue
		}
		wait := idle
		if c.management.holdsPlans() {
			wait = max(idle, keyConnPlanIdle)
		}
		if c.inflight == 0 && now.Sub(c.lastUsed) >= wait && c.management.idle(now) {
			delete(r.keyConns, hash)
		}
	}
}

// accountKeyConnectionsLocked counts accountID's key connections other than
// the one for hash, which a request is about to replace.
func (r *remoteServer) accountKeyConnectionsLocked(accountID, hash string) int {
	n := 0
	for h, c := range r.keyConns {
		if h != hash && c.accountID == accountID {
			n++
		}
	}
	return n
}
