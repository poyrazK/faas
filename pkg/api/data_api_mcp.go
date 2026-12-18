package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MCP data tools (ADR-20261129150000). An owner turns them on per Data API
// with `gregale data-api configure NAME --mcp on`: the CLI stores a third
// server key (slot m) in the app's settings and hands the key to apid, which
// seals it. apid then sends an agent's reads and approved writes to the Data
// API with that key, so row-level security decides what the agent sees, as
// the configured subject when one is set.

// DataAPIMCPServerKeySlot is the server key slot apid holds for MCP tools.
const DataAPIMCPServerKeySlot = "m"

// Data API MCP operations. Reads go to the read route; insert, update and
// write RPCs to the write route, which asks a person first for an agent key;
// delete to the delete route, which asks under the delete category.
const (
	DataAPIMCPSchema   = "schema"
	DataAPIMCPSelect   = "select"
	DataAPIMCPReadRPC  = "rpc"
	DataAPIMCPInsert   = "insert"
	DataAPIMCPUpdate   = "update"
	DataAPIMCPWriteRPC = "write_rpc"
	DataAPIMCPDelete   = "delete"
	// DataAPIMCPIndexes reads the live index inventory of the exposed
	// tables, for `gregale data-api insights` (ADR-20261130200000).
	DataAPIMCPIndexes = "indexes"
	// DataAPIMCPSignFile makes a signed link to one stored file, for
	// `gregale data-api storage link` and the MCP file link tool
	// (ADR-20261021101510 amendment 4). Body is the runtime's optional
	// {"expires_in", "download"}.
	DataAPIMCPSignFile = "sign_file"
)

// Problem codes of the MCP data routes.
const (
	CodeDataAPIMCPDisabled      = "data_api_mcp_disabled"
	CodeDataAPIMCPReadOnly      = "data_api_mcp_read_only"
	CodeDataAPIMCPUnreachable   = "data_api_mcp_unreachable"
	CodeDataAPIMCPResponseLarge = "data_api_mcp_response_too_large"
)

var (
	dataAPIMCPKey      = regexp.MustCompile(`^gdsk_[A-Za-z0-9_-]{43}$`)
	dataAPIMCPSchema   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	dataAPIMCPRelation = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
	dataAPIMCPFunction = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	dataAPIMCPBucket   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	// dataAPIMCPOptions are query parameters PostgREST reads as options
	// rather than filters; and=, or= and every column name filter.
	dataAPIMCPOptions = map[string]bool{"select": true, "order": true, "limit": true, "offset": true, "on_conflict": true, "columns": true}
)

// DataAPIMCPSettingsRequest turns MCP tools on for an app's Data API.
type DataAPIMCPSettingsRequest struct {
	Key      string `json:"key"`
	Subject  string `json:"subject,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// Validate checks the key's form and the subject's bounds.
func (r DataAPIMCPSettingsRequest) Validate() error {
	if !dataAPIMCPKey.MatchString(r.Key) {
		return errors.New("key must be a Data API server key (gdsk_…)")
	}
	return ValidateDataAPIMCPSubject(r.Subject)
}

// ValidateDataAPIMCPSubject checks the subject MCP data tools act as; empty
// means none. The runtime refuses longer subjects or line breaks.
func ValidateDataAPIMCPSubject(subject string) error {
	if len(subject) > DataAPIMCPSubjectMaxBytes || !utf8.ValidString(subject) || strings.ContainsAny(subject, "\r\n\x00") {
		return errors.New("subject must be at most 255 bytes of text on one line")
	}
	return nil
}

// DataAPIMCPSettingsResponse is whether an app's MCP data tools are on.
type DataAPIMCPSettingsResponse struct {
	App string `json:"app"`
	// Environment names the stage environment the settings belong to;
	// empty is production (ADR-590 amendment 2026-12-18).
	Environment string     `json:"environment,omitempty"`
	Enabled     bool       `json:"enabled"`
	Subject     string     `json:"subject,omitempty"`
	ReadOnly    bool       `json:"read_only,omitempty"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
}

