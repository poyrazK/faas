package api

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Sandbox tools (ADR-20261218142233): a sandbox session published as a
// versioned tool. A version keeps the session's disk only; calls restore a
// clean, idle boot of it, run the version's command with the input on stdin
// and read a JSON object back.

// Sandbox tool version states.
const (
	SandboxToolPublishing = "publishing"
	SandboxToolReady      = "ready"
	SandboxToolFailed     = "failed"
)

// Publish pipeline steps (ADR-20261218142233 §4), in order.
const (
	SandboxToolStepSourceCheckpoint = "source_checkpoint"
	SandboxToolStepCleanBoot        = "clean_boot"
	SandboxToolStepReadyCheckpoint  = "ready_checkpoint"
	SandboxToolStepExamples         = "examples"
	SandboxToolStepCleanup          = "cleanup"
	SandboxToolStepDone             = "done"
)

// Version failure codes (ADR-20261218142233 §4).
const (
	SandboxToolErrSourceCheckpoint = "source_checkpoint_failed"
	SandboxToolErrCleanBoot        = "clean_boot_failed"
	// SandboxToolErrSecretFound: a file the version would ship holds a
	// credential; SandboxToolErrSecretCheck: that could not be checked.
	SandboxToolErrSecretFound     = "secret_found"
	SandboxToolErrSecretCheck     = "secret_check_failed"
	SandboxToolErrReadyCheckpoint = "ready_checkpoint_failed"
	SandboxToolErrExample         = "example_failed"
	SandboxToolErrTimeout         = "publish_timeout"
	SandboxToolErrDeleted         = "deleted"
)

// Problem codes of the sandbox tool routes.
const (
	CodeSandboxToolInvalid    = "sandbox_tool_invalid"
	CodeSandboxToolPublishing = "sandbox_tool_publishing"
	CodeSandboxToolUnsafe     = "sandbox_tool_unsafe"
	CodeSandboxToolNotFound   = "sandbox_tool_not_found"
	// CodeSandboxToolInputInvalid: a call's input fails the version's
	// input schema (422).
	CodeSandboxToolInputInvalid = "sandbox_tool_input_invalid"
	// CodeSandboxToolNotReady: the tool has no ready version, or the one
	// named is not ready (409).
	CodeSandboxToolNotReady = "sandbox_tool_not_ready"
	// CodeSandboxToolGranteeNotFound: no account has the email, and no org
	// the slug, a grant names (404).
	CodeSandboxToolGranteeNotFound = "sandbox_tool_grantee_not_found"
	// CodeSandboxToolPeriodOpen: the month to finalize has not ended, or
	// a priced grantee call of it still runs (409).
	CodeSandboxToolPeriodOpen = "sandbox_tool_period_open"
	// CodeSandboxToolSpendCap: grantees' calls of the tool reached the
	// monthly cap its owner set (403).
	CodeSandboxToolSpendCap = "sandbox_tool_spend_cap_reached"
	// CodeSandboxToolInvoiceOverdue: the grantee's statement invoice from
	// the tool's owner is overdue past the owner's rule (402).
	CodeSandboxToolInvoiceOverdue = "sandbox_tool_invoice_overdue"
)

// SandboxToolIODir is the guest directory a call's input and result use:
// input.json is the command's stdin, output.json (when the command writes
// it) its result.
const (
	SandboxToolIODir      = "/workspace/.gregale"
	SandboxToolInputPath  = SandboxToolIODir + "/input.json"
	SandboxToolOutputPath = SandboxToolIODir + "/output.json"
	// SandboxToolFilesDir is where a call's command leaves files; they come
	// back as one archive with a signed download link.
	SandboxToolFilesDir = SandboxToolIODir + "/out"
)

var sandboxToolName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

// ValidSandboxToolName reports a tool name an account may publish.
func ValidSandboxToolName(name string) bool { return sandboxToolName.MatchString(name) }

// SandboxToolExample is one input the publish pipeline runs, and that the
// version's description shows.
type SandboxToolExample struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// PublishSandboxToolRequest is POST /v1/sandbox-tools: the session's disk
// becomes the next version of the account's tool Name.
type PublishSandboxToolRequest struct {
	SandboxID string `json:"sandbox_id"`
	Name      string `json:"name"`
	// Command is the argv a call runs in /workspace. Entrypoint is the
	// short form: a file under /workspace whose extension picks the
	// interpreter. Exactly one is set.
	Command      []string             `json:"command,omitempty"`
	Entrypoint   string               `json:"entrypoint,omitempty"`
	Description  string               `json:"description"`
	InputSchema  json.RawMessage      `json:"input_schema"`
	OutputSchema json.RawMessage      `json:"output_schema,omitempty"`
	Examples     []SandboxToolExample `json:"examples"`
	TimeoutSec   int                  `json:"timeout_sec,omitempty"`
	// PriceMillicents is what another account pays the owner per
	// succeeded call, in USD millicents (100,000 per dollar); 0 is free.
	PriceMillicents int64 `json:"price_millicents,omitempty"`
}

