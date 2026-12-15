package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/dataapiinspectioncommand"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// AppTaskKind identifies why a deployment-attached command runs. Direct API
// admission creates manual tasks, and schema tasks for the reserved SQL
// built-in (ADR-20261201151132); release and cron tasks are scheduler-owned.
type AppTaskKind string

const (
	AppTaskKindManual  AppTaskKind = "manual"
	AppTaskKindRelease AppTaskKind = "release"
	AppTaskKindCron    AppTaskKind = "cron"
	AppTaskKindSchema  AppTaskKind = "schema"
)

// AppTaskStatus is the customer-visible lifecycle for a deployment-attached
// one-off command.
type AppTaskStatus string

const (
	AppTaskStatusQueued    AppTaskStatus = "queued"
	AppTaskStatusRestoring AppTaskStatus = "restoring"
	AppTaskStatusRunning   AppTaskStatus = "running"
	AppTaskStatusSucceeded AppTaskStatus = "succeeded"
	AppTaskStatusFailed    AppTaskStatus = "failed"
	AppTaskStatusTimedOut  AppTaskStatus = "timed_out"
	AppTaskStatusCancelled AppTaskStatus = "cancelled"
)

// Terminal reports whether the task can no longer change lifecycle state.
func (s AppTaskStatus) Terminal() bool {
	switch s {
	case AppTaskStatusSucceeded, AppTaskStatusFailed, AppTaskStatusTimedOut, AppTaskStatusCancelled:
		return true
	default:
		return false
	}
}

const (
	AppTaskDefaultTimeoutSeconds = 600
	AppTaskDefaultMaxOutputBytes = 1024 * 1024
	// AppTaskMaxOutputBytes is the largest combined stdout/stderr tail one
	// app task may retain (max_output_bytes).
	AppTaskMaxOutputBytes = 16 * 1024 * 1024
	// AppTaskServiceBindingProbeCommand is a reserved argv[0] handled directly
	// by guest-init. It runs a bounded HTTPS canary without requiring utilities
	// or a language runtime in the customer image.
	AppTaskServiceBindingProbeCommand       = "__gregale_service_binding_probe_v1__"
	AppTaskServiceBindingTargetProbeCommand = "__gregale_service_binding_probe_v2__"
	// AppTaskPostgresBindingProbeCommand is a reserved argv[0] handled directly
	// by guest-init. It runs a bounded, read-only PostgreSQL connectivity canary
	// using an environment key injected into the customer's deployment.
	AppTaskPostgresBindingProbeCommand = "__gregale_postgres_binding_probe_v1__"
	// AppTaskDataAPIWriteInspectionCommand is handled by guest-init. Until a
	// dispatcher fences the guest version and binding, its output is not proof
	// of identity: older images can contain an executable with the same name.
	AppTaskDataAPIWriteInspectionCommand = dataapiinspectioncommand.Command
	// AppTaskObjectStorageBindingProbeCommand runs a bounded, read-only S3
	// canary using the selected binding's six injected environment variables.
	AppTaskObjectStorageBindingProbeCommand = objectreadprobe.Command
	// V2 opts into a tiny disposable object and carries the selected permission.
	AppTaskObjectStorageWriteProbeCommand = "__gregale_object_storage_binding_probe_v2__"
	AppTaskOutboundBindingProbeCommand    = "__gregale_outbound_binding_probe_v1__"
	// AppTaskServiceBindingSmokeCommand is a reserved argv[0] handled directly
	// by guest-init. It sends one bounded GET through a declared HTTPS service
	// binding to an explicitly pinned target deployment.
	AppTaskServiceBindingSmokeCommand = "__gregale_service_binding_smoke_v1__"
	AppTaskMaxCommandArgs             = 64
	AppTaskMaxCommandArgBytes         = 4096
	AppTaskMaxCommandBytes            = 16384
	// AppTaskRequestMaxBytes permits JSON escaping overhead while the decoded
	// command remains bounded by AppTaskMaxCommandBytes.
	AppTaskRequestMaxBytes int64 = 128 * 1024
)

