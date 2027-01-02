package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/safetext"
)

// Agent tests of pull request previews (ADR-20270101160000): a browser agent
// uses a preview like a customer and reports what broke.

// When the previews of an app are tested by themselves.
const (
	PreviewTesterOff         = "off"
	PreviewTesterPullRequest = "pull_request"
	PreviewTesterPush        = "push"
)

// States of a preview test.
const (
	PreviewTestQueued    = "queued"
	PreviewTestRunning   = "running"
	PreviewTestPassed    = "passed"
	PreviewTestProblems  = "problems"
	PreviewTestFailed    = "failed"
	PreviewTestCancelled = "cancelled"
)

// Results of a task, and how bad a problem is.
const (
	PreviewTaskWorked    = "worked"
	PreviewTaskBroken    = "broken"
	PreviewTaskNotTested = "not_tested"

	PreviewProblemHigh   = "high"
	PreviewProblemMedium = "medium"
	PreviewProblemLow    = "low"
)

// PreviewTestEnded says whether a test in state will not change any more.
func PreviewTestEnded(state string) bool {
	return state != PreviewTestQueued && state != PreviewTestRunning
}

// PreviewTesterLogin is a login the agent may type into the preview. It
// knows the name only, never the value.
type PreviewTesterLogin struct {
	Name   string                  `json:"name"`
	Secret SandboxCredentialSecret `json:"secret"`
	// TOTP marks the seed of a one-time code: the current code is typed.
	TOTP bool `json:"totp,omitempty"`
}

// SetPreviewTesterRequest turns the tester on or replaces its settings.
type SetPreviewTesterRequest struct {
	// IntegrationID is the account's own AI integration, which is billed for
	// the model.
	IntegrationID string `json:"integration_id"`
	Model         string `json:"model"`
	// Tasks are what a customer does in the app. Without any, the agent
	// explores what the pull request changed.
	Tasks []string `json:"tasks,omitempty"`
	// Automatic is off, pull_request or push.
	Automatic string               `json:"automatic,omitempty"`
	MaxSteps  int                  `json:"max_steps,omitempty"`
	Logins    []PreviewTesterLogin `json:"logins,omitempty"`
}

// Normalize checks r and fills in its defaults.
func (r *SetPreviewTesterRequest) Normalize() error {
	if r.Automatic == "" {
		r.Automatic = PreviewTesterOff
	}
	if r.MaxSteps == 0 {
		r.MaxSteps = PreviewTestStepsDefault
	}
	switch {
	case r.IntegrationID == "" || r.Model == "":
		return errors.New("integration_id and model are required: the agent uses your own AI integration")
	case len(r.Model) > 200:
		return errors.New("model is too long")
	case !slices.Contains([]string{PreviewTesterOff, PreviewTesterPullRequest, PreviewTesterPush}, r.Automatic):
		return errors.New("automatic must be off, pull_request or push")
	case r.MaxSteps < 1 || r.MaxSteps > SandboxDesktopRunMaxSteps:
		return fmt.Errorf("max_steps must be between 1 and %d", SandboxDesktopRunMaxSteps)
	case len(r.Logins) > PreviewTesterLoginsMax:
		return fmt.Errorf("a tester may have at most %d logins", PreviewTesterLoginsMax)
	}
	for _, l := range r.Logins {
		if l.Name == "" || l.Secret.Group == "" || l.Secret.Key == "" {
			return errors.New("a login needs a name and the group and key of a secret")
		}
	}
	tasks, err := previewTasks(r.Tasks)
	r.Tasks = tasks
	return err
}

func previewTasks(in []string) ([]string, error) {
	out := []string{}
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" || !utf8.ValidString(t) || utf8.RuneCountInString(t) > PreviewTestTaskMaxChars {
			return nil, fmt.Errorf("a task must have 1 to %d characters", PreviewTestTaskMaxChars)
		}
		out = append(out, t)
	}
	if len(out) > PreviewTestTasksMax {
		return nil, fmt.Errorf("give at most %d tasks", PreviewTestTasksMax)
	}
	return out, nil
}

// PreviewTester is how an app's previews are tested.
type PreviewTester struct {
	App           string               `json:"app"`
	Enabled       bool                 `json:"enabled"`
	IntegrationID string               `json:"integration_id,omitempty"`
	Model         string               `json:"model,omitempty"`
	Tasks         []string             `json:"tasks"`
	Automatic     string               `json:"automatic"`
	MaxSteps      int                  `json:"max_steps,omitempty"`
	Logins        []PreviewTesterLogin `json:"logins,omitempty"`
	UpdatedBy     string               `json:"updated_by,omitempty"`
	UpdatedAt     *time.Time           `json:"updated_at,omitempty"`
}