// SandboxToolExampleResult is one example's outcome at publish.
type SandboxToolExampleResult struct {
	Name       string          `json:"name"`
	Passed     bool            `json:"passed"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	Output     json.RawMessage `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
	StderrTail string          `json:"stderr_tail,omitempty"`
	DurationMS int64           `json:"duration_ms"`
}

// SandboxToolVersion is one version of a sandbox tool.
type SandboxToolVersion struct {
	N            int                  `json:"n"`
	State        string               `json:"state"`
	Step         string               `json:"step,omitempty"`
	Command      []string             `json:"command"`
	Description  string               `json:"description"`
	InputSchema  json.RawMessage      `json:"input_schema"`
	OutputSchema json.RawMessage      `json:"output_schema,omitempty"`
	Examples     []SandboxToolExample `json:"examples"`
	TimeoutSec   int                  `json:"timeout_sec"`
	// PriceMillicents is the version's per-call price (USD millicents).
	PriceMillicents int64                      `json:"price_millicents"`
	SourceID        string                     `json:"source_sandbox_id"`
	Results         []SandboxToolExampleResult `json:"example_results,omitempty"`
	Error           *SandboxToolError          `json:"error,omitempty"`
	CreatedAt       time.Time                  `json:"created_at"`
	ReadyAt         *time.Time                 `json:"ready_at,omitempty"`
}

// SandboxToolError says why a version failed.
type SandboxToolError struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// SandboxTool is one tool: its newest ready version, and on a single
// tool's read every version, newest first.
type SandboxTool struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	LatestN   int                  `json:"latest_version,omitempty"`
	CreatedAt time.Time            `json:"created_at"`
	Versions  []SandboxToolVersion `json:"versions,omitempty"`
	// SpendCapMillicents is the most grantees' calls may cost the owner in
	// a UTC month (USD millicents); absent without a cap. GranteeSpend is
	// this month so far, on a single tool's read.
	SpendCapMillicents int64             `json:"spend_cap_millicents,omitempty"`
	GranteeSpend       *SandboxToolSpend `json:"grantee_spend,omitempty"`
}

// SandboxToolSpend is what other accounts' calls of a tool cost its owner in
// a month, their measured sandbox time at the overage rate. HeldMillicents
// is the most the calls still running or being measured may add.
type SandboxToolSpend struct {
	Period          string `json:"period"`
	SpentMillicents int64  `json:"spent_millicents"`
	HeldMillicents  int64  `json:"held_millicents"`
}

// SetSandboxToolSpendCapRequest is PUT /v1/sandbox-tools/{name}/spend-cap:
// refuse grantees' calls once they could cost the owner more than
// MonthlyMillicents in a UTC month. The owner's own calls never count.
type SetSandboxToolSpendCapRequest struct {
	MonthlyMillicents int64 `json:"monthly_millicents"`
}

// Terms are the cap as a query parameter, for the approval page (see
// GrantSandboxToolRequest.Terms).
func (r SetSandboxToolSpendCapRequest) Terms() url.Values {
	return url.Values{"monthly_millicents": {strconv.FormatInt(r.MonthlyMillicents, 10)}}
}

// PutSandboxToolBillingPolicyRequest is PUT
// /v1/sandbox-tool-statements/billing-policy: refuse a grantee's calls once
// its statement invoice is this many days past due (0: at once).
type PutSandboxToolBillingPolicyRequest struct {
	BlockOverdueAfterDays *int `json:"block_overdue_after_days"`
}

// Terms are the rule as a query parameter, for the approval page.
func (r PutSandboxToolBillingPolicyRequest) Terms() url.Values {
	v := url.Values{}
	if r.BlockOverdueAfterDays != nil {
		v.Set("block_overdue_after_days", strconv.Itoa(*r.BlockOverdueAfterDays))
	}
	return v
}