// DataAPIMCPRequest is one operation on an app's Data API. Query is a
// PostgREST query string (select=, filters, order=, limit=); Body is the
// JSON row or rows to write, or a write RPC's arguments.
type DataAPIMCPRequest struct {
	Operation string          `json:"operation"`
	Schema    string          `json:"schema,omitempty"`
	Relation  string          `json:"relation,omitempty"`
	Function  string          `json:"function,omitempty"`
	Query     string          `json:"query,omitempty"`
	Body      json.RawMessage `json:"body,omitempty"`
	Upsert    bool            `json:"upsert,omitempty"`
	// Bucket and File name a stored file for sign_file.
	Bucket string `json:"bucket,omitempty"`
	File   string `json:"file,omitempty"`
}

// DataAPIMCPResponse is the Data API's answer. Body is its JSON.
type DataAPIMCPResponse struct {
	App          string          `json:"app"`
	Status       int             `json:"status"`
	Body         json.RawMessage `json:"body,omitempty"`
	ContentRange string          `json:"content_range,omitempty"`
	DurationMS   int64           `json:"duration_ms"`
}

// DataAPIMCPRoute names the route an operation belongs to: read, write or
// delete. It is empty for an unknown operation.
func DataAPIMCPRoute(operation string) string {
	switch operation {
	case DataAPIMCPSchema, DataAPIMCPSelect, DataAPIMCPReadRPC, DataAPIMCPIndexes, DataAPIMCPSignFile:
		return "read"
	case DataAPIMCPInsert, DataAPIMCPUpdate, DataAPIMCPWriteRPC:
		return "write"
	case DataAPIMCPDelete:
		return "delete"
	}
	return ""
}

// Validate checks the request against the route it arrived on, and returns
// the parsed query. Update and delete need at least one filter, so an agent
// never changes a whole table by leaving the filter out.
func (r DataAPIMCPRequest) Validate(route string) (url.Values, error) {
	if DataAPIMCPRoute(r.Operation) != route {
		return nil, errors.New("operation does not belong to this route")
	}
	if r.Schema != "" && !dataAPIMCPSchema.MatchString(r.Schema) {
		return nil, errors.New("schema must be a lowercase identifier")
	}
	if r.Operation == DataAPIMCPSignFile {
		return url.Values{}, r.validateSignFile()
	}
	if r.Bucket != "" || r.File != "" {
		return nil, errors.New("bucket and file apply to sign_file only")
	}
	rpc := r.Operation == DataAPIMCPReadRPC || r.Operation == DataAPIMCPWriteRPC
	if r.Operation == DataAPIMCPSchema || r.Operation == DataAPIMCPIndexes {
		if r.Function != "" || r.Relation != "" || r.Query != "" || len(r.Body) > 0 {
			return nil, errors.New(r.Operation + " takes no relation, function, query or body")
		}
		return url.Values{}, nil
	}
	if rpc != (r.Function != "") || rpc == (r.Relation != "") {
		return nil, errors.New("name a function for an RPC and a relation otherwise")
	}
	if (r.Function != "" && !dataAPIMCPFunction.MatchString(r.Function)) || (r.Relation != "" && !dataAPIMCPRelation.MatchString(r.Relation)) {
		return nil, errors.New("relation or function is not a valid identifier")
	}
	if len(r.Query) > DataAPIMCPQueryMaxBytes || strings.ContainsAny(r.Query, "#\r\n") {
		return nil, errors.New("query must be a PostgREST query string of at most 4 KiB")
	}
	query, err := url.ParseQuery(r.Query)
	if err != nil {
		return nil, errors.New("query is not a valid query string")
	}
	writes := r.Operation == DataAPIMCPInsert || r.Operation == DataAPIMCPUpdate || r.Operation == DataAPIMCPWriteRPC
	if writes != (len(r.Body) > 0) && r.Operation != DataAPIMCPWriteRPC {
		return nil, errors.New("body is required for insert and update, and refused otherwise")
	}
	if len(r.Body) > DataAPIMCPBodyMaxBytes || (len(r.Body) > 0 && !json.Valid(r.Body)) {
		return nil, errors.New("body must be JSON of at most 256 KiB")
	}
	if r.Upsert && r.Operation != DataAPIMCPInsert {
		return nil, errors.New("upsert applies to insert only")
	}
	if r.Operation == DataAPIMCPUpdate || r.Operation == DataAPIMCPDelete {
		filtered := false
		for name := range query {
			filtered = filtered || !dataAPIMCPOptions[name]
		}
		if !filtered {
			return nil, errors.New("update and delete need at least one filter, such as id=eq.42")
		}
	}
	return query, nil
}

