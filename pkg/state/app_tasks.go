package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/jobresult"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// AppTaskKind identifies why a deployment-attached command was admitted.
// Manual tasks are arbitrary customer commands; release tasks are deploy
// gates; cron tasks run a saved command on schedule or by manual fire-now.
type AppTaskKind string

const (
	AppTaskKindManual  AppTaskKind = "manual"
	AppTaskKindRelease AppTaskKind = "release"
	AppTaskKindCron    AppTaskKind = "cron"
	// AppTaskKindSchema runs a migration script on demand through the
	// reserved SQL built-in with one migration credential
	// (ADR-20261201151132). Like a release task it is serialized per app
	// scope and counted by the rollback guard.
	AppTaskKindSchema AppTaskKind = "schema"
)

func (k AppTaskKind) Valid() bool {
	return k == AppTaskKindManual || k == AppTaskKindRelease || k == AppTaskKindCron || k == AppTaskKindSchema
}

// ChangesSchema reports a task that receives migration credentials and is
// serialized and counted as a database change: release and schema tasks.
func (k AppTaskKind) ChangesSchema() bool {
	return k == AppTaskKindRelease || k == AppTaskKindSchema
}

// AppTaskStatus is the durable scheduler lifecycle from ADR-230.
type AppTaskStatus string

const (
	AppTaskQueued    AppTaskStatus = "queued"
	AppTaskRestoring AppTaskStatus = "restoring"
	AppTaskRunning   AppTaskStatus = "running"
	AppTaskSucceeded AppTaskStatus = "succeeded"
	AppTaskFailed    AppTaskStatus = "failed"
	AppTaskTimedOut  AppTaskStatus = "timed_out"
	AppTaskCancelled AppTaskStatus = "cancelled"
)

func (s AppTaskStatus) Terminal() bool {
	switch s {
	case AppTaskSucceeded, AppTaskFailed, AppTaskTimedOut, AppTaskCancelled:
		return true
	default:
		return false
	}
}

// AppTask is the payload-free control-plane projection of one command pinned
// to an immutable deployment artifact. Environment and secret values are
// resolved only by the scheduler immediately before the fresh VM boots.
type AppTask struct {
	BindingVerification  *BindingVerificationPin
	WorkDecision         *workpolicy.Decision
	OutcomeCode          string
	FailureRules         *workpolicy.FailureRules
	OccurrenceID         string
	StartDeadlineAt      *time.Time
	ID                   string
	AccountID            string
	AppID                string
	ExclusiveOperationID string
	ExclusiveGeneration  int64
	DeploymentID         string
	CronID               string
	ScheduledFor         *time.Time
	Kind                 AppTaskKind
	Command              []string
	CommandShell         bool
	DeploymentScope      string
	ArtifactKey          string
	ImageDigest          string
	Status               AppTaskStatus
	TimeoutSeconds       int
	MaxOutputBytes       int
	RetryMax             int
	RetryBackoffSeconds  int
	AttemptCount         int
	RetryAt              *time.Time
	LeaseToken           *string
	LeaseOwner           *string
	LeaseExpiresAt       *time.Time
	CancelRequested      *time.Time
	StdoutTail           string
	StderrTail           string
	OutputTruncated      bool
	ExitCode             *int
	FailureCode          *string
	FailureMessage       *string
	StartedAt            *time.Time
	FinishedAt           *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
	// RunLimit is the account's concurrency cap the task was admitted under
	// (ADR-230): it starts only while fewer than RunLimit of the account's
	// capped tasks are restoring or running. Nil is not gated.
	RunLimit *int

	// In-memory equivalent of migration_task_postgres_evidence.
	migrationPostgres *ReleasePostgresBindings
}

const (
	AppTaskDefaultTimeoutSeconds = 600
	AppTaskDefaultMaxOutputBytes = 1024 * 1024
	AppTaskMaxCommandArgs        = 64
	AppTaskMaxCommandArgBytes    = 4096
	AppTaskMaxCommandBytes       = 16384
)