// CreateAppTaskRequest is the public admission contract. Public requests are
// always manual. Reserved binding probes and service smoke commands may select
// a live deployment explicitly through separate, command-specific selectors.
// The reserved
// AppTaskServiceBindingProbeCommand, AppTaskPostgresBindingProbeCommand,
// AppTaskObjectStorageBindingProbeCommand, and
// AppTaskServiceBindingSmokeCommand argv[0] are handled by guest-init for
// `gregale bindings verify`, its `--postgres` and `--object-storage` forms, and
// `gregale bindings smoke`; none is an image executable.
type CreateAppTaskRequest struct {
	VerificationDeploymentID string   `json:"verification_deployment_id,omitempty"`
	SmokeDeploymentID        string   `json:"smoke_deployment_id,omitempty"`
	Command                  []string `json:"command"`
	CommandShell             bool     `json:"command_shell,omitempty"`
	TimeoutSeconds           int      `json:"timeout_seconds,omitempty"`
	MaxOutputBytes           int      `json:"max_output_bytes,omitempty"`
	// Interactive admits an ADR-1037 session: one client attaches to the
	// process's stdin and output. TTY allocates a pseudo-terminal.
	Interactive bool `json:"interactive,omitempty"`
	TTY         bool `json:"tty,omitempty"`
	// Environment runs the task on the deployment serving that project
	// environment ("staging"); empty means production (prod hunt r89).
	Environment string `json:"environment,omitempty"`
}

// ResolvedCreateAppTaskRequest contains validated limits and defensive copies
// suitable for the state admission boundary.
type ResolvedCreateAppTaskRequest struct {
	VerificationDeploymentID string
	SmokeDeploymentID        string
	Command                  []string
	CommandShell             bool
	TimeoutSeconds           int
	MaxOutputBytes           int
	Interactive              bool
	TTY                      bool
	Environment              string
}

