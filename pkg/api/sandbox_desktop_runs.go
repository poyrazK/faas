package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Hosted computer-use runs on a sandbox desktop (ADR-20261215080439): a
// caller posts a goal; outboundd asks a model on the caller's AI gateway
// integration what to do, agentd does it on the session, until the model
// answers.

// Run states (§2). queued, thinking, acting and waiting_for_person are
// active; a session has at most one active run.
const (
	SandboxDesktopRunQueued           = "queued"
	SandboxDesktopRunThinking         = "thinking"
	SandboxDesktopRunActing           = "acting"
	SandboxDesktopRunWaitingForPerson = "waiting_for_person"
	SandboxDesktopRunSucceeded        = "succeeded"
	SandboxDesktopRunFailed           = "failed"
	SandboxDesktopRunCancelled        = "cancelled"
)

// SandboxDesktopRunActiveStates are the states of a run that has not ended.
var SandboxDesktopRunActiveStates = []string{SandboxDesktopRunQueued, SandboxDesktopRunThinking, SandboxDesktopRunActing,
	SandboxDesktopRunWaitingForPerson}

// SandboxDesktopRunEnded reports whether state is a run's last.
func SandboxDesktopRunEnded(state string) bool {
	return state == SandboxDesktopRunSucceeded || state == SandboxDesktopRunFailed || state == SandboxDesktopRunCancelled
}

// SandboxDesktopActionHelpStatus reads a desktop's help request without
// changing anything (§5): whether one is pending, whether a person is in
// the live view, and once it is over, why.
const SandboxDesktopActionHelpStatus = "desktop_help_status"

// Help request ends (§5).
const (
	SandboxDesktopHelpHandedBack = "handed_back"
	SandboxDesktopHelpExpired    = "expired"
)

// SandboxDesktopHelpStatus is a desktop_help_status action's output.
type SandboxDesktopHelpStatus struct {
	Pending    bool   `json:"pending"`
	Controlled bool   `json:"controlled"`
	Ended      string `json:"ended,omitempty"`
}

// SandboxDesktopRunRequest is POST /v1/sandboxes/{id}/runs (§1).
type SandboxDesktopRunRequest struct {
	Goal          string          `json:"goal"`
	IntegrationID string          `json:"integration_id"`
	Model         string          `json:"model"`
	Schema        json.RawMessage `json:"schema,omitempty"`
	MaxSteps      int             `json:"max_steps,omitempty"`
	// View and Confirm are a browser session's (ADR-20261223230500 §1).
	View    string `json:"view,omitempty"`
	Confirm string `json:"confirm,omitempty"`
	// Recipe repeats a saved browser run with Inputs; SkipAnswer ends it
	// after the last step, with no model call (ADR-20261226090000 §3).
	Recipe     string            `json:"recipe,omitempty"`
	Inputs     map[string]string `json:"inputs,omitempty"`
	SkipAnswer bool              `json:"skip_answer,omitempty"`
	// Replay is the recipe's steps with the inputs filled in, and
	// RecipeRevision the revision they are from. apid sets both.
	Replay         json.RawMessage `json:"-"`
	RecipeRevision int             `json:"-"`
	// FilesMode is where a one-call run leaves files (amendment 8):
	// SandboxDesktopRunFilesFolder or SandboxDesktopRunFilesDownloads, empty
	// when it keeps none. apid sets it.
	FilesMode string `json:"-"`
	// InputFiles are the names in /workspace a one-call run's model is told
	// of (amendment 9): nil when its desktop starts with no files, and empty
	// when they were not named. apid sets it.
	InputFiles []string `json:"-"`
}

// SandboxDesktopRunUsage is a run's model usage (§7); its cost is on the
// integration's usage under the sandbox_desktop_run caller.
type SandboxDesktopRunUsage struct {
	Calls int `json:"calls"`
	// InputTokens is the input not read from the provider's cache,
	// including what was written to it.
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
}

// SandboxDesktopRunError is why a run failed.
type SandboxDesktopRunError struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// SandboxDesktopRunHelp is the help a waiting run asked for (§5.6).
type SandboxDesktopRunHelp struct {
	Reason  string    `json:"reason"`
	AskedAt time.Time `json:"asked_at"`
	// Watch is how to open the desktop's live view.
	Watch string `json:"watch"`
}