// validateSignFile checks a sign_file request the way the runtime's storage
// routes do: a bucket identifier, a stored file name, and an optional JSON
// object body the runtime validates in full.
func (r DataAPIMCPRequest) validateSignFile() error {
	if r.Relation != "" || r.Function != "" || r.Query != "" || r.Schema != "" || r.Upsert {
		return errors.New("sign_file takes a bucket, a file and an optional body only")
	}
	if !dataAPIMCPBucket.MatchString(r.Bucket) {
		return errors.New("bucket must be a lowercase identifier")
	}
	if !ValidDataAPIStorageName(r.File) {
		return errors.New("file must be a stored file name of 1 to 1024 bytes, without control characters, backslashes, or empty, . or .. segments")
	}
	if len(r.Body) > DataAPIStorageSignBodyMaxBytes {
		return errors.New("body must be at most 4 KiB")
	}
	if len(r.Body) > 0 {
		var options map[string]json.RawMessage
		if json.Unmarshal(r.Body, &options) != nil || options == nil {
			return errors.New("body must be a JSON object")
		}
	}
	return nil
}

// DataAPISignedLink is the link a sign_file answer carries.
type DataAPISignedLink struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expires_at"`
}

// ErrDataAPISignedLinkShort reports a runtime from before amendment 4: it
// ignores the requested lifetime and signs for 60 seconds.
var ErrDataAPISignedLinkShort = errors.New("the Data API's runtime signs only 60-second links")

// ParseDataAPISignedLink reads a successful sign_file answer and checks that
// the runtime signed the link for expiresIn seconds, so a shorter link is
// never handed out as the one asked for.
func ParseDataAPISignedLink(body json.RawMessage, expiresIn int64) (DataAPISignedLink, error) {
	var link DataAPISignedLink
	if err := json.Unmarshal(body, &link); err != nil || link.URL == "" {
		return link, errors.New("the Data API's answer has no link")
	}
	parsed, err := url.Parse(link.URL)
	if err != nil || parsed.Query().Get("X-Amz-Expires") != strconv.FormatInt(expiresIn, 10) {
		return link, ErrDataAPISignedLinkShort
	}
	return link, nil
}

