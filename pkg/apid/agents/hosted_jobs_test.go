// adr: 20261217120200
package agents_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentHostedJobApproval(t *testing.T) {
	c, o, call := newInventoryCall(t)
	approvals := o.Store.(*evidenceStore)
	configureStorageApproval(t, c, approvals)
	j := state.Job{ID: uuid.NewString(), AccountID: callbackAccount, Name: "report", Kind: "batch", Status: "active",
		RAMMB: 128, TaskTimeoutS: 30, ImageMaterializationStatus: "ready", ImageResolvedDigest: "sha256:" + strings.Repeat("a", 64),
		ImageStorageKey: "private-image", EnvOverrides: json.RawMessage(`{"KEY":"private-env"}`)}
	granted, write, starts := true, true, 0
	var run state.JobRun
	c.Jobs = &agents.HostedJobAccess{
		List: func(_ context.Context, _ state.App, _, _ int) ([]state.Job, error) { return []state.Job{j}, nil },
		Get: func(_ context.Context, _ state.App, id string) (state.Job, bool, error) {
			if !granted || id != j.ID {
				return state.Job{}, false, state.ErrNotFound
			}
			return j, write, nil
		},
		Run: func(_ context.Context, _ state.App, job, id string) (state.JobRun, error) {
			if job != run.JobID || id != run.ID {
				return state.JobRun{}, state.ErrNotFound
			}
			return run, nil
		},
		Task: func(_ context.Context, _ state.App, job, id string, index int) (state.JobTask, error) {
			if job != run.JobID || id != run.ID || index != 0 {
				return state.JobTask{}, state.ErrNotFound
			}
			return state.JobTask{Status: "succeeded", OutputManifest: json.RawMessage(
				`{"version":1,"artifacts":[{"name":"output.csv","uri":"s3://private-location/out.csv","size_bytes":3,"sha256":"sha256:` +
					strings.Repeat("b", 64) + `"}]}`)}, nil
		},
		Start: func(ctx context.Context, _ state.App, job, revision, id string, intent agents.HostedJobIntent, approval state.AgentApproval) (state.JobRun, error) {
			current, _ := state.HostedJobRevision(j)
			if job != j.ID || current != revision || intent.Tasks != 1 || len(intent.Inputs) != 1 || intent.Inputs[0].Ref != "june" {
				t.Fatal(job, revision, intent)
			}
			if _, used, err := approvals.ConsumeAgentApproval(ctx, state.AgentApprovalBinding{
				KeyID: approval.KeyID, Method: approval.Method, Path: approval.Path, BodySHA256: approval.BodySHA256,
			}); err != nil || !used {
				t.Fatal("approval was unavailable when dispatch started", used, err)
			}
			starts++
			run = state.JobRun{ID: id, AccountID: j.AccountID, JobID: j.ID, AggregateStatus: "queued", Tasks: 1}
			return run, nil
		},
	}
	reject := func(op string, a map[string]any) {
		t.Helper()
		if body := call(op, a); !strings.Contains(body, "unavailable") {
			t.Fatal(op, body)
		}
	}
	invoke := func(op string, a map[string]any, status string) map[string]any {
		t.Helper()
		var v map[string]any
		body := call(op, a)
		if json.Unmarshal([]byte(body), &v) != nil || v["status"] != status {
			t.Fatal(op, body)
		}
		return v
	}
	const plan, request = "plan_job_run", "request_job_run"
	args := map[string]any{"job_id": j.ID, "inputs": []map[string]string{{"input_id": "report", "input_ref": "june"}}}
	reject("list_jobs", nil)
	o.JobsEnabled = true
	if body := call("list_jobs", map[string]any{}); !strings.Contains(body, j.ID) {
		t.Fatal(body)
	}
	reject(plan, args)
	o.JobRunsEnabled = true
	write = false
	reject(plan, args)
	write = true
	noInputs := invoke(plan, map[string]any{"job_id": j.ID}, "planned")
	budget, ok := noInputs["input_json_max_chars"].(float64)
	if !ok || budget < 1 {
		t.Fatal(noInputs)
	}
	long := maps.Clone(args)
	long["inputs"] = []map[string]string{{"input_id": "report", "input_ref": strings.Repeat("x", 200)}}
	overLimit := invoke(plan, long, "blocked")
	if overLimit["code"] != "job_review_input_limit" || overLimit["input_json_max_chars"] != budget || overLimit["review_id"] != nil {
		t.Fatal(overLimit)
	}
	planRun := func() string {
		t.Helper()
		p := invoke(plan, args, "planned")
		if p["requires_approval"] != true || p["environment"] != "default" || !strings.Contains(p["summary"].(string), "june") {
			t.Fatal(p)
		}
		return p["review_id"].(string)
	}
	propose := func(review string, approve bool) map[string]any {
		t.Helper()
		a := maps.Clone(args)
		a["review_id"] = review
		id := invoke(request, a, "requested")["approval_id"].(string)
		a["approval_id"] = id
		invoke(request, a, "pending")
		if err := approvals.DecideAgentApproval(t.Context(), id, approve, callbackAccount, ""); err != nil {
			t.Fatal(err)
		}
		return a
	}
	review := planRun()
	invoke(request, propose(review, false), "denied")
	old := propose(review, true)
	j.EnvOverrides = json.RawMessage(`{"KEY":"private-updated"}`)
	invoke(request, old, "blocked")
	fresh := propose(planRun(), true)
	changed := maps.Clone(fresh)
	changed["inputs"] = []map[string]string{{"input_id": "report", "input_ref": "july"}}
	reject(request, changed)
	granted = false
	reject(request, fresh)
	granted = true
	receipt := invoke(request, fresh, "queued")
	replay := invoke(request, fresh, "queued")
	if receipt["run_id"] != replay["run_id"] || starts != 1 {
		t.Fatal("dispatch was not exactly once", receipt, replay, starts)
	}
	lookup := map[string]any{"job_id": j.ID, "run_id": run.ID}
	invoke("get_job_run", lookup, "queued")
	lookup["task_index"] = 0
	if body := call("list_job_run_artifacts", lookup); !strings.Contains(body, "output.csv") || !strings.Contains(body, "/download") {
		t.Fatal(body)
	}
	lookup["job_id"] = uuid.NewString()
	reject("list_job_run_artifacts", lookup)
}