// CreateAppTaskParams is already-resolved app-task intent. Scope, artifact
// key, and image digest are copied atomically from DeploymentID by the store.
type CreateAppTaskParams struct {
	ReleaseApprovalPolicyUpdatedAt *time.Time // The policy revision used to evaluate pre-command approval.
	promotionMigrationID           string
	RequireLiveDeployment          bool                    // Explicit binding probes and smoke callers must remain live at atomic admission.
	BindingVerification            *BindingVerificationPin // Internal admission metadata, never caller-selected.
	FailureRules                   *workpolicy.FailureRules
	Interactive                    *AppTaskInteractive // ADR-1037; nil for batch tasks.
	OccurrenceID                   string
	StartDeadlineAt                *time.Time
	AccountID                      string
	AppID                          string
	ExclusiveOperationID           string
	ExclusiveGeneration            int64
	DeploymentID                   string
	CronID                         string
	ScheduledFor                   *time.Time
	Kind                           AppTaskKind
	Command                        []string
	CommandShell                   bool
	TimeoutSeconds                 int
	MaxOutputBytes                 int
	RetryMax                       int
	RetryBackoffSeconds            int
	CreatedAt                      time.Time
	// CapActiveTasks limits the account's own manual tasks running at once to
	// MaxActiveTasks (0 refuses every one). A batch command
	// (api.AppTaskWaitsForSlot) is admitted while fewer than MaxActiveTasks +
	// MaxQueuedTasks are queued, restoring or running and waits queued for a
	// slot; a session is admitted only while fewer than MaxActiveTasks are.
	// Platform probe commands (api.AppTaskCountsTowardConcurrency) neither
	// count nor are capped. The count and the insert are serialized per
	// account.
	CapActiveTasks bool
	MaxActiveTasks int
	MaxQueuedTasks int
	runLimit       int // set by the store on a capped admission
}

// CompleteAppTaskParams is the scheduler-owned terminal compare-and-swap.
// LeaseToken prevents a stale scheduler from overwriting a task recovered by
// another owner.
type CompleteAppTaskParams struct {
	ID              string
	LeaseToken      string
	Status          AppTaskStatus
	StdoutTail      string
	StderrTail      string
	OutputTruncated bool
	ExitCode        *int
	FailureCode     *string
	FailureMessage  *string
	OutcomeCode     string
	// DataAPIInspectionProtocol is scheduler-owned dispatch evidence. Zero
	// means no protocol provenance was recorded; it is not supplied by a guest.
	DataAPIInspectionProtocol uint16
	FinishedAt                time.Time
}

// AppTaskSweepResult reports recovery work. Restoring tasks are safe to
// replay because running is the at-most-once dispatch fence.
type AppTaskSweepResult struct {
	RequeuedRestores int
	FailedRuns       int
	Cancelled        int
}

var (
	ErrAppTaskInvalid = errors.New("state: invalid app task")
	// ErrAppTaskConcurrencyLimit is wrapped by *AppTaskConcurrencyError.
	ErrAppTaskConcurrencyLimit      = errors.New("state: app task concurrency limit reached")
	ErrAppTaskDeploymentUnavailable = errors.New("state: app task deployment artifact is unavailable")
	ErrAppTaskLeaseLost             = errors.New("state: app task lease lost")
	ErrAppTaskCancellationPending   = errors.New("state: app task cancellation is pending")
	ErrAppTaskCronDisabled          = errors.New("state: command cron is disabled")
	ErrAppTaskCronSuspended         = errors.New("state: command cron is suspended")
	ErrAppTaskCronOverlap           = errors.New("state: command cron already has an active run")
)

