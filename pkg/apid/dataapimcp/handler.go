// Package dataapimcp serves MCP data tools for a Data API (ADR-20261129150000).
// apid holds one server key per app (slot m), sealed, and sends an agent's
// reads and writes to the app's platform URL with it, so the Data API's
// row-level security decides what the agent may see and change. Writes reach
// this package only after the agent approval gate classified their route.
package dataapimcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	keystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

// KeyStore keeps the sealed keys and the per-agent scopes
// (ADR-20261205134954).
type KeyStore interface {
	Put(ctx context.Context, accountID, appID string, key keystore.Key) error
	Get(ctx context.Context, accountID, appID string) (keystore.Key, error)
	Delete(ctx context.Context, accountID, appID string) error
	SetAgentsOnlyListed(ctx context.Context, accountID, appID string, onlyListed bool) error
	PutAgentScope(ctx context.Context, accountID, appID string, scope keystore.AgentScope) error
	ListAgentScopes(ctx context.Context, accountID, appID string) ([]keystore.AgentScope, error)
	AgentScope(ctx context.Context, accountID, appID, connectionID string) (keystore.AgentScope, error)
	DeleteAgentScope(ctx context.Context, accountID, appID, name string) error
	MoveAgentScope(ctx context.Context, accountID, appID, from, to string) error
}

// Handler serves the settings and request routes. Seal and Open bind a key
// to its app with the namespace Namespace(appID).
type Handler struct {
	Store  KeyStore
	Seal   func(namespace string, key []byte) ([]byte, error)
	Open   func(ctx context.Context, sealed []byte) (namespace string, key []byte, err error)
	Client *http.Client
	// AppURL is the app's platform HTTPS origin, never a custom domain: in a
	// stage, the stage's host.
	AppURL func(slug string) string
	// Environment is the stage environment's ID, "" for production, and
	// EnvironmentSlug its name (ADR-590 amendment 2026-12-18). Store is
	// then that environment's view, and the key's namespace names it.
	Environment     string
	EnvironmentSlug string
	Log             *slog.Logger
	Audit           func(ctx context.Context, kind, accountID string, data map[string]any)
	// Caller names the request's credential and whether it is an agent (an
	// agent key, a hosted sign-in or an app agent). connections is the
	// credential's id followed by the ids of the keys it was rotated from,
	// so a scope written for an earlier key still applies; empty is no key.
	Caller func(r *http.Request) (connections []string, agent bool)
	// LiveConnections returns the ids of the account's usable agent
	// connections; nil reports every scope's connection live.
	LiveConnections func(ctx context.Context, accountID string) (map[string]bool, error)
}

// caller is Caller, with no credential when it is unset.
func (h Handler) caller(r *http.Request) ([]string, bool) {
	if h.Caller == nil {
		return nil, false
	}
	connections, agent := h.Caller(r)
	return connections, agent && len(connections) > 0
}

// liveConnections is LiveConnections, or nil (all live) when it is unset or
// fails: liveness is advice in a listing, never access.
func (h Handler) liveConnections(r *http.Request, accountID string) map[string]bool {
	if h.LiveConnections == nil {
		return nil
	}
	live, err := h.LiveConnections(r.Context(), accountID)
	if err != nil {
		h.Log.WarnContext(r.Context(), "data api mcp agent connections unavailable", "err", err)
		return nil
	}
	return live
}

// Namespace is the seal namespace of an app's production key.
func Namespace(appID string) string { return "data_api_mcp:" + appID }

// EnvironmentNamespace is the seal namespace of an app's key in environment
// environmentID; "" is production. A stage key never opens as production's.
func EnvironmentNamespace(appID, environmentID string) string {
	if environmentID == "" {
		return Namespace(appID)
	}
	return Namespace(appID) + ":environment:" + environmentID
}

// configureHint is the command that turns the tools on for this app and
// environment.
func (h Handler) configureHint(app string) string {
	if h.Environment == "" {
		return "gregale data-api configure " + app + " --mcp on"
	}
	return "gregale data-api configure " + app + " --scope " + h.EnvironmentSlug + " --mcp on"
}

func (h Handler) available(w http.ResponseWriter) bool {
	if h.Store == nil || h.Seal == nil || h.Open == nil {
		api.WriteProblem(w, api.ErrCapacity("MCP data tools are not available on this platform"))
		return false
	}
	return true
}

