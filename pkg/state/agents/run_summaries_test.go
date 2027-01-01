package agents_test

// adr: 20270101112000

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestRunSummaries(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	agent, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10)
	if err != nil {
		t.Fatal(err)
	}
	run := func(state, code string, exit *int, endedMinutesAgo int) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO agent_runs (id, account_id, agent_id, agent_version, trigger, state, outcome_code, exit_code, ram_mb, timeout_sec, queued_at, started_at, running_at, finished_at)
			VALUES ($1,$2,$3,1,'api',$4,nullif($5,''),$6,1024,60, now()-make_interval(mins=>$7+5), now()-make_interval(mins=>$7+4), now()-make_interval(mins=>$7+3), now()-make_interval(mins=>$7))`,
			id, account, agent.ID, state, code, exit, endedMinutesAgo)
		return id
	}
	one := 1
	full := run("failed", "", &one, 10)
	exec(`INSERT INTO agent_run_usage (run_id, account_id, method, samples, expected_samples, measured_ms, paused_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
		VALUES ($1,$2,1,10,10,10000,4000,100,100,100,410,false)`, full, account)
	exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1,$2,1234,7)`, full, account)
	memory := run("out_of_memory", "", nil, 9)
	run("succeeded", "", nil, 1)     // its last usage may still arrive
	run("succeeded", "", nil, 21*60) // too old: a pruned summary must not come back

	session := func(state, code string, used bool) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO sandbox_sessions (account_id, preset, ram_mb, idle_timeout_sec, expires_at, state, outcome_code, closed_at, created_at)
			VALUES ($1,'codex',2048,60,now()+interval '1 hour',$2,$3,now()-interval '8 minutes',now()-interval '20 minutes') RETURNING id::text`, account, state, code).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if used {
			exec(`INSERT INTO sandbox_session_usage (sandbox_id, account_id, method, samples, expected_samples, measured_ms, paused_ms, frozen_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
				VALUES ($1,$2,1,5,5,5000,1000,500,50,50,50,300,false)`, id, account)
		}
		return id
	}
	box := session("closed", "closed", true)
	for i := range api.RunSummaryHostsMax + 5 {
		exec(`INSERT INTO sandbox_session_domains (sandbox_id, domain, refused, first_seen) VALUES ($1,$2,'',now()-interval '1 hour'+make_interval(secs=>$3))`, box, fmt.Sprintf("h%03d.example.com", i), i)
	}
	exec(`INSERT INTO sandbox_session_domains (sandbox_id, domain, refused, first_seen) VALUES ($1,'blocked.example.com','policy',now())`, box)
	session("closed", "closed", false) // never had a machine
	jobBox := session("closed", "closed", true)
	job := uuid.NewString()
	exec(`INSERT INTO sandbox_jobs (id, account_id, sandbox_id, idempotency_key, request, progress, state, expires_at, updated_at)
		VALUES ($1,$2,$3,'k','{}','{"failure":{"code":"sandbox_job_command_exit_nonzero","phase":"command"},"exit_code":2}','failed',now()+interval '1 day',now()-interval '7 minutes')`, job, account, jobBox)
	if _, err := s.AddExternalSpans(ctx, account, nil, ampleTraceLimits); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO agent_traces (account_id, trace_id, agent, failed, started_at, ended_at, model_calls, input_tokens, created_at)
		VALUES ($1,$2::text::uuid,'bot',true,now()-interval '30 minutes',now()-interval '29 minutes',3,90,now()-interval '20 minutes')`, account, trace1)

	if n, err := s.SummariseRuns(ctx); err != nil || n != 5 {
		t.Fatalf("wrote %d, %v; want 5", n, err)
	}
	if n, err := s.SummariseRuns(ctx); err != nil || n != 0 {
		t.Fatalf("wrote %d again, %v", n, err)
	}

	page := func(f agents.RunSummaryFilter) []api.RunSummary {
		t.Helper()
		f.KeepDays = 30
		if f.Limit == 0 {
			f.Limit = 50
		}
		got, err := s.RunSummaries(ctx, account, f)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	all := page(agents.RunSummaryFilter{})
	byID := map[string]api.RunSummary{}
	for _, v := range all {
		byID[v.ID] = v
	}
	if v := byID[full]; v.Result != api.RunResultFailed || v.FailureReason != api.RunFailureCommand || v.Name != "triage" || v.Harness != "codex" ||
		*v.PeakMemoryMB != 410 || *v.RAMMB != 1024 || *v.PausedMS != 4000 || *v.AISpendMillicents != 1234 || *v.ModelCalls != 7 || *v.ExitCode != 1 || v.HostsReached != nil {
		t.Errorf("agent run %+v", v)
	}
	if v := byID[memory]; v.FailureReason != api.RunFailureOutOfMemory || v.PeakMemoryMB != nil {
		t.Errorf("run without usage %+v", v)
	}
	if v := byID[box]; v.Result != api.RunResultUnknown || v.FailureReason != "" || len(v.Hosts) != api.RunSummaryHostsMax || v.Hosts[0] != "h000.example.com" ||
		*v.HostsReached != api.RunSummaryHostsMax+5 || *v.HostsRefused != 1 || slices.Contains(v.Hosts, "blocked.example.com") {
		t.Errorf("sandbox %+v", v)
	}
	if v := byID[job]; v.Kind != api.RunSummarySandboxJob || v.FailureReason != api.RunFailureCommand || *v.PeakMemoryMB != 300 || *v.ExitCode != 2 {
		t.Errorf("job %+v", v)
	}
	if _, listed := byID[jobBox]; listed {
		t.Error("a job's sandbox has a summary of its own")
	}
	if got := page(agents.RunSummaryFilter{Kind: api.RunSummaryAgentTrace}); len(got) != 1 || got[0].Name != "bot" || *got[0].InputTokens != 90 || got[0].RAMMB != nil {
		t.Errorf("trace %+v", got)
	}
	if got := page(agents.RunSummaryFilter{FailureReason: api.RunFailureOutOfMemory}); len(got) != 1 || got[0].ID != memory {
		t.Errorf("by reason %+v", got)
	}
	var walked []string
	f := agents.RunSummaryFilter{Limit: 2}
	for got := page(f); len(got) > 0; got = page(f) {
		for _, v := range got {
			walked = append(walked, v.ID)
		}
		f.BeforeEnded, f.BeforeID = got[len(got)-1].EndedAt, got[len(got)-1].ID
	}
	if len(walked) != len(all) || walked[0] != all[0].ID || walked[4] != all[4].ID {
		t.Errorf("pages gave %v, want %d", walked, len(all))
	}
	if got, err := s.RunSummaries(ctx, other, agents.RunSummaryFilter{KeepDays: 30, Limit: 50}); err != nil || len(got) != 0 {
		t.Errorf("another account reads %+v, %v", got, err)
	}

	if err := s.DeleteExternalTrace(ctx, account, trace1); err != nil {
		t.Fatal(err)
	}
	if got := page(agents.RunSummaryFilter{Kind: api.RunSummaryAgentTrace}); len(got) != 0 {
		t.Errorf("a deleted trace keeps its summary: %+v", got)
	}
	exec(`UPDATE run_summaries SET ended_at=now()-interval '40 days' WHERE source_id=$1`, full)
	if n, err := s.PruneRunSummaries(ctx); err != nil || n != 1 {
		t.Errorf("pruned %d, %v", n, err)
	}
}