// AppTaskStore is deliberately separate from ExecutionStore: disposable
// source execution and deployment-attached commands have different security,
// network, environment, and artifact contracts.
type AppTaskStore interface {
	CreateAppTask(ctx context.Context, params CreateAppTaskParams) (AppTask, error)
	AppTaskByID(ctx context.Context, accountID, appID, taskID string) (AppTask, error)
	// ReleaseAppTaskByDeployment returns the unique internal release task for
	// a deployment. It is the idempotency read used by imaged when a durable
	// build or task notification is replayed.
	ReleaseAppTaskByDeployment(ctx context.Context, deploymentID string) (AppTask, error)
	ListAppTasks(ctx context.Context, accountID, appID string, limit, offset int) ([]AppTask, error)
	ClaimNextAppTask(ctx context.Context, owner string, claimedAt time.Time, leaseDuration time.Duration) (AppTask, error)
	RenewAppTaskLease(ctx context.Context, taskID, leaseToken string, renewedAt time.Time, leaseDuration time.Duration) error
	MarkAppTaskRunning(ctx context.Context, taskID, leaseToken string, startedAt time.Time) (AppTask, error)
	RequestAppTaskCancellation(ctx context.Context, accountID, appID, taskID string, requestedAt time.Time) (AppTask, error)
	CompleteAppTask(ctx context.Context, params CompleteAppTaskParams) (AppTask, error)
	SweepExpiredAppTasks(ctx context.Context, at time.Time) (AppTaskSweepResult, error)
	CreateScheduledCronAppTask(ctx context.Context, cronID string, expectedLastFiredAt *time.Time, firedAt time.Time) (AppTask, bool, error)
	// CreateManualCronAppTaskForFireNow atomically queues one command-cron
	// task for a claimed fire-now request and stamps that request succeeded
	// with the new task id. It deliberately leaves crons.last_fired_at alone.
	CreateManualCronAppTaskForFireNow(ctx context.Context, requestID string, firedAt time.Time) (AppTask, error)
	CountActiveCronAppTasks(ctx context.Context, cronID string) (int, error)
	ListCronAppTaskRuns(ctx context.Context, cronID string, limit int, before string) ([]AppTask, error)
	ListAppTasksByExclusiveOperation(ctx context.Context, accountID, operationID string) ([]AppTask, error)
}

// NodeScopedAppTaskClaimer claims only tasks whose app a schedd on nodeID may
// place: apps it owns and unowned apps. Placement refuses an app owned by
// another node, so an unscoped claim on a multi-node fleet failed such tasks
// before any command ran. An empty nodeID claims any app.
type NodeScopedAppTaskClaimer interface {
	ClaimNextAppTaskForNode(ctx context.Context, owner, nodeID string, claimedAt time.Time, leaseDuration time.Duration) (AppTask, error)
}

// ReleaseAppTaskClaimer is NodeScopedAppTaskClaimer restricted to release
// commands and schema runs, which hold up a deploy. schedd keeps a worker for
// them, so long one-off tasks and port forwards cannot block every release on
// a node (prod hunt r154).
type ReleaseAppTaskClaimer interface {
	ClaimNextReleaseAppTaskForNode(ctx context.Context, owner, nodeID string, claimedAt time.Time, leaseDuration time.Duration) (AppTask, error)
}

// AppTaskCapacityDeferrer returns a release command whose placement node
// budgets refused to the queue (ADR-20261029103512 amendment 3). The wait is
// measured from the task's first such refusal: inside maxWait the restoring
// lease is released, the task is queued until retryAt and deferred is true;
// once the wait is over deferred is false and the task is unchanged, so the
// caller fails it. A task that is not a release command is never deferred. A
// lost lease or a requested cancellation yields ErrAppTaskLeaseLost.
type AppTaskCapacityDeferrer interface {
	DeferAppTaskForCapacity(ctx context.Context, taskID, leaseToken string, at, retryAt time.Time, maxWait time.Duration) (waitStartedAt time.Time, deferred bool, err error)
}

// ScheduledCronOccurrenceStore creates one command-cron occurrence and its
// durable task atomically, or records an explained skip without a task.
type ScheduledCronOccurrenceStore interface {
	CreateScheduledCronAppTaskOccurrence(ctx context.Context, cronID string, expectedLastFiredAt *time.Time, evaluatedAt time.Time, options CronScheduledOccurrenceOptions) (AppTask, ScheduleOccurrence, bool, error)
}

// ExclusiveCommandCronTaskStore materializes the command task only after the
// operation worker has acquired its current fencing generation.
type ExclusiveCommandCronTaskStore interface {
	CreateExclusiveCommandCronAppTask(ctx context.Context, accountID, appID, operationID string, generation int64, cronID string, createdAt time.Time) (AppTask, error)
}