// Resolve validates all caller-controlled fields and fills bounded defaults.
func (r CreateAppTaskRequest) Resolve() (ResolvedCreateAppTaskRequest, *Problem) {
	if len(r.Command) > 0 && r.Command[0] == AppTaskMigrationDependenciesCommand {
		if _, valid := ParseMigrationDependenciesCommand(r.Command, r.CommandShell); !valid || r.Interactive || r.VerificationDeploymentID != "" || r.SmokeDeploymentID != "" {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("invalid migration dependency command")
		}
	}
	if r.TTY && !r.Interactive {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("tty requires interactive")
	}
	if IsPostgresTaskSQLCommand(r.Command) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid(PostgresTaskSQLCommand + " runs only as a database task, never as an app task")
	}
	if IsAppTaskSQLCommand(r.Command) {
		if !ValidAppTaskSQLCommand(r.Command, r.CommandShell, r.Interactive, r.TTY) || r.VerificationDeploymentID != "" || r.SmokeDeploymentID != "" {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("schema runs require an interactive, non-tty request: __gregale_sql_v1__ ENV_KEY SHA256_HEX BYTES")
		}
		if r.TimeoutSeconds == 0 {
			r.TimeoutSeconds = PostgresSchemaRunDefaultTimeoutSeconds
		}
		if r.TimeoutSeconds > PostgresSchemaRunMaxTimeoutSeconds {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid(fmt.Sprintf("schema runs time out after at most %d seconds", PostgresSchemaRunMaxTimeoutSeconds))
		}
	}
	if IsAppTaskPgTunnelCommand(r.Command) {
		if !ValidAppTaskSchemaCommand(r.Command, r.CommandShell, r.Interactive, r.TTY) || r.VerificationDeploymentID != "" || r.SmokeDeploymentID != "" {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("migration tunnels require an interactive, non-tty request: " + AppTaskPgTunnelCommand + " ENV_KEY")
		}
		if r.TimeoutSeconds == 0 {
			r.TimeoutSeconds = PostgresMigrationTunnelDefaultTimeoutSeconds
		}
		if r.TimeoutSeconds > PostgresMigrationTunnelMaxTimeoutSeconds {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid(fmt.Sprintf("migration tunnels time out after at most %d seconds", PostgresMigrationTunnelMaxTimeoutSeconds))
		}
	}
	if r.Interactive {
		if r.VerificationDeploymentID != "" || r.SmokeDeploymentID != "" {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("interactive sessions cannot select a verification or smoke deployment")
		}
		if r.MaxOutputBytes != 0 {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("interactive sessions do not retain output; omit max_output_bytes")
		}
		if len(r.Command) == 0 {
			r.Command = []string{AppTaskInteractiveDefaultCommand}
		}
		if r.TimeoutSeconds == 0 {
			r.TimeoutSeconds = AppTaskInteractiveDefaultTimeoutSeconds
		}
	}
	if r.VerificationDeploymentID != "" && r.SmokeDeploymentID != "" {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("verification_deployment_id and smoke_deployment_id are mutually exclusive")
	}
	smokeDeploymentID := r.SmokeDeploymentID
	if smokeDeploymentID != "" {
		parsed, err := uuid.Parse(smokeDeploymentID)
		if err != nil || parsed == uuid.Nil || !IsServiceBindingSmokeCommand(r.Command, r.CommandShell) && !IsObjectStorageReadProbeCommand(r.Command, r.CommandShell) {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("smoke_deployment_id requires a deployment UUID and a reserved binding smoke command")
		}
		smokeDeploymentID = parsed.String()
	}
	if len(r.Command) > 0 && r.Command[0] == AppTaskServiceBindingSmokeCommand && !IsServiceBindingSmokeCommand(r.Command, r.CommandShell) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("invalid service binding smoke command")
	}
	if len(r.Command) > 0 && r.Command[0] == AppTaskObjectStorageWriteProbeCommand && !IsObjectStorageWriteProbeCommand(r.Command, r.CommandShell) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("invalid object-storage write probe command")
	}
	if objectreadprobe.IsCommand(r.Command) && (smokeDeploymentID == "" || !IsObjectStorageReadProbeCommand(r.Command, r.CommandShell)) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("object-storage read probe requires an exact deployment, expected destination, key, and SHA-256")
	}
	if len(r.Command) > 0 && r.Command[0] == AppTaskServiceBindingTargetProbeCommand && (r.VerificationDeploymentID == "" || !IsServiceBindingTargetProbeCommand(r.Command, r.CommandShell)) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("target service probe requires an exact caller deployment and a canonical target UUID")
	}
	if len(r.Command) > 0 && r.Command[0] == AppTaskDataAPIWriteInspectionCommand && (!IsDataAPIWriteInspectionCommand(r.Command, r.CommandShell) || r.Interactive) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("invalid Data API write inspection command")
	}
	if r.Interactive && (IsServiceBindingSmokeCommand(r.Command, r.CommandShell) || IsBindingVerificationCommand(r.Command, r.CommandShell) ||
		IsObjectStorageWriteProbeCommand(r.Command, r.CommandShell)) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("platform probe commands cannot run interactively")
	}
	if IsAppTaskDebugCommand(r.Command) && !ValidAppTaskDebugCommand(r.Command, r.Interactive, r.CommandShell) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("debug sessions require an interactive request, no command_shell, and a command after the debug marker")
	}
	if IsAppTaskRedisCommand(r.Command) && !ValidAppTaskRedisCommand(r.Command, r.CommandShell, r.Interactive) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("redis commands run without a shell, non-interactively, against <cache>.svc.gregale:6379, with one command that answers once (not SUBSCRIBE or MONITOR)")
	}
	if IsAppTaskSessionBuiltin(r.Command) && (!r.Interactive || !ValidAppTaskSessionBuiltin(r.Command, r.CommandShell, r.TTY)) {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("copy and port-forward sessions require an interactive, non-tty request with one argument")
	}
	deploymentID := r.VerificationDeploymentID
	if deploymentID != "" {
		parsed, err := uuid.Parse(deploymentID)
		if err != nil || !IsBindingVerificationCommand(r.Command, r.CommandShell) {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("verification_deployment_id requires a deployment UUID and a reserved binding verification probe")
		}
		deploymentID = parsed.String()
	}
	if len(r.Command) == 0 || len(r.Command) > AppTaskMaxCommandArgs {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid(
			fmt.Sprintf("command must contain between 1 and %d arguments", AppTaskMaxCommandArgs),
		)
	}
	total := 0
	for i, arg := range r.Command {
		if strings.ContainsRune(arg, '\x00') {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid(fmt.Sprintf("command argument %d contains NUL", i))
		}
		if len(arg) > AppTaskMaxCommandArgBytes {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid(
				fmt.Sprintf("command argument %d exceeds %d bytes", i, AppTaskMaxCommandArgBytes),
			)
		}
		total += len(arg)
	}
	if strings.TrimSpace(r.Command[0]) == "" {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("command executable is required")
	}
	if total > AppTaskMaxCommandBytes {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid(
			fmt.Sprintf("command exceeds %d bytes", AppTaskMaxCommandBytes),
		)
	}
	if r.CommandShell && len(r.Command) != 1 {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("command_shell requires exactly one command string")
	}

	environment := strings.TrimSpace(r.Environment)
	if environment != "" {
		if r.VerificationDeploymentID != "" || r.SmokeDeploymentID != "" {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("environment cannot be combined with a verification or smoke deployment")
		}
		if problem := ValidateScope(environment); problem != nil {
			return ResolvedCreateAppTaskRequest{}, appTaskInvalid("environment: " + problem.Detail)
		}
	}
	timeoutSeconds := r.TimeoutSeconds
	if timeoutSeconds == 0 {
		timeoutSeconds = AppTaskDefaultTimeoutSeconds
	}
	if timeoutSeconds < 1 || timeoutSeconds > 3600 {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid("timeout_seconds must be between 1 and 3600")
	}
	maxOutputBytes := r.MaxOutputBytes
	if maxOutputBytes == 0 {
		maxOutputBytes = AppTaskDefaultMaxOutputBytes
	}
	if maxOutputBytes < 1024 || maxOutputBytes > AppTaskMaxOutputBytes {
		return ResolvedCreateAppTaskRequest{}, appTaskInvalid(fmt.Sprintf("max_output_bytes must be between 1024 and %d", AppTaskMaxOutputBytes))
	}

	return ResolvedCreateAppTaskRequest{
		VerificationDeploymentID: deploymentID,
		SmokeDeploymentID:        smokeDeploymentID,
		Command:                  append([]string(nil), r.Command...),
		CommandShell:             r.CommandShell,
		TimeoutSeconds:           timeoutSeconds,
		MaxOutputBytes:           maxOutputBytes,
		Interactive:              r.Interactive,
		TTY:                      r.TTY,
		Environment:              environment,
	}, nil
}

