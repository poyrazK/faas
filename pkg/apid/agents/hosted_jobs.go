// adr: 20261217120200
package agents

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/jobresult"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	jobList      = "gregale_list_jobs"
	jobRunList   = "gregale_list_job_runs"
	jobRunGet    = "gregale_get_job_run"
	jobArtifacts = "gregale_list_job_run_artifacts"
	jobPlan      = "gregale_plan_job_run"
	jobRequest   = "gregale_request_job_run"

	jobListRoute      = "GET /v1/jobs"
	jobRunListRoute   = "GET /v1/jobs/{name}/runs"
	jobRunGetRoute    = "GET /v1/jobs/{name}/runs/{id}"
	jobTaskListRoute  = "GET /v1/jobs/{name}/runs/{id}/tasks"
	jobRunCreateRoute = "POST /v1/jobs/{name}/runs"
	hostedJobPage     = 4
)

type HostedJobIntent struct {
	Tasks  int              `json:"tasks"`
	Inputs []state.JobInput `json:"inputs,omitempty"`
}

// HostedJobAccess is constructed from a live personal key and operator grants.
type HostedJobAccess struct {
	List  func(context.Context, state.App, int, int) ([]state.Job, error)
	Get   func(context.Context, state.App, string) (state.Job, bool, error)
	Runs  func(context.Context, state.App, string, int, int) ([]state.JobRun, error)
	Run   func(context.Context, state.App, string, string) (state.JobRun, error)
	Task  func(context.Context, state.App, string, string, int) (state.JobTask, error)
	Start func(context.Context, state.App, string, string, string, HostedJobIntent, state.AgentApproval) (state.JobRun, error)
}

func (o *Observations) hostedJobTools() []rapTool {
	if !o.JobsEnabled {
		return nil
	}
	id := func() map[string]any { return map[string]any{"type": "string", "format": "uuid"} }
	offset := map[string]any{"type": "integer", "minimum": 0, "maximum": api.AppResourceInventoryMaxOffset}
	out := []rapTool{
		objectTool(jobList, "List existing jobs explicitly granted to this inbox app. Page with next_offset.", map[string]any{"offset": offset}),
		objectTool(jobRunList, "List run receipts for a granted job. Page with next_offset.", map[string]any{"job_id": id(), "offset": offset}, "job_id"),
		objectTool(jobRunGet, "Read status and task counters for one exact run of a granted job.", map[string]any{"job_id": id(), "run_id": id()}, "job_id", "run_id"),
		objectTool(jobArtifacts, "List declared output files for one succeeded job task. Native downloads require storage access.",
			map[string]any{"job_id": id(), "run_id": id(), "task_index": map[string]any{"type": "integer", "minimum": 0}, "offset": offset},
			"job_id", "run_id", "task_index"),
	}
	if o.JobRunsEnabled {
		fields := func() map[string]any {
			item := objectTool("", "", jobInputFields(), "input_id", "input_ref")
			return map[string]any{
				"job_id": id(), "tasks": map[string]any{"type": "integer", "minimum": 1},
				"inputs": map[string]any{"type": "array", "minItems": 1, "items": item.InputSchema,
					"description": "The encoded JSON array must fit the job and task count's input_json_max_chars from gregale_plan_job_run."},
			}
		}
		out = append(out, objectTool(jobPlan, "Plan a run of a granted job using its current configuration and optional non-secret input references. The account owner must approve before dispatch.", fields(), "job_id"))
		request := fields()
		request["review_id"] = map[string]any{"type": "string", "pattern": pgDigest.String()}
		request["approval_id"] = id()
		out = append(out, objectTool(jobRequest, "Request owner approval for the reviewed job run. After approval, resume with the same arguments and approval_id. A consumed approval retrieves its existing run receipt.", request, "job_id", "review_id"))
	}
	return out
}

func jobInputFields() map[string]any {
	return map[string]any{
		"input_id":  map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
		"input_ref": map[string]any{"type": "string", "minLength": 1, "maxLength": api.MaxAgentReasonChars},
	}
}

type hostedJobArgs struct {
	JobID      string            `json:"job_id"`
	RunID      string            `json:"run_id"`
	Offset     int               `json:"offset"`
	TaskIndex  int               `json:"task_index"`
	Tasks      int               `json:"tasks"`
	Inputs     []json.RawMessage `json:"inputs"`
	ReviewID   string            `json:"review_id"`
	ApprovalID string            `json:"approval_id"`
}

func (o *Observations) parseHostedJob(inv rapInvocation) (hostedJobArgs, bool) {
	var a hostedJobArgs
	for _, t := range o.hostedJobTools() {
		if t.Name != inv.Operation {
			continue
		}
		fields, ok := changeFields(inv.Arguments, t.InputSchema)
		if !ok || json.Unmarshal(inv.Arguments, &a) != nil ||
			fields["job_id"] && !eventUUID(a.JobID) || fields["run_id"] && !eventUUID(a.RunID) ||
			fields["approval_id"] && !eventUUID(a.ApprovalID) || fields["review_id"] && !pgDigest.MatchString(a.ReviewID) ||
			a.Offset < 0 || a.Offset > api.AppResourceInventoryMaxOffset || a.TaskIndex < 0 ||
			fields["tasks"] && a.Tasks < 1 || fields["inputs"] && len(a.Inputs) == 0 {
			return a, false
		}
		return a, true
	}
	return a, false
}