// ExclusiveCommandCronFireNowStore atomically admits a command fire-now into
// its operation lane and stamps the durable request receipt with that operation.
type ExclusiveCommandCronFireNowStore interface {
	AdmitExclusiveCommandCronFireNow(ctx context.Context, requestID string, firedAt time.Time, admission ExclusiveAdmission) (ExclusiveOperation, bool, error)
}

func validateExclusiveCommandCronAdmission(admission ExclusiveAdmission, accountID, appID, cronID string) error {
	if admission.AccountID != accountID || admission.AppID != appID || admission.JobID != "" || cronID == "" {
		return ErrInvalidArgument
	}
	var request struct {
		Kind   string `json:"kind"`
		CronID string `json:"cron_id"`
	}
	if json.Unmarshal(admission.Request, &request) != nil || request.Kind != "command_cron" || request.CronID != cronID {
		return ErrInvalidArgument
	}
	return nil
}

func resolveCreateAppTask(params CreateAppTaskParams) (CreateAppTaskParams, error) {
	if err := validateBindingVerificationPin(params); err != nil {
		return CreateAppTaskParams{}, err
	}
	if err := validateAppTaskInteractive(params); err != nil {
		return CreateAppTaskParams{}, err
	}
	if params.AccountID == "" || params.AppID == "" || params.DeploymentID == "" {
		return CreateAppTaskParams{}, fmt.Errorf("%w: account, app, and deployment are required", ErrAppTaskInvalid)
	}
	if (params.ExclusiveOperationID == "") != (params.ExclusiveGeneration == 0) || params.ExclusiveGeneration < 0 {
		return CreateAppTaskParams{}, fmt.Errorf("%w: exclusive task ownership is incomplete", ErrAppTaskInvalid)
	}
	if !params.Kind.Valid() {
		return CreateAppTaskParams{}, fmt.Errorf("%w: unsupported kind %q", ErrAppTaskInvalid, params.Kind)
	}
	if params.FailureRules != nil {
		if err := params.FailureRules.Validate(); err != nil {
			return CreateAppTaskParams{}, fmt.Errorf("%w: %w", ErrAppTaskInvalid, err)
		}
		encoded, err := json.Marshal(params.FailureRules)
		if err != nil || len(encoded) > 16*1024 {
			return CreateAppTaskParams{}, fmt.Errorf("%w: failure rules exceed the size limit", ErrAppTaskInvalid)
		}
	}
	if (params.Kind == AppTaskKindCron) != (params.CronID != "") ||
		(params.ScheduledFor != nil && params.Kind != AppTaskKindCron) {
		return CreateAppTaskParams{}, fmt.Errorf("%w: cron task identity is inconsistent", ErrAppTaskInvalid)
	}
	if err := validateAppTaskCommand(params.Command); err != nil {
		return CreateAppTaskParams{}, err
	}
	// ADR-20261204214006: the database task SQL built-in never runs as an app
	// task; only a database task, which owns no app, may run it.
	if api.IsPostgresTaskSQLCommand(params.Command) {
		return CreateAppTaskParams{}, fmt.Errorf("%w: the database task SQL built-in never runs as an app task", ErrAppTaskInvalid)
	}
	// ADR-20261201151132: a schema task runs only the SQL built-in or the
	// migration tunnel (amendment 1), without a tty, and those built-ins run
	// only as a schema task, because the task receives a migration credential.
	if (params.Kind == AppTaskKindSchema) != api.IsAppTaskSchemaCommand(params.Command) ||
		params.Kind == AppTaskKindSchema && (params.Interactive == nil || !api.ValidAppTaskSchemaCommand(params.Command, params.CommandShell, true, params.Interactive.TTY)) {
		return CreateAppTaskParams{}, fmt.Errorf("%w: schema tasks run only the interactive SQL or tunnel built-in", ErrAppTaskInvalid)
	}
	if params.CommandShell && len(params.Command) != 1 {
		return CreateAppTaskParams{}, fmt.Errorf("%w: shell commands must be stored as one command string", ErrAppTaskInvalid)
	}
	if params.TimeoutSeconds == 0 {
		params.TimeoutSeconds = AppTaskDefaultTimeoutSeconds
	}
	if params.TimeoutSeconds < 1 || params.TimeoutSeconds > 3600 {
		return CreateAppTaskParams{}, fmt.Errorf("%w: timeout_seconds must be between 1 and 3600", ErrAppTaskInvalid)
	}
	if params.MaxOutputBytes == 0 {
		params.MaxOutputBytes = AppTaskDefaultMaxOutputBytes
	}
	if params.MaxOutputBytes < 1024 || params.MaxOutputBytes > 16*1024*1024 {
		return CreateAppTaskParams{}, fmt.Errorf("%w: max_output_bytes must be between 1024 and 16777216", ErrAppTaskInvalid)
	}
	if params.RetryMax < 0 || params.RetryMax > CronRetryMaxLimit {
		return CreateAppTaskParams{}, fmt.Errorf("%w: retry_max must be between 0 and %d", ErrAppTaskInvalid, CronRetryMaxLimit)
	}
	if params.Kind != AppTaskKindCron && params.RetryMax > 0 {
		return CreateAppTaskParams{}, fmt.Errorf("%w: retries are supported only for command cron tasks", ErrAppTaskInvalid)
	}
	if params.RetryBackoffSeconds == 0 {
		params.RetryBackoffSeconds = DefaultCronRetryBackoffSeconds
	}
	if params.RetryBackoffSeconds < 1 || params.RetryBackoffSeconds > CronRetryBackoffSecondsLimit {
		return CreateAppTaskParams{}, fmt.Errorf("%w: retry_backoff_seconds must be between 1 and %d", ErrAppTaskInvalid, CronRetryBackoffSecondsLimit)
	}
	if params.CreatedAt.IsZero() {
		params.CreatedAt = time.Now().UTC()
	} else {
		params.CreatedAt = params.CreatedAt.UTC()
	}
	params.BindingVerification = cloneBindingVerificationPin(params.BindingVerification)
	params.Command = append([]string(nil), params.Command...)
	params.FailureRules = workpolicy.Clone(params.FailureRules)
	params.StartDeadlineAt = cloneAppTaskTimePtr(params.StartDeadlineAt)
	params.Interactive = cloneAppTaskInteractive(params.Interactive)
	return params, nil
}