func TestAgentHostedJobPgPin(t *testing.T) {
	f := newEventFixture(t, "")
	s := state.NewPgStore(f.pool)
	ctx := t.Context()
	j, err := s.JobCreate(ctx, callbackAccount, "hosted-report", "batch", "oci://registry.example/report:latest",
		[]string{"report"}, 128, 30, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.sql(t, `UPDATE jobs SET image_materialization_status='ready',image_storage_key='jobs/report.ext4',
		image_resolved_digest=$2 WHERE id=$1`, j.ID, "sha256:"+strings.Repeat("a", 64))
	j, err = s.JobGetByID(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.AppByID(ctx, eventApp)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := state.HostedJobRevision(j)
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.OrgByPersonalAccount(ctx, callbackAccount)
	if errors.Is(err, state.ErrNotFound) {
		id := callbackAccount
		org, err = s.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(id), Personal: true, PersonalOwnerAccountID: &id})
	}
	if err != nil {
		t.Fatal(err)
	}
	_, keyHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.CreateAPIKey(ctx, callbackAccount, keyHash, "hosted-job-test", []string{api.ScopeAgent, api.ScopeDeployWrite})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("reviewed job inputs"))
	requestApproval := func() state.AgentApproval {
		t.Helper()
		a, err := s.RequestAgentApproval(ctx, state.AgentApproval{
			ID: uuid.NewString(), KeyID: key.ID, AccountID: callbackAccount, OrgID: org.ID,
			Category: api.AgentApprovalProduction, Method: "POST", Path: "/v1/jobs/" + j.ID + "/runs",
			BodySHA256: digest[:], ExpiresAt: f.now.Add(api.AgentApprovalTTL),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DecideAgentApproval(ctx, a.ID, true, callbackAccount, ""); err != nil {
			t.Fatal(err)
		}
		a.HostedOrigin = &state.HostedApprovalOrigin{Kind: state.HostedApprovalJobRun, Scope: state.HostedApprovalScope{
			AccountID: callbackAccount, OrgID: org.ID, KeyID: key.ID, AppID: eventApp, EndpointID: eventEndpoint,
			ThreadID: "hosted-job", IssuedAt: f.now.Truncate(time.Microsecond), ExpiresAt: f.now.Add(time.Hour),
		}}
		return a
	}
	approval := requestApproval()
	checkApproval := func(want string) {
		t.Helper()
		got, err := s.AgentApproval(ctx, approval.ID)
		if err != nil || got.Status != want {
			t.Fatalf("approval status = %q, want %q, error: %v", got.Status, want, err)
		}
	}
	pin := &state.HostedJobRunPin{AppID: eventApp, OrgID: app.OrgID, Revision: rev, Approval: &approval}
	create := func(id string) (state.JobRun, error) {
		r, _, err := s.JobRunCreate(ctx, j.ID, callbackAccount, "manual", nil, nil, nil, nil, 1,
			state.JobRunOptions{ID: id, HostedPin: pin})
		return r, err
	}
	// Change a snapshotted field without touching the timestamp.
	f.sql(t, `UPDATE jobs SET env_overrides='{"REPORT":"latest"}' WHERE id=$1`, j.ID)
	if _, err := create(uuid.NewString()); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	j, err = s.JobGetByID(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	pin.Revision, err = state.HostedJobRevision(j)
	if err != nil || pin.Revision == rev {
		t.Fatal("environment change did not invalidate review", err)
	}
	pin.AppID = uuid.NewString()
	if _, err := create(uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unbound app: %v", err)
	}
	pin.AppID = eventApp
	checkApproval(api.AgentApprovalApproved)
	id := uuid.NewString()
	r, err := create(id)
	if err != nil || r.ID != id || r.JobID != j.ID || !strings.Contains(string(r.EffectiveEnvSnapshot), "latest") {
		t.Fatal(r, err)
	}
	checkApproval(api.AgentApprovalConsumed)
	if _, err := create(uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("consumed approval produced another execution", err)
	}
	checkApproval(api.AgentApprovalConsumed)

	approval = requestApproval()
	if _, err := f.store.RevokeCallbacks(ctx, callbackAccount, eventEndpoint, approval.HostedOrigin.Scope.ThreadID); err != nil {
		t.Fatal(err)
	}
	if _, err := create(uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("revoked callback created a run: %v", err)
	}
	checkApproval(api.AgentApprovalApproved)

	approval = requestApproval()
	approval.HostedOrigin.Scope.ThreadID = "hosted-job-revoked-key"
	if _, err := s.MarkAPIKeyRevoked(ctx, callbackAccount, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := create(uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("revoked key created a run: %v", err)
	}
	checkApproval(api.AgentApprovalApproved)
	if rows, err := s.JobRunListByJob(ctx, j.ID, 10, 0); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
}