// SandboxToolBillingPolicy is the owner's overdue rule and the grantees it
// refuses now.
type SandboxToolBillingPolicy struct {
	BlockOverdueAfterDays int                         `json:"block_overdue_after_days"`
	Blocked               []SandboxToolBlockedGrantee `json:"blocked"`
}

// SandboxToolBlockedGrantee is a grantee whose calls are refused, with its
// oldest overdue statement.
type SandboxToolBlockedGrantee struct {
	Grantee         SandboxToolGrantee `json:"grantee"`
	StatementID     string             `json:"statement_id"`
	Period          string             `json:"period"`
	TotalMillicents int64              `json:"total_millicents"`
	DueAt           time.Time          `json:"due_at"`
}

// PublishSandboxToolResponse answers a publish: the tool and the version
// now publishing.
type PublishSandboxToolResponse struct {
	Tool    SandboxTool        `json:"tool"`
	Version SandboxToolVersion `json:"version"`
}

// ListSandboxToolsResponse is GET /v1/sandbox-tools.
type ListSandboxToolsResponse struct {
	Tools []SandboxTool `json:"tools"`
}

// Sandbox tool call states (ADR-20261218142233 §6).
const (
	SandboxToolCallQueued    = "queued"
	SandboxToolCallRunning   = "running"
	SandboxToolCallSucceeded = "succeeded"
	SandboxToolCallFailed    = "failed"
)

// Call failure codes. SandboxToolCallErrTool is the command's own failure
// (a non-zero exit, a timeout, a result that is not a JSON object or fails
// the output schema), an MCP tool error; the rest are the platform's.
const (
	SandboxToolCallErrTool     = "tool_error"
	SandboxToolCallErrStart    = "start_failed"
	SandboxToolCallErrDispatch = "dispatch_failed"
	SandboxToolCallErrTimeout  = "call_timeout"
	SandboxToolCallErrDeleted  = "deleted"
	SandboxToolCallErrFiles    = "files_failed"
)

// CallSandboxToolRequest is POST /v1/sandbox-tools/{name}/calls: Input
// for the tool's newest ready version, or Version when set. An
// Idempotency-Key header makes a repeated request answer with the call the
// first made.
type CallSandboxToolRequest struct {
	Input   json.RawMessage `json:"input"`
	Version int             `json:"version,omitempty"`
}

// SandboxToolCall is one call of a sandbox tool. Output is the result once
// succeeded; a failed call has Error, and its exit code and stderr tail
// when its command ran.
type SandboxToolCall struct {
	ID         string            `json:"id"`
	Tool       string            `json:"tool"`
	Version    int               `json:"version"`
	State      string            `json:"state"`
	Output     json.RawMessage   `json:"output,omitempty"`
	ExitCode   *int              `json:"exit_code,omitempty"`
	StderrTail string            `json:"stderr_tail,omitempty"`
	Error      *SandboxToolError `json:"error,omitempty"`
	// Files is the archive of the files the command left under
	// SandboxToolFilesDir, with a download link signed for this read.
	Files      *SandboxToolCallFiles `json:"files,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
	StartedAt  *time.Time            `json:"started_at,omitempty"`
	FinishedAt *time.Time            `json:"finished_at,omitempty"`
	DurationMS int64                 `json:"duration_ms,omitempty"`
	// PriceMillicents is the per-call price agreed when a grantee made the
	// call (USD millicents); Charged says the grantee owes it, which only
	// a succeeded call does.
	PriceMillicents int64 `json:"price_millicents,omitempty"`
	Charged         bool  `json:"charged,omitempty"`
}

// SandboxToolCallerOwner is the caller kind of the owner's own calls; a
// grantee's calls have its grant's kind.
const SandboxToolCallerOwner = "owner"

// SandboxToolCallerSelf is the caller filter that picks the owner's own
// calls. It is shorter than any org slug (MinOrgSlugLen).
const SandboxToolCallerSelf = "me"

// ListSandboxToolCallsQuery filters GET /v1/sandbox-tools/{name}/calls.
// Caller is a grantee's email or org slug, or SandboxToolCallerSelf. Cursor
// is the previous page's NextCursor.
type ListSandboxToolCallsQuery struct {
	Caller string
	State  string
	Limit  int
	Cursor string
}

// SandboxToolCallSummary is one call in its tool's history. Read the call
// itself for its result and files.
type SandboxToolCallSummary struct {
	ID              string             `json:"id"`
	Version         int                `json:"version"`
	State           string             `json:"state"`
	Caller          SandboxToolGrantee `json:"caller"`
	ExitCode        *int               `json:"exit_code,omitempty"`
	Error           *SandboxToolError  `json:"error,omitempty"`
	CreatedAt       time.Time          `json:"created_at"`
	StartedAt       *time.Time         `json:"started_at,omitempty"`
	FinishedAt      *time.Time         `json:"finished_at,omitempty"`
	DurationMS      int64              `json:"duration_ms,omitempty"`
	PriceMillicents int64              `json:"price_millicents,omitempty"`
	Charged         bool               `json:"charged,omitempty"`
}

// SandboxToolCallTotals adds up a tool's calls of the last RetentionDays,
// in every state. ChargedMillicents is what grantees owe for them.
type SandboxToolCallTotals struct {
	Calls             int64 `json:"calls"`
	Succeeded         int64 `json:"succeeded"`
	Failed            int64 `json:"failed"`
	Active            int64 `json:"active"`
	AverageDurationMS int64 `json:"average_duration_ms"`
	ChargedMillicents int64 `json:"charged_millicents"`
	RetentionDays     int   `json:"retention_days"`
}

// ListSandboxToolCallsResponse is GET /v1/sandbox-tools/{name}/calls: the
// tool's calls, newest first, and on the first page the totals of every
// call the caller filter picks.
type ListSandboxToolCallsResponse struct {
	Calls      []SandboxToolCallSummary `json:"calls"`
	Totals     *SandboxToolCallTotals   `json:"totals,omitempty"`
	NextCursor string                   `json:"next_cursor,omitempty"`
}

// Done reports a call that will not change again.
func (c SandboxToolCall) Done() bool {
	return c.State == SandboxToolCallSucceeded || c.State == SandboxToolCallFailed
}

// SandboxToolCallFiles is a call's file archive (a tar of
// SandboxToolFilesDir). URL is a download link signed for one read, empty
// once the archive expired.
type SandboxToolCallFiles struct {
	SnapshotID string    `json:"snapshot_id"`
	Bytes      int64     `json:"bytes"`
	SHA256     string    `json:"sha256"`
	Entries    int64     `json:"entries,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
	URL        string    `json:"url,omitempty"`
}

