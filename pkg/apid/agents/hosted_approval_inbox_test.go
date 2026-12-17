// adr: 20261217133700
package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentHostedApprovalInbox(t *testing.T) {
	ctx := t.Context()
	s := state.NewPgStore(eventDB(t))
	account, err := s.CreateAccount(ctx, "inbox-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	owner := account.ID
	org, err := s.OrgByPersonalAccount(ctx, owner)
	if errors.Is(err, state.ErrNotFound) {
		org, err = s.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(owner), Personal: true, PersonalOwnerAccountID: &owner})
	}
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: owner, OrgID: org.ID, Slug: "approval-" + uuid.NewString(),
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.CreateAPIKey(ctx, owner, hash, "approval-agent", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := newToolFixture(t)
	f.now = time.Now().UTC()
	f.enabled[owner] = true
	f.inbox.endpoints[eventEndpoint] = state.ManagedRealtimeEndpoint{ID: eventEndpoint, AppID: app.ID, AccountID: owner, Enabled: true}
	f.h.Access = s
	f.h.ApprovalInbox = s
	f.h.HostedApprovalActive = func(_ context.Context, scope state.HostedApprovalScope) (bool, error) {
		if scope.KeyID != key.ID || scope.EndpointID != eventEndpoint || scope.AppID != app.ID || scope.AccountID != owner {
			t.Fatal(scope)
		}
		return true, nil
	}
	f.h.Observations = &agents.Observations{Store: s, JobsEnabled: true, JobRunsEnabled: true}
	job := state.Job{ID: uuid.NewString(), AccountID: owner, Name: "report", Kind: "batch", Status: "active",
		ImageMaterializationStatus: "ready", ImageStorageKey: "image", ImageResolvedDigest: "sha256:" + strings.Repeat("c", 64)}
	c := keyCaller(owner)
	c.Observe = func(context.Context, state.App, string) bool { return true }
	c.Production = &agents.ProductionAccess{Store: s, KeyID: key.ID, KeyOrgID: org.ID, ReviewURL: func(id string) string { return "/review/" + id }}
	c.Jobs = &agents.HostedJobAccess{
		Get: func(context.Context, state.App, string) (state.Job, bool, error) { return job, true, nil },
		Start: func(context.Context, state.App, string, string, string, agents.HostedJobIntent) (state.JobRun, error) {
			t.Fatal("approval inbox executed a job")
			return state.JobRun{}, nil
		},
	}
	issue := func(thread string, events bool) string {
		t.Helper()
		req := api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread}
		if events {
			req.Kinds = []string{api.AgentCallbackKindToolResult, api.AgentCallbackKindEvent}
		}
		token, code := f.issueAs(t, c, req)
		if code != 201 {
			t.Fatal(thread, code)
		}
		return token
	}
	invoke := func(token, thread, op, id string, args map[string]any) state.ManagedRealtimeChannelMessage {
		t.Helper()
		inv := invocation(token, thread, id, args)
		inv["operation"] = "gregale_" + op
		if code := f.invokeAs(t, inv, &c); code != 200 {
			t.Fatal(op, code)
		}
		return f.inbox.messages[len(f.inbox.messages)-1]
	}
	const thread = "review"
	token := issue(thread, true)
	call := func(op string, args map[string]any) map[string]any {
		t.Helper()
		var out map[string]any
		body := resultText(t, invoke(token, thread, op, uuid.NewString(), args))
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(op, body)
		}
		return out
	}
	plan := call("plan_job_run", map[string]any{"job_id": job.ID})
	req := map[string]any{"job_id": job.ID, "review_id": plan["review_id"]}
	id := call("request_job_run", req)["approval_id"].(string)
	args := map[string]any{"approval_id": id}
	if out := call("get_approval", args); out["status"] != "pending" || out["kind"] != state.HostedApprovalJobRun || out["path"] != nil {
		t.Fatal(out)
	}
	if out := call("list_approvals", map[string]any{}); len(out["items"].([]any)) != 1 {
		t.Fatal(out)
	}

	other := issue("other", true)
	if body := resultText(t, invoke(other, "other", "get_approval", uuid.NewString(), args)); !strings.Contains(body, "unavailable") {
		t.Fatal(body)
	}
	f.now = f.now.Add(time.Second)
	reissued := issue(thread, true)
	if body := resultText(t, invoke(reissued, thread, "get_approval", uuid.NewString(), args)); !strings.Contains(body, "unavailable") {
		t.Fatal(body)
	}
	c.Production.KeyID = uuid.NewString()
	if body := resultText(t, invoke(token, thread, "get_approval", uuid.NewString(), args)); !strings.Contains(body, "unavailable") {
		t.Fatal(body)
	}
	c.Production.KeyID = key.ID

	reusedCall := uuid.NewString()
	invoke(token, thread, "get_approval", reusedCall, args)
	collision := invocation(token, thread, reusedCall, args)
	collision["operation"] = "gregale_watch_approval"
	if code := f.invokeAs(t, collision, &c); code != 409 {
		t.Fatal("watch accepted an existing non-watch call ID", code)
	}
	watchID := uuid.NewString()
	first := invoke(token, thread, "watch_approval", watchID, args)
	if !bytes.Contains(first.Data, []byte(`"subscription":true`)) {
		t.Fatal(string(first.Data))
	}
	if out := call("watch_approval", args); out["status"] != "already_watching" || out["watch_call_id"] != watchID {
		t.Fatal(out)
	}
	n := len(f.inbox.messages)
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(f.inbox.messages) != n {
		t.Fatal("pending watch delivered", err)
	}
	if err := s.DecideAgentApproval(ctx, id, true, owner, ""); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimHostedApprovalWatches(ctx, f.now, 8)
	if err != nil || len(claimed) != 1 || claimed[0].Receipt.Status != api.AgentApprovalApproved {
		t.Fatal(claimed, err)
	}
	if again, err := s.ClaimHostedApprovalWatches(ctx, f.now, 8); err != nil || len(again) != 0 {
		t.Fatal("claimed on a second replica", again, err)
	}
	actual, err := s.AgentApproval(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, used, err := s.ConsumeAgentApproval(ctx, state.AgentApprovalBinding{KeyID: key.ID,
		Method: actual.Method, Path: actual.Path, BodySHA256: actual.BodySHA256}); err != nil || !used {
		t.Fatal(used, err)
	}
	f.now = f.now.Add(time.Minute)
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(f.inbox.messages) != n+1 {
		t.Fatal("decision did not reach the inbox", err)
	}
	var event struct {
		Type string `json:"type"`
		Call string `json:"tool_call_id"`
		Text string `json:"text"`
	}
	var receipt map[string]any
	data := f.inbox.messages[n].Data
	if json.Unmarshal(data, &event) != nil || json.Unmarshal([]byte(event.Text), &receipt) != nil ||
		event.Type != "subscription_event" || event.Call != watchID || receipt["status"] != "approved" || receipt["approval_id"] != id {
		t.Fatal(string(data))
	}
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(f.inbox.messages) != n+1 {
		t.Fatal("duplicate decision", err)
	}
	if out := call("get_approval", args); out["status"] != "consumed" {
		t.Fatal(out)
	}
}
