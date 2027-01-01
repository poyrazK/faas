package api

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
)

const (
	SandboxJobQueued        = "queued"
	SandboxJobReady         = "ready"
	SandboxJobStarting      = "starting"
	SandboxJobRunning       = "running"
	SandboxJobArchiving     = "archiving"
	SandboxJobSavingArchive = "saving_archive"
	SandboxJobClosing       = "closing"
	SandboxJobSucceeded     = "succeeded"
	SandboxJobFailed        = "failed"
	SandboxJobCancelled     = "cancelled"
)

const (
	SandboxJobPhaseProvisioning    = "provisioning"
	SandboxJobPhasePreparingSource = "preparing_source"
	SandboxJobPhaseCommand         = "command"
	SandboxJobPhaseSavingReport    = "saving_report"
	SandboxJobPhaseCleanup         = "cleanup"
)

// SandboxJobPhase records the worker's observed boundaries for one job phase.
// An active phase has no finish time or outcome.
type SandboxJobPhase struct {
	Name       string     `json:"name"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
}

const (
	SandboxJobFailureVMLost          = "sandbox_job_vm_lost"
	SandboxJobFailureNodeEvacuated   = "sandbox_job_node_evacuated"
	SandboxJobFailureSessionExpired  = "sandbox_job_session_expired"
	SandboxJobFailureCommandExit     = "sandbox_job_command_exit_nonzero"
	SandboxJobFailureCommandSignaled = "sandbox_job_command_signaled"
)

// SandboxJobFailure describes the job failure that led to cleanup.
// Phase is the failed phase, even after the job stops or enters cleanup.
type SandboxJobFailure struct {
	Phase      string `json:"phase"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	NextAction string `json:"next_action"`
}

// SandboxJobOutcome is an additive terminal receipt. Retry disposition only
// describes the risk of repeating the command, not whether rerun admission
// (including source retention, budget, and permissions) will succeed.
type SandboxJobOutcome struct {
	Category         string `json:"category"`
	CommandStatus    string `json:"command_status"`
	RetryDisposition string `json:"retry_disposition"`
}

const (
	SandboxJobOutcomeSuccess        = "success"
	SandboxJobOutcomeInfrastructure = "infrastructure"
	SandboxJobOutcomeCommand        = "command"
	SandboxJobOutcomeReport         = "report"
	SandboxJobOutcomeSetup          = "setup"
	SandboxJobOutcomeCancelled      = "cancelled"
	SandboxJobOutcomeUnknown        = "unknown"

	SandboxJobCommandNotStarted = "not_started"
	SandboxJobCommandUnknown    = "unknown"
	SandboxJobCommandStarted    = "started"
	SandboxJobCommandCompleted  = "completed"

	SandboxJobRetryIfSourceRetained = "retry_if_source_retained"
	SandboxJobRetryReviewRequired   = "review_required"
	SandboxJobRetryNotRecommended   = "not_recommended"
)