func validateAppTaskCommand(command []string) error {
	if len(command) == 0 || len(command) > AppTaskMaxCommandArgs {
		return fmt.Errorf("%w: command must contain between 1 and %d arguments", ErrAppTaskInvalid, AppTaskMaxCommandArgs)
	}
	total := 0
	for i, arg := range command {
		if strings.ContainsRune(arg, '\x00') {
			return fmt.Errorf("%w: command argument %d contains NUL", ErrAppTaskInvalid, i)
		}
		if len(arg) > AppTaskMaxCommandArgBytes {
			return fmt.Errorf("%w: command argument %d exceeds %d bytes", ErrAppTaskInvalid, i, AppTaskMaxCommandArgBytes)
		}
		total += len(arg)
	}
	if strings.TrimSpace(command[0]) == "" {
		return fmt.Errorf("%w: command executable is required", ErrAppTaskInvalid)
	}
	if total > AppTaskMaxCommandBytes {
		return fmt.Errorf("%w: command exceeds %d bytes", ErrAppTaskInvalid, AppTaskMaxCommandBytes)
	}
	return nil
}

func validateDeploymentReleaseCommand(command []string, shell bool) error {
	if len(command) == 0 {
		if shell {
			return fmt.Errorf("%w: release command shell form requires a command", ErrInvalidArgument)
		}
		return nil
	}
	if err := validateAppTaskCommand(command); err != nil {
		return fmt.Errorf("%w: release command: %w", ErrInvalidArgument, err)
	}
	if shell && len(command) != 1 {
		return fmt.Errorf("%w: release shell command must contain exactly one string", ErrInvalidArgument)
	}
	return nil
}

