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
	// DataAPIMCPStorageRelation is the table a scope must list for signed
	// file links: storage_objects in the API's first exposed schema, so
	// unqualified like every default-schema name.
	DataAPIMCPStorageRelation = "storage_objects"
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
// Functions take "name", in the API's first exposed schema (DATA_API_SCHEMAS,
// default api), or "schema.name". Entries keep that form: apid cannot see
// which schema is first, so "name" matches requests that name no schema and
// "schema.name" requests that name that schema (ADR-20261205134954).
type DataAPIMCPAgentScopeRequest struct {
	ConnectionID string   `json:"connection_id"`
	Tables       []string `json:"tables,omitempty"`
	Functions    []string `json:"functions,omitempty"`
	Subject      string   `json:"subject,omitempty"`
	ReadOnly     bool     `json:"read_only,omitempty"`
}

// Normalize checks the request and returns its tables and functions sorted
// and without repeats.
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
	// Bound the work before checking each entry; the limit itself counts
	// distinct entries.
	if len(names) > 4*DataAPIMCPAgentScopeEntries {
		return nil, fmt.Errorf("%s: at most %d entries (got %d)", field, DataAPIMCPAgentScopeEntries, len(names))
	}
	out := make([]string, 0, len(names))
	for _, raw := range names {
		entry := strings.TrimSpace(raw)
		schema, name, qualified := strings.Cut(entry, ".")
		if !qualified {
			schema, name = "", schema
		}
		if (qualified && !dataAPIMCPSchema.MatchString(schema)) || !shape.MatchString(name) {
			return nil, fmt.Errorf("%s: %q is not a table or function name (name or schema.name)", field, raw)
		}
		out = append(out, entry)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > DataAPIMCPAgentScopeEntries {
		return nil, fmt.Errorf("%s: at most %d entries (got %d)", field, DataAPIMCPAgentScopeEntries, len(out))
	}
	return out, nil
}

