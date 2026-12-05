package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Per-agent scopes on a Data API's MCP data tools (ADR-20261205134954).

// Agents modes: every agent credential may use the tools (unlisted ones with
// the API-wide settings), or only agents with a scope.
const (
	DataAPIMCPAgentsAll        = "all"
	DataAPIMCPAgentsOnlyListed = "only-listed"
	// DataAPIMCPDefaultSchema is the schema an unqualified table or function
	// name belongs to.
	DataAPIMCPDefaultSchema = "api"
	// DataAPIMCPStorageRelation is the table a scope must list for signed
	// file links.
	DataAPIMCPStorageRelation = "api.storage_objects"
	// DataAPIMCPAgentHeader carries a listed agent's name to the runtime,
	// which turns it into the gregale_agent claim.
	DataAPIMCPAgentHeader = "X-Gregale-Agent"
)

// Problem codes of agent scopes.
const (
	CodeDataAPIMCPAgentNotListed  = "data_api_mcp_agent_not_listed"
	CodeDataAPIMCPAgentScope      = "data_api_mcp_agent_scope"
	CodeDataAPIMCPAgentNameTaken  = "data_api_mcp_agent_name_taken"
	CodeDataAPIMCPAgentScopesFull = "data_api_mcp_agent_scopes_full"
	CodeDataAPIMCPAgentCredential = "data_api_mcp_agent_credential"
)