// IsDataAPIWriteInspectionCommand validates the fixed table and fresh nonce.
// It does not establish the origin or trustworthiness of a task result.
func IsDataAPIWriteInspectionCommand(command []string, shell bool) bool {
	return dataapiinspectioncommand.Valid(command, shell)
}

// IsBindingVerificationCommand excludes generic commands and service smoke
// requests; explicit deployment selection is limited to these four probes.
func IsBindingVerificationCommand(command []string, shell bool) bool {
	if IsServiceBindingTargetProbeCommand(command, shell) || IsObjectStorageWriteProbeCommand(command, shell) {
		return true
	}
	if shell || len(command) != 2 || command[1] == "" {
		return false
	}
	switch command[0] {
	case AppTaskServiceBindingProbeCommand, AppTaskPostgresBindingProbeCommand, AppTaskObjectStorageBindingProbeCommand, AppTaskOutboundBindingProbeCommand:
		return true
	default:
		return false
	}
}

func IsServiceBindingTargetProbeCommand(command []string, shell bool) bool {
	if shell || len(command) != 3 || command[0] != AppTaskServiceBindingTargetProbeCommand {
		return false
	}
	names, err := NormalizeServiceBindingTargets([]string{command[1]})
	id, parseErr := uuid.Parse(command[2])
	return err == nil && len(names) == 1 && names[0] == command[1] && parseErr == nil && id != uuid.Nil && id.String() == command[2]
}

func IsObjectStorageWriteProbeCommand(command []string, shell bool) bool {
	return !shell && len(command) == 3 && command[0] == AppTaskObjectStorageWriteProbeCommand &&
		ValidObjectStorageBindingPrefix(command[1]) && ValidObjectStorageWriteProbeMode(command[2])
}

func IsObjectStorageReadProbeCommand(command []string, shell bool) bool {
	spec, ok := objectreadprobe.Parse(command, shell)
	return ok && ValidObjectStorageBindingPrefix(spec.Prefix)
}