// Settings answers whether the app's MCP data tools are on.
func (h Handler) Settings(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) {
		return
	}
	out := api.DataAPIMCPSettingsResponse{App: app.Slug, Environment: h.EnvironmentSlug}
	key, err := h.Store.Get(r.Context(), acct.ID, app.ID)
	switch {
	case errors.Is(err, keystore.ErrNotFound):
	case err != nil:
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp settings", "Could not read the MCP data tool settings.", "Retry shortly.", err)
		return
	default:
		updated := key.UpdatedAt.UTC()
		out.Enabled, out.Subject, out.ReadOnly, out.UpdatedAt = true, key.Subject, key.ReadOnly, &updated
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Enable seals and stores the key the CLI made for slot m.
func (h Handler) Enable(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) {
		return
	}
	var req api.DataAPIMCPSettingsRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DataAPIMCPEnvelopeBytes) {
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	sealed, err := h.Seal(EnvironmentNamespace(app.ID, h.Environment), []byte(req.Key))
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not seal the MCP data tool key"))
		return
	}
	if err := h.Store.Put(r.Context(), acct.ID, app.ID, keystore.Key{Sealed: sealed, Subject: req.Subject, ReadOnly: req.ReadOnly}); err != nil {
		if errors.Is(err, keystore.ErrNotFound) {
			httpkit.NotFound(w, "app")
			return
		}
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp enable", "Could not store the MCP data tool key.", "Retry shortly.", err)
		return
	}
	h.audit(r.Context(), "data_api.mcp_enabled", acct.ID, map[string]any{"app": app.Slug, "app_id": app.ID, "read_only": req.ReadOnly, "subject_set": req.Subject != ""})
	now := time.Now().UTC()
	httpkit.WriteJSON(w, http.StatusOK, api.DataAPIMCPSettingsResponse{App: app.Slug, Environment: h.EnvironmentSlug, Enabled: true, Subject: req.Subject, ReadOnly: req.ReadOnly, UpdatedAt: &now})
}

// Disable forgets the key.
func (h Handler) Disable(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) {
		return
	}
	if err := h.Store.Delete(r.Context(), acct.ID, app.ID); err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp disable", "Could not remove the MCP data tool key.", "Retry shortly.", err)
		return
	}
	h.audit(r.Context(), "data_api.mcp_disabled", acct.ID, map[string]any{"app": app.Slug, "app_id": app.ID})
	w.WriteHeader(http.StatusNoContent)
}

// Request sends one operation of route (read, write or delete) to the app.
func (h Handler) Request(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, route string) {
	if !h.available(w) {
		return
	}
	var req api.DataAPIMCPRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DataAPIMCPBodyMaxBytes+api.DataAPIMCPQueryMaxBytes+api.DataAPIMCPEnvelopeBytes) {
		return
	}
	query, err := req.Validate(route)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if req.Operation == api.DataAPIMCPSelect && !boundRows(w, query) {
		return
	}
	key, ok := h.key(w, r, acct, app)
	if !ok {
		return
	}
	scope, ok := h.agentScope(w, r, acct, app, req, &key)
	if !ok {
		return
	}
	if key.readOnly && route != "read" {
		api.WriteProblem(w, readOnlyProblem(app.Slug, scope))
		return
	}
	target := h.AppURL(app.Slug) + req.Path()
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	out, prob := h.send(r.Context(), req, target, key)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out.App = app.Slug
	if req.Operation == api.DataAPIMCPSchema && scope != nil {
		out.Body = filterSchema(out.Body, req.Schema, scope.Relations, scope.Functions)
	}
	h.auditRequest(r.Context(), acct.ID, app, route, req, out.Status, scope)
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// auditRequest records writes, deletes and signed links, naming the agent
// whose scope applied. A signed link is a bearer share of the file for up to
// 7 days, so it is audited although it travels the read route
// (ADR-20261021101510 amendment 4).
func (h Handler) auditRequest(ctx context.Context, accountID string, app state.App, route string, req api.DataAPIMCPRequest, status int, scope *keystore.AgentScope) {
	var kind string
	data := map[string]any{"app": app.Slug, "app_id": app.ID, "operation": req.Operation, "status": status}
	switch {
	case req.Operation == api.DataAPIMCPSignFile:
		kind, data["bucket"], data["file"] = "data_api.mcp_sign_file", req.Bucket, req.File
		if len(req.Body) > 0 {
			data["options"] = req.Body
		}
	case route != "read":
		kind, data["relation"], data["function"] = "data_api.mcp_"+route, req.Relation, req.Function
	default:
		return
	}
	if scope != nil {
		data["agent"], data["connection_id"] = scope.Name, scope.ConnectionID
	}
	h.audit(ctx, kind, accountID, data)
}

