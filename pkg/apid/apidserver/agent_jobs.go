// adr: 20261217120200
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

type hostedJobGrants map[string]map[string]bool

// Native jobs have account ownership. Only an explicit immutable app/job
// pair delegates a job to hosted tools. The value allows reviewed writes.
func parseHostedJobGrants(raw string) (hostedJobGrants, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	validID := func(s string) bool {
		id, err := uuid.Parse(s)
		return err == nil && id != uuid.Nil && id.String() == s
	}
	out := make(hostedJobGrants)
	for _, entry := range strings.Split(raw, ",") {
		parts := strings.Split(strings.TrimSpace(entry), "/")
		if len(parts) != 3 || !validID(parts[0]) || !validID(parts[1]) || (parts[2] != "read" && parts[2] != "run") {
			return nil, errors.New("expected APP_UUID/JOB_UUID/read or APP_UUID/JOB_UUID/run")
		}
		app, job := parts[0], parts[1]
		if out[app] == nil {
			out[app] = make(map[string]bool)
		}
		if _, exists := out[app][job]; exists {
			return nil, errors.New("duplicate hosted app and job grant")
		}
		out[app][job] = parts[2] == "run"
	}
	return out, nil
}

func (g hostedJobGrants) allowAnyRun() bool {
	for _, jobs := range g {
		for _, run := range jobs {
			if run {
				return true
			}
		}
	}
	return false
}

type agentJobsReader struct {
	server  *server
	account state.Account
	org     string
}

func (s *server) hostedJobsAccess(r *http.Request, c agents.CallbackCaller) *agents.HostedJobAccess {
	p, ok := httpkit.PrincipalFrom(r)
	if !ok || p.Key == nil || c.AppID != "" || p.Key.AppID != "" || p.Key.AccountID != c.Account.ID ||
		p.Key.PlatformTenantID != "" || p.Key.HostingSiteID != "" || p.Key.ProjectLimited || agentconnections.Kind(*p.Key) == "" ||
		!httpkit.APIKeyCarriesScope(*p.Key, api.ScopeAppsRead) {
		return nil
	}
	org, err := s.store.OrgByPersonalAccount(r.Context(), c.Account.ID)
	if err != nil || !org.Personal || org.ID == "" || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != c.Account.ID ||
		p.Key.OrgID != "" && p.Key.OrgID != org.ID {
		return nil
	}
	a := agentJobsReader{server: s, account: c.Account, org: org.ID}
	out := &agents.HostedJobAccess{List: a.list, Get: a.get, Runs: a.runs, Run: a.run, Task: a.task}
	if s.agentAPI.Observations.JobRunsEnabled && httpkit.APIKeyCarriesScope(*p.Key, api.ScopeDeployWrite) {
		out.Start = a.start
	}
	return out
}

func (a agentJobsReader) checkApp(ctx context.Context, app state.App) error {
	live, err := a.server.store.AppByID(ctx, app.ID)
	if err != nil || live.ID != app.ID || live.AccountID != a.account.ID || live.OrgID != app.OrgID ||
		live.OrgID != "" && live.OrgID != a.org || live.Slug != app.Slug || live.Status != state.AppActive ||
		live.PreviewOfSlug != "" || state.IsAPISandbox(live) || !a.account.Plan.JobsAllowed() {
		return state.ErrNotFound
	}
	return nil
}

func (a agentJobsReader) list(ctx context.Context, app state.App, limit, offset int) ([]state.Job, error) {
	if err := a.checkApp(ctx, app); err != nil {
		return nil, err
	}
	grants := a.server.agentJobGrants[app.ID]
	ids := make([]string, 0, len(grants))
	for id := range grants {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]state.Job, 0, limit)
	for _, id := range ids {
		j, err := a.visibleJob(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if offset > 0 {
			offset--
			continue
		}
		out = append(out, j)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (a agentJobsReader) visibleJob(ctx context.Context, id string) (state.Job, error) {
	j, err := a.server.store.JobGetByID(ctx, id)
	if err != nil {
		return state.Job{}, err
	}
	if j.ID != id || j.AccountID != a.account.ID || !state.HostedJobVisible(j) {
		return state.Job{}, state.ErrNotFound
	}
	return j, nil
}

func (a agentJobsReader) get(ctx context.Context, app state.App, id string) (state.Job, bool, error) {
	run, granted := a.server.agentJobGrants[app.ID][id]
	if !granted || a.checkApp(ctx, app) != nil {
		return state.Job{}, false, state.ErrNotFound
	}
	j, err := a.visibleJob(ctx, id)
	return j, run, err
}

func (a agentJobsReader) runs(ctx context.Context, app state.App, job string, limit, offset int) ([]state.JobRun, error) {
	if _, _, err := a.get(ctx, app, job); err != nil {
		return nil, err
	}
	rows, err := a.server.store.JobRunListByJob(ctx, job, limit, offset)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.JobID != job || r.AccountID != a.account.ID {
			return nil, state.ErrNotFound
		}
	}
	return rows, nil
}

func (a agentJobsReader) run(ctx context.Context, app state.App, job, id string) (state.JobRun, error) {
	if _, _, err := a.get(ctx, app, job); err != nil {
		return state.JobRun{}, err
	}
	r, err := a.server.store.JobRunGetByID(ctx, id)
	if err != nil || r.ID != id || r.JobID != job || r.AccountID != a.account.ID {
		return state.JobRun{}, state.ErrNotFound
	}
	return r, nil
}

func (a agentJobsReader) task(ctx context.Context, app state.App, job, run string, index int) (state.JobTask, error) {
	r, err := a.run(ctx, app, job, run)
	if err != nil || index < 0 || index >= r.Tasks {
		return state.JobTask{}, state.ErrNotFound
	}
	t, err := a.server.store.JobTaskGet(ctx, run, index)
	if err != nil || t.RunID != run || t.TaskIndex != index {
		return state.JobTask{}, state.ErrNotFound
	}
	return t, nil
}

func (a agentJobsReader) start(ctx context.Context, app state.App, job, revision, run string, intent agents.HostedJobIntent, approval state.AgentApproval) (state.JobRun, error) {
	_, granted, err := a.get(ctx, app, job)
	if err != nil || !granted || intent.Tasks < 1 || intent.Tasks > api.JobMaxTasksPerRun[a.account.Plan.PlanIndex()] {
		return state.JobRun{}, state.ErrNotFound
	}
	r, _, err := a.server.store.JobRunCreate(ctx, job, a.account.ID, "manual", nil, nil, nil, nil, intent.Tasks,
		state.JobRunOptions{ID: run, Inputs: intent.Inputs, HostedPin: &state.HostedJobRunPin{AppID: app.ID, OrgID: app.OrgID, Revision: revision, Approval: &approval}})
	if err != nil {
		return state.JobRun{}, err
	}
	a.server.audit.Emit(ctx, "job.run.created", &a.account.ID, map[string]any{
		"job_id": job, "run_id": r.ID, "tasks": r.Tasks, "app_id": app.ID, "source": "hosted_agent",
	})
	_ = a.server.notif.Notify(ctx, db.NotifyJobChanged,
		fmt.Sprintf(`{"kind":"run_created","job_id":"%s","run_id":"%s","account_id":"%s"}`, job, r.ID, a.account.ID))
	return r, nil
}
