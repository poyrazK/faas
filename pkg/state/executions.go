package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ExecutionEventType is the bounded event vocabulary exposed by the
// resumable execution stream. Events never contain source or input.
type ExecutionEventType string

const (
	ExecutionEventStatus   ExecutionEventType = "status"
	ExecutionEventStdout   ExecutionEventType = "stdout"
	ExecutionEventStderr   ExecutionEventType = "stderr"
	ExecutionEventTerminal ExecutionEventType = "terminal"
	// Gap is synthesized on reads when the requested cursor predates the
	// retained replay log. The complete bounded output remains in the receipt.
	ExecutionEventGap      ExecutionEventType = "gap"
	ExecutionEventMaxBytes                    = 64 * 1024
)

// ExecutionEvent is a control-plane event for one disposable execution.
// Sequence is globally monotonic so clients can reconnect with the value of
// the last SSE id they received. Payload is already JSON encoded and bounded.
type ExecutionEvent struct {
	ExecutionID string
	AccountID   string
	Sequence    int64
	Type        ExecutionEventType
	Payload     json.RawMessage
	CreatedAt   time.Time
}

// ExecutionEventStore is optional so older Store test doubles remain source
// compatible. Production PgStore and MemStore implement it; callers must
// type-assert before using the event stream.
type ExecutionEventStore interface {
	AppendExecutionEvent(ctx context.Context, accountID, executionID string, eventType ExecutionEventType, payload json.RawMessage, at time.Time) (ExecutionEvent, error)
	ListExecutionEvents(ctx context.Context, accountID, executionID string, afterSequence int64, limit int) ([]ExecutionEvent, error)
}