// Grantee kinds of a sandbox tool grant.
const (
	SandboxToolGranteeAccount = "account"
	SandboxToolGranteeOrg     = "org"
)

// GrantSandboxToolRequest is POST /v1/sandbox-tools/{name}/grants: let
// Grantee (an account's email or an org's slug) call the tool's versions
// MinVersion through MaxVersion (0: every later one) at most CallsPerDay a
// day, for ExpiresInDays days. The calls run in, and are billed to, the
// owner's account. A grantee that already has a grant gets this one
// instead.
type GrantSandboxToolRequest struct {
	Grantee       string `json:"grantee"`
	MinVersion    int    `json:"min_version,omitempty"`
	MaxVersion    int    `json:"max_version,omitempty"`
	CallsPerDay   int    `json:"calls_per_day"`
	ExpiresInDays int    `json:"expires_in_days,omitempty"`
	// PriceMillicents, when set, replaces the version's per-call price for
	// this grantee (USD millicents; 0 makes the grantee's calls free).
	PriceMillicents *int64 `json:"price_millicents,omitempty"`
}

// Terms are the grant's set fields as query parameters. The page where a
// person approves an agent's request shows its URL, not its body, so an
// agent's grant repeats the body's terms there (ADR-20261218142233
// amendment 3); apid refuses one whose URL and body differ.
func (r GrantSandboxToolRequest) Terms() url.Values {
	v := url.Values{"grantee": {r.Grantee}, "calls_per_day": {strconv.Itoa(r.CallsPerDay)}}
	for key, n := range map[string]int{"min_version": r.MinVersion, "max_version": r.MaxVersion, "expires_in_days": r.ExpiresInDays} {
		if n != 0 {
			v.Set(key, strconv.Itoa(n))
		}
	}
	if r.PriceMillicents != nil {
		v.Set("price_millicents", strconv.FormatInt(*r.PriceMillicents, 10))
	}
	return v
}

// SetSandboxToolPriceRequest is PUT /v1/sandbox-tools/{name}/price: set
// Version's (0: the newest ready one) per-call price for calls made from
// now on. A call keeps the price it was made at.
type SetSandboxToolPriceRequest struct {
	Version         int   `json:"version,omitempty"`
	PriceMillicents int64 `json:"price_millicents"`
}

