// adr: 20261217133700
package agents_test

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	f := newEventFixture(t, "")
	s := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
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
	endpoint, err := s.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{
		ID: uuid.NewString(), AccountID: owner, AppID: app.ID, Enabled: true,
		CallbackURL: "https://example.test/inbox", CallbackAuthTokenSealed: []byte("sealed"), AuthTokenSealed: []byte{},
		ConnectPath: "/connect", MessagePath: "/message", DisconnectPath: "/disconnect",
		MaxConnections: 5, MaxMessageBytes: 4096, MaxConnectionAgeSeconds: 3600,
	}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	f.now = time.Now().UTC().Truncate(time.Microsecond)
	f.enabled[owner] = true
	f.h.Inbox, f.h.WorkQueues, f.h.Access = s, s, s
	f.h.ApprovalInbox = s
	f.h.HostedApprovalActive = func(ctx context.Context, scope state.HostedApprovalScope) (bool, error) {
		if scope.KeyID != key.ID || scope.EndpointID != endpoint.ID || scope.AppID != app.ID || scope.AccountID != owner {
			t.Fatal(scope)
		}
		current, err := s.ManagedRealtimeEndpointByID(ctx, scope.EndpointID)
		return err == nil && current.Enabled, err
	}
	f.h.Observations = &agents.Observations{Store: s, JobsEnabled: true, JobRunsEnabled: true}
	job := state.Job{ID: uuid.NewString(), AccountID: owner, Name: "report", Kind: "batch", Status: "active",
		ImageMaterializationStatus: "ready", ImageStorageKey: "image", ImageResolvedDigest: "sha256:" + strings.Repeat("c", 64)}
	c := keyCaller(owner)
	c.Observe = func(context.Context, state.App, string) bool { return true }
	c.Production = &agents.ProductionAccess{Store: s, KeyID: key.ID, KeyOrgID: org.ID, ReviewURL: func(id string) string { return "/review/" + id }}
	c.Jobs = &agents.HostedJobAccess{
		Get: func(context.Context, state.App, string) (state.Job, bool, error) { return job, true, nil },
		Start: func(context.Context, state.App, string, string, string, agents.HostedJobIntent, state.AgentApproval) (state.JobRun, error) {
			t.Fatal("approval inbox executed a job")
			return state.JobRun{}, nil
		},
	}
	messages := func() []state.ManagedRealtimeChannelMessage {
		t.Helper()
		history, err := s.ReadManagedRealtimeChannelHistory(ctx, endpoint.ID, api.AgentInboxChannel, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		return history.Messages
	}
	issue := func(thread string, events bool) string {
		t.Helper()
		req := api.CreateAgentCallbackRequest{EndpointID: endpoint.ID, ThreadID: thread}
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
		rows := messages()
		return rows[len(rows)-1]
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
	n := len(messages())
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(messages()) != n {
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
	f.enabled[owner] = false
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(messages()) != n {
		t.Fatal("paused agents received a decision", err)
	}
	f.enabled[owner] = true
	enabled := false
	if _, err := s.UpdateManagedRealtimeEndpoint(ctx, endpoint.ID, state.UpdateManagedRealtimeEndpointParams{Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(messages()) != n {
		t.Fatal("disabled endpoint received a decision", err)
	}
	enabled = true
	if _, err := s.UpdateManagedRealtimeEndpoint(ctx, endpoint.ID, state.UpdateManagedRealtimeEndpointParams{Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	// Fail the completion write after the event would have been appended.
	// Neither write may survive, and the leased decision must remain retryable.
	f.sql(t, "ALTER TABLE hosted_agent_approval_threads ADD CONSTRAINT test_block_watch_completion CHECK (watch_finished_at IS NULL) NOT VALID")
	f.now = f.now.Add(time.Minute)
	if err := f.h.DeliverHostedApprovalWatches(ctx); err == nil || len(messages()) != n {
		t.Fatal("decision was visible without watch completion", err)
	}
	f.sql(t, "ALTER TABLE hosted_agent_approval_threads DROP CONSTRAINT test_block_watch_completion")
	f.now = f.now.Add(time.Minute)
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(messages()) != n+1 {
		t.Fatal("decision did not reach the inbox", err)
	}
	var finished bool
	if err := f.pool.QueryRow(ctx, "SELECT watch_finished_at IS NOT NULL FROM hosted_agent_approval_threads WHERE approval_id=$1", id).Scan(&finished); err != nil || !finished {
		t.Fatal("published decision did not finish its watch", err)
	}
	var event struct {
		Type string `json:"type"`
		Call string `json:"tool_call_id"`
		Text string `json:"text"`
	}
	var receipt map[string]any
	msg := messages()[n]
	var ref struct {
		ID string `json:"gregale_inbox_payload"`
	}
	if err := json.Unmarshal(msg.Data, &ref); err != nil || ref.ID == "" {
		t.Fatal("missing private event reference", err)
	}
	payload, err := s.AgentInboxPayload(ctx, state.AgentInboxAddress{
		AccountID: owner, AppID: app.ID, EndpointID: endpoint.ID, ThreadID: thread,
		MessageID: msg.Metadata["message_id"], Kind: api.AgentCallbackKindEvent,
	}, ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	data := payload.Data
	if json.Unmarshal(data, &event) != nil || json.Unmarshal([]byte(event.Text), &receipt) != nil ||
		event.Type != "subscription_event" || event.Call != watchID || receipt["status"] != "approved" || receipt["approval_id"] != id {
		t.Fatal(string(data))
	}
	if err := f.h.DeliverHostedApprovalWatches(ctx); err != nil || len(messages()) != n+1 {
		t.Fatal("duplicate decision", err)
	}
	if out := call("get_approval", args); out["status"] != "consumed" {
		t.Fatal(out)
	}

	// Admission must reject reuse before spending a different approval.
	otherApproval := call("request_job_run", req)["approval_id"].(string)
	if err := s.DecideAgentApproval(ctx, otherApproval, true, owner, ""); err != nil {
		t.Fatal(err)
	}
	resume := invocation(token, thread, reusedCall, map[string]any{
		"job_id": job.ID, "review_id": plan["review_id"], "approval_id": otherApproval,
	})
	resume["operation"] = "gregale_request_job_run"
	if code := f.invokeAs(t, resume, &c); code != 409 {
		t.Fatal("reused call was not rejected before dispatch", code)
	}
	untouched, err := s.AgentApproval(ctx, otherApproval)
	if err != nil || untouched.Status != api.AgentApprovalApproved {
		t.Fatal("call conflict spent approval", untouched.Status, err)
	}

	started := 0
	c.Jobs.Start = func(ctx context.Context, _ state.App, jobID, _, runID string, intent agents.HostedJobIntent, approval state.AgentApproval) (state.JobRun, error) {
		if _, used, err := s.ConsumeAgentApproval(ctx, state.AgentApprovalBinding{
			KeyID: approval.KeyID, Method: approval.Method, Path: approval.Path, BodySHA256: approval.BodySHA256,
		}); err != nil || !used {
			t.Fatal("approval was unavailable when dispatch started", used, err)
		}
		started++
		return state.JobRun{ID: runID, JobID: jobID, AccountID: owner, Tasks: intent.Tasks, AggregateStatus: "pending"}, nil
	}
	resume["id"] = uuid.NewString()
	for range 2 {
		if code := f.invokeAs(t, resume, &c); code != 200 {
			t.Fatal("approved call or exact retry failed", code)
		}
	}
	used, err := s.AgentApproval(ctx, otherApproval)
	if err != nil || used.Status != api.AgentApprovalConsumed || started != 1 {
		t.Fatal("exact retry dispatched again or lost its receipt", used.Status, started, err)
	}

	t.Run("native write claim rejects revocation", func(t *testing.T) {
		// The handler's revocation reader is independent of the approval
		// database here, so the final database check must reject the claim.
		f.now = time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
		const lane = "native-write"
		token := issue(lane, false)
		f.h.Observations.RecoveryEnabled = true
		f.h.Observations.Health = func(context.Context, state.Account, state.App) api.AppHealthResponse {
			return api.AppHealthResponse{}
		}
		c.Production.Check = func(context.Context, state.App, api.RollbackRequest) ([]api.BindingCheckFinding, *api.Problem) {
			return nil, nil
		}
		c.Production.Start = func(context.Context, state.Account, state.App, api.RollbackRequest) (api.RollbackOperation, *api.Problem) {
			t.Fatal("revoked callback reached native rollback")
			return api.RollbackOperation{}, nil
		}
		rollback := map[string]any{"expected_current_deployment_id": uuid.NewString(), "target_deployment_id": uuid.NewString()}
		proposal := invoke(token, lane, "request_rollback", uuid.NewString(), rollback)
		var receipt struct {
			ID string `json:"approval_id"`
		}
		if err := json.Unmarshal([]byte(resultText(t, proposal)), &receipt); err != nil || receipt.ID == "" {
			t.Fatalf("missing approval: %v", err)
		}
		if err := s.DecideAgentApproval(ctx, receipt.ID, true, owner, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.RevokeCallbacks(ctx, owner, endpoint.ID, lane); err != nil {
			t.Fatal(err)
		}
		rollback["approval_id"] = receipt.ID
		invoke(token, lane, "request_rollback", uuid.NewString(), rollback)
		if after, err := s.AgentApproval(ctx, receipt.ID); err != nil || after.Status != api.AgentApprovalApproved {
			t.Fatalf("revoked callback spent approval: %s, %v", after.Status, err)
		}
	})

	t.Run("key expires while approval claim waits", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		const lane = "expiry-during-claim"
		issued := time.Now().Add(-time.Minute)
		scope := state.HostedApprovalScope{AccountID: owner, OrgID: org.ID, KeyID: key.ID,
			AppID: app.ID, EndpointID: endpoint.ID, ThreadID: lane, IssuedAt: issued, ExpiresAt: issued.Add(time.Hour)}
		sum := sha256.Sum256([]byte(lane))
		want, err := s.RequestAgentApproval(ctx, state.AgentApproval{
			ID: uuid.NewString(), KeyID: key.ID, AccountID: owner, OrgID: org.ID, Category: api.AgentApprovalProduction,
			Method: "POST", Path: "/v1/apps/" + app.Slug + "/tasks", BodySHA256: sum[:], ExpiresAt: time.Now().Add(api.AgentApprovalTTL),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DecideAgentApproval(ctx, want.ID, true, owner, ""); err != nil {
			t.Fatal(err)
		}
		blocker, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback(ctx)
		if err := state.LockAgentCallbackThread(ctx, blocker, endpoint.ID, lane); err != nil {
			t.Fatal(err)
		}
		var pid int32
		if err := blocker.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			t.Fatal(err)
		}
		var expires time.Time
		if err := f.pool.QueryRow(ctx, "UPDATE api_keys SET expires_at=clock_timestamp()+interval '4 seconds' WHERE id=$1 RETURNING expires_at", key.ID).Scan(&expires); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() { result <- s.ConsumeHostedAgentApproval(ctx, want, scope) }()
		for {
			var waiting bool
			if err := f.pool.QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid))
			)`, pid).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case err := <-result:
				t.Fatalf("authorization failed to wait for the callback lock: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
		if _, err := blocker.Exec(ctx, "SELECT pg_sleep(greatest(0, extract(epoch FROM ($1::timestamptz-clock_timestamp()))))", expires); err != nil {
			t.Fatal(err)
		}
		if err := blocker.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-result; !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("expired key could claim the approval: %v", err)
		}
		if after, err := s.AgentApproval(ctx, want.ID); err != nil || after.Status != api.AgentApprovalApproved {
			t.Fatalf("expired key spent the approval: %s, %v", after.Status, err)
		}
	})
}