// Execution is the durable, payload-free projection of one disposable
// one-shot execution. Source and input deliberately live in ExecutionClaim
// only, after a scheduler has acquired the row's lease.
type Execution struct {
	Attribution        *api.RunAttribution
	Task               *api.ExecutionTaskRef
	EnvironmentID      string
	InputFileBytes     int64
	Profile            api.ExecutionProfile
	RuntimeImageDigest string
	ID                 string
	AccountID          string
	WorkflowID         string
	StepLabel          string
	// RunsPrincipalID is the stable API-key family that created this run.
	// Nil rows are legacy or dashboard-created and remain visible to
	// account-wide principals only.
	RunsPrincipalID  *string `json:"-"`
	Runtime          api.ExecutionRuntime
	Status           api.ExecutionStatus
	NetworkMode      api.ExecutionNetworkMode
	NetworkAllow     []string // the domain names an allowlist Run may reach
	Limits           api.ResolvedExecutionLimits
	SourceBytes      int
	InputBytes       int
	DeadlineAt       time.Time
	LeaseToken       *string
	LeaseOwner       *string
	LeaseExpiresAt   *time.Time
	CancelRequested  *time.Time
	Artifacts        []api.ExecutionArtifact
	Result           json.RawMessage
	ResultValidation *api.ExecutionResultValidation
	Stdout           string
	Stderr           string
	OutputTruncated  bool
	ExitCode         *int
	FailureCode      *string
	FailureMessage   *string
	Usage            api.ExecutionUsage
	StartedAt        *time.Time
	// StartPath is how the VM started; empty until the Run is running and on
	// rows started before the column existed.
	StartPath  api.ExecutionStartPath
	FinishedAt *time.Time
	// OutputExpiredAt is set when the retention sweep cleared the output.
	OutputExpiredAt *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ExecutionClaim is returned only to the schedd claim path. The encrypted
// payload stays opaque to pkg/state and is never returned by customer reads.
type ExecutionClaim struct {
	Execution
	SealedPayload []byte
	PayloadKID    string
	// OutboundIntegrationIDs is scheduler-only metadata, separate from the
	// encrypted guest request. A future broker must recheck each live grant.
	OutboundIntegrationIDs []string `json:"-"`
}

// CreateExecutionParams contains an already-resolved execution request and
// its caller-payload ciphertext. AdmittedAt and DeadlineAt are supplied
// together so queue time is part of the immutable wall-clock budget.
type CreateExecutionParams struct {
	Pipeline                 *ExecutionPipelineAdmission
	CustomerRef              string
	ControlAccountWide       bool
	Task                     *ExecutionTaskAdmission
	FilesAccountWide         bool
	AccountID                string
	WorkflowID               string
	StepLabel                string
	RunsPrincipalID          *string                            `json:"-"`
	ArtifactGrantRedemptions []ExecutionArtifactGrantRedemption `json:"-"`
	OutboundIntegrationIDs   []string                           `json:"-"`
	Request                  api.ResolvedExecutionRequest
	SourceBytes              int
	InputBytes               int
	AdmittedAt               time.Time
	DeadlineAt               time.Time
	SealedPayload            []byte
	PayloadKID               string
}

// ExecutionArtifactGrant authorizes a different Runs key family to import one
// named artifact. TokenHash is internal capability material and is never
// serialized or returned by public APIs.
type ExecutionArtifactGrant struct {
	ID                  string     `json:"-"`
	AccountID           string     `json:"-"`
	SourceExecutionID   string     `json:"-"`
	ArtifactName        string     `json:"-"`
	CreatorPrincipalID  *string    `json:"-"`
	TokenHash           []byte     `json:"-"`
	ExpiresAt           time.Time  `json:"-"`
	RedeemedAt          *time.Time `json:"-"`
	RedeemedExecutionID *string    `json:"-"`
	RevokedAt           *time.Time `json:"-"`
	CreatedAt           time.Time  `json:"-"`
}

type CreateExecutionArtifactGrantParams struct {
	ID                 string    `json:"-"`
	AccountID          string    `json:"-"`
	SourceExecutionID  string    `json:"-"`
	ArtifactName       string    `json:"-"`
	CreatorPrincipalID *string   `json:"-"`
	TokenHash          []byte    `json:"-"`
	ExpiresAt          time.Time `json:"-"`
	CreatedAt          time.Time `json:"-"`
}

type ExecutionArtifactGrantRedemption struct {
	GrantID   string `json:"-"`
	TokenHash []byte `json:"-"`
}

// ExecutionArtifactGrantStore is an optional extension so existing focused
// Store test doubles remain source compatible. Implementations must atomically
// redeem grants together with execution admission.
type ExecutionArtifactGrantStore interface {
	CreateExecutionArtifactGrant(ctx context.Context, params CreateExecutionArtifactGrantParams) (ExecutionArtifactGrant, error)
	ExecutionArtifactGrantByToken(ctx context.Context, accountID string, tokenHash []byte, at time.Time) (ExecutionArtifactGrant, error)
	RevokeExecutionArtifactGrant(ctx context.Context, accountID, grantID string, principalID *string, accountWide bool, at time.Time) (ExecutionArtifactGrant, error)
}

// CompleteExecutionParams is the scheduler-owned compare-and-swap that makes
// an execution terminal. LeaseToken prevents a stale scheduler from
// overwriting a row recovered by a newer owner.
type CompleteExecutionParams struct {
	ID               string
	LeaseToken       string
	Status           api.ExecutionStatus
	Artifacts        []api.ExecutionArtifact
	Result           json.RawMessage
	ResultValidation *api.ExecutionResultValidation
	Stdout           string
	Stderr           string
	OutputTruncated  bool
	ExitCode         *int
	FailureCode      *string
	FailureMessage   *string
	Usage            api.ExecutionUsage
	FinishedAt       time.Time
	// OutputEventsPersisted is true when stdout/stderr were appended by the
	// live execution stream. Terminalization must not append the same bytes a
	// second time; false preserves the unary execution behavior.
	OutputEventsPersisted bool
}

// ExecutionSweepResult reports the recovery work completed in one bounded
// sweep. Restoring leases can be requeued because MarkExecutionRunning is the
// dispatch fence; running leases are terminalized and never replayed.
type ExecutionSweepResult struct {
	ExpiredQueued    int
	RequeuedRestores int
	FinishedRestores int
	FinishedRuns     int
	PayloadsDeleted  int
}

// ExecutionQueueStats is a payload-free snapshot of work that is eligible for
// dispatch at a point in time. OldestCreatedAt is nil when the queue is empty.
// It is intentionally separate from Execution so queue dashboards never need
// to read source, input, or terminal output.
type ExecutionQueueStats struct {
	Queued          int
	OldestCreatedAt *time.Time
}

// ExecutionQueueAccount is the bounded scheduling view for one account with
// queued execution work. AccountID is used only by the scheduler to select a
// fair claim; it must never be exported as a metric label.
type ExecutionQueueAccount struct {
	AccountID       string
	Queued          int
	OldestCreatedAt time.Time
}

// ExecutionQueueStore is an optional scheduler extension. Older focused test
// doubles may implement only ExecutionStore and continue to use the global
// oldest-first claim path. Production stores implement these methods so the
// coordinator can spread workers across accounts without changing the durable
// execution state machine.
type ExecutionQueueStore interface {
	ExecutionQueueStats(ctx context.Context, at time.Time) (ExecutionQueueStats, error)
	ListExecutionQueueAccounts(ctx context.Context, at time.Time, limit int) ([]ExecutionQueueAccount, error)
	ClaimExecutionForAccount(ctx context.Context, accountID, owner string, claimedAt time.Time, leaseDuration time.Duration) (ExecutionClaim, error)
}

// ExecutionQueueCursorStore advances the bounded account page across the
// complete queue, rather than repeatedly sampling the same UUID prefix.
type ExecutionQueueCursorStore interface {
	ListExecutionQueueAccountsAfter(ctx context.Context, at time.Time, afterAccountID string, limit int) ([]ExecutionQueueAccount, error)
}

// ExecutionUsageSummary is the account-scoped aggregate of terminal
// disposable executions in one UTC calendar month. It is backed by the
// append-only execution usage ledger rather than the payload-bearing
// execution row so payload cleanup cannot remove billing facts.
type ExecutionUsageSummary struct {
	AccountID    string
	Month        time.Time
	Runs         int64
	WallTimeMS   int64
	CPUTimeMS    int64
	PeakMemoryMB int64
	OutputBytes  int64
	Succeeded    int64
	Failed       int64
	TimedOut     int64
	OutOfMemory  int64
	Cancelled    int64
}

// ExecutionUsageStore is deliberately narrower than Store. The scheduler
// writes the ledger inside its terminalization transaction; customer reads
// use this optional seam so older Store test doubles remain source-compatible.
type ExecutionUsageStore interface {
	ExecutionUsageByAccount(ctx context.Context, accountID string, month time.Time) (ExecutionUsageSummary, error)
}

// ExecutionWorkflowStore provides workflow-filtered run pages and an aggregate
// summary. Both methods must apply account and optional key-family ownership
// in storage before returning data.
type ExecutionWorkflowStore interface {
	ListExecutionsByWorkflow(ctx context.Context, accountID, workflowID string, principalID *string, status api.ExecutionStatus, limit, offset int) ([]Execution, error)
	// ExecutionWorkflowStepByLabel requires a concrete principal so managed
	// continuation can recover a receipt without crossing key-family boundaries.
	ExecutionWorkflowStepByLabel(ctx context.Context, accountID, workflowID string, principalID *string, stepLabel string) (Execution, error)
	ExecutionWorkflowSummary(ctx context.Context, accountID, workflowID string, principalID *string) (ExecutionWorkflowResponse, error)
}

// ExecutionWorkflowResponse is the storage-layer aggregate used to build the
// public workflow summary without returning individual cross-family receipts.
type ExecutionWorkflowResponse struct {
	RunCount     int64
	StatusCounts api.ExecutionWorkflowStatusCounts
	Usage        api.ExecutionWorkflowUsage
}

// ExecutionDailyQuotaError is returned when an account has admitted its plan's
// Runs for the last api.ExecutionRunsWindow. Observed includes the refused Run.
type ExecutionDailyQuotaError struct {
	Limit    int
	Observed int
}

func (e *ExecutionDailyQuotaError) Error() string {
	return fmt.Sprintf("state: daily execution limit reached (limit=%d, observed=%d)", e.Limit, e.Observed)
}

// ExecutionQuotaError is returned when atomic admission observes the active
// per-account limit. Observed includes the execution the caller attempted to
// admit, matching the API problem-detail convention.
type ExecutionQuotaError struct {
	Limit    int
	Observed int
}

func (e *ExecutionQuotaError) Error() string {
	return fmt.Sprintf("state: execution concurrency exceeded (limit=%d, observed=%d)", e.Limit, e.Observed)
}

func (e *ExecutionQuotaError) Is(target error) bool {
	return target == ErrExecutionQuotaExceeded
}

var (
	ErrExecutionRuntimeUnpinned                = errors.New("state: execution runtime is not pinned")
	ErrExecutionQuotaExceeded                  = errors.New("state: execution concurrency exceeded")
	ErrExecutionsNotAllowed                    = errors.New("state: executions are not allowed for account plan")
	ErrExecutionLeaseLost                      = errors.New("state: execution lease lost")
	ErrExecutionInvalid                        = errors.New("state: invalid execution")
	ErrExecutionInvalidTerminal                = errors.New("state: invalid execution terminal transition")
	ErrExecutionWorkflowStepExists             = errors.New("state: agent workflow step already exists")
	ErrExecutionArtifactGrantUnavailable       = errors.New("state: execution artifact grant unavailable")
	ErrExecutionOutboundIntegrationUnavailable = errors.New("state: execution outbound integration unavailable")
)

func isAgentWorkflowStep(params CreateExecutionParams) bool {
	return params.RunsPrincipalID != nil && params.WorkflowID != "" && strings.HasPrefix(params.StepLabel, "gwf:")
}

// ExecutionStore is split from Store so scheduler-focused tests and future
// daemons can depend on the narrow ownership surface.
type ExecutionStore interface {
	CreateExecution(ctx context.Context, params CreateExecutionParams) (Execution, error)
	ExecutionByID(ctx context.Context, accountID, executionID string) (Execution, error)
	ListExecutions(ctx context.Context, accountID string, limit, offset int) ([]Execution, error)
	ListExecutionsByStatus(ctx context.Context, accountID string, status api.ExecutionStatus, limit, offset int) ([]Execution, error)
	ClaimExecution(ctx context.Context, owner string, claimedAt time.Time, leaseDuration time.Duration) (ExecutionClaim, error)
	MarkExecutionRunning(ctx context.Context, executionID, leaseToken string, startedAt time.Time) (Execution, error)
	// MarkExecutionRunningVia is MarkExecutionRunning that also records how
	// the VM started. An empty startPath records nothing.
	MarkExecutionRunningVia(ctx context.Context, executionID, leaseToken string, startPath api.ExecutionStartPath, startedAt time.Time) (Execution, error)
	RenewExecutionLease(ctx context.Context, executionID, leaseToken string, renewedAt time.Time, leaseDuration time.Duration) error
	CompleteExecution(ctx context.Context, params CompleteExecutionParams) (Execution, error)
	RequestExecutionCancellation(ctx context.Context, accountID, executionID string, requestedAt time.Time) (Execution, error)
	SweepExecutions(ctx context.Context, at time.Time, limit int) (ExecutionSweepResult, error)
}

// ExecutionPrincipalListStore is an optional secure listing extension for
// narrow Runs API keys. Implementations must filter ownership in storage
// before pagination; callers must fail closed when it is unavailable.
type ExecutionPrincipalListStore interface {
	ListExecutionsByPrincipal(ctx context.Context, accountID, principalID string, limit, offset int) ([]Execution, error)
	ListExecutionsByPrincipalStatus(ctx context.Context, accountID, principalID string, status api.ExecutionStatus, limit, offset int) ([]Execution, error)
}

func validateCreateExecution(params CreateExecutionParams) error {
	if params.Pipeline == nil && strings.HasPrefix(params.StepLabel, "gwf:p2:") {
		return ErrExecutionInvalid
	}
	if _, err := api.NormalizeExecutionIntegrationIDs(params.OutboundIntegrationIDs); err != nil {
		return fmt.Errorf("%w: %w", ErrExecutionInvalid, err)
	}
	if err := api.ValidateExecutionWorkflowMetadata(params.WorkflowID, params.StepLabel); err != nil {
		return fmt.Errorf("%w: %w", ErrExecutionInvalid, err)
	}
	if params.Request.EnvironmentID != "" && (!validEnvironmentID(params.Request.EnvironmentID) || params.Request.Profile.Normalized() != api.ExecutionProfileStandard) {
		return ErrExecutionInvalid
	}
	if err := params.Request.Profile.Validate(params.Request.Runtime); err != nil {
		return fmt.Errorf("%w: %w", ErrExecutionInvalid, err)
	}
	if err := validateStoredOutputs(params); err != nil {
		return err
	}
	if params.AccountID == "" {
		return fmt.Errorf("%w: account id is required", ErrExecutionInvalid)
	}
	if !params.Request.Runtime.Valid() || params.Request.Network.Validate() != nil {
		return fmt.Errorf("%w: unsupported runtime or network mode", ErrExecutionInvalid)
	}
	limits := params.Request.Limits
	if !limits.Class.ValidTimeout(limits.TimeoutMS) ||
		!api.ValidExecutionMemoryMB(limits.MemoryMB) ||
		!api.ValidAppCPUMillicores(limits.CPUMillicores) ||
		!api.ValidExecutionEphemeralDiskMB(limits.EphemeralDiskMB) ||
		limits.MaxOutputBytes < api.ExecutionOutputMinBytes ||
		limits.MaxOutputBytes > api.ExecutionOutputHardMaxBytes || limits.PIDsMax != api.ExecutionPIDsMax {
		return fmt.Errorf("%w: resolved resource envelope is outside hard bounds", ErrExecutionInvalid)
	}
	if params.SourceBytes < 1 || params.SourceBytes > api.ExecutionPlaintextFieldMaxBytes ||
		params.InputBytes < 0 || params.InputBytes > api.ExecutionPlaintextFieldMaxBytes {
		return fmt.Errorf("%w: plaintext byte counts are outside hard bounds", ErrExecutionInvalid)
	}
	if len(params.SealedPayload) == 0 || len(params.SealedPayload) > api.ExecutionSealedPayloadMaxBytes ||
		strings.TrimSpace(params.PayloadKID) == "" || len(params.PayloadKID) > api.AgeRecipientMaxBytes {
		return fmt.Errorf("%w: sealed payload or key id is outside hard bounds", ErrExecutionInvalid)
	}
	for _, redemption := range params.ArtifactGrantRedemptions {
		if strings.TrimSpace(redemption.GrantID) == "" || !storedCredentialShape(redemption.TokenHash) {
			return fmt.Errorf("%w: invalid artifact grant redemption", ErrExecutionInvalid)
		}
	}
	duration := params.DeadlineAt.Sub(params.AdmittedAt)
	maxDuration := time.Duration(limits.TimeoutMS) * time.Millisecond
	if params.AdmittedAt.IsZero() || duration <= 0 || duration > maxDuration || params.Pipeline == nil && duration != maxDuration {
		return fmt.Errorf("%w: deadline must fit the execution timeout and pipeline budget", ErrExecutionInvalid)
	}

	return nil
}

func validateExecutionPlan(params CreateExecutionParams, limits api.ExecutionPlanLimits) error {
	request := params.Request.Limits
	limits = limits.ForClass(request.Class)
	if !limits.Allowed || limits.MaxConcurrent <= 0 {
		return ErrExecutionsNotAllowed
	}
	if params.SourceBytes > limits.MaxSourceBytes || params.InputBytes > limits.MaxInputBytes ||
		request.TimeoutMS > limits.MaxTimeoutMS || request.MemoryMB > limits.MaxMemoryMB ||
		request.CPUMillicores > limits.MaxCPUMillicores ||
		request.EphemeralDiskMB > limits.MaxEphemeralDiskMB || request.MaxOutputBytes > limits.MaxOutputBytes {
		return fmt.Errorf("%w: resolved envelope exceeds the account plan", ErrExecutionInvalid)
	}
	return nil
}

func validateCompletion(params CompleteExecutionParams, maxOutputBytes int) error {
	if err := params.ResultValidation.Validate(); err != nil || params.ResultValidation != nil && params.Status != api.ExecutionStatusSucceeded {
		return ErrExecutionInvalidTerminal
	}
	if params.ID == "" || params.LeaseToken == "" || params.FinishedAt.IsZero() || !params.Status.Terminal() {
		return ErrExecutionInvalidTerminal
	}
	if err := api.ValidateExecutionArtifacts(params.Artifacts); err != nil || (params.Status != api.ExecutionStatusSucceeded && len(params.Artifacts) != 0) {
		return fmt.Errorf("%w: invalid artifacts", ErrExecutionInvalidTerminal)
	}
	if params.Status == api.ExecutionStatusSucceeded {
		if len(params.Result) != 0 && !json.Valid(params.Result) {
			return fmt.Errorf("%w: result is not valid JSON", ErrExecutionInvalidTerminal)
		}
	} else if len(params.Result) != 0 {
		return fmt.Errorf("%w: only succeeded executions may store a result", ErrExecutionInvalidTerminal)
	}
	if len(params.Result)+len(params.Stdout)+len(params.Stderr)+api.ExecutionArtifactsOutputBytes(params.Artifacts) > maxOutputBytes {
		return fmt.Errorf("%w: combined output exceeds admitted budget", ErrExecutionInvalidTerminal)
	}
	if params.ExitCode != nil && (*params.ExitCode < 0 || *params.ExitCode > 255) {
		return fmt.Errorf("%w: exit code is outside 0..255", ErrExecutionInvalidTerminal)
	}
	if params.FailureCode != nil && (len(*params.FailureCode) == 0 || len(*params.FailureCode) > 64) {
		return fmt.Errorf("%w: failure code is outside hard bounds", ErrExecutionInvalidTerminal)
	}
	if params.FailureCode != nil && params.Status != api.ExecutionStatusFailed &&
		params.Status != api.ExecutionStatusTimedOut && params.Status != api.ExecutionStatusOutOfMemory {
		return fmt.Errorf("%w: failure code is not valid for terminal status", ErrExecutionInvalidTerminal)
	}
	if (params.FailureCode == nil) != (params.FailureMessage == nil) {
		return fmt.Errorf("%w: failure code and message must be supplied together", ErrExecutionInvalidTerminal)
	}
	if params.FailureMessage != nil && len(*params.FailureMessage) > 4096 {
		return fmt.Errorf("%w: failure message is outside hard bounds", ErrExecutionInvalidTerminal)
	}
	if params.Usage.WallTimeMS < 0 || params.Usage.CPUTimeMS < 0 || params.Usage.PeakMemoryMB < 0 {
		return fmt.Errorf("%w: usage cannot be negative", ErrExecutionInvalidTerminal)
	}
	return nil
}

func normalizeExecutionPage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// ExecutionClassQueueStore reserves independent dispatch capacity for short
// and extended work. A class-aware worker never falls back to an unfiltered claim.
type ExecutionClassQueueStore interface {
	ClaimExecutionForClass(context.Context, string, string, api.ExecutionClass, time.Time, time.Duration) (ExecutionClaim, error)
}