func (h *Handler) hostedJobTool(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller) *api.Problem {
	if c == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Agent key required", "Hosted jobs require a live agent key.")
	}
	unavailable := func() *api.Problem {
		return h.answerTool(ctx, g, inv, "Job unavailable for this inbox app, credential or request.")
	}
	o := h.Observations
	if o == nil || c.Jobs == nil || c.Observe == nil || c.Account.ID != g.AccountID || c.AppID != "" || g.IssuerOrgID != "" {
		return unavailable()
	}
	args, ok := o.parseHostedJob(inv)
	if !ok || !validMCPCallIDs(inv) {
		return unavailable()
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ep, p := c.endpoint(work, h.Inbox, g.EndpointID)
	if p != nil || !ep.Enabled {
		return errCallbackGone
	}
	app, err := o.resolve(work, c, ep, "")
	if err != nil || app.AccountID != g.AccountID || app.Status != state.AppActive || app.PreviewOfSlug != "" {
		return unavailable()
	}
	if !c.Observe(work, app, hostedJobRoute(inv.Operation)) {
		return unavailable()
	}
	var out any
	if inv.Operation == jobPlan || inv.Operation == jobRequest {
		out, err = h.hostedJobWrite(work, g, inv, c, app, args)
	} else {
		out, err = c.Jobs.inspect(work, app, inv.Operation, args)
	}
	if err != nil {
		return unavailable()
	}
	return h.reportEvidence(ctx, g, inv, out, nil)
}

func hostedJobRoute(op string) string {
	switch op {
	case jobRunList:
		return jobRunListRoute
	case jobRunGet:
		return jobRunGetRoute
	case jobArtifacts:
		return jobTaskListRoute
	case jobPlan, jobRequest:
		return jobRunCreateRoute
	default:
		return jobListRoute
	}
}

func (a *HostedJobAccess) inspect(ctx context.Context, app state.App, op string, args hostedJobArgs) (any, error) {
	switch op {
	case jobList:
		jobs, err := a.List(ctx, app, hostedJobPage+1, args.Offset)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, min(len(jobs), hostedJobPage))
		for _, j := range jobs[:min(len(jobs), hostedJobPage)] {
			items = append(items, map[string]any{"job_id": j.ID, "name": j.Name, "kind": j.Kind, "status": j.Status,
				"image_status": j.ImageMaterializationStatus, "ram_mb": j.RAMMB, "task_timeout_s": j.TaskTimeoutS})
		}
		return pagedObservationItems(items, args.Offset, len(jobs) > hostedJobPage), nil
	case jobRunList:
		runs, err := a.Runs(ctx, app, args.JobID, hostedJobPage+1, args.Offset)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, min(len(runs), hostedJobPage))
		for _, r := range runs[:min(len(runs), hostedJobPage)] {
			items = append(items, hostedJobRunReceipt(r))
		}
		return pagedObservationItems(items, args.Offset, len(runs) > hostedJobPage), nil
	case jobRunGet:
		r, err := a.Run(ctx, app, args.JobID, args.RunID)
		if err != nil {
			return nil, err
		}
		return hostedJobRunReceipt(r), nil
	case jobArtifacts:
		j, _, err := a.Get(ctx, app, args.JobID)
		if err != nil {
			return nil, err
		}
		t, err := a.Task(ctx, app, args.JobID, args.RunID, args.TaskIndex)
		if err != nil {
			return nil, err
		}
		return hostedJobArtifactPage(j.Name, t, args)
	}
	return nil, state.ErrNotFound
}

func hostedJobRunReceipt(r state.JobRun) map[string]any {
	return map[string]any{"job_id": r.JobID, "run_id": r.ID, "status": r.AggregateStatus, "tasks": r.Tasks,
		"succeeded": r.TasksSucceeded, "failed": r.TasksFailed, "running": r.TasksRunning,
		"cancelled": r.TasksCancelled, "dead_letter": r.DeadLetterCount, "created_at": r.CreatedAt.UTC().Format(time.RFC3339)}
}

func hostedJobArtifactPage(job string, t state.JobTask, args hostedJobArgs) (any, error) {
	items := []map[string]any{}
	if t.Status != "succeeded" || len(t.OutputManifest) == 0 {
		return map[string]any{"status": t.Status, "items": items}, nil
	}
	manifest, err := jobresult.Validate(t.OutputManifest)
	if err != nil {
		return nil, state.ErrNotFound
	}
	start := min(args.Offset, len(manifest.Artifacts))
	end := min(start+hostedJobPage, len(manifest.Artifacts))
	for _, f := range manifest.Artifacts[start:end] {
		path := strings.Join([]string{"/v1/jobs", url.PathEscape(job), "runs", args.RunID, "tasks",
			strconv.Itoa(args.TaskIndex), "artifacts", url.PathEscape(f.Name), "download"}, "/")
		items = append(items, map[string]any{"name": f.Name, "size_bytes": f.SizeBytes, "sha256": f.SHA256, "download_path": path})
	}
	return pagedObservationItems(items, args.Offset, end < len(manifest.Artifacts)), nil
}
