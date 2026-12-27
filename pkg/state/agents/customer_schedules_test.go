package agents_test

// adr: 20261222164500 — amendment 8: free first runs, accounts a customer
// connects first, runs it schedules and the emails about them.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func execSQL(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestTrialRunsAreCountedPerCustomerForLife(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	put := func(price int64, trials int) {
		t.Helper()
		o := startable(price)
		o.TrialRuns = trials
		if _, _, err := s.PutOffer(ctx, account, "triage", o, 5); err != nil {
			t.Fatal(err)
		}
	}
	trial := func(tenantID string) bool {
		t.Helper()
		run, _, err := start(s, tenantID, "") //nolint:contextcheck // the shared start helper uses its own background context
		if err != nil {
			t.Fatal(err)
		}
		var free bool
		var most int64
		if err := pool.QueryRow(ctx, `SELECT trial, max_millicents FROM agent_run_charge_queue WHERE run_id = $1`, run.ID).Scan(&free, &most); err != nil {
			t.Fatal(err)
		}
		if free != (most == 0) {
			t.Fatalf("a run with trial %v reserves %d", free, most)
		}
		return free
	}
	put(500, 2)
	if !trial(tenant) || !trial(tenant) || trial(tenant) {
		t.Fatal("want two free runs, then none")
	}
	if !trial(neighbor) {
		t.Fatal("another customer has its own free runs")
	}
	put(900, 2)
	if trial(tenant) {
		t.Fatal("a new price gave the customer new free runs")
	}
	put(900, 3)
	if !trial(tenant) {
		t.Fatal("a third free run was offered")
	}
	list, err := s.CustomerAgents(ctx, account, neighbor)
	if err != nil || len(list) != 1 || list[0].TrialRunsLeft != 2 {
		t.Fatalf("the neighbor's agents = %+v, %v; want 2 free runs left", list, err)
	}
}

func TestConnectionsComeBeforeRuns(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	execSQL(t, pool, `CREATE TABLE IF NOT EXISTS tenant_connections (account_id uuid, platform_tenant_id uuid, provider text, scopes text[], state text)`)
	o := startable(0)
	o.Connections = `[{"provider":"github","scopes":["repo"]}]`
	if _, _, err := s.PutOffer(ctx, account, "triage", o, 5); !errors.Is(err, agents.ErrOfferConnection) {
		t.Fatalf("an agent that does not use GitHub: %v", err)
	}
	v := spec()
	v.CapabilityPolicy = &api.AgentCapabilityPolicy{Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{{Name: "issues", Provider: "github",
		Tools: []api.AgentConnectionTool{{Name: "get_issue", Mode: api.AgentCapabilityAllow}}}}}}
	if _, _, err := s.AddVersion(ctx, account, "triage", v, 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutOffer(ctx, account, "triage", o, 5); err != nil {
		t.Fatal(err)
	}
	connect := func(tenantID, state string, scopes ...string) {
		execSQL(t, pool, `DELETE FROM tenant_connections`)
		execSQL(t, pool, `INSERT INTO tenant_connections VALUES ($1, $2, 'github', $3, $4)`, account, tenantID, scopes, state)
	}
	refused := func(name string) {
		t.Helper()
		var missing *agents.CustomerConnectionError
		if _, _, err := start(s, tenant, ""); !errors.As(err, &missing) || !slices.Equal(missing.Providers, []string{"github"}) {
			t.Errorf("%s: %v, want a connection to github first", name, err)
		}
	}
	refused("nothing connected")
	connect(neighbor, "active", "repo")
	refused("another customer's account")
	connect(tenant, "reconnect_required", "repo")
	refused("an ended connection")
	connect(tenant, "active", "read:user")
	refused("less access")
	connect(tenant, "active", "read:user", "repo")
	if _, _, err := start(s, tenant, ""); err != nil {
		t.Fatalf("connected: %v", err)
	}
}

func newSchedule(at time.Time) agents.NewSchedule {
	return agents.NewSchedule{Agent: "triage", Cron: "0 9 * * 1", Timezone: "UTC", Inputs: json.RawMessage(`{"n":1}`), FirstAt: at, Max: 2, CheckInputs: valid}
}

