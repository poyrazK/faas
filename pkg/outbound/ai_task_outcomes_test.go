package outbound

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func TestTaskRollout(t *testing.T) {
	h := &Handler{}
	i := Integration{AccountID: uuid.NewString(), AccountPlan: api.PlanPro}
	trace := aitasks.TracePrefix + uuid.NewString()
	on := platformflags.Definition{Enabled: true, Default: true}
	for _, flags := range []map[string]platformflags.Definition{
		{platformflags.AIGateway: on, platformflags.AIGatewayModelComparisons: on, platformflags.AIGatewayDevCredentialsAndCI: on, platformflags.AIGatewayTaskOutcomes: {}},
		{platformflags.AIGateway: {}, platformflags.AIGatewayTaskOutcomes: on},
	} {
		h.AIGatewayFlags = platformflags.NewSet(flags)
		if h.taskTrace(i, trace) != "" {
			t.Fatal("study visible without both gates")
		}
	}
	h.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayTaskOutcomes: on})
	if h.taskTrace(i, trace) != trace || h.taskTrace(i, "ordinary") != "" {
		t.Fatal("unexpected trace selection")
	}
	i.AccountPlan = api.PlanFree
	if h.taskTrace(i, trace) != "" {
		t.Fatal("pilot unlocked paid reporting")
	}
}