// SandboxDesktopRunAction is one tool call of a step in the trace (§7).
type SandboxDesktopRunAction struct {
	// Member is the computer toolset member or the run's own tool
	// (request_help, type_secret).
	Member string          `json:"member"`
	Input  json.RawMessage `json:"input,omitempty"`
	// Seq is the session action it ran as; zero when it ran no action
	// (zoom, wait, one not executed).
	Seq           int    `json:"seq,omitempty"`
	ScreenshotURL string `json:"screenshot_url,omitempty"`
	Error         string `json:"error,omitempty"`
}

// SandboxDesktopRunStep is one model turn in the trace (§7).
type SandboxDesktopRunStep struct {
	N           int                       `json:"n"`
	Note        string                    `json:"note,omitempty"`
	Actions     []SandboxDesktopRunAction `json:"actions"`
	AIRequestID string                    `json:"ai_request_id,omitempty"`
}

// SandboxDesktopRun is a run as GET /v1/sandboxes/{id}/runs/{run_id}
// answers it (§7).
type SandboxDesktopRun struct {
	ID            string          `json:"id"`
	SandboxID     string          `json:"sandbox_id"`
	State         string          `json:"state"`
	Goal          string          `json:"goal"`
	IntegrationID string          `json:"integration_id"`
	Model         string          `json:"model"`
	View          string          `json:"view,omitempty"`
	Confirm       string          `json:"confirm,omitempty"`
	StartURL      string          `json:"start_url,omitempty"`
	Schema        json.RawMessage `json:"schema,omitempty"`
	MaxSteps      int             `json:"max_steps"`
	Steps         int             `json:"steps"`
	Answer        *string         `json:"answer,omitempty"`
	Data          json.RawMessage `json:"data,omitempty"`
	// GoalReached is whether the model said it reached the goal (amendment
	// 12), absent when it did not say. A succeeded run may have false: the
	// model ended it with an answer and without the goal. GoalProblem is why.
	GoalReached *bool                   `json:"goal_reached,omitempty"`
	GoalProblem string                  `json:"goal_problem,omitempty"`
	Error       *SandboxDesktopRunError `json:"error,omitempty"`
	Help        *SandboxDesktopRunHelp  `json:"help,omitempty"`
	Usage       SandboxDesktopRunUsage  `json:"usage"`
	CreatedAt   time.Time               `json:"created_at"`
	FinishedAt  *time.Time              `json:"finished_at,omitempty"`
	ResultURL   string                  `json:"result_url"`
	Existing    bool                    `json:"existing,omitempty"`
	Trace       []SandboxDesktopRunStep `json:"trace,omitempty"`
	// Files are what a one-call run left in its output folder (amendment 8);
	// FilesLeftOut counts what was there and not kept, and FilesError is why
	// none could be saved. Contents can be read until FilesExpireAt.
	Files         []SandboxDesktopRunFile `json:"files,omitempty"`
	FilesLeftOut  int                     `json:"files_left_out,omitempty"`
	FilesError    string                  `json:"files_error,omitempty"`
	FilesExpireAt *time.Time              `json:"files_expire_at,omitempty"`
	// Recipe is how the repeat of a saved run went.
	Recipe *SandboxBrowserRunRecipe `json:"recipe,omitempty"`
}

// SandboxDesktopRunList is GET /v1/sandboxes/{id}/runs, newest first.
type SandboxDesktopRunList struct {
	Runs []SandboxDesktopRun `json:"runs"`
}

// SandboxRunListPageMax bounds a page of an account's runs.
const SandboxRunListPageMax = 100

// SandboxRunList is GET /v1/desktop-runs: the account's desktop and browser
// runs in every session, newest first. A browser run has a view. Runs come
// without their answer, data and schema; read a run at its result_url for
// those. NextBefore, when set, is the next page's before.
type SandboxRunList struct {
	Runs       []SandboxDesktopRun `json:"runs"`
	NextBefore string              `json:"next_before,omitempty"`
}

