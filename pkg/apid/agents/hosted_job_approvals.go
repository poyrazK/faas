// adr: 20261217120200
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (a hostedJobArgs) intent(plan api.Plan) (HostedJobIntent, bool) {
	maxTasks := api.JobMaxTasksPerRun[plan.PlanIndex()]
	if !plan.JobsAllowed() || len(a.Inputs) > maxTasks {
		return HostedJobIntent{}, false
	}
	tasks := a.Tasks
	if tasks == 0 {
		tasks = max(1, len(a.Inputs))
	}
	if tasks > maxTasks || len(a.Inputs) > 0 && tasks != len(a.Inputs) {
		return HostedJobIntent{}, false
	}
	out := HostedJobIntent{Tasks: tasks}
	schema := objectTool("", "", jobInputFields(), "input_id", "input_ref").InputSchema
	seen := make(map[string]bool, len(a.Inputs))
	for _, raw := range a.Inputs {
		var i state.JobInput
		_, ok := changeFields(raw, schema)
		if !ok || json.Unmarshal(raw, &i) != nil || i.ID == "" || len(i.ID) > 128 || seen[i.ID] ||
			strings.TrimSpace(i.ID) != i.ID || strings.ContainsRune(i.ID, 0) ||
			i.Ref == "" || len(i.Ref) > 2048 || !utf8.ValidString(i.Ref) || strings.ContainsRune(i.Ref, 0) {
			return HostedJobIntent{}, false
		}
		seen[i.ID] = true
		out.Inputs = append(out.Inputs, i)
	}
	return out, true
}

type hostedJobReview struct {
	Revision          string
	ID                string
	Summary           string
	InputJSONMaxChars int
}

func (a *HostedJobAccess) plan(ctx context.Context, app state.App, id string, in HostedJobIntent) (hostedJobReview, error) {
	j, grant, err := a.Get(ctx, app, id)
	if err != nil || !grant {
		return hostedJobReview{}, state.ErrNotFound
	}
	rev, err := state.HostedJobRevision(j)
	if err != nil {
		return hostedJobReview{}, err
	}
	summary := fmt.Sprintf("Run job %s for app %s in %s with %d task(s). Job revision %s.", j.Name, app.Slug, api.DefaultEnvScope, in.Tasks, rev)
	const inputLabel = " Input references "
	remaining := api.MaxAgentReasonChars - utf8.RuneCountInString(summary)
	if remaining < 0 {
		return hostedJobReview{}, state.ErrInvalidArgument
	}
	inputBudget := max(0, remaining-len(inputLabel))
	if len(in.Inputs) > 0 {
		inputs, _ := json.Marshal(in.Inputs)
		if utf8.RuneCount(inputs) > inputBudget {
			return hostedJobReview{InputJSONMaxChars: inputBudget}, nil
		}
		summary += inputLabel + string(inputs)
	}
	raw, _ := json.Marshal([]any{"hosted-job-review-v1", app.AccountID, app.OrgID, app.ID, app.Slug, api.DefaultEnvScope, j.ID, rev, in})
	digest := sha256.Sum256(raw)
	return hostedJobReview{Revision: rev, ID: hex.EncodeToString(digest[:]), Summary: summary, InputJSONMaxChars: inputBudget}, nil
}

