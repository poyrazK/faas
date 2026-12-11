package api

import (
	"context"
	"encoding/json"
	"net/url"
	"time"
)

// A sold MCP server's public listing (ADR-20261126175800).

// MCPListingTool is one tool on a listing.
type MCPListingTool struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// PutMCPListingRequest publishes or republishes an app's listing. Tools is
// the snapshot of the live server's tools/list the seller's CLI took.
type PutMCPListingRequest struct {
	Title    string           `json:"title"`
	Summary  string           `json:"summary,omitempty"`
	Endpoint string           `json:"endpoint"`
	Tools    []MCPListingTool `json:"tools"`
	// RegistryName is the server's MCP registry name, such as
	// io.github.acme/search; empty serves no server.json.
	RegistryName string `json:"registry_name,omitempty"`
	// ShowUsage shows the open customer count on the public page.
	ShowUsage bool `json:"show_usage,omitempty"`
	// ShowStatus shows the server's availability, error rate and latency
	// from real calls on the public page (ADR-20261209184217).
	ShowStatus bool `json:"show_status,omitempty"`
	// Contract is the live server's format-2 catalog contract
	// (mcphosting.MarshalContract) the CLI took with the tools. Production
	// deploys are then checked against it (ADR-20261127191645). Without
	// it a republish keeps the contract production deploys are checked
	// against now, and its probe secret, unless DropContract is set.
	Contract json.RawMessage `json:"contract,omitempty"`
	// DropContract republishes without a contract, which ends the gate.
	DropContract bool `json:"drop_contract,omitempty"`
	// ProbeSecret names an app secret holding a bearer token for a server
	// that checks credentials itself; the gate sends it when listing a
	// candidate's tools. Empty on a republish that keeps the contract keeps
	// the current one.
	ProbeSecret string `json:"probe_secret,omitempty"`
	// ScanReviewReason publishes despite high-severity tool safety scan
	// findings (ADR-20261128135329): the seller's audited reason, at most
	// MCPContractReasonMax bytes.
	ScanReviewReason string `json:"scan_review_reason,omitempty"`
	// BehaviorChecks are example calls with expected results (the
	// gregale-mcp.tests.json format, at most MCPBehaviorChecksMax) every
	// production deploy must still pass (ADR-20261129075023). Tool checks
	// may call only tools the contract marks readOnlyHint. Empty on a
	// republish keeps the stored checks; DropBehaviorChecks removes them.
	BehaviorChecks     json.RawMessage `json:"behavior_checks,omitempty"`
	DropBehaviorChecks bool            `json:"drop_behavior_checks,omitempty"`
}

// MCPListingResponse is the owner's view of a published listing.
type MCPListingResponse struct {
	App          string           `json:"app"`
	Title        string           `json:"title"`
	Summary      string           `json:"summary"`
	Endpoint     string           `json:"endpoint"`
	Tools        []MCPListingTool `json:"tools"`
	RegistryName string           `json:"registry_name,omitempty"`
	ShowUsage    bool             `json:"show_usage"`
	ShowStatus   bool             `json:"show_status,omitempty"`
	Version      int              `json:"version"`
	PublishedAt  time.Time        `json:"published_at"`
	// PageURL is the public page; ServerJSONURL is set with a registry name.
	PageURL       string `json:"page_url"`
	ServerJSONURL string `json:"server_json_url,omitempty"`
	// ContractSHA256 is the published tool contract's digest; empty when
	// the listing is not gated.
	ContractSHA256 string `json:"contract_sha256,omitempty"`
	ProbeSecret    string `json:"probe_secret,omitempty"`
	// ToolScan is the tool safety scan of what was published.
	ToolScan *MCPToolScan `json:"tool_scan,omitempty"`
	// BehaviorChecks are the stored behavior checks, every comparison's
	// match explicit; BehaviorChecksSHA256 digests them.
	BehaviorChecks       json.RawMessage `json:"behavior_checks,omitempty"`
	BehaviorChecksSHA256 string          `json:"behavior_checks_sha256,omitempty"`
}

// MCPToolScan is a tool safety scan as the seller sees it
// (ADR-20261128135329).
type MCPToolScan struct {
	RuleSet   int                  `json:"rule_set"`
	ScannedAt time.Time            `json:"scanned_at"`
	High      int                  `json:"high"`
	Medium    int                  `json:"medium"`
	Low       int                  `json:"low"`
	Truncated bool                 `json:"truncated,omitempty"`
	Findings  []MCPToolScanFinding `json:"findings"`
	// Review is the seller's reason for publishing despite high findings.
	Review string `json:"review,omitempty"`
}

// MCPToolScanFinding is one rule match of a tool safety scan.
type MCPToolScanFinding struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Excerpt  string `json:"excerpt,omitempty"`
	// TextSHA256 digests the whole field; a review covers that exact text.
	TextSHA256 string `json:"text_sha256,omitempty"`
}

// MCPToolScanBadge is what the public listing shows of the scan: no rules
// or excerpts.
type MCPToolScanBadge struct {
	RuleSet   int       `json:"rule_set"`
	ScannedAt time.Time `json:"scanned_at"`
	// Status is "clean" (no high-severity findings) or "reviewed" (the
	// seller shipped ReviewedHigh high findings with an audited reason).
	Status       string `json:"status"`
	ReviewedHigh int    `json:"reviewed_high,omitempty"`
	// Source is what was scanned: "listing", the tools the seller
	// published, or "deployment", the tools the live deployment served to
	// the platform's deploy check.
	Source string `json:"source"`
}