// Run codes (§1, §3, §5, §6). A gateway refusal fails the run with the
// gateway's own outbound_ai_* code.
const (
	CodeSandboxDesktopRunUnavailable   = "sandbox_desktop_run_unavailable"
	CodeSandboxDesktopRunActive        = "sandbox_desktop_run_active"
	CodeSandboxDesktopRunNotFound      = "sandbox_desktop_run_not_found"
	CodeSandboxDesktopRunFileNotFound  = "sandbox_desktop_run_file_not_found"
	CodeSandboxDesktopRunIntegration   = "sandbox_desktop_run_integration_unsupported"
	CodeSandboxDesktopRunInvalidOutput = "sandbox_desktop_run_invalid_output"
	CodeSandboxDesktopRunRefused       = "sandbox_desktop_run_refused"
	CodeSandboxDesktopRunStepLimit     = "sandbox_desktop_run_step_limit"
	CodeSandboxDesktopRunHelpExpired   = "sandbox_desktop_run_help_expired"
	CodeSandboxDesktopRunSessionEnded  = "sandbox_desktop_run_session_ended"
	CodeSandboxDesktopRunFailed        = "sandbox_desktop_run_failed"
)

// SandboxDesktopRunsDocsURL documents runs.
const SandboxDesktopRunsDocsURL = "https://gregale.dev/docs/desktop-runs"

// ValidateSandboxDesktopRunRequest says why r is not a run a desktop takes,
// or "". It fills MaxSteps's default.
func ValidateSandboxDesktopRunRequest(r *SandboxDesktopRunRequest) string {
	goal := strings.TrimSpace(r.Goal)
	switch {
	case goal == "" || utf8.RuneCountInString(r.Goal) > SandboxDesktopRunGoalMaxChars || !utf8.ValidString(r.Goal) ||
		strings.ContainsRune(r.Goal, 0):
		return "goal must be 1 to " + strconv.Itoa(SandboxDesktopRunGoalMaxChars) + " characters of UTF-8"
	case !sandboxExtractIntegrationID.MatchString(r.IntegrationID):
		return "integration_id must be an AI gateway integration ID"
	case r.Model == "" || utf8.RuneCountInString(r.Model) > SandboxBrowserExtractModelMaxChars || !printableLine(r.Model):
		return "model must be 1 to " + strconv.Itoa(SandboxBrowserExtractModelMaxChars) + " printable characters"
	case r.MaxSteps < 0 || r.MaxSteps > SandboxDesktopRunMaxSteps:
		return "max_steps must be 1 to " + strconv.Itoa(SandboxDesktopRunMaxSteps) + ", or omitted for " +
			strconv.Itoa(SandboxDesktopRunDefaultSteps)
	}
	if len(r.Schema) > 0 {
		if p := ValidateSandboxJSONSchema("schema", r.Schema); p != "" {
			return p
		}
	}
	if r.MaxSteps == 0 {
		r.MaxSteps = SandboxDesktopRunDefaultSteps
	}
	return ""
}

// SandboxDesktopOneCallRunRequest is POST /v1/desktop-runs (amendment 7): a
// run and the desktop session Gregale opens for it and closes when it ends.
// The session fields are CreateSandboxRequest's.
type SandboxDesktopOneCallRunRequest struct {
	SandboxDesktopRunRequest
	Resolution     string                    `json:"resolution,omitempty"`
	DesktopProfile *SandboxBrowserProfileRef `json:"desktop_profile,omitempty"`
	Network        *SandboxNetwork           `json:"network,omitempty"`
	Locale         string                    `json:"locale,omitempty"`
	Timezone       string                    `json:"timezone,omitempty"`
	RAMMB          int                       `json:"ram_mb,omitempty"`
	Record         bool                      `json:"record,omitempty"`
	LifetimeS      int                       `json:"lifetime_s,omitempty"`
	Labels         map[string]string         `json:"labels,omitempty"`
	// SnapshotID is a workspace snapshot the desktop starts with in
	// /workspace, such as an uploaded archive of the files the goal is about.
	// Files names those of its files or folders the model is told of
	// (amendment 9).
	SnapshotID string   `json:"snapshot_id,omitempty"`
	Files      []string `json:"files,omitempty"`
	// Credentials are typed ones only (use type): the run signs in with
	// them by name and never reads their values.
	Credentials []SandboxCredential `json:"credentials,omitempty"`
}

