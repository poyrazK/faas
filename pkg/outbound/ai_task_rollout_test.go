package outbound

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentcheck"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/behaviorcompare"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRolloutDark(t *testing.T) {
	on := platformflags.Definition{Enabled: true, Default: true}
	h := &Handler{AIGatewayFlags: platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayModelComparisons: on, platformflags.AIGatewayDevCredentialsAndCI: on, platformflags.AIGatewayTaskOutcomes: on, platformflags.AIGatewayTaskCanaries: {}})}
	if h.AIGatewayFlags.Snapshot().GloballyEnabled(platformflags.AIGatewayTaskCanaries) {
		t.Fatal("rollout visible")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("PUT", taskRolloutPrefix+uuid.NewString()+"/tasks/"+uuid.NewString(), nil))
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestRolloutJourney(t *testing.T) {

	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	acct, app, integration := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO accounts(id,email,plan) VALUES($1,$2,'pro')`, acct, acct+"@example.invalid")
	exec(`INSERT INTO apps(id,account_id,slug,ram_mb) VALUES($1,$2,$3,256)`, app, acct, "tasks-"+app[:8])
	exec(`INSERT INTO outbound_integrations(id,account_id,name,origin,token_hash,rate_per_second,burst,max_in_flight,request_timeout_ms,provider_auth_mode,allowed_methods,allowed_path_prefixes,credential_source,owner_kind,ai_provider)
 VALUES($1,$2,'tasks','https://api.openai.com',decode(repeat('00',32),'hex'),100,20,4,30000,'managed','{POST}','{/v1}','customer_sealed','customer','openai')`, integration, acct)
	exec(`INSERT INTO outbound_app_bindings(account_id,app_id,integration_id) VALUES($1,$2,$3)`, acct, app, integration)
	cfg := aitasks.Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(), MinCompletion: 80, MinQuality: 90, MaxP95MS: 10000, DeadlineMinutes: 5}
	for _, id := range []string{cfg.Control, cfg.Candidate} {
		exec(`INSERT INTO outbound_ai_routes(id,account_id,name) VALUES($1,$2,$3)`, id, acct, "r-"+id[:8])
		exec(`INSERT INTO outbound_ai_route_targets(route_id,position,integration_id,model) VALUES($1,1,$2,'gpt-4o-mini')`, id, integration)
	}

	dep, prompt, instance, node := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO deployments(id,app_id,kind,status,scope,traffic_percent,image_digest) VALUES($1,$2,'image','live','default',100,'sha256:test')`, dep, app)
	exec(`INSERT INTO compute_nodes(id,name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb) VALUES($1,'task-host','unix:///run/test.sock',2,1024,10,512)`, node)
	exec(`INSERT INTO instances(id,app_id,deployment_id,state,ram_mb,node_id) VALUES($1,$2,$3,'cold_booting',128,$4)`, instance, app, dep, node)
	exec(`UPDATE outbound_ai_routes SET format='openai' WHERE account_id=$1`, acct)
	exec(`UPDATE outbound_ai_route_targets SET model='gpt-4o' WHERE route_id=$1`, cfg.Candidate)
	exec(`INSERT INTO outbound_ai_prompts(id,account_id,name,latest_version,live_version) VALUES($1,$2,'support',1,1)`, prompt, acct)
	exec(`INSERT INTO outbound_ai_prompt_versions(prompt_id,version,route_id,messages,params) VALUES ($1,1,$2,'[{"role":"user","content":"{{question}}"}]','{"max_tokens":32}')`, prompt, cfg.Control)
	exec(`INSERT INTO outbound_ai_route_targets(route_id,position,integration_id,model) VALUES($1,2,$2,'gpt-alt')`, cfg.Candidate, integration)
	store := aitasks.New(pool)
	c := aitasks.RolloutConfig{Config: cfg, Deployment: dep, PromptID: prompt, Version: 1, Window: 60, Success: "resolved"}
	c.Comparison = uuid.NewString()
	if _, err := store.Launch(ctx, acct, app, c); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatalf("unlinked comparison: %v", err)
	}
	c.Comparison = ""
	c.CI = &aitasks.CIEvidence{Run: "123", Suite: "suite", Version: 1, Digest: strings.Repeat("a", 64), Passed: true}
	if _, err := store.Launch(ctx, acct, app, c); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatalf("unapproved manifest: %v", err)
	}
	exec(`INSERT INTO outbound_ai_dev_suites(account_id,app_id,name,version,digest) VALUES($1,$2,'suite',1,$3)`, acct, app, c.CI.Digest)
	margin := 1.5
	c.MaxPassLossPP = &margin
	testLaunchRefusals(t, store, acct, app, integration, c, exec)
	r, err := store.Launch(ctx, acct, app, c)
	if err != nil {
		t.Fatal(err)
	}
	k := aitasks.Scope{ID: r.ID, Account: acct, App: app, Instance: instance}
	if _, err = store.Launch(ctx, acct, app, c); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal("overlap", err)
	}
	if _, err = store.Decide(ctx, k, aitasks.Decision{Action: "promote", Revision: r.Revision}); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal("early promotion", err)
	}
	exec(`INSERT INTO outbound_ai_route_canaries(route_id,position,percent,max_error_rate_increase,min_calls,window_minutes) VALUES($1,2,5,10,10,10)`, cfg.Candidate)
	if _, err = store.Enroll(ctx, k, uuid.NewString()); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal("second canary split", err)
	}
	exec(`DELETE FROM outbound_ai_route_canaries WHERE route_id=$1`, cfg.Candidate)
	var attempts atomic.Int32
	var onControl atomic.Bool
	provider := newTLSUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Model string }
		n := attempts.Add(1)
		want := "gpt-4o"
		if n == 2 {
			want = "gpt-alt"
		}
		if onControl.Load() {
			want = "gpt-4o-mini"
		}
		if json.NewDecoder(r.Body).Decode(&v) != nil || v.Model != want {
			t.Errorf("wrong route %+v", v)
		}
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"error":"busy"}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"x","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`)
	})
	i := phase9Integration(t, integration, provider.URL, api.OutboundAIProviderOpenAI, acct, app)
	h, _ := phase9Handler(t, provider.Client(), i)
	h.Backend, err = NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	h.Prompts, _ = NewPostgresPromptResolver(pool)
	h.Routes, _ = NewPostgresRouteResolver(pool)
	on := platformflags.Definition{Enabled: true, Default: true}
	h.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayTaskCanaries: on})
	who := WorkloadIdentity{AccountID: acct, AppID: app, InstanceID: instance, Environment: workloadidentity.DefaultEnvironment}
	send := func(method, task, suffix, body string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, taskRolloutPrefix+r.ID+"/tasks/"+task+suffix, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req.WithContext(withRelayIdentity(req.Context(), who)))
		if w.Code != code {
			t.Fatalf("%s %s = %d %s", method, suffix, w.Code, w.Body)
		}
		return w.Body.String()
	}
	task := uuid.NewString()
	flags := h.AIGatewayFlags
	h.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayTaskOutcomes: on, platformflags.AIGatewayTaskCanaries: {}})
	send("PUT", task, "", "", 404)
	h.AIGatewayFlags = flags
	who.InstanceID = uuid.NewString()
	send("PUT", task, "", "", 404)
	who.InstanceID = instance
	first := send("PUT", task, "", "", 200)
	if first != send("PUT", task, "", "", 200) {
		t.Fatal("assignment changed")
	}
	exec(`UPDATE outbound_ai_rollout_tasks SET arm='candidate' WHERE rollout_id=$1`, r.ID)
	for range 2 {
		send("POST", task, "/call", `{"variables":{"question":"hello"}}`, 200)
	}
	verdict := `{"event_id":"` + uuid.NewString() + `","status":"completed","quality_passed":true}`
	for range 2 {
		send("PUT", task, "/outcome", verdict, 204)
	}
	send("PUT", task, "/outcome", strings.Replace(verdict, "true", "false", 1), 409)
	var receipt aitasks.Receipt
	if err := json.Unmarshal([]byte(send("GET", task, "", "", 200)), &receipt); err != nil || receipt.Calls != 2 || receipt.Attempts != 3 || receipt.Status != "completed" || receipt.Spend != 36 || receipt.Open != 0 || receipt.Uncertain {
		t.Fatalf("receipt %+v %v", receipt, err)
	}
	review, err := store.Review(ctx, k)
	if err != nil || review.Report.Candidate.Completed != 1 || review.Report.Candidate.Spend != 36 || review.Report.Candidate.Calls != 3 || review.Report.Candidate.FailedCalls != 1 || review.FallbackCandidate != 50 || review.Report.Candidate.Uncertain != 0 || len(review.Targets) != 2 || review.Targets[1].Position != 2 || review.Targets[1].Model != "gpt-alt" || review.Targets[0].Position != 1 || !slices.Contains(review.Report.Recommendation.Reasons, "enrollment_open") {
		t.Fatalf("review %+v %v", review, err)
	}
	// Synthetic closed cohort, with one outcome deliberately arriving after promotion.
	exec(`INSERT INTO outbound_ai_rollout_tasks(rollout_id,task_id,arm,trace_id,event_id,completed,quality_passed,reported_at)
 SELECT $1,gen_random_uuid(),CASE WHEN i%2=1 THEN 'candidate' ELSE 'control' END,gen_random_uuid()::text,gen_random_uuid(),true,true,clock_timestamp() FROM generate_series(1,200)i`, r.ID)
	exec(`INSERT INTO outbound_ai_rollout_calls(id,rollout_id,task_id,status,finished_at)
 SELECT gen_random_uuid(),rollout_id,task_id,200,now() FROM outbound_ai_rollout_tasks WHERE rollout_id=$1 AND task_id<>$2`, r.ID, task)
	exec(`INSERT INTO outbound_ai_rollout_charges SELECT gen_random_uuid(),c.id,1,$2,'test',CASE t.arm WHEN 'candidate' THEN 40 ELSE 100 END,1,false,false FROM outbound_ai_rollout_calls c JOIN outbound_ai_rollout_tasks t USING(rollout_id,task_id) WHERE c.rollout_id=$1 AND c.task_id<>$3`, r.ID, integration, task)
	late := uuid.NewString()
	exec(`INSERT INTO outbound_ai_rollout_tasks(rollout_id,task_id,arm,trace_id,started_at) VALUES($1,$2,'candidate',gen_random_uuid()::text,now()-interval '1 hour')`, r.ID, late)
	call := uuid.NewString()
	exec(`INSERT INTO outbound_ai_rollout_calls(id,rollout_id,task_id,status,finished_at) VALUES($1,$2,$3,200,now())`, call, r.ID, late)
	exec(`INSERT INTO outbound_ai_rollout_charges VALUES(gen_random_uuid(),$1,2,$2,'fallback',10,1,false,false)`, call, integration)
	exec(`UPDATE outbound_ai_rollouts SET closes_at=now()-interval '10 minutes' WHERE id=$1`, r.ID)
	review, err = store.Review(ctx, k)
	if err != nil || review.Report.Recommendation.Action != "suggest_candidate" || review.FallbackCandidate <= 0 {
		t.Fatalf("closed decision %+v %v", review.Report.Recommendation, err)
	}
	if review.QualityCost != nil || review.FallbackAnalysis != nil {
		t.Fatal("comparison calculated without opt-in")
	}
	// Gateways that died during a few calls: up to 2% of an arm is left out,
	// and still charged; any other unknown spend blocks the promotion.
	const some = ` WHERE id IN (SELECT c.id FROM outbound_ai_rollout_calls c JOIN outbound_ai_rollout_tasks t USING(rollout_id,task_id)
 WHERE c.rollout_id=$1 AND t.arm='control' ORDER BY c.id LIMIT $2)`
	for _, tc := range []struct {
		status, calls, lost, compared int
		blocked                       bool
	}{{-1, 2, 2, 98, false}, {-1, 3, 3, 100, true}, {599, 1, 0, 100, true}} {
		exec(`UPDATE outbound_ai_rollout_calls SET status=$3`+some, r.ID, tc.calls, tc.status)
		v, err := store.Review(ctx, k)
		if err != nil || v.LostControl != tc.lost || v.LostCandidate != 0 || v.Report.Control.Tasks != tc.compared ||
			slices.Contains(v.Report.Recommendation.Reasons, "incomplete_spend") != tc.blocked ||
			(v.Report.Recommendation.Action == "suggest_candidate") == tc.blocked {
			t.Errorf("%d calls closed as %d: lost %d, compared %d, %+v, %v", tc.calls, tc.status, v.LostControl, v.Report.Control.Tasks, v.Report.Recommendation, err)
		}
		if i := slices.IndexFunc(v.Targets, func(s aitasks.Served) bool { return s.Arm == "control" }); i < 0 || v.Targets[i].Calls != 100 {
			t.Errorf("a lost call left the targets: %+v", v.Targets)
		}
		exec(`UPDATE outbound_ai_rollout_calls SET status=200`+some, r.ID, tc.calls)
	}
	testRefusedCallsCostNothing(t, store, k, exec)
	k.FallbackAnalysis = true
	inspected, err := store.Review(ctx, k)
	if err != nil || inspected.FallbackAnalysis == nil || inspected.QualityCost != nil || inspected.Rollout.Revision != review.Rollout.Revision || inspected.Report.Recommendation.Action != review.Report.Recommendation.Action {
		t.Fatal("independent fallback analysis", err)
	}
	a := inspected.FallbackAnalysis.Candidate
	if a.Fallback.Tasks != 2 || a.Fallback.Passed != 1 || a.Fallback.Unreported != 1 || a.Fallback.Spend != 46 || a.Primary.Tasks != 100 || a.Calls != 103 || a.FallbackCalls != 2 {
		t.Fatal(a)
	}
	k.QualityCost = true
	observed, err := store.Review(ctx, k)
	if err != nil || observed.Rollout.Config.MaxPassLossPP == nil || *observed.Rollout.Config.MaxPassLossPP != margin || observed.QualityCost == nil || observed.QualityCost.Action != "inconclusive" || !slices.Contains(observed.QualityCost.Reasons, "missing_outcomes") || observed.Report.Recommendation.Action != "suggest_candidate" || observed.Rollout.Revision != review.Rollout.Revision {
		t.Fatal("observation must leave the live decision intact", observed.QualityCost, err)
	}
	// An inconclusive observation must never prevent a valid manual decision.
	if _, err = store.Decide(ctx, k, aitasks.Decision{Action: "promote", Revision: 1}); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal("stale approval", err)
	}
	if _, err = store.Decide(ctx, k, aitasks.Decision{Action: "promote", Revision: review.Rollout.Revision}); err != nil {
		t.Fatal(err)
	}
	if a, err := store.Enroll(ctx, k, uuid.NewString()); err != nil || a.Arm != "promoted" {
		t.Fatal(a, err)
	}
	if err = store.Outcome(ctx, k, late, aitasks.Outcome{EventID: uuid.NewString(), Status: "failed"}); err != nil {
		t.Fatal(err)
	}
	if a, err := store.Enroll(ctx, k, uuid.NewString()); err != nil || a.Arm != "normal" {
		t.Fatal(a, err)
	}
	list, err := store.Rollouts(ctx, acct, app)
	if err != nil || list[0].Reason != "late_evidence" {
		t.Fatal(list, err)
	}
	// A mature matching cohort can inform planning without enrolling a new task.
	historical := c
	historical.CI = nil
	request := aitasks.PlanRequest{Config: historical, History: r.ID, Daily: 120000, Completion: 100}
	plan, err := store.Plan(ctx, acct, app, request)
	if err != nil || plan.Simulation == nil || plan.Simulation.Control != 100 || plan.Simulation.Candidate != 102 || plan.Simulation.Clear == 0 || plan.Simulation.QualityClear == nil {
		t.Fatalf("historical forecast %+v %v", plan.Simulation, err)
	}
	if _, err = store.Plan(ctx, acct, uuid.NewString(), request); !errors.Is(err, aitasks.ErrNotFound) {
		t.Fatal("foreign forecast", err)
	}
	request.Config.Success = "different"
	if _, err = store.Plan(ctx, acct, app, request); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal("wrong outcome", err)
	}

	// An app that still names a rollout after 30 days is served, unmeasured.
	rows := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM outbound_ai_rollout_tasks WHERE rollout_id=$1)+(SELECT count(*) FROM outbound_ai_rollout_calls WHERE rollout_id=$1)`, r.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	serve := func(arm, route string) {
		t.Helper()
		before, task := rows(), uuid.NewString()
		var a aitasks.Assignment
		if err := json.Unmarshal([]byte(send("PUT", task, "", "", 200)), &a); err != nil || a.Arm != arm || a.Route != route {
			t.Fatalf("expired assignment %+v %v", a, err)
		}
		send("POST", task, "/call", `{"variables":{"question":"hello"}}`, 200)
		send("PUT", task, "/outcome", strings.Replace(verdict, "true", "false", 1), 204)
		send("GET", task, "", "", 404)
		if after := rows(); after != before {
			t.Fatalf("expired rollout recorded %d rows", after-before)
		}
	}
	exec(`UPDATE outbound_ai_rollouts SET starts_at=now()-interval '31 days',closes_at=now()+interval '1 hour',state='running' WHERE id=$1`, r.ID)
	onControl.Store(true)
	serve("normal", cfg.Control)
	send("POST", task, "/call", `{"variables":{"question":"hello"}}`, 200)
	if _, err = store.Review(ctx, k); !errors.Is(err, aitasks.ErrNotFound) {
		t.Fatal("expired review", err)
	}
	if list, err = store.Rollouts(ctx, acct, app); err != nil || len(list) != 0 {
		t.Fatal("expired list", list, err)
	}
	// A promotion outlives the evidence, so its operator can still stop it.
	exec(`UPDATE outbound_ai_rollouts SET state='promoted' WHERE id=$1`, r.ID)
	onControl.Store(false)
	serve("promoted", cfg.Candidate)
	if list, err = store.Rollouts(ctx, acct, app); err != nil || len(list) != 1 || list[0].State != "promoted" {
		t.Fatal("expired promotion", list, err)
	}
	if _, err = store.Review(ctx, k); err != nil {
		t.Fatal("expired promotion review", err)
	}
	if _, err = store.Decide(ctx, k, aitasks.Decision{Action: "stop"}); err != nil {
		t.Fatal("expired promotion stop", err)
	}
	expired := r
	r, err = store.Launch(ctx, acct, app, c)
	if err != nil {
		t.Fatal(err)
	}
	k.ID = r.ID
	launched := r
	r = expired
	if n := rows(); n != 0 {
		t.Fatalf("launch kept %d expired rows", n)
	}
	onControl.Store(true)
	serve("normal", cfg.Control)
	exec(`UPDATE outbound_ai_routes SET strategy='latency' WHERE id=$1`, cfg.Candidate)
	send("PUT", uuid.NewString(), "", "", 409)
	send("POST", uuid.NewString(), "/call", `{"variables":{"question":"hello"}}`, 409)
	exec(`UPDATE outbound_ai_routes SET strategy='ordered' WHERE id=$1`, cfg.Candidate)
	r = launched
	// A call refused after its admission, or that never reached the provider,
	// keeps its own status: nothing is left to settle.
	unserved := func(code int) {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO outbound_ai_rollout_tasks(rollout_id,task_id,arm,trace_id) VALUES($1,$2,'control',gen_random_uuid()::text)`, r.ID, id)
		sent := attempts.Load()
		send("POST", id, "/call", `{"variables":{"question":"hello"}}`, code)
		var status int
		if err := pool.QueryRow(ctx, `SELECT status FROM outbound_ai_rollout_calls WHERE rollout_id=$1 AND task_id=$2`, r.ID, id).Scan(&status); err != nil || status != code {
			t.Errorf("a call answered with %d was recorded as %d, %v", code, status, err)
		}
		receipt, err := store.Receipt(ctx, k, id)
		if err != nil || receipt.Uncertain || receipt.Calls != 1 || receipt.Spend != 0 || attempts.Load() != sent {
			t.Errorf("receipt %+v, %d provider calls, %v", receipt, attempts.Load()-sent, err)
		}
	}
	provider.Close()
	unserved(http.StatusBadGateway)
	var changed time.Time
	if err := pool.QueryRow(ctx, `SELECT updated_at FROM outbound_integrations WHERE id=$1`, integration).Scan(&changed); err != nil {
		t.Fatal(err)
	}
	if err := h.Backend.(ProviderCooldownBackend).RecordProviderCooldown(ctx, integration, changed.UnixNano(), time.Minute); err != nil {
		t.Fatal(err)
	}
	unserved(http.StatusTooManyRequests)
	for range 3 {
		id := uuid.NewString()
		exec(`INSERT INTO outbound_ai_rollout_tasks(rollout_id,task_id,arm,trace_id) VALUES($1,$2,'candidate',gen_random_uuid()::text)`, r.ID, id)
		d, err := store.BeginCall(ctx, k, id)
		if err != nil {
			t.Fatal(err)
		}
		if err = store.FinishCall(ctx, k, d, 502, 0); err != nil {
			t.Fatal(err)
		}
	}
	review, err = store.Review(ctx, k)
	if err != nil || review.Rollout.Reason != "operational_regression" {
		t.Fatal(review.Rollout, err)
	}
	exec(`UPDATE outbound_ai_routes SET updated_at=now() WHERE id=$1`, cfg.Candidate)
	if _, err = store.Enroll(ctx, k, uuid.NewString()); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal("drift", err)
	}
	// Bind the simulated result to an actual successful build.
	c.CI = nil
	if _, err = store.AgentPins(ctx, acct, app, c); !errors.Is(err, agentcheck.ErrBuild) {
		t.Fatal("unpinned build", err)
	}
	build := uuid.NewString()
	exec(`INSERT INTO builds(id,deployment_id,kind,source_bytes,status) VALUES($1,$2,'github',1,'succeeded')`, build, dep)
	exec(`UPDATE deployments SET build_id=$1,commit_sha=repeat('a',40) WHERE id=$2`, build, dep)
	p, err := store.AgentPins(ctx, acct, app, c)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	policy := agentcheck.Policy{PublicKey: pub, Digests: agentcheck.Digests{Fixture: strings.Repeat("b", 64), Contract: strings.Repeat("c", 64), Recipe: strings.Repeat("d", 64)}}
	policies, _ := json.Marshal(map[string]agentcheck.Policy{app: policy})
	checked := aitasks.NewRollouts(pool, string(policies))
	behavior := behaviorcompare.Evidence{Version: 1, Status: "complete", Provenance: behaviorcompare.Provenance, ContractSHA256: policy.Contract, FixtureSHA256: policy.Fixture,
		Specs: []behaviorcompare.Spec{{Key: "agent.check", Kind: "application"}}, Observations: agentcheck.Report{Status: "passed"}.Document().Observations}
	runs := []any{map[string]any{"engine": "simulated", "status": "passed", "behavior": behavior}}
	report, err := json.Marshal(map[string]any{"version": 1, "id": "ci-flight", "status": "passed", "recipe_sha256": policy.Recipe, "finished_at": time.Now().UTC(),
		"baseline": map[string]string{"commit": strings.Repeat("e", 40)}, "candidate": map[string]string{"commit": p.Commit}, "baseline_runs": runs, "candidate_runs": runs})
	if err != nil {
		t.Fatal(err)
	}
	token, err := agentcheck.Sign(report, p, priv.Seed(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.LaunchVerified(ctx, acct, app, c, token); !errors.Is(err, agentcheck.ErrReceipt) {
		t.Fatal("no trust root", err)
	}
	verified, err := checked.LaunchVerified(ctx, acct, app, c, token)
	if err != nil || verified.AgentRun != "ci-flight" {
		t.Fatal("verified launch", err)
	}
	if raw, _ := json.Marshal(verified); strings.Contains(string(raw), token) {
		t.Fatal("receipt leaked")
	}
	k.ID = verified.ID
	k.AgentChecks = true
	if v, err := checked.Review(ctx, k); err != nil || slices.Contains(v.Report.Recommendation.Reasons, "agent_evidence_changed") {
		t.Fatal("valid evidence", v.Report.Recommendation, err)
	}
	if v, err := store.Review(ctx, k); err != nil || !slices.Contains(v.Report.Recommendation.Reasons, "agent_evidence_changed") {
		t.Fatal("trust revoked", v.Report.Recommendation, err)
	}
	if _, err = checked.Decide(ctx, k, aitasks.Decision{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE outbound_ai_routes SET updated_at=clock_timestamp() WHERE id=$1`, cfg.Control)
	if _, err = checked.LaunchVerified(ctx, acct, app, c, token); !errors.Is(err, agentcheck.ErrRoutes) {
		t.Fatal("stale receipt", err)
	}
	testFallbackSettlements(t, store, k, integration, exec)
}

// testRefusedCallsCostNothing adds refused calls to a finished cohort whose
// review suggests the candidate, and removes them again.
func testRefusedCallsCostNothing(t *testing.T, store *aitasks.Store, k aitasks.Scope, exec func(string, ...any)) {
	t.Helper()
	task, call := uuid.NewString(), uuid.NewString()
	for name, tc := range map[string]struct {
		retried, completed bool
		status             int
		blocked            bool
	}{
		"refused, then served":         {retried: true, completed: true, status: 429},
		"refused and failed":           {status: 429},
		"refused and completed anyway": {completed: true, status: 429, blocked: true},
		"served, but nothing settled":  {status: 599, blocked: true},
		"served, then nothing settled": {retried: true, completed: true, status: 599, blocked: true},
	} {
		exec(`INSERT INTO outbound_ai_rollout_tasks(rollout_id,task_id,arm,trace_id,event_id,completed,quality_passed,reported_at)
 VALUES($1,$2,'control',gen_random_uuid()::text,gen_random_uuid(),$3::boolean,CASE WHEN $3::boolean THEN true END,clock_timestamp())`, k.ID, task, tc.completed)
		exec(`INSERT INTO outbound_ai_rollout_calls(id,rollout_id,task_id,status,finished_at) VALUES($1,$2,$3,$4,now())`, call, k.ID, task, tc.status)
		if tc.retried {
			exec(`WITH c AS (INSERT INTO outbound_ai_rollout_calls(id,rollout_id,task_id,status,finished_at) VALUES(gen_random_uuid(),$1,$2,200,now()) RETURNING id)
 INSERT INTO outbound_ai_rollout_charges SELECT gen_random_uuid(),c.id,1,b.integration_id,'test',100,1,false,false FROM c, (SELECT integration_id FROM outbound_ai_rollout_charges LIMIT 1) b`, k.ID, task)
		}
		v, err := store.Review(t.Context(), k)
		if err != nil || v.Report.Control.Tasks != 101 || slices.Contains(v.Report.Recommendation.Reasons, "incomplete_spend") != tc.blocked ||
			(v.Report.Recommendation.Action == "suggest_candidate") == tc.blocked {
			t.Errorf("%s: %+v, control %+v, %v", name, v.Report.Recommendation, v.Report.Control, err)
		}
		exec(`DELETE FROM outbound_ai_rollout_tasks WHERE rollout_id=$1 AND task_id=$2`, k.ID, task)
	}
}

// Each case breaks one condition, checks that the refusal names it and
// repairs it. $1 is the case's id.
func testLaunchRefusals(t *testing.T, store *aitasks.Store, acct, app, integration string, c aitasks.RolloutConfig, exec func(string, ...any)) {
	t.Helper()
	refused := func(want string, c aitasks.RolloutConfig) *aitasks.Refusal {
		t.Helper()
		_, err := store.Launch(t.Context(), acct, app, c)
		var refusal *aitasks.Refusal
		if !errors.Is(err, aitasks.ErrConflict) || !errors.As(err, &refusal) || !strings.Contains(refusal.Reason, want) {
			t.Fatalf("launch refusal = %v, want %q", err, want)
		}
		return refusal
	}
	for _, v := range []struct{ want, id, broken, fixed string }{
		{"app is parked", app, `UPDATE apps SET status='evicted_cold' WHERE id=$1`, `UPDATE apps SET status='active' WHERE id=$1`},
		{"app is not active", app, `UPDATE apps SET status='deleted' WHERE id=$1`, `UPDATE apps SET status='active' WHERE id=$1`},
		{"preview app", app, `UPDATE apps SET preview_of_slug='parent' WHERE id=$1`, `UPDATE apps SET preview_of_slug=NULL WHERE id=$1`},
		{"not a production deployment", c.Deployment, `UPDATE deployments SET scope='staging' WHERE id=$1`, `UPDATE deployments SET scope='default' WHERE id=$1`},
		{"deployment is not live", c.Deployment, `UPDATE deployments SET status='superseded' WHERE id=$1`, `UPDATE deployments SET status='live' WHERE id=$1`},
		{"openai format", c.Candidate, `UPDATE outbound_ai_routes SET format='native' WHERE id=$1`, `UPDATE outbound_ai_routes SET format='openai' WHERE id=$1`},
		{"ordered strategy", c.Control, `UPDATE outbound_ai_routes SET strategy='latency' WHERE id=$1`, `UPDATE outbound_ai_routes SET strategy='ordered' WHERE id=$1`},
		{"route canary", c.Candidate, `INSERT INTO outbound_ai_route_canaries(route_id,position,percent,max_error_rate_increase,min_calls,window_minutes) VALUES($1,2,5,10,10,10)`, `DELETE FROM outbound_ai_route_canaries WHERE route_id=$1`},
		{"first target", c.Control, `UPDATE outbound_ai_route_targets SET position=3 WHERE route_id=$1`, `UPDATE outbound_ai_route_targets SET position=1 WHERE route_id=$1`},
		{"not bound", app, `DELETE FROM outbound_app_bindings WHERE app_id=$1`, `INSERT INTO outbound_app_bindings(account_id,app_id,integration_id) SELECT i.account_id,$1,i.id FROM outbound_integrations i JOIN apps x ON x.account_id=i.account_id WHERE x.id=$1`},
		{"disabled integration", integration, `UPDATE outbound_integrations SET enabled=false WHERE id=$1`, `UPDATE outbound_integrations SET enabled=true WHERE id=$1`},
		{"explicit model", c.Control, `UPDATE outbound_ai_route_targets SET model=NULL WHERE route_id=$1`, `UPDATE outbound_ai_route_targets SET model='gpt-4o-mini' WHERE route_id=$1`},
	} {
		exec(v.broken, v.id)
		refused(v.want, c)
		exec(v.fixed, v.id)
	}
	for want, change := range map[string]func(*aitasks.RolloutConfig){
		"does not belong":              func(c *aitasks.RolloutConfig) { c.Deployment = uuid.NewString() },
		"prompt does not exist":        func(c *aitasks.RolloutConfig) { c.PromptID = uuid.NewString() },
		"not the live version":         func(c *aitasks.RolloutConfig) { c.Version = 2 },
		"control route does not exist": func(c *aitasks.RolloutConfig) { c.Control = uuid.NewString() },
		"candidate route does not":     func(c *aitasks.RolloutConfig) { c.Candidate = uuid.NewString() },
		"does not use the control":     func(c *aitasks.RolloutConfig) { c.Control, c.Candidate = c.Candidate, c.Control },
		"suite version and digest":     func(c *aitasks.RolloutConfig) { ci := *c.CI; ci.Version = 2; c.CI = &ci },
		"comparison must have passed":  func(c *aitasks.RolloutConfig) { c.Comparison = uuid.NewString() },
	} {
		changed := c
		change(&changed)
		refused(want, changed)
	}
	// Only the last 30 days count towards the limit.
	exec(`INSERT INTO outbound_ai_rollouts(id,account_id,app_id,config,prompt_name,control_revision,candidate_revision,closes_at,state)
 SELECT gen_random_uuid(),$1,$2,'{}','support',now(),now(),now(),'stopped' FROM generate_series(1,$3::int)`, acct, app, api.AITaskRolloutsPerApp)
	if r := refused("limit of task canaries", c); r.Limit != api.AITaskRolloutsPerApp || r.Observed != api.AITaskRolloutsPerApp {
		t.Fatalf("limit refusal %+v", r)
	}
	exec(`DELETE FROM outbound_ai_rollouts WHERE app_id=$1`, app)
}

// Reuse the rollout journey's app and database after its launch checks.
// The copied rollout has its own assignments and no traffic.
func testFallbackSettlements(t *testing.T, store *aitasks.Store, k aitasks.Scope, integration string, exec func(string, ...any)) {
	t.Helper()
	original := k.ID
	k.ID = uuid.NewString()
	k.FallbackAnalysis = true
	k.QualityCost = false
	exec(`INSERT INTO outbound_ai_rollouts(id,account_id,app_id,config,prompt_name,control_revision,candidate_revision,closes_at,state)
 SELECT $1,account_id,app_id,config,prompt_name,control_revision,candidate_revision,closes_at,'stopped' FROM outbound_ai_rollouts WHERE id=$2`, k.ID, original)
	add := func(arm string, reported bool) string {
		task := uuid.NewString()
		exec(`INSERT INTO outbound_ai_rollout_tasks(rollout_id,task_id,trace_id,arm) VALUES($1,$2,gen_random_uuid()::text,$3)`, k.ID, task, arm)
		if reported {
			exec(`UPDATE outbound_ai_rollout_tasks SET event_id=gen_random_uuid(),reported_at=now(),completed=true,quality_passed=true WHERE rollout_id=$1 AND task_id=$2`, k.ID, task)
		}
		return task
	}
	call := func(task string, status int) string {
		id := uuid.NewString()
		exec(`INSERT INTO outbound_ai_rollout_calls(id,rollout_id,task_id,status,finished_at) VALUES($1,$2,$3,nullif($4::int,0),CASE WHEN $4::int=0 THEN NULL ELSE now() END)`, id, k.ID, task, status)
		return id
	}
	charge := func(id string, pos, attempts, spend int, uncertain bool) {
		exec(`INSERT INTO outbound_ai_rollout_charges VALUES(gen_random_uuid(),$1,$2,$3,'shared',$4,$5,false,$6)`, id, pos, integration, spend, attempts, uncertain)
	}
	ticket := add("candidate", true)
	multi := call(ticket, 200)
	charge(multi, 1, 3, 7, false)
	charge(multi, 2, 2, 5, false)
	charge(multi, 3, 1, 11, false)
	charge(call(ticket, 200), 2, 0, 0, false)
	charge(call(add("candidate", false), 200), 1, 0, 0, false)
	charge(call(add("control", true), 200), 1, 2, 13, false)
	for _, arm := range []string{"normal", "promoted"} {
		charge(call(add(arm, true), 200), 2, 5, 1000, false)
	}
	read := func() aitasks.FallbackReview {
		v, err := store.Review(t.Context(), k)
		if err != nil || v.FallbackAnalysis == nil || v.QualityCost != nil {
			t.Fatalf("review %+v %v", v, err)
		}
		return *v.FallbackAnalysis
	}
	v := read()
	a := v.Candidate
	if a.Calls != 3 || a.FallbackCalls != 2 || a.PrimaryHits != 1 || a.BackupHits != 1 || a.PrimaryRetries != 2 || a.BackupRetries != 1 ||
		a.BackupSpend != 16 || a.Fallback.Tasks != 1 || a.Fallback.Passed != 1 || a.Fallback.Spend != 23 || a.Primary.Unreported != 1 ||
		a.Incomplete != 0 || v.Control.PrimaryRetries != 1 || v.Control.Primary.Spend != 13 || v.Control.Fallback.Tasks != 0 {
		t.Fatalf("%+v", v)
	}
	add("control", true)
	call(add("control", false), 200)
	charge(call(add("control", true), 599), 1, 1, 1, false)
	charge(call(add("control", false), 0), 1, 1, 2, false)
	charge(call(add("control", false), 200), 1, 1, 3, true)
	a = read().Control
	if a.Unverified.Tasks != 5 || a.Unverified.Passed != 2 || a.Incomplete != 5 || a.Unverified.Unreported != 3 || a.Unverified.Spend != 6 {
		t.Fatalf("%+v", a)
	}
}