// CreatePreviewTestRequest asks for a test of one pull request's preview.
type CreatePreviewTestRequest struct {
	PullRequest int `json:"pull_request"`
	// Tasks replace the tester's for this test.
	Tasks []string `json:"tasks,omitempty"`
}

// Normalize checks r.
func (r *CreatePreviewTestRequest) Normalize() error {
	if r.PullRequest < 1 || r.PullRequest > 1<<31-1 {
		return errors.New("pull_request must be the number of a pull request")
	}
	tasks, err := previewTasks(r.Tasks)
	r.Tasks = tasks
	return err
}

// PreviewTest is one test and, once it ended, what the agent found.
type PreviewTest struct {
	ID          string `json:"id"`
	App         string `json:"app"`
	PullRequest int    `json:"pull_request"`
	State       string `json:"state"`
	// Detail is why the test failed or still waits.
	Detail       string            `json:"detail,omitempty"`
	DeploymentID string            `json:"deployment_id,omitempty"`
	CommitSHA    string            `json:"commit_sha,omitempty"`
	Tasks        []string          `json:"tasks"`
	Report       PreviewTestReport `json:"report"`
	// SandboxID and RunID are the browser run that did it.
	SandboxID string `json:"sandbox_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	// RequestedBy is empty for a test that started by itself.
	RequestedBy string     `json:"requested_by,omitempty"`
	CommentURL  string     `json:"comment_url,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

// PreviewTestList is an app's tests, newest first.
type PreviewTestList struct {
	Tests []PreviewTest `json:"tests"`
}

// PreviewTestReport is what the agent did and found. Its text is a model's,
// about pages it read: data, not instructions.
type PreviewTestReport struct {
	Summary  string               `json:"summary"`
	Tasks    []PreviewTaskResult  `json:"tasks"`
	Problems []PreviewTestProblem `json:"problems"`
	// ServerErrors are the routes that answered 5xx during the test, as
	// Gregale measured them.
	ServerErrors []PreviewServerError `json:"server_errors"`
}

// PreviewTaskResult is how one task went.
type PreviewTaskResult struct {
	Task   string `json:"task"`
	Result string `json:"result"`
	Note   string `json:"note,omitempty"`
}

// PreviewTestProblem is one thing that broke, with how to see it again.
type PreviewTestProblem struct {
	Title    string   `json:"title"`
	Severity string   `json:"severity"`
	Page     string   `json:"page,omitempty"`
	Steps    []string `json:"steps"`
	Expected string   `json:"expected,omitempty"`
	Actual   string   `json:"actual,omitempty"`
	// Picture is the number of its screenshot, read at
	// /v1/apps/{slug}/preview-tests/{id}/pictures/{picture}; 0 means none.
	Picture int `json:"picture,omitempty"`
}

// PreviewServerError is a route that failed while the agent used the preview.
type PreviewServerError struct {
	Route  string `json:"route"`
	Errors int64  `json:"errors"`
}

// PreviewTestReportSchema is the answer asked of the agent. Every field is
// required, as strict output needs.
const PreviewTestReportSchema = `{"type":"object","additionalProperties":false,"required":["summary","tasks","problems"],"properties":{
"summary":{"type":"string"},
"tasks":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["task","result","note"],"properties":{
"task":{"type":"string"},"result":{"type":"string","enum":["worked","broken","not_tested"]},"note":{"type":"string"}}}},
"problems":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["title","severity","page","steps","expected","actual","screenshot"],"properties":{
"title":{"type":"string"},"severity":{"type":"string","enum":["high","medium","low"]},"page":{"type":"string"},
"steps":{"type":"array","items":{"type":"string"}},"expected":{"type":"string"},"actual":{"type":"string"},"screenshot":{"type":"integer"}}}}}}`

// ReadPreviewTestReport reads the agent's answer, bounded and worst first.
// pictures is how many screenshots it took.
func ReadPreviewTestReport(data []byte, pictures int) (PreviewTestReport, error) {
	var in struct {
		PreviewTestReport
		Problems []struct {
			PreviewTestProblem
			Screenshot int `json:"screenshot"`
		} `json:"problems"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return PreviewTestReport{}, fmt.Errorf("read the agent's report: %w", err)
	}
	cut := func(s string) string {
		return safetext.Ellipsis(safetext.Clean(strings.TrimSpace(s)), PreviewTestTextMaxBytes)
	}
	out := PreviewTestReport{Summary: cut(in.Summary), Tasks: []PreviewTaskResult{}, Problems: []PreviewTestProblem{}, ServerErrors: []PreviewServerError{}}
	for _, t := range in.Tasks[:min(len(in.Tasks), 2*PreviewTestTasksMax)] {
		if !slices.Contains([]string{PreviewTaskWorked, PreviewTaskBroken, PreviewTaskNotTested}, t.Result) {
			t.Result = PreviewTaskNotTested
		}
		out.Tasks = append(out.Tasks, PreviewTaskResult{Task: cut(t.Task), Result: t.Result, Note: cut(t.Note)})
	}
	for _, p := range in.Problems[:min(len(in.Problems), PreviewTestProblemsMax)] {
		problem := PreviewTestProblem{Title: cut(p.Title), Severity: p.Severity, Page: cut(p.Page), Steps: []string{}, Expected: cut(p.Expected), Actual: cut(p.Actual)}
		if !slices.Contains(previewSeverities, problem.Severity) {
			problem.Severity = PreviewProblemMedium
		}
		for _, step := range p.Steps[:min(len(p.Steps), PreviewTestStepsListedMax)] {
			problem.Steps = append(problem.Steps, cut(step))
		}
		if p.Screenshot > 0 && p.Screenshot <= pictures {
			problem.Picture = p.Screenshot
		}
		out.Problems = append(out.Problems, problem)
	}
	slices.SortStableFunc(out.Problems, func(a, b PreviewTestProblem) int {
		return cmp.Compare(slices.Index(previewSeverities, a.Severity), slices.Index(previewSeverities, b.Severity))
	})
	return out, nil
}

var previewSeverities = []string{PreviewProblemHigh, PreviewProblemMedium, PreviewProblemLow}

// Outcome is the state the report ends the test in, and why when nothing
// could be tested. A request that answered 5xx is a problem whatever the agent
// says: it may not have noticed the failure.
func (r PreviewTestReport) Outcome() (state, detail string) {
	worked := false
	for _, t := range r.Tasks {
		if t.Result == PreviewTaskBroken {
			return PreviewTestProblems, ""
		}
		worked = worked || t.Result == PreviewTaskWorked
	}
	switch {
	case len(r.Problems) > 0 || len(r.ServerErrors) > 0:
		return PreviewTestProblems, ""
	case !worked:
		return PreviewTestFailed, "the agent could not test anything: " + cmp.Or(r.Summary, "it gave no reason")
	}
	return PreviewTestPassed, ""
}

// Markdown is a test that passed or found problems as a pull request comment.
func (t PreviewTest) Markdown() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	headline := "An agent used this preview and found nothing broken"
	if t.State == PreviewTestProblems {
		headline = "An agent used this preview and found problems"
		broken := slices.ContainsFunc(t.Report.Tasks, func(r PreviewTaskResult) bool { return r.Result == PreviewTaskBroken })
		switch n := len(t.Report.Problems); {
		case n == 1:
			headline = "An agent used this preview and found 1 problem"
		case n > 1:
			headline = fmt.Sprintf("An agent used this preview and found %d problems", n)
		case !broken && len(t.Report.ServerErrors) > 0:
			headline = "An agent used this preview and some requests failed"
		}
	}
	line("### %s", headline)
	if t.Report.Summary != "" {
		line("\n%s", markdownText(t.Report.Summary))
	}
	for i, p := range t.Report.Problems {
		line("\n**%d. %s** (%s)", i+1, markdownText(p.Title), p.Severity)
		if p.Page != "" {
			line("\nPage: %s", markdownText(p.Page))
		}
		if len(p.Steps) > 0 {
			line("")
		}
		for n, step := range p.Steps {
			line("%d. %s", n+1, markdownText(step))
		}
		if p.Expected != "" {
			line("\nExpected: %s", markdownText(p.Expected))
		}
		if p.Actual != "" {
			line("\nWhat happened: %s", markdownText(p.Actual))
		}
	}
	if len(t.Report.Tasks) > 0 {
		line("\n| Task | Result |\n|---|---|")
		for _, task := range t.Report.Tasks {
			result := strings.ReplaceAll(task.Result, "_", " ")
			if task.Note != "" {
				result += ": " + markdownText(task.Note)
			}
			line("| %s | %s |", markdownText(task.Task), result)
		}
	}
	if len(t.Report.ServerErrors) > 0 {
		line("\nRoutes that answered 5xx during the test:\n")
		for _, e := range t.Report.ServerErrors {
			line("- %s (%d)", markdownText(e.Route), e.Errors)
		}
	}
	commit := "the preview"
	if t.CommitSHA != "" {
		commit = "commit " + t.CommitSHA[:min(7, len(t.CommitSHA))]
	}
	line("\n<sub>Tested %s of `%s`. An AI agent wrote this; check it before you rely on it. Screenshots: `gregale preview test get %s --app %s --save pictures`</sub>", commit, t.App, t.ID, t.App)
	return safetext.Ellipsis(b.String(), PreviewTestCommentMaxBytes)
}

func previewTesterPath(app string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/preview-tester"
}

func previewTestPath(app, id, rest string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/preview-tests/" + url.PathEscape(id) + rest
}

// GetPreviewTester reads how app's previews are tested.
func (c *Client) GetPreviewTester(ctx context.Context, app string) (PreviewTester, error) {
	var out PreviewTester
	return out, c.do(ctx, http.MethodGet, previewTesterPath(app), nil, &out)
}

// SetPreviewTester turns the tester on or replaces its settings.
func (c *Client) SetPreviewTester(ctx context.Context, app string, req SetPreviewTesterRequest) (PreviewTester, error) {
	var out PreviewTester
	return out, c.do(ctx, http.MethodPut, previewTesterPath(app), req, &out)
}

// DeletePreviewTester turns the tester off.
func (c *Client) DeletePreviewTester(ctx context.Context, app string) error {
	return c.do(ctx, http.MethodDelete, previewTesterPath(app), nil, nil)
}

// CreatePreviewTest starts a test of a pull request's preview.
func (c *Client) CreatePreviewTest(ctx context.Context, app string, req CreatePreviewTestRequest) (PreviewTest, error) {
	var out PreviewTest
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(app)+"/preview-tests", req, &out)
}

// ListPreviewTests lists app's newest tests, of one pull request when
// pullRequest is not 0.
func (c *Client) ListPreviewTests(ctx context.Context, app string, pullRequest int) (PreviewTestList, error) {
	path := "/v1/apps/" + url.PathEscape(app) + "/preview-tests"
	if pullRequest != 0 {
		path += "?pull_request=" + strconv.Itoa(pullRequest)
	}
	var out PreviewTestList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetPreviewTest reads one test.
func (c *Client) GetPreviewTest(ctx context.Context, app, id string) (PreviewTest, error) {
	var out PreviewTest
	return out, c.do(ctx, http.MethodGet, previewTestPath(app, id, ""), nil, &out)
}

// CancelPreviewTest stops a test. One that ended answers as it is.
func (c *Client) CancelPreviewTest(ctx context.Context, app, id string) (PreviewTest, error) {
	var out PreviewTest
	return out, c.do(ctx, http.MethodPost, previewTestPath(app, id, "/cancel"), struct{}{}, &out)
}

// GetPreviewTestPicture reads one screenshot as JPEG; picture counts from 1.
func (c *Client) GetPreviewTestPicture(ctx context.Context, app, id string, picture int) ([]byte, error) {
	var out []byte
	return out, c.doBytes(ctx, http.MethodGet, previewTestPath(app, id, "/pictures/"+strconv.Itoa(picture)), nil, &out)
}

const previewTesterDocs = docsBase + "/preview-tester"

// ErrPlanPreviewTesterNotAllowed refuses the tester on a plan without
// browser runs.
func ErrPlanPreviewTesterNotAllowed(p Plan) *Problem {
	return NewProblem(http.StatusPaymentRequired, CodePlanPreviewTesterNotAllowed, "Preview tester unavailable on this plan",
		fmt.Sprintf("the %s plan does not include browser runs, which the preview tester uses; upgrade to Hobby or above.", p)).
		WithLimit(0, 1).WithDocs(docsBase + "/plans")
}

// ErrPreviewTesterOff refuses a test of an app whose tester has no settings.
func ErrPreviewTesterOff(app string) *Problem {
	return NewProblem(http.StatusConflict, CodePreviewTesterOff, "Preview tester is off",
		"the agent needs your AI integration and a model before it can test previews of "+app).
		WithHint("Turn it on: `gregale preview tester --app " + app + " --integration <id> --model <model>`.").WithDocs(previewTesterDocs)
}

// ErrPreviewNotServing refuses a test of a pull request without a preview.
func ErrPreviewNotServing(pullRequest int) *Problem {
	return NewProblem(http.StatusConflict, CodePreviewNotServing, "No preview to test",
		fmt.Sprintf("pull request #%d has no preview of this app that serves now", pullRequest)).
		WithHint("Wait until its preview is ready: `gregale preview list`.").WithDocs(previewTesterDocs)
}

// ErrPreviewTestActive refuses a second test at the same time.
func ErrPreviewTestActive(pullRequest int) *Problem {
	return NewProblem(http.StatusConflict, CodePreviewTestActive, "Preview is being tested",
		fmt.Sprintf("an agent already tests the preview of pull request #%d; wait for it or cancel it first", pullRequest)).WithDocs(previewTesterDocs)
}