// ValidateSandboxDesktopOneCallRun says why r is not a run that opens its
// own desktop, or "". It fills the defaults; the session's shape is checked
// against the plan when it is admitted.
func ValidateSandboxDesktopOneCallRun(r *SandboxDesktopOneCallRunRequest) string {
	switch {
	case r.View != "" || r.Confirm != "":
		return "view and confirm go with a browser run"
	case r.Recipe != "" || len(r.Inputs) > 0 || r.SkipAnswer:
		return "recipe, inputs and skip_answer go with a browser run"
	}
	if problem := ValidateSandboxDesktopRunRequest(&r.SandboxDesktopRunRequest); problem != "" {
		return problem
	}
	if problem := validateSandboxDesktopRunInputFiles(r); problem != "" {
		return problem
	}
	if r.Network == nil {
		r.Network = &SandboxNetwork{}
	}
	if r.Network.Mode == "" {
		r.Network.Mode = SandboxNetworkWeb
	}
	for _, c := range r.Credentials {
		if !c.Typed() {
			return "a desktop run's credentials are typed ones: set use to " + SandboxCredentialUseType
		}
	}
	return ""
}

// validateSandboxDesktopRunInputFiles says why r's files are not ones a run's
// desktop starts with, or "".
func validateSandboxDesktopRunInputFiles(r *SandboxDesktopOneCallRunRequest) string {
	switch {
	case r.SnapshotID == "" && len(r.Files) > 0:
		return "files names what snapshot_id has: upload the files and give their snapshot_id"
	case r.SnapshotID != "" && uuid.Validate(r.SnapshotID) != nil:
		return "snapshot_id must be a sandbox snapshot ID"
	case len(r.Files) > SandboxDesktopRunInputFilesMax:
		return "files names at most " + strconv.Itoa(SandboxDesktopRunInputFilesMax) + " files; name their folder"
	}
	for _, name := range r.Files {
		if !ValidSandboxDesktopRunFileName(name) {
			return "files must be paths in /workspace, such as orders.csv or invoices"
		}
		if name == SandboxDesktopRunFilesDir || strings.HasPrefix(name, SandboxDesktopRunFilesDir+"/") {
			return "/workspace/" + SandboxDesktopRunFilesDir + " is where the run leaves its own files; give the file another folder"
		}
	}
	return ""
}

// ErrSandboxDesktopRunFilesUnavailable refuses a run's input files while run
// files are switched off on this installation (amendment 9).
func ErrSandboxDesktopRunFilesUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxDesktopRunUnavailable, "Run files are not available",
		"files for desktop runs are not switched on for this installation yet; leave out snapshot_id and files").WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrSandboxDesktopRunUnavailable refuses runs while they are switched off
// on this installation (§10).
func ErrSandboxDesktopRunUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxDesktopRunUnavailable, "Desktop runs are not available",
		"hosted computer-use runs are not switched on for this installation yet").WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrSandboxDesktopRunActive refuses a second run, or a driving action, on
// a session that has an active run (§1, §6).
func ErrSandboxDesktopRunActive(runID string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxDesktopRunActive, "A run is driving this session",
		"run "+runID+" is active on this session; wait for it or cancel it with POST /v1/sandboxes/{id}/runs/"+runID+"/cancel").
		WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrSandboxDesktopRunNotFound is a run that is not the session's.
func ErrSandboxDesktopRunNotFound() *Problem {
	return NewProblem(http.StatusNotFound, CodeSandboxDesktopRunNotFound, "Run not found",
		"no run with this ID on this session").WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrSandboxDesktopRunFileNotFound is a file the run did not keep, or no
// longer has (amendment 8).
func ErrSandboxDesktopRunFileNotFound(expired bool) *Problem {
	detail := "the run kept no file of that name"
	if expired {
		detail = "the run's files are deleted " + strconv.Itoa(SandboxDesktopRunFilesRetentionDays) + " days after it ends"
	}
	return NewProblem(http.StatusNotFound, CodeSandboxDesktopRunFileNotFound, "File not found", detail).WithDocs(SandboxDesktopRunsDocsURL)
}

// ErrSandboxDesktopRunIntegration refuses an integration a run cannot use:
// not the account's, or not an Anthropic (§3) or OpenAI (amendment 3) one.
func ErrSandboxDesktopRunIntegration(id, why string) *Problem {
	return NewProblem(http.StatusUnprocessableEntity, CodeSandboxDesktopRunIntegration, "AI integration cannot drive a run",
		"integration_id "+id+" "+why+"; runs use Anthropic's or OpenAI's models, so name an Anthropic or OpenAI integration "+
			"(gregale ai integration list)").WithDocs(SandboxDesktopRunsDocsURL)
}