func validateCompleteAppTask(params CompleteAppTaskParams, maxOutputBytes int) error {
	if params.ID == "" || params.LeaseToken == "" || !params.Status.Terminal() {
		return fmt.Errorf("%w: id, lease token, and terminal status are required", ErrAppTaskInvalid)
	}
	if params.FinishedAt.IsZero() {
		return fmt.Errorf("%w: finished_at is required", ErrAppTaskInvalid)
	}
	if len(params.StdoutTail)+len(params.StderrTail) > maxOutputBytes {
		return fmt.Errorf("%w: terminal output exceeds admitted byte budget", ErrAppTaskInvalid)
	}
	if params.ExitCode != nil && (*params.ExitCode < 0 || *params.ExitCode > 255) {
		return fmt.Errorf("%w: exit code must be between 0 and 255", ErrAppTaskInvalid)
	}
	if err := jobresult.ValidateOutcomeCode(params.OutcomeCode); err != nil {
		return fmt.Errorf("%w: %w", ErrAppTaskInvalid, err)
	}
	failurePresent := params.FailureCode != nil || params.FailureMessage != nil
	if (params.FailureCode == nil) != (params.FailureMessage == nil) {
		return fmt.Errorf("%w: failure code and message must be supplied together", ErrAppTaskInvalid)
	}
	if failurePresent && params.Status != AppTaskFailed && params.Status != AppTaskTimedOut {
		return fmt.Errorf("%w: only failed or timed-out tasks may store failure details", ErrAppTaskInvalid)
	}
	if params.Status == AppTaskSucceeded {
		if params.ExitCode == nil || *params.ExitCode != 0 || failurePresent {
			return fmt.Errorf("%w: succeeded task requires exit code 0 and no failure", ErrAppTaskInvalid)
		}
	}
	if params.Status == AppTaskFailed || params.Status == AppTaskTimedOut {
		if params.FailureCode == nil || len(*params.FailureCode) == 0 || len(*params.FailureCode) > 64 || len(*params.FailureMessage) > 4096 {
			return fmt.Errorf("%w: failed task requires bounded failure details", ErrAppTaskInvalid)
		}
	}
	return nil
}

// cronAppTaskRetryAt returns the durable retry deadline for a failed command
// attempt. RetryMax counts additional attempts after the initial execution;
// only execution attempts (not restore-only failures) consume that budget.
func cronAppTaskRetryAt(task AppTask, currentStatus, resultStatus AppTaskStatus, finishedAt time.Time) *time.Time {
	if task.WorkDecision != nil && task.WorkDecision.Action != "retry" {
		return nil
	}
	if task.Kind != AppTaskKindCron || currentStatus != AppTaskRunning ||
		task.AttemptCount < 1 || task.AttemptCount > task.RetryMax ||
		(resultStatus != AppTaskFailed && resultStatus != AppTaskTimedOut) {
		return nil
	}
	base := task.RetryBackoffSeconds
	if base <= 0 {
		base = DefaultCronRetryBackoffSeconds
	}
	shift := task.AttemptCount - 1
	if shift > 10 {
		shift = 10
	}
	seconds := int64(base) << shift
	const maxRetryDelaySeconds = int64(24 * 60 * 60)
	if seconds > maxRetryDelaySeconds {
		seconds = maxRetryDelaySeconds
	}
	retryAt := finishedAt.UTC().Add(time.Duration(seconds) * time.Second)
	return &retryAt
}

func validAppTaskDeployment(d Deployment, appID string) bool {
	if d.AppID != appID || d.RootfsKey == "" || d.ImageDigest == "" {
		return false
	}
	switch d.Status {
	case DeployImaging, DeploySnapshotting, DeployLive, DeploySuperseded:
		return api.ValidateScope(normalizedDeploymentScope(d.Scope)) == nil
	default:
		return false
	}
}