// IsServiceBindingSmokeCommand admits only a bounded platform GET with an exact
// target, canonical service name, origin-form path and explicit status policy.
func IsServiceBindingSmokeCommand(command []string, shell bool) bool {
	if shell || len(command) != 5 || command[0] != AppTaskServiceBindingSmokeCommand {
		return false
	}
	names, err := NormalizeServiceBindingTargets([]string{command[1]})
	if err != nil || len(names) != 1 || names[0] != command[1] {
		return false
	}
	id, err := uuid.Parse(command[2])
	if err != nil || id == uuid.Nil {
		return false
	}
	if _, err := NormalizeServiceBindingSmokePath(command[3]); err != nil {
		return false
	}
	status, err := strconv.Atoi(command[4])
	return err == nil && (status == 0 || status >= 200 && status <= 599)
}

func appTaskInvalid(detail string) *Problem {
	return NewProblem(http.StatusUnprocessableEntity, CodeValidation, "Invalid app task", detail)
}

// AppTaskFailure is present for a queued retry's latest failed attempt, or a
// task's terminal failed/timed-out outcome.
type AppTaskFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// AppTaskResponse deliberately excludes scheduler leases, artifact storage
// keys, and image digests. DeploymentID is sufficient for a customer to
// identify the immutable release that was selected at admission.
type AppTaskResponse struct {
	WorkDecision        *workpolicy.Decision `json:"work_decision,omitempty"`
	OutcomeCode         string               `json:"outcome_code,omitempty"`
	ID                  string               `json:"id"`
	AppID               string               `json:"app_id"`
	DeploymentID        string               `json:"deployment_id"`
	DeploymentScope     string               `json:"deployment_scope"`
	Kind                AppTaskKind          `json:"kind"`
	Command             []string             `json:"command"`
	CommandShell        bool                 `json:"command_shell"`
	Status              AppTaskStatus        `json:"status"`
	TimeoutSeconds      int                  `json:"timeout_seconds"`
	MaxOutputBytes      int                  `json:"max_output_bytes"`
	RetryMax            int                  `json:"retry_max,omitempty"`
	RetryBackoffSeconds int                  `json:"retry_backoff_seconds,omitempty"`
	AttemptCount        int                  `json:"attempt_count"`
	RetryAt             *string              `json:"retry_at,omitempty"`
	StdoutTail          string               `json:"stdout_tail,omitempty"`
	StderrTail          string               `json:"stderr_tail,omitempty"`
	OutputTruncated     bool                 `json:"output_truncated"`
	ExitCode            *int                 `json:"exit_code,omitempty"`
	Failure             *AppTaskFailure      `json:"failure,omitempty"`
	CancelRequestedAt   *string              `json:"cancel_requested_at,omitempty"`
	StartedAt           *string              `json:"started_at,omitempty"`
	FinishedAt          *string              `json:"finished_at,omitempty"`
	CreatedAt           string               `json:"created_at"`
	UpdatedAt           string               `json:"updated_at"`
	// Interactive and Attach describe an ADR-1037 session. Attach is present
	// only in the create response: its token is shown once.
	Interactive bool               `json:"interactive,omitempty"`
	Attach      *AppTaskAttachInfo `json:"attach,omitempty"`
}

// CommandLine renders the task's command for display as a POSIX shell would
// read it: a shell task shows its one command string; an argv task quotes
// each argument that is not plainly safe, so ["sh","-c","echo a; rm b"]
// shows as sh -c 'echo a; rm b', what actually ran.
func (t AppTaskResponse) CommandLine() string {
	if t.CommandShell && len(t.Command) == 1 {
		return t.Command[0]
	}
	quoted := make([]string, len(t.Command))
	for i, arg := range t.Command {
		quoted[i] = shellQuoteArg(arg)
	}
	return strings.Join(quoted, " ")
}

func shellQuoteArg(arg string) string {
	if arg != "" && strings.IndexFunc(arg, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') &&
			(r < '0' || r > '9') && !strings.ContainsRune("_@%+=:,./-", r)
	}) == -1 {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
}

// AppTaskAttachInfo is returned once, when an interactive task is created.
type AppTaskAttachInfo struct {
	Token       string `json:"token"`
	Path        string `json:"path"`
	Subprotocol string `json:"subprotocol"`
}

type AppTaskListResponse struct {
	Tasks      []AppTaskResponse `json:"tasks"`
	Limit      int               `json:"limit"`
	Offset     int               `json:"offset"`
	NextOffset int               `json:"next_offset"`
}