func TestCustomerSchedules(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	due := time.Now().Add(-time.Minute).Truncate(time.Second)
	schedule, err := s.CreateCustomerSchedule(ctx, account, tenant, newSchedule(due))
	if err != nil || schedule.State != agents.ScheduleActive || schedule.AgentName != "triage" || schedule.Title != "Triage" || !schedule.NextAt.Equal(due) {
		t.Fatalf("schedule = %+v, %v", schedule, err)
	}
	if _, err := s.CreateCustomerSchedule(ctx, account, tenant, newSchedule(due.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCustomerSchedule(ctx, account, tenant, newSchedule(due)); limitName(err) != agents.CustomerLimitSchedules {
		t.Fatalf("a third schedule: %v", err)
	}
	// Another customer neither sees nor changes it.
	for name, act := range map[string]func() error{
		"read":   func() error { _, err := s.CustomerSchedule(ctx, account, neighbor, schedule.ID); return err },
		"pause":  func() error { _, err := s.PauseCustomerSchedule(ctx, account, neighbor, schedule.ID); return err },
		"resume": func() error { _, err := s.ResumeCustomerSchedule(ctx, account, neighbor, schedule.ID, due); return err },
		"delete": func() error { return s.DeleteCustomerSchedule(ctx, account, neighbor, schedule.ID) },
	} {
		if err := act(); !errors.Is(err, agents.ErrScheduleNotFound) {
			t.Errorf("a neighbor's %s: %v", name, err)
		}
	}

	claim := func(want int) []agents.DueSchedule {
		t.Helper()
		list, err := s.ClaimDueSchedules(ctx, 10, time.Minute)
		if err != nil || len(list) != want {
			t.Fatalf("claimed %+v, %v; want %d", list, err, want)
		}
		return list
	}
	d := claim(1)[0]
	claim(0) // leased
	// An apid that dies before it saves the outcome starts no second run.
	first, err := s.AdmitScheduledRun(ctx, d, api.PlanPro, valid)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.AdmitScheduledRun(ctx, d, api.PlanPro, valid); err != nil || again != first {
		t.Fatalf("the same planned time started %s and %s, %v", first, again, err)
	}
	run, err := s.CustomerRun(ctx, account, tenant, first)
	if err != nil || !run.CustomerStarted || !run.Scheduled || run.DedupeKey != "" {
		t.Fatalf("scheduled run = %+v, %v", run, err)
	}
	next := due.Add(7 * 24 * time.Hour)
	if ok, err := s.FinishDueSchedule(ctx, d, agents.ScheduleOutcome{RunID: first, NextDue: next, NextTry: next}); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}
	if got, err := s.CustomerSchedule(ctx, account, tenant, schedule.ID); err != nil || got.LastRunID != first || !got.NextAt.Equal(next) {
		t.Fatalf("after the run = %+v, %v", got, err)
	}

	// A pause while a run is being started wins over its outcome.
	execSQL(t, pool, `UPDATE agent_customer_schedules SET due_at = now() - interval '1 minute', next_at = now() - interval '1 minute' WHERE id = $1`, schedule.ID)
	d = claim(1)[0]
	if d.LastRunState != agents.StateQueued {
		t.Fatalf("the run before = %q", d.LastRunState)
	}
	if got, err := s.PauseCustomerSchedule(ctx, account, tenant, schedule.ID); err != nil || got.PausedReason != agents.SchedulePausedCustomer {
		t.Fatalf("pause = %+v, %v", got, err)
	}
	if ok, err := s.FinishDueSchedule(ctx, d, agents.ScheduleOutcome{NextDue: next, NextTry: next}); err != nil || ok {
		t.Fatalf("the outcome changed a paused schedule: %v, %v", ok, err)
	}
	claim(0)
	if got, err := s.ResumeCustomerSchedule(ctx, account, tenant, schedule.ID, next); err != nil || got.State != agents.ScheduleActive || got.PausedReason != "" {
		t.Fatalf("resume = %+v, %v", got, err)
	}
	// The last run still runs, so it is kept; once it ended, a resume forgets
	// it and its failure is not counted again.
	resumed := func() string {
		t.Helper()
		if _, err := s.PauseCustomerSchedule(ctx, account, tenant, schedule.ID); err != nil {
			t.Fatal(err)
		}
		got, err := s.ResumeCustomerSchedule(ctx, account, tenant, schedule.ID, next)
		if err != nil {
			t.Fatal(err)
		}
		return got.LastRunID
	}
	if got := resumed(); got != first {
		t.Fatalf("resumed while %s runs: last run %q", first, got)
	}
	execSQL(t, pool, `UPDATE agent_runs SET state = 'failed', finished_at = now() WHERE id = $1`, first)
	if got := resumed(); got != "" {
		t.Fatalf("resumed after its last run failed: last run %q", got)
	}
	if err := s.DeleteCustomerSchedule(ctx, account, tenant, schedule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CustomerRun(ctx, account, tenant, first); err != nil {
		t.Fatalf("the run left with its schedule: %v", err)
	}
}

func newEmail(address, runs, secret string) agents.NewCustomerEmail {
	return agents.NewCustomerEmail{Email: address, Runs: runs, ConfirmSecret: secret, StopToken: "stop-" + secret, ConfirmTTL: time.Hour, TenantPerDay: 3, AccountPerDay: 4}
}

func TestCustomerEmails(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	put := func(tenantID string, in agents.NewCustomerEmail) bool {
		t.Helper()
		confirm, err := s.PutCustomerEmail(ctx, account, tenantID, in)
		if err != nil {
			t.Fatal(err)
		}
		return confirm
	}
	if _, err := s.CustomerEmail(ctx, account, tenant); !errors.Is(err, agents.ErrEmailNotFound) {
		t.Fatalf("no address yet: %v", err)
	}
	if !put(tenant, newEmail("a@example.com", agents.EmailRunsScheduled, "one")) {
		t.Fatal("a new address needs no confirmation")
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT e::text FROM agent_customer_emails e`).Scan(&stored); err != nil || strings.Contains(stored, ",one,") {
		t.Fatalf("the confirmation is stored in the clear: %s, %v", stored, err)
	}
	if ok, err := s.TakeCustomerEmail(ctx, tenant, 9); err != nil || ok {
		t.Fatalf("an address nobody confirmed gets email: %v, %v", ok, err)
	}
	// A newer confirmation replaces the last; each works once.
	put(tenant, newEmail("a@example.com", agents.EmailRunsScheduled, "two"))
	if _, err := s.ConfirmCustomerEmail(ctx, "one"); !errors.Is(err, agents.ErrEmailLink) {
		t.Fatalf("a replaced confirmation: %v", err)
	}
	if got, err := s.ConfirmCustomerEmail(ctx, "two"); err != nil || got.TenantID != tenant || got.Email != "a@example.com" {
		t.Fatalf("confirm = %+v, %v", got, err)
	}
	if _, err := s.ConfirmCustomerEmail(ctx, "two"); !errors.Is(err, agents.ErrEmailLink) {
		t.Fatalf("a used confirmation: %v", err)
	}
	if put(tenant, newEmail("a@example.com", agents.EmailRunsAll, "three")) {
		t.Fatal("a confirmed address was asked again")
	}
	if got, err := s.CustomerEmail(ctx, account, tenant); err != nil || !got.Confirmed || got.Runs != agents.EmailRunsAll || got.StopToken != "stop-two" {
		t.Fatalf("email = %+v, %v", got, err)
	}

	// Runs admitted from now on are written about once they finish.
	run, _, err := start(s, tenant, "")
	if err != nil {
		t.Fatal(err)
	}
	admit(t, s, agents.Admission{TenantID: tenant}) // the seller's own
	if list, err := s.ClaimRunNotices(ctx, 10); err != nil || len(list) != 0 {
		t.Fatalf("notices before the end = %+v, %v", list, err)
	}
	execSQL(t, pool, `UPDATE agent_runs SET state = 'succeeded', finished_at = now()`)
	list, err := s.ClaimRunNotices(ctx, 10)
	if err != nil || len(list) != 1 || list[0].RunID != run.ID || list[0].Title != "Triage" || list[0].Attempts != 1 || !list[0].TenantActive {
		t.Fatalf("notices = %+v, %v", list, err)
	}
	if again, err := s.ClaimRunNotices(ctx, 10); err != nil || len(again) != 0 {
		t.Fatalf("claimed twice: %+v, %v", again, err)
	}
	if err := s.SettleRunNotice(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, true, false} {
		if ok, err := s.TakeCustomerEmail(ctx, tenant, 2); err != nil || ok != want {
			t.Fatalf("email %d of 2 = %v, %v", i+1, ok, err)
		}
	}

	// Stopping forgets the address but not the day's confirmations.
	if got, err := s.StopCustomerEmail(ctx, "stop-two"); err != nil || got.TenantID != tenant {
		t.Fatalf("stop = %+v, %v", got, err)
	}
	if _, err := s.StopCustomerEmail(ctx, "stop-two"); !errors.Is(err, agents.ErrEmailLink) {
		t.Fatalf("a used stop link: %v", err)
	}
	put(tenant, newEmail("b@example.com", agents.EmailRunsAll, "four"))
	if _, err := s.PutCustomerEmail(ctx, account, tenant, newEmail("c@example.com", agents.EmailRunsAll, "five")); limitName(err) != agents.CustomerLimitEmailConfirmations {
		t.Fatalf("a fourth confirmation in a day: %v", err)
	}
	put(neighbor, newEmail("d@example.com", agents.EmailRunsAll, "six"))
	if _, err := s.PutCustomerEmail(ctx, account, neighbor, newEmail("e@example.com", agents.EmailRunsAll, "seven")); !errors.Is(err, agents.ErrCustomerShareFull) {
		t.Fatalf("the seller's day is used up: %v", err)
	}
	execSQL(t, pool, `UPDATE agent_customer_emails SET confirm_expires_at = now() WHERE tenant_id = $1`, neighbor)
	if _, err := s.ConfirmCustomerEmail(ctx, "six"); !errors.Is(err, agents.ErrEmailLink) {
		t.Fatalf("an expired confirmation: %v", err)
	}
	if err := s.RemoveCustomerEmail(ctx, account, tenant); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCustomerEmail(ctx, account, tenant); !errors.Is(err, agents.ErrEmailNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
}