// ValidDataAPIStorageName reports whether name is a file name the Data API's
// storage routes accept: 1–1024 bytes, no control characters or backslashes,
// and no empty, "." or ".." segments.
func ValidDataAPIStorageName(name string) bool {
	if name == "" || len(name) > 1024 || !utf8.ValidString(name) {
		return false
	}
	for _, c := range name {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// HTTPMethod is the Data API method of the operation.
func (r DataAPIMCPRequest) HTTPMethod() string {
	switch r.Operation {
	case DataAPIMCPInsert, DataAPIMCPWriteRPC, DataAPIMCPSignFile:
		return http.MethodPost
	case DataAPIMCPUpdate:
		return http.MethodPatch
	case DataAPIMCPDelete:
		return http.MethodDelete
	}
	return http.MethodGet
}

// Path is the Data API path of the operation.
func (r DataAPIMCPRequest) Path() string {
	if r.Operation == DataAPIMCPSchema {
		return "/openapi.json"
	}
	if r.Operation == DataAPIMCPIndexes {
		return "/__gregale/indexes"
	}
	if r.Operation == DataAPIMCPSignFile {
		segments := strings.Split(r.File, "/")
		for i, segment := range segments {
			segments[i] = url.PathEscape(segment)
		}
		return "/storage/v1/sign/" + r.Bucket + "/" + strings.Join(segments, "/")
	}
	if r.Function != "" {
		return "/rest/v1/rpc/" + r.Function
	}
	return "/rest/v1/" + r.Relation
}

// DataAPIMCPPath is the path of app's MCP data tool route suffix ("" for
// the settings) in environment; "" or production is the app itself, any
// other name a stage of its project (ADR-590 amendment 2026-12-18). The
// stage is a path segment, not a query parameter, so an apid that predates
// stage keys answers 404 instead of serving production.
func DataAPIMCPPath(app, environment, suffix string) string {
	if environment == "" || environment == DefaultEnvScope || environment == "production" {
		return "/v1/apps/" + url.PathEscape(app) + "/data-api/mcp" + suffix
	}
	return "/v1/apps/" + url.PathEscape(app) + "/environments/" + url.PathEscape(environment) + "/data-api/mcp" + suffix
}

// DataAPIMCPSettings reports whether MCP data tools are on for app.
func (c *Client) DataAPIMCPSettings(ctx context.Context, app string) (DataAPIMCPSettingsResponse, error) {
	return c.DataAPIMCPSettingsIn(ctx, app, "")
}

// DataAPIMCPSettingsIn is DataAPIMCPSettings in environment.
func (c *Client) DataAPIMCPSettingsIn(ctx context.Context, app, environment string) (DataAPIMCPSettingsResponse, error) {
	var out DataAPIMCPSettingsResponse
	err := c.do(ctx, http.MethodGet, DataAPIMCPPath(app, environment, ""), nil, &out)
	return out, err
}

// EnableDataAPIMCP stores the key apid sends MCP data requests with.
func (c *Client) EnableDataAPIMCP(ctx context.Context, app string, req DataAPIMCPSettingsRequest) (DataAPIMCPSettingsResponse, error) {
	return c.EnableDataAPIMCPIn(ctx, app, "", req)
}

// EnableDataAPIMCPIn is EnableDataAPIMCP in environment: the stage's own key.
func (c *Client) EnableDataAPIMCPIn(ctx context.Context, app, environment string, req DataAPIMCPSettingsRequest) (DataAPIMCPSettingsResponse, error) {
	var out DataAPIMCPSettingsResponse
	err := c.do(ctx, http.MethodPut, DataAPIMCPPath(app, environment, ""), req, &out)
	return out, err
}

// DisableDataAPIMCP forgets the key; MCP data tools then refuse the app.
func (c *Client) DisableDataAPIMCP(ctx context.Context, app string) error {
	return c.DisableDataAPIMCPIn(ctx, app, "")
}

// DisableDataAPIMCPIn is DisableDataAPIMCP in environment.
func (c *Client) DisableDataAPIMCPIn(ctx context.Context, app, environment string) error {
	return c.do(ctx, http.MethodDelete, DataAPIMCPPath(app, environment, ""), nil, nil)
}

// DataAPIMCP sends one operation to app's Data API through apid.
func (c *Client) DataAPIMCP(ctx context.Context, app string, req DataAPIMCPRequest) (DataAPIMCPResponse, error) {
	return c.DataAPIMCPIn(ctx, app, "", req)
}

// DataAPIMCPIn is DataAPIMCP against the copy of app in environment.
func (c *Client) DataAPIMCPIn(ctx context.Context, app, environment string, req DataAPIMCPRequest) (DataAPIMCPResponse, error) {
	var out DataAPIMCPResponse
	route := DataAPIMCPRoute(req.Operation)
	if route == "" {
		return out, errors.New("unknown Data API operation")
	}
	err := c.do(ctx, http.MethodPost, DataAPIMCPPath(app, environment, "/"+route), req, &out)
	return out, err
}