// agentScope applies the calling agent's scope (ADR-20261205134954): an
// unlisted agent keeps the API-wide settings unless the owner listed agents
// only; a listed one is held to its tables and functions, acts as its
// subject, and may be read-only. Owner keys and sessions get no scope.
func (h Handler) agentScope(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, req api.DataAPIMCPRequest, key *openedKey) (*keystore.AgentScope, bool) {
	connections, agent := h.caller(r)
	if !agent {
		return nil, true
	}
	connection := connections[0]
	scope, err := h.lineageScope(r, acct.ID, app.ID, connections)
	switch {
	case errors.Is(err, keystore.ErrNotFound):
		if !key.onlyListed {
			return nil, true
		}
		h.audit(r.Context(), "data_api.mcp_refused", acct.ID, map[string]any{"app": app.Slug, "app_id": app.ID, "operation": req.Operation, "connection_id": connection, "reason": "not_listed"})
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeDataAPIMCPAgentNotListed, "This agent has no scope on this Data API",
			"the owner of "+app.Slug+" lets only listed agents use its MCP data tools").
			WithHint("Ask the owner to run gregale data-api agents add "+app.Slug+" NAME --connection "+connection+"."))
		return nil, false
	case err != nil:
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp agent scope", "Could not read the agent's scope.", "Retry shortly.", err)
		return nil, false
	}
	if allowed, lacks := api.DataAPIMCPAgentAllows(scope.Relations, scope.Functions, req); !allowed {
		h.audit(r.Context(), "data_api.mcp_refused", acct.ID, map[string]any{"app": app.Slug, "app_id": app.ID, "operation": req.Operation, "target": lacks,
			"agent": scope.Name, "connection_id": connection, "reason": "outside_scope"})
		api.WriteProblem(w, scopeProblem(app.Slug, scope, req, lacks))
		return nil, false
	}
	if scope.Subject != "" {
		key.subject = scope.Subject
	}
	key.readOnly = key.readOnly || scope.ReadOnly
	key.agent = scope.Name
	return &scope, true
}

// lineageScope finds the scope of the caller's key, or of the nearest key it
// was rotated from, so rotating an agent key keeps its scope. A scope found
// on a predecessor moves to the current key (best effort: it still applies
// where it is if the move fails), so the listing names the live key.
func (h Handler) lineageScope(r *http.Request, accountID, appID string, connections []string) (keystore.AgentScope, error) {
	scopes, err := h.Store.ListAgentScopes(r.Context(), accountID, appID)
	if err != nil {
		return keystore.AgentScope{}, err
	}
	for i, connection := range connections {
		for _, scope := range scopes {
			if scope.ConnectionID != connection {
				continue
			}
			if i > 0 {
				if err := h.Store.MoveAgentScope(r.Context(), accountID, appID, connection, connections[0]); err == nil {
					scope.ConnectionID = connections[0]
				} else if !errors.Is(err, keystore.ErrNotFound) {
					h.Log.WarnContext(r.Context(), "data api mcp agent scope move failed", "app_id", appID, "err", err)
				}
			}
			return scope, nil
		}
	}
	return keystore.AgentScope{}, keystore.ErrNotFound
}

// scopeProblem names what the scope lacks. Entries match the form a request
// names: bare for the API's first exposed schema, schema.name otherwise.
func scopeProblem(app string, scope keystore.AgentScope, req api.DataAPIMCPRequest, lacks string) *api.Problem {
	detail := "agent " + scope.Name + " may not use " + lacks + " on " + app
	if req.Operation == api.DataAPIMCPSignFile {
		detail = "agent " + scope.Name + " may not sign file links on " + app + " (its scope does not list " + api.DataAPIMCPStorageRelation + ")"
	}
	return api.NewProblem(http.StatusForbidden, api.CodeDataAPIMCPAgentScope, "Outside this agent's scope", detail).
		WithHint("Use gregale_get_data_schema to see what this agent may use, or ask the owner to add " + lacks +
			" with gregale data-api agents add (bare names cover the API's default schema; requests naming a schema need schema.name).")
}