// CreateSandboxJobRequest runs one command or ordered steps in the same checkout.
type CreateSandboxJobRequest struct {
	SandboxCheckoutRequest
	// WorkflowRunID couples the job lifetime to an active code workflow.
	WorkflowRunID  string                     `json:"workflow_run_id,omitempty"`
	JUnitFile      string                     `json:"junit_file,omitempty" jsonschema:"Source-relative JUnit XML report for saved definitions without secrets."`
	TestGate       *SandboxJobTestGate        `json:"test_gate,omitempty" jsonschema:"Optional JUnit quality gate on a saved definition. Requires junit_file."`
	Workflow       *SandboxJobWorkflowBinding `json:"workflow,omitempty" jsonschema:"Definition only. Allow one app to run this plan on an approved source."`
	RAMMB          int                        `json:"ram_mb,omitempty" jsonschema:"Memory in MB, in 512 MB increments within the plan limit"`
	Assertions     []SandboxJobAssertion      `json:"assertions,omitempty" jsonschema:"Optional checks against structured outputs. Requires output_file."`
	Secrets        []SandboxJobSecretRef      `json:"secrets,omitempty" jsonschema:"References to explicitly provisioned sandbox job credentials"`
	Network        *SandboxNetwork            `json:"network,omitempty" jsonschema:"Requested egress mode and web domain rules. Defaults to registries and is subject to the account policy"`
	Template       string                     `json:"template,omitempty" jsonschema:"Name of a ready sandbox template whose build supplies the job runtime"`
	SnapshotID     string                     `json:"snapshot_id,omitempty" jsonschema:"An existing workspace snapshot ID to use instead of a GitHub repository"`
	Command        []string                   `json:"command,omitempty" jsonschema:"Program and arguments to run directly in the checkout instead of steps"`
	Steps          []SandboxJobStep           `json:"steps,omitempty" jsonschema:"Ordered commands in one sandbox. By default, skip later steps after a failure. Supply steps or command."`
	Cache          []SandboxJobCache          `json:"cache,omitempty" jsonschema:"Optional dependency directories relative to the source. Restore before commands and fill misses on success."`
	Concurrency    *SandboxJobConcurrency     `json:"concurrency,omitempty" jsonschema:"Account-scoped group for mutually exclusive jobs."`
	OutputFile     string                     `json:"output_file,omitempty" jsonschema:"Optional source-relative JSON file with named scalar results. Available on jobs without secrets."`
	Artifact       string                     `json:"artifact,omitempty" jsonschema:"Result directory relative to the checkout"`
	Artifacts      []string                   `json:"artifacts,omitempty" jsonschema:"Result directories relative to the checkout instead of artifact"`
	OnFailure      string                     `json:"on_failure,omitempty" jsonschema:"save_workspace to archive the source directory instead of artifacts on command failure"`
	TimeoutSeconds int                        `json:"timeout_seconds,omitempty" jsonschema:"Command time budget shared by all steps in seconds. Defaults to the plan limit."`
	// Docker starts a Docker Engine in the job's session before the source
	// is prepared (ADR-20261207161113 §8); the session needs
	// SandboxDockerRAMMBMin.
	Docker bool `json:"docker,omitempty" jsonschema:"Start a Docker Engine in the job's session before the command runs, for docker compose or Testcontainers"`
	// RegistryCredentials brokers a project's stored registry credentials
	// to the job's Docker Engine (ADR-20261207161113 §12). Needs Docker.
	RegistryCredentials *SandboxRegistryCredentials `json:"registry_credentials,omitempty" jsonschema:"With docker: pull private images with a project's stored registry credentials. The job sees placeholders, never the password. Needs the registry_credentials:read scope"`
}

func (r CreateSandboxJobRequest) Validate() *Problem {
	if r.Workflow != nil {
		return ErrValidation("workflow bindings are only allowed on saved definitions")
	}
	if r.WorkflowRunID != "" && uuid.Validate(r.WorkflowRunID) != nil {
		return ErrValidation("workflow_run_id must be a workflow run ID")
	}
	if r.SnapshotID != "" {
		if r.SandboxCheckoutRequest != (SandboxCheckoutRequest{}) {
			return ErrValidation("supply either a workspace snapshot or a GitHub repository")
		}
		if err := uuid.Validate(r.SnapshotID); err != nil {
			return ErrValidation("snapshot_id must be a workspace snapshot ID")
		}
	} else if prob := r.SandboxCheckoutRequest.Validate(); prob != nil {
		return prob
	}
	return r.ValidateCommand()
}