var (
	dataAPIMCPAgentName  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	dataAPIMCPConnection = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// ValidDataAPIMCPAgentName reports whether name may name an agent scope (and
// so be a gregale_agent claim).
func ValidDataAPIMCPAgentName(name string) bool { return dataAPIMCPAgentName.MatchString(name) }

// DataAPIMCPAgentScopeRequest adds or replaces one agent's scope. Tables and
// Functions take "name" (schema api) or "schema.name".
type DataAPIMCPAgentScopeRequest struct {
	ConnectionID string   `json:"connection_id"`
	Tables       []string `json:"tables,omitempty"`
	Functions    []string `json:"functions,omitempty"`
	Subject      string   `json:"subject,omitempty"`
	ReadOnly     bool     `json:"read_only,omitempty"`
}

// Normalize checks the request and returns its tables and functions
// schema-qualified, sorted and without repeats.
func (r DataAPIMCPAgentScopeRequest) Normalize() (tables, functions []string, err error) {
	if !dataAPIMCPConnection.MatchString(r.ConnectionID) {
		return nil, nil, errors.New("connection_id must be the id `gregale mcp connection list` shows")
	}
	if err := ValidateDataAPIMCPSubject(r.Subject); err != nil {
		return nil, nil, err
	}
	if tables, err = qualifyDataAPINames("tables", r.Tables, dataAPIMCPRelation); err != nil {
		return nil, nil, err
	}
	if functions, err = qualifyDataAPINames("functions", r.Functions, dataAPIMCPFunction); err != nil {
		return nil, nil, err
	}
	return tables, functions, nil
}

func qualifyDataAPINames(field string, names []string, shape *regexp.Regexp) ([]string, error) {
	if len(names) > DataAPIMCPAgentScopeEntries {
		return nil, fmt.Errorf("%s: at most %d entries (got %d)", field, DataAPIMCPAgentScopeEntries, len(names))
	}
	out := make([]string, 0, len(names))
	for _, raw := range names {
		schema, name, qualified := strings.Cut(strings.TrimSpace(raw), ".")
		if !qualified {
			schema, name = DataAPIMCPDefaultSchema, schema
		}
		if !dataAPIMCPSchema.MatchString(schema) || !shape.MatchString(name) {
			return nil, fmt.Errorf("%s: %q is not a table or function name (name or schema.name)", field, raw)
		}
		out = append(out, schema+"."+name)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// DataAPIMCPAgentScope is one agent's scope as apid reports it.
// ConnectionLive is false when the connection was revoked or expired.
type DataAPIMCPAgentScope struct {
	Name           string    `json:"name"`
	ConnectionID   string    `json:"connection_id"`
	ConnectionLive bool      `json:"connection_live"`
	Tables         []string  `json:"tables"`
	Functions      []string  `json:"functions"`
	Subject        string    `json:"subject,omitempty"`
	ReadOnly       bool      `json:"read_only,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// DataAPIMCPAgentsResponse lists a Data API's agent scopes and its mode.
type DataAPIMCPAgentsResponse struct {
	App    string                 `json:"app"`
	Mode   string                 `json:"mode"`
	Agents []DataAPIMCPAgentScope `json:"agents"`
}

// DataAPIMCPAgentsModeRequest sets whether unlisted agents may use the tools.
type DataAPIMCPAgentsModeRequest struct {
	Mode string `json:"mode"`
}

// Validate checks the mode.
func (r DataAPIMCPAgentsModeRequest) Validate() error {
	if r.Mode != DataAPIMCPAgentsAll && r.Mode != DataAPIMCPAgentsOnlyListed {
		return fmt.Errorf("mode must be %s or %s", DataAPIMCPAgentsAll, DataAPIMCPAgentsOnlyListed)
	}
	return nil
}

// DataAPIMCPQualifiedTarget is the schema-qualified relation or function a
// request names, or "" for an operation that names neither.
func (r DataAPIMCPRequest) DataAPIMCPQualifiedTarget() (relation, function string) {
	schema := r.Schema
	if schema == "" {
		schema = DataAPIMCPDefaultSchema
	}
	switch {
	case r.Operation == DataAPIMCPSignFile:
		return DataAPIMCPStorageRelation, ""
	case r.Function != "":
		return "", schema + "." + r.Function
	case r.Relation != "":
		return schema + "." + r.Relation, ""
	}
	return "", ""
}

// DataAPIMCPAgentAllows reports whether a scope with these tables and
// functions may run req. Two empty lists allow everything; once either is
// set both are allowlists, so a table-only scope calls no functions (one
// could read past the tables as its definer). With any list, index advice
// (the owner's inventory) is refused.
func DataAPIMCPAgentAllows(tables, functions []string, req DataAPIMCPRequest) bool {
	if len(tables) == 0 && len(functions) == 0 {
		return true
	}
	if req.Operation == DataAPIMCPIndexes {
		return false
	}
	relation, function := req.DataAPIMCPQualifiedTarget()
	switch {
	case function != "":
		return slices.Contains(functions, function)
	case relation != "":
		return slices.Contains(tables, relation)
	}
	return true // the schema, filtered to the scope
}

// DataAPIMCPAgents lists a Data API's agent scopes.
func (c *Client) DataAPIMCPAgents(ctx context.Context, app string) (DataAPIMCPAgentsResponse, error) {
	var out DataAPIMCPAgentsResponse
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(app)+"/data-api/mcp/agents", nil, &out)
	return out, err
}

// PutDataAPIMCPAgent adds or replaces the scope named name.
func (c *Client) PutDataAPIMCPAgent(ctx context.Context, app, name string, req DataAPIMCPAgentScopeRequest) (DataAPIMCPAgentScope, error) {
	var out DataAPIMCPAgentScope
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(app)+"/data-api/mcp/agents/"+url.PathEscape(name), req, &out)
	return out, err
}

// DeleteDataAPIMCPAgent removes the scope named name.
func (c *Client) DeleteDataAPIMCPAgent(ctx context.Context, app, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(app)+"/data-api/mcp/agents/"+url.PathEscape(name), nil, nil)
}

// SetDataAPIMCPAgentsMode sets whether unlisted agents may use the tools.
func (c *Client) SetDataAPIMCPAgentsMode(ctx context.Context, app, mode string) (DataAPIMCPAgentsResponse, error) {
	var out DataAPIMCPAgentsResponse
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(app)+"/data-api/mcp/agents-mode", DataAPIMCPAgentsModeRequest{Mode: mode}, &out)
	return out, err
}

// DataAPIMCPAgentAuditPrefix is the kind prefix of every Data API MCP audit
// line: requests, refusals and settings changes.
const DataAPIMCPAgentAuditPrefix = "data_api.mcp_"

// DataAPIMCPAgentEvent is one audited MCP data request or refusal, as
// `data-api agents activity` and gregale_get_data_agent_activity show it.
type DataAPIMCPAgentEvent struct {
	At           string `json:"at"`
	Kind         string `json:"kind"`
	Agent        string `json:"agent,omitempty"`
	ConnectionID string `json:"connection_id,omitempty"`
	Operation    string `json:"operation,omitempty"`
	Target       string `json:"target,omitempty"`
	Status       int    `json:"status,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// DataAPIMCPAgentActivity keeps the request and refusal events of one app,
// and of one agent when named, newest first, at most limit. Settings changes
// share the kind prefix and are left out; reads are never audited.
func DataAPIMCPAgentActivity(events []AuditEventResponse, slug, agent string, limit int) []DataAPIMCPAgentEvent {
	out := []DataAPIMCPAgentEvent{}
	for _, e := range events {
		var data struct {
			App          string `json:"app"`
			Agent        string `json:"agent"`
			ConnectionID string `json:"connection_id"`
			Operation    string `json:"operation"`
			Relation     string `json:"relation"`
			Function     string `json:"function"`
			Bucket       string `json:"bucket"`
			File         string `json:"file"`
			Status       int    `json:"status"`
			Reason       string `json:"reason"`
		}
		if !dataAPIMCPRequestKind(e.Kind) || json.Unmarshal(e.Data, &data) != nil || data.App != slug || (agent != "" && data.Agent != agent) {
			continue
		}
		target := data.Relation
		switch {
		case data.Function != "":
			target = data.Function
		case data.Bucket != "":
			target = data.Bucket + "/" + data.File
		}
		out = append(out, DataAPIMCPAgentEvent{At: e.At, Kind: e.Kind, Agent: data.Agent, ConnectionID: data.ConnectionID, Operation: data.Operation,
			Target: target, Status: data.Status, Reason: data.Reason})
		if len(out) == limit {
			break
		}
	}
	return out
}

func dataAPIMCPRequestKind(kind string) bool {
	rest, ok := strings.CutPrefix(kind, DataAPIMCPAgentAuditPrefix)
	return ok && (rest == "write" || rest == "delete" || rest == "sign_file" || rest == "refused")
}