func readOnlyProblem(app string, scope *keystore.AgentScope) *api.Problem {
	if scope != nil && scope.ReadOnly {
		return api.NewProblem(http.StatusForbidden, api.CodeDataAPIMCPReadOnly, "This agent is read-only",
			"the owner gave agent "+scope.Name+" read-only access to "+app).
			WithHint("Ask the owner to run gregale data-api agents add " + app + " " + scope.Name + " without --read-only.")
	}
	return api.NewProblem(http.StatusForbidden, api.CodeDataAPIMCPReadOnly, "MCP data tools are read-only",
		"the owner turned on MCP data tools for "+app+" with --mcp-read-only").
		WithHint("Ask the owner to run gregale data-api configure " + app + " --mcp on without --mcp-read-only.")
}

// filterSchema drops the OpenAPI paths, definitions and named parameters a
// scope does not list, so an agent sees only what it may use. PostgREST
// names a table's parameters rowFilter.<table>.<column> and body.<table>;
// any parameter whose second segment is not listed goes. schema is the
// request's, "" for the API's first exposed schema, matching how scope
// entries are written. A body that is not an OpenAPI document is returned
// as it was.
func filterSchema(body json.RawMessage, schema string, tables, functions []string) json.RawMessage {
	if len(tables) == 0 && len(functions) == 0 {
		return body
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(body, &doc) != nil {
		return body
	}
	scoped := func(name string) string {
		if schema == "" {
			return name
		}
		return schema + "." + name
	}
	listed := func(name string) bool {
		return slices.Contains(tables, scoped(name)) || slices.Contains(functions, scoped(name))
	}
	path := func(path string) bool {
		name := strings.TrimPrefix(path, "/")
		if fn, ok := strings.CutPrefix(name, "rpc/"); ok {
			return slices.Contains(functions, scoped(fn))
		}
		return name == "" || slices.Contains(tables, scoped(name))
	}
	definition := func(name string) bool { return path("/" + name) }
	parameter := func(name string) bool {
		parts := strings.Split(name, ".")
		return len(parts) < 2 || listed(parts[1])
	}
	prune := func(raw json.RawMessage, keep func(string) bool) (json.RawMessage, bool) {
		var entries map[string]json.RawMessage
		if json.Unmarshal(raw, &entries) != nil {
			return raw, false
		}
		for name := range entries {
			if !keep(name) {
				delete(entries, name)
			}
		}
		out, err := json.Marshal(entries)
		return out, err == nil
	}
	for field, keep := range map[string]func(string) bool{"paths": path, "definitions": definition, "parameters": parameter} {
		if pruned, ok := prune(doc[field], keep); ok {
			doc[field] = pruned
		}
	}
	if components, ok := doc["components"]; ok {
		var c map[string]json.RawMessage
		if json.Unmarshal(components, &c) == nil {
			for field, keep := range map[string]func(string) bool{"schemas": definition, "parameters": parameter, "requestBodies": parameter} {
				if pruned, ok := prune(c[field], keep); ok {
					c[field] = pruned
				}
			}
			doc["components"], _ = json.Marshal(c)
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return out
}

// boundRows adds the default limit to a select, and refuses one above the cap.
func boundRows(w http.ResponseWriter, query map[string][]string) bool {
	values := query["limit"]
	if len(values) == 0 {
		query["limit"] = []string{strconv.Itoa(api.DataAPIMCPDefaultRows)}
		return true
	}
	n, err := strconv.Atoi(values[0])
	if len(values) != 1 || err != nil || n < 1 || n > api.DataAPIMCPMaxRows {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("limit must be one number from 1 to %d", api.DataAPIMCPMaxRows)))
		return false
	}
	return true
}

type openedKey struct {
	key        string
	subject    string
	readOnly   bool
	onlyListed bool
	agent      string // the listed agent the request runs as, if any
}

func (h Handler) key(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) (openedKey, bool) {
	stored, err := h.Store.Get(r.Context(), acct.ID, app.ID)
	if errors.Is(err, keystore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeDataAPIMCPDisabled, "MCP data tools are off for this Data API",
			"the owner has not turned on MCP data tools for "+app.Slug).
			WithHint("Ask the owner to run "+h.configureHint(app.Slug)+"."))
		return openedKey{}, false
	}
	if err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp key", "Could not read the MCP data tool key.", "Retry shortly.", err)
		return openedKey{}, false
	}
	namespace, plain, err := h.Open(r.Context(), stored.Sealed)
	if err != nil || namespace != EnvironmentNamespace(app.ID, h.Environment) {
		httpkit.LogCustomerFailure(h.Log, "data api mcp key open", fmt.Errorf("app %s environment %q: namespace %q: %w", app.ID, h.Environment, namespace, err))
		api.WriteProblem(w, api.ErrCapacity("could not open the MCP data tool key; run "+h.configureHint(app.Slug)+" again"))
		return openedKey{}, false
	}
	return openedKey{key: string(plain), subject: stored.Subject, readOnly: stored.ReadOnly, onlyListed: stored.AgentsOnlyListed}, true
}