// ValidateCommand checks job settings that do not depend on the source.
func (r CreateSandboxJobRequest) ValidateCommand() *Problem {
	if r.RAMMB < 0 || r.RAMMB > SandboxEphemeralRAMMBBound || r.RAMMB%AgentRunRAMMBMin != 0 || r.Docker && r.RAMMB != 0 && r.RAMMB < SandboxDockerRAMMBMin {
		return ErrValidation("ram_mb must be an allowed sandbox memory size in 512 MB increments")
	}
	if prob := validateSandboxJobSecrets(r.Secrets); prob != nil {
		return prob
	}
	if r.Template != "" && !ValidSandboxTemplateRef(r.Template) {
		return ErrValidation("template must be a name of 1 to 63 lowercase letters, digits, and inner hyphens, alone or with a version as name:tag")
	}
	if r.TimeoutSeconds < 0 {
		return ErrValidation("timeout_seconds must be positive or omitted")
	}
	if prob := r.validateJobSteps(); prob != nil {
		return prob
	}
	if prob := r.validateJobArtifacts(); prob != nil {
		return prob
	}
	return r.validateJobOptions()
}

func validateSandboxJobArgv(command []string) *Problem {
	if len(command) == 0 || len(command) > SandboxMCPCommandArgsMax || command[0] == "" {
		return ErrValidation("command must contain a program and at most 64 arguments including the program")
	}
	var bytes int
	for _, arg := range command {
		bytes += len(arg)
		if len(arg) > SandboxMCPCommandArgMaxBytes || strings.ContainsRune(arg, 0) {
			return ErrValidation("command contains an invalid argument")
		}
	}
	if bytes > SandboxMCPShellMaxBytes/2 {
		return ErrValidation("the total command size exceeds the sandbox job limit")
	}
	return nil
}

func validJobArtifact(dir string) bool {
	return dir != "." && fs.ValidPath(dir) && len(dir) <= 1024 && !strings.ContainsFunc(dir, unicode.IsControl)
}

func validateSandboxJobSecrets(secrets []SandboxJobSecretRef) *Problem {
	if len(secrets) > SandboxJobSecretMaxBindings {
		return ErrValidation("a sandbox job can use at most eight secret references")
	}
	seen := make(map[string]bool, len(secrets))
	for _, binding := range secrets {
		if ValidateSecretKey(binding.Env) != nil || IsPlatformIdentityEnvKey(binding.Env) {
			return ErrValidation("each sandbox job secret needs a valid environment variable name")
		}
		if seen[binding.Env] {
			return ErrValidation("sandbox job secret environment variables must be unique")
		}
		seen[binding.Env] = true
		if _, problem := ParseSandboxJobSecretPath(binding.Reference); problem != nil {
			return problem
		}
		// The value is checked when the job opens it; "-" stands in here.
		if cred := binding.SandboxCredential(strings.Repeat("x", SandboxCredentialValueMinBytes)); cred != nil {
			if problem := ValidateSandboxCredentials([]SandboxCredential{*cred}); problem != nil {
				return problem
			}
		}
	}
	return nil
}

// ValidSandboxJobKey reports whether a job submission key is safe to use in
// the HTTP header and persistent, account-scoped lookup.
func ValidSandboxJobKey(key string) bool {
	return key != "" && len(key) <= OperationIdempotencyKeyMaxBytes &&
		!strings.ContainsFunc(key, func(c rune) bool { return c <= ' ' || c > '~' })
}