func (h *Handler) hostedJobWrite(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller, app state.App, a hostedJobArgs) (any, error) {
	org, err := c.personalProduction(ctx, app, g)
	if err != nil || c.Jobs.Start == nil {
		return nil, state.ErrNotFound
	}
	in, ok := a.intent(c.Account.Plan)
	if !ok {
		return nil, state.ErrInvalidArgument
	}
	if inv.Operation == jobPlan {
		p, err := c.Jobs.plan(ctx, app, a.JobID, in)
		if err != nil {
			return nil, err
		}
		if p.ID == "" {
			return map[string]any{"status": "blocked", "code": "job_review_input_limit", "input_json_max_chars": p.InputJSONMaxChars}, nil
		}
		return map[string]any{"status": "planned", "requires_approval": true, "job_id": a.JobID, "review_id": p.ID,
			"job_revision": p.Revision, "app": app.Slug, "environment": api.DefaultEnvScope, "tasks": in.Tasks,
			"summary": p.Summary, "input_json_max_chars": p.InputJSONMaxChars}, nil
	}
	if _, allowed, err := c.Jobs.Get(ctx, app, a.JobID); err != nil || !allowed {
		return nil, state.ErrNotFound
	}
	return h.requestHostedJobRun(ctx, g, inv, c, app, a, in, org)
}

func (h *Handler) requestHostedJobRun(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller,
	app state.App, a hostedJobArgs, in HostedJobIntent, org string) (any, error) {
	want := c.Production.approval(g, org, inv.ID, "hosted-job-approval-v1")
	if a.ApprovalID != "" {
		if a.ApprovalID == want.ID {
			return nil, state.ErrInvalidArgument
		}
		want.ID = a.ApprovalID
	}
	want.Method, want.Path = http.MethodPost, "/v1/jobs/"+a.JobID+"/runs"
	raw, _ := json.Marshal([]any{"hosted-job-run-v1", want.ID, want.KeyID, want.AccountID, org,
		app.ID, app.Slug, api.DefaultEnvScope, g.EndpointID, g.ThreadID, g.IssuedAt.UTC(), g.ExpiresAt.UTC(), a.JobID, a.ReviewID, in})
	digest := sha256.Sum256(raw)
	want.BodySHA256 = digest[:]
	var reviewed hostedJobReview
	check := func() *api.Problem {
		p, err := c.Jobs.plan(ctx, app, a.JobID, in)
		if err != nil || p.ID != a.ReviewID {
			return api.NewProblem(409, "review_changed", "Review required", "Check the job configuration, input references and grant before replanning.")
		}
		reviewed = p
		return nil
	}
	if a.ApprovalID == "" {
		h.recordHostedApproval(g, app, state.HostedApprovalJobRun, &want)
		return c.Production.propose(ctx, want, func(w *state.AgentApproval) *api.Problem {
			if p := check(); p != nil {
				return p
			}
			w.Reason = reviewed.Summary
			return nil
		})
	}
	runID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-hosted-job-run-v1:"+want.ID)).String()
	return h.resumeProduction(ctx, g, c, app, want, productionWrite{
		route: jobRunCreateRoute, check: check,
		progress: func() (any, error) {
			return c.Jobs.jobRunProgress(ctx, app, a.JobID, runID, want.ID), nil
		},
		executeWithApproval: func(approved state.AgentApproval) (any, error) {
			approved.HostedOrigin = &state.HostedApprovalOrigin{Kind: state.HostedApprovalJobRun,
				Scope: hostedApprovalScope(g, app.ID, approved.OrgID, approved.KeyID)}
			r, err := c.Jobs.Start(ctx, app, a.JobID, reviewed.Revision, runID, in, approved)
			if err == nil && r.JobID == a.JobID && r.ID == runID && r.AccountID == g.AccountID {
				out := hostedJobRunReceipt(r)
				out["approval_id"] = want.ID
				return out, nil
			}
			return c.Jobs.jobRunProgress(ctx, app, a.JobID, runID, want.ID), nil
		},
	})
}

func (a *HostedJobAccess) jobRunProgress(ctx context.Context, app state.App, jobID, runID, approval string) map[string]any {
	if r, err := a.Run(ctx, app, jobID, runID); err == nil && r.JobID == jobID && r.ID == runID && r.AccountID == app.AccountID {
		out := hostedJobRunReceipt(r)
		out["approval_id"] = approval
		return out
	}
	return map[string]any{"status": "unknown", "approval_id": approval, "run_id": runID}
}