// noRedirectClient is the client send uses when the handler has none: one
// shared client keeps the transport's connection pool, and a redirect is
// returned to the caller rather than followed with the API key.
var noRedirectClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (h Handler) send(ctx context.Context, req api.DataAPIMCPRequest, target string, key openedKey) (api.DataAPIMCPResponse, *api.Problem) {
	ctx, cancel := context.WithTimeout(ctx, api.DataAPIMCPTimeout)
	defer cancel()
	var body io.Reader
	if len(req.Body) > 0 {
		body = bytes.NewReader(req.Body)
	}
	outbound, err := http.NewRequestWithContext(ctx, req.HTTPMethod(), target, body)
	if err != nil {
		return api.DataAPIMCPResponse{}, api.ErrValidation("could not build the Data API request")
	}
	outbound.Header.Set("Authorization", "Bearer "+key.key)
	outbound.Header.Set("Accept", "application/json")
	outbound.Header.Set("Cache-Control", "no-cache")
	if key.subject != "" {
		outbound.Header.Set("X-Gregale-Subject", key.subject)
	}
	if key.agent != "" {
		outbound.Header.Set(api.DataAPIMCPAgentHeader, key.agent)
	}
	if req.Schema != "" {
		outbound.Header.Set("Accept-Profile", req.Schema)
		outbound.Header.Set("Content-Profile", req.Schema)
	}
	if body != nil {
		outbound.Header.Set("Content-Type", "application/json")
	}
	switch {
	case req.Upsert:
		outbound.Header.Set("Prefer", "return=representation,resolution=merge-duplicates")
	case req.Operation == api.DataAPIMCPInsert || req.Operation == api.DataAPIMCPUpdate || req.Operation == api.DataAPIMCPDelete:
		outbound.Header.Set("Prefer", "return=representation")
	}
	client := h.Client
	if client == nil {
		client = noRedirectClient
	}
	started := time.Now()
	response, err := client.Do(outbound)
	if err != nil {
		return api.DataAPIMCPResponse{}, api.NewProblem(http.StatusBadGateway, api.CodeDataAPIMCPUnreachable, "Data API unreachable", "the Data API did not answer in time").
			WithHint("Check gregale data-api status, then retry.")
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(response.Body, api.DataAPIMCPResponseMaxBytes+1))
	if err != nil {
		return api.DataAPIMCPResponse{}, api.NewProblem(http.StatusBadGateway, api.CodeDataAPIMCPUnreachable, "Data API unreachable", "the Data API's answer was cut short")
	}
	if len(raw) > api.DataAPIMCPResponseMaxBytes {
		return api.DataAPIMCPResponse{}, api.NewProblem(http.StatusUnprocessableEntity, api.CodeDataAPIMCPResponseLarge, "Answer too large",
			"the Data API answered with more than 1 MiB").WithHint("Ask for fewer columns with select= or fewer rows with limit=.")
	}
	out := api.DataAPIMCPResponse{Status: response.StatusCode, ContentRange: response.Header.Get("Content-Range"), DurationMS: time.Since(started).Milliseconds()}
	switch {
	case len(bytes.TrimSpace(raw)) == 0:
	case json.Valid(raw):
		out.Body = raw
	default:
		out.Body, _ = json.Marshal(string(raw))
	}
	return out, nil
}

func (h Handler) audit(ctx context.Context, kind, accountID string, data map[string]any) {
	if h.Audit == nil {
		return
	}
	if h.Environment != "" {
		data["environment_id"], data["environment"] = h.Environment, h.EnvironmentSlug
	}
	h.Audit(ctx, kind, accountID, data)
}