// SandboxJob is durable after submission, including the result receipt once
// the owned ephemeral sandbox closes.
type SandboxJob struct {
	Diagnostic          *SandboxJobDiagnostic    `json:"diagnostic,omitempty"`
	InfrastructureRetry int                      `json:"infrastructure_retry,omitempty"`
	WorkflowRunID       string                   `json:"workflow_run_id,omitempty"`
	WorkflowStep        string                   `json:"workflow_step,omitempty"`
	RAMMB               int                      `json:"ram_mb,omitempty"`
	Queue               *SandboxJobQueue         `json:"queue,omitempty"`
	Quality             *SandboxJobQuality       `json:"quality,omitempty"`
	Definition          *SandboxJobDefinitionRef `json:"definition,omitempty"`
	// Matrix holds the values a trigger's matrix gave the job as environment
	// variables.
	Matrix         map[string]string `json:"matrix,omitempty"`
	Outputs        SandboxJobOutputs `json:"outputs,omitempty"`
	OutputError    string            `json:"output_error,omitempty"`
	Usage          *SandboxJobUsage  `json:"usage,omitempty"`
	ID             string            `json:"id"`
	RerunOf        string            `json:"rerun_of,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	Template       string            `json:"template,omitempty"`
	// Docker says the job's session runs a Docker Engine.
	Docker bool `json:"docker,omitempty"`
	// Network is the effective egress policy at admission.
	Network         *SandboxNetwork           `json:"network,omitempty"`
	Secrets         []SandboxJobSecretBinding `json:"secrets,omitempty"`
	TemplateBuildID string                    `json:"template_build_id,omitempty"`
	SandboxID       string                    `json:"sandbox_id"`
	State           string                    `json:"state"`
	Phase           string                    `json:"phase,omitempty"`
	Timeline        []SandboxJobPhase         `json:"timeline,omitempty"`
	Steps           []SandboxJobStepResult    `json:"steps,omitempty"`
	Cache           []SandboxJobCacheResult   `json:"cache,omitempty"`
	Concurrency     *SandboxJobConcurrency    `json:"concurrency,omitempty"`
	Artifacts       []SandboxJobArtifact      `json:"artifacts,omitempty"`
	CancelRequested bool                      `json:"cancel_requested,omitempty"`
	Repository      string                    `json:"repository"`
	SourceSnapshot  *SandboxSnapshot          `json:"source_snapshot,omitempty"`
	Checkout        *SandboxCheckout          `json:"checkout,omitempty"`
	ExitCode        *int                      `json:"exit_code,omitempty"`
	Signal          int                       `json:"signal,omitempty"`
	// TimedOut marks a command stopped at its time limit; Signal is then the
	// signal that stopped it.
	TimedOut      bool                             `json:"timed_out,omitempty"`
	Archive       *PersistSandboxWorkspaceResponse `json:"archive,omitempty"`
	Failure       *SandboxJobFailure               `json:"failure,omitempty"`
	Outcome       *SandboxJobOutcome               `json:"outcome,omitempty"`
	Problem       *Problem                         `json:"problem,omitempty"`
	LogsTruncated bool                             `json:"logs_truncated,omitempty"`
	CreatedAt     time.Time                        `json:"created_at"`
	UpdatedAt     time.Time                        `json:"updated_at"`
	ExpiresAt     time.Time                        `json:"expires_at"`
}

type SandboxJobQueue struct {
	Position int        `json:"position,omitempty"`
	Deadline time.Time  `json:"deadline"`
	EndedAt  *time.Time `json:"ended_at,omitempty"`
	Reason   string     `json:"reason,omitempty"`
}

func (j SandboxJob) Done() bool {
	return j.State == SandboxJobSucceeded || j.State == SandboxJobFailed || j.State == SandboxJobCancelled
}

// SandboxJobListParams filters recent jobs and pages backwards by creation time.
type SandboxJobListParams struct {
	Definition string `json:"definition,omitempty" jsonschema:"Filter executions by saved definition name"`
	Revision   int    `json:"revision,omitempty" jsonschema:"Filter by revision within the named definition"`
	Repository string `json:"repository,omitempty" jsonschema:"Connected GitHub repository in owner/name form"`
	State      string `json:"state,omitempty" jsonschema:"Sandbox job state, such as running, failed, succeeded, or cancelled"`
	Before     string `json:"before,omitempty" jsonschema:"next_before from the previous page"`
	Limit      int    `json:"limit,omitempty" jsonschema:"Maximum jobs to return; default 50"`
}

func (p SandboxJobListParams) Validate() *Problem {
	if p.Definition != "" || p.Revision != 0 {
		if prob := ValidateSandboxJobDefinitionRef(p.Definition, p.Revision); prob != nil {
			return prob
		}
	}
	if p.Repository != "" {
		if prob := (SandboxCheckoutRequest{Repository: p.Repository}).Validate(); prob != nil {
			return prob
		}
	}
	switch p.State {
	case "", SandboxJobQueued, SandboxJobReady, SandboxJobStarting, SandboxJobRunning, SandboxJobArchiving,
		SandboxJobSavingArchive, SandboxJobClosing, SandboxJobSucceeded, SandboxJobFailed, SandboxJobCancelled:
	default:
		return ErrValidation("state is not a sandbox job state")
	}
	if p.Before != "" {
		if err := uuid.Validate(p.Before); err != nil {
			return ErrValidation("before must be a sandbox job ID")
		}
	}
	if p.Limit < 0 || p.Limit > AgentListPageMax {
		return ErrValidation("limit must be between 1 and " + strconv.Itoa(AgentListPageMax))
	}
	return nil
}

type SandboxJobList struct {
	Items      []SandboxJob `json:"items"`
	NextBefore string       `json:"next_before,omitempty"`
}

// SandboxJobLogs is a bounded page of the saved log bytes. The offsets count
// bytes in the retained stdout and stderr, including any binary output.
type SandboxJobLogs struct {
	Phase        string `json:"phase,omitempty"`
	Stdout       []byte `json:"stdout"`
	Stderr       []byte `json:"stderr"`
	StdoutOffset int64  `json:"stdout_offset"`
	StderrOffset int64  `json:"stderr_offset"`
	Truncated    bool   `json:"truncated,omitempty"`
	Done         bool   `json:"done"`
}

// SandboxJobSnapshotVerifyTimeout bounds the server's read of older snapshots
// whose receipts lack unpacked size metadata.
const SandboxJobSnapshotVerifyTimeout = 5 * time.Minute

// SandboxJobSnapshotAdmissionTimeout allows time to return a response after verification.
const SandboxJobSnapshotAdmissionTimeout = SandboxJobSnapshotVerifyTimeout + 10*time.Second

var sandboxJobAdmissionTransport = sync.OnceValue(func() http.RoundTripper {
	return newClientTransportWithHeaderTimeout(SandboxJobSnapshotAdmissionTimeout)
})

func (c *Client) sandboxJobAdmissionHTTP(snapshotPossible bool) *http.Client {
	if !snapshotPossible || c.requestTimeoutExplicit {
		return c.http
	}
	return c.sandboxSessionWithTimeout(c.token, SandboxJobSnapshotAdmissionTimeout, sandboxJobAdmissionTransport).http
}

func (c *Client) CreateSandboxJob(ctx context.Context, key string, request CreateSandboxJobRequest) (SandboxJob, error) {
	var job SandboxJob
	err := c.doWithClientAndIdempotencyKey(ctx, c.sandboxJobAdmissionHTTP(request.SnapshotID != ""), http.MethodPost, "/v1/sandbox-jobs", request, &job, key)
	return job, err
}

// SandboxJobLocalSourceReplayRequest describes an earlier local submission
// using the staged archive's identity, which survives snapshot replacement.
type SandboxJobLocalSourceReplayRequest struct {
	CreateSandboxJobRequest
	SourceBytes  int64  `json:"source_bytes"`
	SourceSHA256 string `json:"source_sha256"`
}

// RecoverSandboxJobFromLocalSource replays an existing submission by key
// and local archive contents. A missing job or older API returns found=false.
func (c *Client) RecoverSandboxJobFromLocalSource(ctx context.Context, key string, request SandboxJobLocalSourceReplayRequest) (job SandboxJob, found bool, err error) {
	err = c.doWithIdempotencyKey(ctx, http.MethodPost, "/v1/sandbox-jobs/replay-local-source", request, &job, key)
	var problem *APIError
	if errors.As(err, &problem) && (problem.Problem.Status == http.StatusNotFound || problem.Problem.Status == http.StatusMethodNotAllowed) {
		return SandboxJob{}, false, nil
	}
	return job, err == nil, err
}

func (c *Client) ListSandboxJobs(ctx context.Context, p SandboxJobListParams) (SandboxJobList, error) {
	var jobs SandboxJobList
	q := url.Values{}
	if p.Definition != "" {
		q.Set("definition", p.Definition)
	}
	if p.Revision != 0 {
		q.Set("revision", strconv.Itoa(p.Revision))
	}
	if p.Repository != "" {
		q.Set("repo", p.Repository)
	}
	if p.State != "" {
		q.Set("state", p.State)
	}
	if p.Before != "" {
		q.Set("before", p.Before)
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	reqPath := "/v1/sandbox-jobs"
	if len(q) > 0 {
		reqPath += "?" + q.Encode()
	}
	err := c.do(ctx, http.MethodGet, reqPath, nil, &jobs)
	return jobs, err
}

func (c *Client) RerunSandboxJob(ctx context.Context, id, key string) (SandboxJob, error) {
	var job SandboxJob
	err := c.doWithClientAndIdempotencyKey(ctx, c.sandboxJobAdmissionHTTP(true), http.MethodPost, sandboxJobPath(id)+"/rerun", nil, &job, key)
	return job, err
}

func (c *Client) GetSandboxJob(ctx context.Context, id string) (SandboxJob, error) {
	var job SandboxJob
	err := c.do(ctx, http.MethodGet, sandboxJobPath(id), nil, &job)
	return job, err
}

// WaitSandboxJob polls from a known job receipt and returns the last observed
// job if the context ends or a status read fails.
func (c *Client) WaitSandboxJob(ctx context.Context, job SandboxJob) (SandboxJob, error) {
	for !job.Done() {
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-time.After(time.Second):
		}
		next, err := c.GetSandboxJob(ctx, job.ID)
		if err != nil {
			return job, err
		}
		job = next
	}
	return job, nil
}

func (c *Client) CancelSandboxJob(ctx context.Context, id string) (SandboxJob, error) {
	var job SandboxJob
	err := c.do(ctx, http.MethodPost, sandboxJobPath(id)+"/cancel", nil, &job)
	return job, err
}

func (c *Client) ReadSandboxJobLogs(ctx context.Context, id string, stdout, stderr int64) (SandboxJobLogs, error) {
	return c.ReadSandboxJobStepLogs(ctx, id, "", stdout, stderr)
}

// ReadSandboxJobStepLogs pages through one named step, using offsets relative
// to its retained streams. An empty name reads the complete job's logs.
func (c *Client) ReadSandboxJobStepLogs(ctx context.Context, id, step string, stdout, stderr int64) (SandboxJobLogs, error) {
	return c.readSandboxJobLogs(ctx, id, step, 0, stdout, stderr)
}

// ReadSandboxJobAttemptLogs reads a one-based attempt with offsets relative
// to the beginning of that attempt's retained output.
func (c *Client) ReadSandboxJobAttemptLogs(ctx context.Context, id, step string, attempt int, stdout, stderr int64) (SandboxJobLogs, error) {
	if !ValidSandboxJobFieldName(step) || attempt < 1 || attempt > SandboxJobStepRetriesMax+1 {
		return SandboxJobLogs{}, ErrValidation("provide a step name and valid one-based attempt")
	}
	return c.readSandboxJobLogs(ctx, id, step, attempt, stdout, stderr)
}

func (c *Client) readSandboxJobLogs(ctx context.Context, id, step string, attempt int, stdout, stderr int64) (SandboxJobLogs, error) {
	var logs SandboxJobLogs
	query := url.Values{"stdout_offset": {strconv.FormatInt(stdout, 10)}, "stderr_offset": {strconv.FormatInt(stderr, 10)}}
	if step != "" {
		query.Set("step", step)
	}
	if attempt != 0 {
		query.Set("attempt", strconv.Itoa(attempt))
	}
	err := c.do(ctx, http.MethodGet, sandboxJobPath(id)+"/logs?"+query.Encode(), nil, &logs)
	return logs, err
}

func sandboxJobPath(id string) string {
	return "/v1/sandbox-jobs/" + url.PathEscape(id)
}
