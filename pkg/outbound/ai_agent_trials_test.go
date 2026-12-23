package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agenttrial"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func trialFlags() *platformflags.Set {
	on := platformflags.Definition{Enabled: true, Default: true}
	return platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayTaskCanaries: on, platformflags.AIGatewaySimulatedToolTrials: on})
}

func TestAgentTrialAdmission(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 3 {
			w.WriteHeader(429)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"gpt-first","usage":{"prompt_tokens":100,"completion_tokens":12},"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer provider.Close()
	i := phase9Integration(t, "first", provider.URL, "openai", "account", "app")
	i.BindingAppIDs = map[string]struct{}{"app": {}}
	i.MaxRetries = 2
	i.ResponseCacheTTLSeconds = 60
	h, _ := phase9Handler(t, provider.Client(), i)
	target := agenttrial.Target{Integration: i.ID, Model: "gpt-first"}
	if err := priceTrial(&target, i); err != nil {
		t.Fatal(err)
	}
	bad := agenttrial.Target{Integration: i.ID, Model: "unpriced"}
	if QuoteAgentTrial(&bad, nil) == nil {
		t.Fatal("unpriced model")
	}
	body := []byte(`{"model":"gpt-first","messages":[{"role":"user","content":"test"}],"max_tokens":256,"temperature":0}`)
	attempt := func(v agenttrial.Target) agenttrial.Reply { return h.trialTurn(t.Context(), "account", "app", v, body) }
	h.AIGatewayFlags = comparisonFlags()
	if v := attempt(target); v.Sent || v.Stop == "" {
		t.Fatal("dark", v)
	}
	h.AIGatewayFlags = trialFlags()
	bad = target
	bad.Reserve--
	if v := attempt(bad); v.Sent || v.Stop != "price_changed" {
		t.Fatal("price drift", v)
	}
	if calls.Load() != 0 {
		t.Fatal("paid before admission")
	}
	for range 2 {
		if v := attempt(target); !v.Sent || v.Stop != "" || v.Charge != 124 {
			t.Fatalf("%+v", v)
		}
	}
	if v := attempt(target); !v.Sent || v.Stop != "provider_error" || v.Charge != target.Reserve || calls.Load() != 3 {
		t.Fatal(v, calls.Load())
	}
}

// Run the real queue and gateway against a local, deterministic provider.
// Its next decision depends on the simulated result fed back by the runner.
func TestAgentTrialJourney(t *testing.T) {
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
	exec(`INSERT INTO apps(id,account_id,slug,ram_mb) VALUES($1,$2,$3,256)`, app, acct, "trial-"+app[:8])
	exec(`INSERT INTO outbound_integrations(id,account_id,name,origin,token_hash,rate_per_second,burst,max_in_flight,request_timeout_ms,provider_auth_mode,allowed_methods,allowed_path_prefixes,credential_source,owner_kind,ai_provider)
 VALUES($1,$2,'trial','https://api.openai.com',decode(repeat('00',32),'hex'),100,20,4,30000,'managed','{POST}','{/v1}','customer_sealed','customer','openai')`, integration, acct)
	exec(`INSERT INTO outbound_app_bindings(account_id,app_id,integration_id) VALUES($1,$2,$3)`, acct, app, integration)
	c := aitasks.RolloutConfig{Config: aitasks.Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(), MinCompletion: 80, MinQuality: 90, MaxP95MS: 10000, DeadlineMinutes: 5}, Deployment: uuid.NewString(), PromptID: uuid.NewString(), Version: 1, Window: 60, Success: "resolved"}
	for id, model := range map[string]string{c.Control: "gpt-first", c.Candidate: "gpt-next"} {
		exec(`INSERT INTO outbound_ai_routes(id,account_id,name,format) VALUES($1,$2,$3,'openai')`, id, acct, "r-"+id[:8])
		exec(`INSERT INTO outbound_ai_route_targets(route_id,position,integration_id,model) VALUES($1,1,$2,$3)`, id, integration, model)
	}
	exec(`INSERT INTO deployments(id,app_id,kind,status,scope,traffic_percent,image_digest) VALUES($1,$2,'image','live','default',100,'sha256:test')`, c.Deployment, app)
	build := uuid.NewString()
	exec(`INSERT INTO builds(id,deployment_id,kind,source_bytes,status) VALUES($1,$2,'github',1,'succeeded')`, build, c.Deployment)
	exec(`UPDATE deployments SET build_id=$1,commit_sha=repeat('a',40) WHERE id=$2`, build, c.Deployment)
	exec(`INSERT INTO outbound_ai_prompts(id,account_id,name,latest_version,live_version) VALUES($1,$2,'support',1,1)`, c.PromptID, acct)
	exec(`INSERT INTO outbound_ai_prompt_versions(prompt_id,version,route_id,messages) VALUES ($1,1,$2,'[{"role":"user","content":"private-template {{ticket}}"}]')`, c.PromptID, c.Control)
	var calls atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		data, _ := io.ReadAll(r.Body)
		var input struct {
			Model    string `json:"model"`
			Tools    []any  `json:"tools"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if json.Unmarshal(data, &input) != nil || len(input.Tools) != 3 || len(input.Messages) < 2 || !strings.HasPrefix(input.Messages[1].Content, "private-template ") || r.URL.Path != "/v1/chat/completions" {
			t.Error("bad request")
			w.WriteHeader(400)
			return
		}
		ticket := input.Messages[1].Content
		last := input.Messages[len(input.Messages)-1].Content
		order, name := "demo-42", "lookup"
		if strings.Contains(ticket, "missing-42") {
			order = "missing-42"
		}
		answer := ""
		switch {
		case strings.Contains(last, "order_not_found"):
			answer = `{"outcome":"escalated"}`
		case strings.Contains(last, "refund_confirmed"):
			answer = `{"outcome":"refunded","cents":"1200"}`
		case strings.Contains(last, "timeout"):
			name = "refund_status"
		case strings.Contains(last, "shipped"):
			if strings.Contains(ticket, "refund") {
				name = "refund"
			} else {
				answer = `{"outcome":"shipped"}`
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":%q,"usage":{"prompt_tokens":30,"completion_tokens":20},"choices":[`, input.Model)
		if answer != "" {
			fmt.Fprintf(w, `{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, answer)
			return
		}
		args := map[string]string{"order": order}
		if name == "refund" {
			args["cents"] = "1200"
			args["idempotency_key"] = "private-key"
		}
		a, _ := json.Marshal(args)
		fmt.Fprintf(w, `{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"call-%d","type":"function","function":{"name":%q,"arguments":%q}}]}}]}`, len(input.Messages), name, string(a))
	}))
	defer provider.Close()
	i := phase9Integration(t, integration, provider.URL, "openai", acct, app)
	i.BindingAppIDs = map[string]struct{}{app: {}}
	i.Burst = 100
	h, _ := phase9Handler(t, provider.Client(), i)
	h.AIGatewayFlags = trialFlags()
	store := agenttrial.Store{Pool: pool}
	rate := func(_ context.Context, account string, target *agenttrial.Target) error {
		if account != acct || target.Integration != integration {
			t.Fatal(account, target)
		}
		return priceTrial(target, i)
	}
	req := agenttrial.Request{Config: c, Suite: agenttrial.Suite{Version: 1, Order: 42, Cents: 1200}, Repeats: 2, Budget: api.AIComparisonMaxCost, Seconds: 120}
	makeJob := func(r agenttrial.Request) agenttrial.Job {
		t.Helper()
		j, err := store.Prepare(ctx, acct, app, r, rate)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	read := func(id string) agenttrial.Job {
		t.Helper()
		j, err := store.Read(ctx, acct, app, id, rate)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	q := makeJob(req)
	if q.State != "ready" || q.Plan.MaxCalls != 48 || q.Plan.Estimate > req.Budget || q.Plan.Pins.Build != build {
		t.Fatal(q)
	}
	altered := q.Plan.Request
	altered.Suite.Cents++
	if _, err := store.Prepare(ctx, acct, app, altered, rate); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal(err)
	}
	cheap := req
	cheap.Budget = 1
	if _, err := store.Prepare(ctx, acct, app, makeJob(cheap).Plan.Request, rate); !errors.Is(err, aitasks.ErrInvalid) {
		t.Fatal(err)
	}
	run := makeJob(q.Plan.Request)
	id := run.Plan.Request.ID
	if run.State != "pending" || read(id).State != "pending" || calls.Load() != 0 {
		t.Fatal(run)
	}
	if _, err := store.Read(ctx, acct, uuid.NewString(), id, rate); !errors.Is(err, aitasks.ErrNotFound) {
		t.Fatal(err)
	}
	if err := h.processTrials(ctx, store); err != nil {
		t.Fatal(err)
	}
	j := read(id)
	if j.State != "done" || j.Stale || j.Report == nil || j.Report.Action != "consider_manual_canary" || j.Report.Calls != 32 ||
		j.Report.Control.Consistent != 3 || j.Report.Candidate.Consistent != 3 || calls.Load() != 32 {
		t.Fatalf("%+v %+v", j, j.Report)
	}
	b, _ := json.Marshal(j)
	if strings.Contains(string(b), "private-") {
		t.Fatal("raw trial content stored")
	}
	if _, err := store.Prepare(ctx, acct, app, q.Plan.Request, rate); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatal("double approval", err)
	}
	run = makeJob(makeJob(req).Plan.Request)
	exec(`UPDATE outbound_ai_routes SET updated_at=updated_at+interval '1 minute' WHERE id=$1`, c.Control)
	if err := h.processTrials(ctx, store); err != nil {
		t.Fatal(err)
	}
	if j = read(id); !j.Stale || j.Report.Action != "inconclusive" {
		t.Fatal(j)
	}
	if j = read(run.Plan.Request.ID); j.Report.Stop != "configuration_changed" || calls.Load() != 32 {
		t.Fatal(j)
	}
}