// MCPToolScanBadge statuses.
const (
	MCPToolScanClean    = "clean"
	MCPToolScanReviewed = "reviewed"

	MCPToolScanSourceListing    = "listing"
	MCPToolScanSourceDeployment = "deployment"
)

// MCPListingInstall is how a client adds the server.
type MCPListingInstall struct {
	CursorURL string `json:"cursor_url"`
	VSCodeURL string `json:"vscode_url"`
	// ClientConfig is a JSON client configuration for the server, as
	// {"mcpServers": {"<app>": {"url": "<endpoint>"}}}.
	ClientConfig json.RawMessage `json:"client_config"`
}

// PublicMCPListingResponse is what the public page shows.
type PublicMCPListingResponse struct {
	App         string               `json:"app"`
	Title       string               `json:"title"`
	Summary     string               `json:"summary"`
	Endpoint    string               `json:"endpoint"`
	Tools       []MCPListingTool     `json:"tools"`
	Plans       []ConsumerSignupPlan `json:"plans"`
	TrialDays   int                  `json:"trial_days,omitempty"`
	Livemode    bool                 `json:"livemode"`
	SignupOpen  bool                 `json:"signup_open"`
	SignupURL   string               `json:"signup_url,omitempty"`
	Install     MCPListingInstall    `json:"install"`
	PublishedAt time.Time            `json:"published_at"`
	// Customers is the open customer count, only when the seller shows it.
	Customers *int64 `json:"customers,omitempty"`
	// Changelog lists the tool contract changes shipped since the listing
	// was published, newest first (ADR-20261127191645).
	Changelog []MCPContractChangelogEntry `json:"changelog,omitempty"`
	// ToolScan is the tool safety scan badge of the tools the server serves
	// now (ADR-20261128135329).
	ToolScan *MCPToolScanBadge `json:"tool_scan,omitempty"`
	// Status is the server's record from its consumers' real calls, only
	// when the seller shows it (ADR-20261209184217 §3).
	Status *MCPListingStatus `json:"status,omitempty"`
}

// MCPListingStatus is the public status block: percentages and latency
// only, never call counts (those are the seller's usage to show or not).
type MCPListingStatus struct {
	// Window is the last MCPListingStatusWindowDays UTC days, today to date.
	Window MCPListingStatusSpan `json:"window"`
	// Days are the last MCPListingStatusStripDays UTC days, oldest first.
	Days []MCPListingStatusDay `json:"days"`
	// Incident is an open readiness incident: its scope and start only.
	Incident *MCPListingIncident `json:"incident,omitempty"`
}

// MCPListingStatusSpan is the status of a span. The percentages are zero
// when EnoughCalls is false (fewer than APIStatusMinDailyCalls a day).
type MCPListingStatusSpan struct {
	Days                int     `json:"days"`
	EnoughCalls         bool    `json:"enough_calls"`
	AvailabilityPercent float64 `json:"availability_percent,omitempty"`
	ErrorPercent        float64 `json:"error_percent,omitempty"`
	// MaintenanceHours are hours in a readiness maintenance window; they
	// are left out of the availability.
	MaintenanceHours int `json:"maintenance_hours,omitempty"`
	P50MS               int     `json:"p50_ms,omitempty"`
	P95MS               int     `json:"p95_ms,omitempty"`
}

// MCPListingStatusDay is one UTC day of the strip.
type MCPListingStatusDay struct {
	// Date is YYYY-MM-DD.
	Date                string  `json:"date"`
	EnoughCalls         bool    `json:"enough_calls"`
	AvailabilityPercent float64 `json:"availability_percent,omitempty"`
	MaintenanceHours    int     `json:"maintenance_hours,omitempty"`
}

// MCPListingIncident is an open readiness incident as the public sees it.
type MCPListingIncident struct {
	Scope     string    `json:"scope,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// GetMCPListing reads an app's published listing.
func (c *Client) GetMCPListing(ctx context.Context, app string) (MCPListingResponse, error) {
	var out MCPListingResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(app)+"/mcp-listing", nil, &out)
}

// PutMCPListing publishes or republishes an app's listing.
func (c *Client) PutMCPListing(ctx context.Context, app string, req PutMCPListingRequest) (MCPListingResponse, error) {
	var out MCPListingResponse
	return out, c.do(ctx, "PUT", "/v1/apps/"+url.PathEscape(app)+"/mcp-listing", req, &out)
}

// DeleteMCPListing unpublishes an app's listing.
func (c *Client) DeleteMCPListing(ctx context.Context, app string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+url.PathEscape(app)+"/mcp-listing", nil, nil)
}

// GetPublicMCPListing reads a published listing. It needs no credential.
func (c *Client) GetPublicMCPListing(ctx context.Context, app string) (PublicMCPListingResponse, error) {
	var out PublicMCPListingResponse
	return out, c.do(ctx, "GET", "/v1/consumer-signup/"+url.PathEscape(app)+"/listing", nil, &out)
}

// GetMCPListingServerJSON reads a listing's MCP registry server.json. It
// needs no credential.
func (c *Client) GetMCPListingServerJSON(ctx context.Context, app string) (json.RawMessage, error) {
	var out json.RawMessage
	return out, c.do(ctx, "GET", "/v1/consumer-signup/"+url.PathEscape(app)+"/server.json", nil, &out)
}