func TestTaskSettlementAndOutcomes(t *testing.T) {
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
 VALUES($1,$2,'tasks','https://api.openai.com',decode(repeat('00',32),'hex'),1,2,2,30000,'managed','{POST}','{/v1}','customer_sealed','customer','openai')`, integration, acct)
	exec(`INSERT INTO outbound_app_bindings(account_id,app_id,integration_id) VALUES($1,$2,$3)`, acct, app, integration)
	cfg := aitasks.Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(), MinCompletion: 80, MinQuality: 90, MaxP95MS: 10000, DeadlineMinutes: 5}
	for _, id := range []string{cfg.Control, cfg.Candidate} {
		exec(`INSERT INTO outbound_ai_routes(id,account_id,name) VALUES($1,$2,$3)`, id, acct, "r-"+id[:8])
		exec(`INSERT INTO outbound_ai_route_targets(route_id,position,integration_id,model) VALUES($1,1,$2,'gpt-4o-mini')`, id, integration)
	}
	store := aitasks.New(pool)
	st, err := store.Create(ctx, acct, app, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := store.List(ctx, acct, app); err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	task := uuid.NewString()
	a, err := store.Start(ctx, acct, app, st.ID, task)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := store.Start(ctx, acct, app, st.ID, task); err != nil || b != a {
		t.Fatalf("retry moved tasks: %+v %v", b, err)
	}
	if _, err = store.Results(ctx, uuid.NewString(), app, st.ID); !errors.Is(err, aitasks.ErrNotFound) {
		t.Fatalf("foreign study %v", err)
	}
	before := time.Now()
	key := uuid.NewString()
	r := AIUsageRecord{IntegrationID: integration, Caller: app, LeaseID: key, Usage: AIUsage{Model: "first", Known: true, InputTokens: 1}, Outcome: AIUsageOutcomeKnown, CostMillicents: 75,
		task: &taskCall{trace: a.Trace, route: a.Route, started: before, model: "first", attempts: 2, prompt: promptCall{promptID: uuid.NewString(), version: 3}}}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			b, err := NewPostgresBackend(pool)
			if err != nil {
				t.Error(err)
				return
			}
			if err = b.RecordAIUsage(ctx, r); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	b, _ := NewPostgresBackend(pool)
	pass := true
	o := aitasks.Outcome{EventID: uuid.NewString(), Status: "completed", Quality: &pass}
	for range 2 {
		if err := store.ReportOutcome(ctx, acct, app, st.ID, task, o); err != nil {
			t.Fatal(err)
		}
	}
	r.LeaseID = uuid.NewString()
	r.task = &taskCall{trace: a.Trace, route: a.Route, started: before.Add(time.Second), model: "fallback", attempts: 1}
	r.CostMillicents = 25
	if err = b.RecordAIUsage(ctx, r); err != nil {
		t.Fatal(err)
	}
	second := uuid.NewString()
	if _, err = store.Start(ctx, acct, app, st.ID, second); err != nil {
		t.Fatal(err)
	}
	if err = store.ReportOutcome(ctx, acct, app, st.ID, second, o); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatalf("duplicate event: %v", err)
	}
	o.EventID = uuid.NewString()
	if err = store.ReportOutcome(ctx, acct, app, st.ID, task, o); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatalf("overwrote result: %v", err)
	}
	report, err := store.Results(ctx, acct, app, st.ID)
	if err != nil {
		t.Fatal(err)
	}
	m := report.Control
	if a.Arm == "candidate" {
		m = report.Candidate
	}
	if m.Spend != 100 || m.Completed != 1 || m.Calls != 2 || m.Attempts != 3 || m.OffRoute != 0 || report.Control.Pending+report.Candidate.Pending != 1 {
		t.Fatalf("settlement %+v", report)
	}
	found := false
	for _, g := range report.Groups {
		if g.Dimension == "model" && g.Value == "first" && g.Spend == 100 {
			found = true
		}
	}
	if !found {
		t.Fatal("missing first-attempt attribution")
	}
	testStudyStreaming(t, pool, acct, app, integration, st)
	exec(`UPDATE outbound_ai_routes SET updated_at=now() WHERE id=$1`, cfg.Candidate)
	if _, err = store.Start(ctx, acct, app, st.ID, uuid.NewString()); !errors.Is(err, aitasks.ErrConflict) {
		t.Fatalf("route drift %v", err)
	}
}

// Hand the same logical task to another handler after an interrupted
// provider stream. Both instances use the shared PostgreSQL settlement key.
func testStudyStreaming(t *testing.T, pool *pgxpool.Pool, acct, app, integration string, st aitasks.Study) {
	t.Helper()
	ctx := t.Context()
	store := aitasks.New(pool)
	assignment, err := store.Start(ctx, acct, app, st.ID, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	provider := newTLSUpstream(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, strings.Split(streamedChat, "\n\n")[0]+"\n\n")
			return
		}
		_, _ = io.WriteString(w, streamedChat)
	})
	token := AIAccessToken{ID: uuid.NewString(), AccountID: acct, AppID: app, ExpiresAt: time.Now().Add(time.Minute)}
	on := platformflags.Definition{Enabled: true, Default: true}
	var first int64
	for n := 1; n <= 2; n++ {
		i := phase9Integration(t, integration, provider.URL, api.OutboundAIProviderOpenAI, acct, app)
		h, _ := phase9Handler(t, provider.Client(), i)
		backend, err := NewPostgresBackend(pool)
		if err != nil {
			t.Fatal(err)
		}
		h.Backend = backend
		h.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayTaskOutcomes: on})
		h.Routes = StaticRouteResolver{assignment.Route: {ID: assignment.Route, AccountID: acct, Targets: []AIRouteTarget{{IntegrationID: integration}}}}
		req := httptest.NewRequest("POST", "/r/"+assignment.Route+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","max_tokens":512,"stream":true,"messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.OutboundAITraceHeader, assignment.Trace)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req.WithContext(withAccessToken(req.Context(), token)))
		if w.Code != 200 {
			t.Fatalf("replica %d: %d %s", n, w.Code, w.Body)
		}
		var count int
		var spend int64
		var uncertain, off bool
		err = pool.QueryRow(ctx, `SELECT calls,cost_millicents,uncertain,off_route FROM outbound_ai_tasks WHERE trace_id=$1`, assignment.Trace).Scan(&count, &spend, &uncertain, &off)
		if err != nil || count != n || spend <= first || !uncertain || off {
			t.Fatalf("stream %d: calls %d spend %d uncertain %t off-route %t err %v", n, count, spend, uncertain, off, err)
		}
		first = spend
	}
}