// dataAPIMCPScopeName is how a scope entry names a relation or function a
// request reaches: bare in the default schema, schema.name otherwise.
func dataAPIMCPScopeName(schema, name string) string {
	if schema == "" {
		return name
	}
	return schema + "." + name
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

// DataAPIMCPScopeTarget is the relation or function a request names, as a
// scope entry names it, or "" for an operation that names neither. A signed
// link reads storage_objects in the default schema.
func (r DataAPIMCPRequest) DataAPIMCPScopeTarget() (relation, function string) {
	switch {
	case r.Operation == DataAPIMCPSignFile:
		return DataAPIMCPStorageRelation, ""
	case r.Function != "":
		return "", dataAPIMCPScopeName(r.Schema, r.Function)
	case r.Relation != "":
		return dataAPIMCPScopeName(r.Schema, r.Relation), ""
	}
	return "", ""
}

// DataAPIMCPAgentAllows reports whether a scope with these tables and
// functions may run req, and if not, the relation or function it lacks. Two
// empty lists allow everything; once either is set both are allowlists, so
// a table-only scope calls no functions (one could read past the tables as
// its definer). Relations a select= embeds must be listed too, in the
// request's schema, and a select this reader cannot classify is refused.
// With any list, index advice (the owner's inventory) is refused.
func DataAPIMCPAgentAllows(tables, functions []string, req DataAPIMCPRequest) (bool, string) {
	if len(tables) == 0 && len(functions) == 0 {
		return true, ""
	}
	if req.Operation == DataAPIMCPIndexes {
		return false, "index advice"
	}
	relation, function := req.DataAPIMCPScopeTarget()
	switch {
	case function != "" && !slices.Contains(functions, function):
		return false, function
	case relation != "" && !slices.Contains(tables, relation):
		return false, relation
	}
	query, err := url.ParseQuery(req.Query)
	if err != nil {
		return false, "the query"
	}
	selects := query["select"]
	if len(selects) > 1 {
		return false, "a repeated select"
	}
	if len(selects) == 1 {
		embedded, ok := DataAPISelectEmbeddings(selects[0])
		if !ok {
			return false, "a select it cannot check (" + selects[0] + ")"
		}
		for _, name := range embedded {
			if scoped := dataAPIMCPScopeName(req.Schema, name); !slices.Contains(tables, scoped) {
				return false, scoped
			}
		}
	}
	return true, "" // or the schema, filtered to the scope
}

var dataAPIAggregates = map[string]bool{"sum": true, "avg": true, "min": true, "max": true, "count": true}

// DataAPISelectEmbeddings lists every relation a PostgREST select parameter
// embeds; ok is false for syntax this conservative reader cannot classify,
// which callers must refuse. It mirrors the runtime's selectEmbeddings
// (templates/data-api/access.mjs).
func DataAPISelectEmbeddings(selectParam string) (embedded []string, ok bool) {
	if len(selectParam) > DataAPIMCPQueryMaxBytes || strings.Contains(selectParam, `"`) {
		return nil, false
	}
	depth, start := 0, 0
	for i := 0; i < len(selectParam); i++ {
		switch selectParam[i] {
		case ',':
			start = i + 1
		case ')':
			if depth--; depth < 0 {
				return nil, false
			}
			start = i + 1
		case '(':
			depth++
			token := strings.TrimSpace(selectParam[start:i])
			start = i + 1
			closes := i+1 < len(selectParam) && selectParam[i+1] == ')'
			// An alias precedes a single colon; casts use a double colon
			// after ')'.
			if m := dataAPISelectAlias.FindStringSubmatch(token); m != nil && !strings.HasPrefix(m[2], ":") {
				token = m[2]
			}
			token = strings.TrimPrefix(token, "...")
			if m := dataAPISelectAggregate.FindStringSubmatch(token); m != nil {
				if !dataAPIAggregates[m[2]] || !closes {
					return nil, false
				}
				continue
			}
			if token == "count" && closes {
				continue
			}
			parts := strings.Split(token, "!")
			for _, part := range parts {
				if !dataAPIMCPRelation.MatchString(part) {
					return nil, false
				}
			}
			embedded = append(embedded, parts[0])
		}
	}
	if depth != 0 {
		return nil, false
	}
	return embedded, true
}

var (
	dataAPISelectAlias     = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*):(.*)$`)
	dataAPISelectAggregate = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\.([a-z]+)$`)
)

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
			Target       string `json:"target"`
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
		target := data.Target
		switch {
		case target != "":
		case data.Function != "":
			target = data.Function
		case data.Bucket != "":
			target = data.Bucket + "/" + data.File
		default:
			target = data.Relation
		}
		out = append(out, DataAPIMCPAgentEvent{At: e.At, Kind: e.Kind, Agent: data.Agent, ConnectionID: data.ConnectionID, Operation: data.Operation,
			Target: target, Status: data.Status, Reason: data.Reason})
		if len(out) == limit {
			break
		}
	}
	return out
}

// dataAPIMCPRequestKinds are the audited request kinds; settings changes
// share the prefix and are not activity.
var dataAPIMCPRequestKinds = []string{"write", "delete", "sign_file", "refused"}

func dataAPIMCPRequestKind(kind string) bool {
	rest, ok := strings.CutPrefix(kind, DataAPIMCPAgentAuditPrefix)
	return ok && slices.Contains(dataAPIMCPRequestKinds, rest)
}

// DataAPIMCPAgentActivity reads an app's newest MCP data requests and
// refusals, of one agent when named. It asks the audit trail for each
// request kind of this app alone, so settings changes and other apps cannot
// crowd its events out of the trail's page, and merges them newest first.
func (c *Client) DataAPIMCPAgentActivity(ctx context.Context, appID, slug, agent string, limit int) ([]DataAPIMCPAgentEvent, error) {
	var events []AuditEventResponse
	for _, kind := range dataAPIMCPRequestKinds {
		page, err := c.ListAuditEvents(ctx, "", DataAPIMCPAgentAuditPrefix+kind, appID, DataAPIMCPAgentActivityMax, false)
		if err != nil {
			return nil, err
		}
		events = append(events, page.Events...)
	}
	slices.SortStableFunc(events, func(a, b AuditEventResponse) int {
		at, _ := time.Parse(time.RFC3339Nano, a.At)
		bt, _ := time.Parse(time.RFC3339Nano, b.At)
		return bt.Compare(at)
	})
	return DataAPIMCPAgentActivity(events, slug, agent, limit), nil
}