func normalizeAppTaskPage(limit, offset int) (int, int) {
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

func cloneAppTask(task AppTask) AppTask {
	task.BindingVerification = cloneBindingVerificationPin(task.BindingVerification)
	task.FailureRules = workpolicy.Clone(task.FailureRules)
	task.WorkDecision = workpolicy.Clone(task.WorkDecision)
	task.StartDeadlineAt = cloneAppTaskTimePtr(task.StartDeadlineAt)
	task.RunLimit = cloneAppTaskIntPtr(task.RunLimit)
	task.Command = append([]string(nil), task.Command...)
	task.ScheduledFor = cloneAppTaskTimePtr(task.ScheduledFor)
	task.RetryAt = cloneAppTaskTimePtr(task.RetryAt)
	task.LeaseToken = cloneAppTaskStringPtr(task.LeaseToken)
	task.LeaseOwner = cloneAppTaskStringPtr(task.LeaseOwner)
	task.LeaseExpiresAt = cloneAppTaskTimePtr(task.LeaseExpiresAt)
	task.CancelRequested = cloneAppTaskTimePtr(task.CancelRequested)
	task.ExitCode = cloneAppTaskIntPtr(task.ExitCode)
	task.FailureCode = cloneAppTaskStringPtr(task.FailureCode)
	task.FailureMessage = cloneAppTaskStringPtr(task.FailureMessage)
	task.StartedAt = cloneAppTaskTimePtr(task.StartedAt)
	task.FinishedAt = cloneAppTaskTimePtr(task.FinishedAt)
	return task
}

func cloneAppTaskStringPtr(value *string) *string {
	if value == nil {
		return nil
	}
	copyValue := *value
	return &copyValue
}

func cloneAppTaskIntPtr(value *int) *int {
	if value == nil {
		return nil
	}
	copyValue := *value
	return &copyValue
}

func cloneAppTaskTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copyValue := *value
	return &copyValue
}

// AppTaskConcurrencyError refuses a manual task at its admission limit;
// Active is the account's counted tasks queued, restoring or running.
// Session reports a session refused at MaxActiveTasks while batch commands
// could still queue.
type AppTaskConcurrencyError struct {
	Limit, Active int
	Session       bool
}

func (e *AppTaskConcurrencyError) Error() string {
	return fmt.Sprintf("%v: %d active, limit %d", ErrAppTaskConcurrencyLimit, e.Active, e.Limit)
}

func (e *AppTaskConcurrencyError) Unwrap() error { return ErrAppTaskConcurrencyLimit }

// capsAppTaskConcurrency reports whether params is a manual task the
// account's concurrency cap applies to.
func capsAppTaskConcurrency(params CreateAppTaskParams) bool {
	return params.CapActiveTasks && params.Kind == AppTaskKindManual &&
		params.BindingVerification == nil && !params.RequireLiveDeployment &&
		api.AppTaskCountsTowardConcurrency(params.Command)
}

// appTaskAdmissionLimit is how many counted tasks the account may have
// queued, restoring or running for params to be admitted.
func appTaskAdmissionLimit(params CreateAppTaskParams) (limit int, session bool) {
	if params.MaxActiveTasks <= 0 {
		return 0, false
	}
	queued := max(params.MaxQueuedTasks, 0)
	if api.AppTaskWaitsForSlot(params.Command, params.Interactive != nil) {
		return params.MaxActiveTasks + queued, false
	}
	return params.MaxActiveTasks, queued > 0
}

// admitCappedAppTask refuses params at its limit, else stamps the run limit
// the claim gates it on.
func admitCappedAppTask(params *CreateAppTaskParams, active int) error {
	limit, session := appTaskAdmissionLimit(*params)
	if active >= limit {
		return &AppTaskConcurrencyError{Limit: limit, Active: active, Session: session}
	}
	params.runLimit = params.MaxActiveTasks
	return nil
}

// countsTowardAppTaskConcurrency reports whether an existing task holds one
// of the account's concurrency slots.
func countsTowardAppTaskConcurrency(task AppTask) bool {
	if task.Kind != AppTaskKindManual || !api.AppTaskCountsTowardConcurrency(task.Command) {
		return false
	}
	switch task.Status {
	case AppTaskQueued, AppTaskRestoring, AppTaskRunning:
		return true
	}
	return false
}