// SandboxToolGrantee is who a grant names.
type SandboxToolGrantee struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// SandboxToolGrant is one live grant of a tool.
type SandboxToolGrant struct {
	ID          string             `json:"id"`
	Tool        string             `json:"tool"`
	Grantee     SandboxToolGrantee `json:"grantee"`
	MinVersion  int                `json:"min_version"`
	MaxVersion  int                `json:"max_version,omitempty"`
	CallsPerDay int                `json:"calls_per_day"`
	// PriceMillicents is the grantee's own per-call price; unset means
	// the version's.
	PriceMillicents *int64    `json:"price_millicents,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
	CreatedAt       time.Time `json:"created_at"`
}

// ListSandboxToolGrantsResponse is GET /v1/sandbox-tools/{name}/grants.
type ListSandboxToolGrantsResponse struct {
	Grants []SandboxToolGrant `json:"grants"`
}

// GrantedSandboxTool is another account's tool the caller may call, as
// Name (OWNER.TOOL, OWNER the owner's handle) with the newest version the
// grant covers.
type GrantedSandboxTool struct {
	Name         string          `json:"name"`
	Owner        string          `json:"owner"`
	Tool         string          `json:"tool"`
	GrantID      string          `json:"grant_id"`
	Version      int             `json:"version,omitempty"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	MinVersion   int             `json:"min_version"`
	MaxVersion   int             `json:"max_version,omitempty"`
	CallsPerDay  int             `json:"calls_per_day"`
	// PriceMillicents is what the caller pays per succeeded call of
	// Version (USD millicents).
	PriceMillicents int64     `json:"price_millicents"`
	ExpiresAt       time.Time `json:"expires_at"`
}

// ListGrantedSandboxToolsResponse is GET /v1/sandbox-tools-granted.
type ListGrantedSandboxToolsResponse struct {
	Tools []GrantedSandboxTool `json:"tools"`
}

// SplitSandboxToolName splits a granted tool's OWNER.TOOL; owner is empty
// for one of the caller's own tools. Tool names never contain a dot.
func SplitSandboxToolName(name string) (owner, tool string) {
	if i := strings.IndexByte(name, '.'); i >= 0 {
		return name[:i], name[i+1:]
	}
	return "", name
}

// Sandbox tool statement statuses (ADR-20261218142233 §9): an open
// statement is the month's charges so far; a finalized one is frozen and
// can be exported to the owner's billing provider.
const (
	SandboxToolStatementOpen      = "open"
	SandboxToolStatementFinalized = "finalized"
)

// SandboxToolStatementLine is one tool version's succeeded calls at one
// price.
type SandboxToolStatementLine struct {
	Tool             string `json:"tool"`
	Version          int    `json:"version"`
	PriceMillicents  int64  `json:"price_millicents"`
	Calls            int64  `json:"calls"`
	AmountMillicents int64  `json:"amount_millicents"`
}

// SandboxToolStatement is what one grantee owes the owner for one UTC month
// (Period, YYYY-MM) of priced, succeeded calls. Invoice is its export to
// the owner's billing provider, with the provider's payment status.
type SandboxToolStatement struct {
	ID              string                          `json:"id,omitempty"`
	Period          string                          `json:"period"`
	Status          string                          `json:"status"`
	Grantee         SandboxToolGrantee              `json:"grantee"`
	Currency        string                          `json:"currency"`
	Lines           []SandboxToolStatementLine      `json:"lines"`
	TotalMillicents int64                           `json:"total_millicents"`
	FinalizedAt     *time.Time                      `json:"finalized_at,omitempty"`
	Invoice         *StatementInvoiceExportResponse `json:"invoice,omitempty"`
}

// ListSandboxToolStatementsResponse is GET /v1/sandbox-tool-statements:
// one month's finalized statements, and open ones for grantees not
// finalized yet.
type ListSandboxToolStatementsResponse struct {
	Statements []SandboxToolStatement `json:"statements"`
}

// FinalizeSandboxToolStatementsRequest is POST
// /v1/sandbox-tool-statements/finalize: freeze one statement per grantee
// for Period (YYYY-MM), a month that has ended.
type FinalizeSandboxToolStatementsRequest struct {
	Period string `json:"period"`
}

// InvoiceSandboxToolStatementRequest is POST
// /v1/sandbox-tool-statements/{id}/invoice: export the finalized statement
// to the account's own billing provider (default stripe) for Customer, the
// provider's customer reference.
type InvoiceSandboxToolStatementRequest struct {
	Provider string `json:"provider,omitempty"`
	Customer string `json:"customer"`
}
