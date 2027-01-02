package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agents "github.com/onebox-faas/faas/pkg/state/agents"
)

const batchRunKeyID = "6f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"

// adr: 20261226110000 §1, §3 — an item is tied to its run in the transaction
// that creates the run, so it starts once and never after a cancel.
func TestBrowserRunBatches(t *testing.T) {
	pool, s := agentdFixture(t)
	kinds := []string{agents.RunKindBrowser}
	ctx := context.Background()
	key := agents.BrowserRunKey{AccountID: account, ID: batchRunKeyID}
	request, inputs := json.RawMessage(`{"goal":"Find {{q}}"}`), json.RawMessage(`[{"q":"a"},{"q":"b"},{"q":"c"}]`)
	var full *agents.LimitError
	if _, err := s.CreateBrowserRunBatch(ctx, account, agents.RunKindBrowser, key, request, inputs, 2, kinds); !errors.As(err, &full) || full.Observed != 3 ||
		full.Limit != agents.LimitBrowserRunItemsWaiting {
		t.Fatalf("past the cap = %v", err)
	}
	id, err := s.CreateBrowserRunBatch(ctx, account, agents.RunKindBrowser, key, request, inputs, 3, kinds)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimBrowserRunBatch(ctx, time.Minute, []string{agents.RunKindBrowser})
	if err != nil || claim.ID != id || claim.AccountID != account || claim.Key != key {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	if _, err := s.ClaimBrowserRunBatch(ctx, time.Minute, []string{agents.RunKindBrowser}); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a leased batch claimed again: %v", err)
	}
	items, err := s.WaitingBrowserRunItems(ctx, id, 2)
	if err != nil || len(items) != 2 || items[0].N != 1 || items[1].N != 2 {
		t.Fatalf("waiting = %+v, %v", items, err)
	}
	start := func(n, maxActive int) error {
		_, _, err := s.CreateSandboxWithRun(ctx, sandboxAdmission(agents.SandboxAdmission{Preset: "codex", RAMMB: 2048, NetworkMode: "web", Browser: true,
			BrowserRunItem: &agents.BrowserRunItem{BatchID: id, N: n}}),
			api.SandboxDesktopRunRequest{Goal: "Find a", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "m", MaxSteps: 5, View: "text", Confirm: "ask"},
			nil, "https://shop.test/", maxActive)
		return err
	}
	if err := start(1, 5); err != nil {
		t.Fatal(err)
	}
	if err := start(1, 5); !errors.Is(err, agents.ErrBrowserRunItemGone) {
		t.Fatalf("an item started twice: %v", err)
	}
	var busy *agents.SandboxDesktopRunsBusyError
	if err := start(2, 1); !errors.As(err, &busy) {
		t.Fatalf("past the active cap = %v", err)
	}
	if err := s.FailBrowserRunItems(ctx, id, 2, "over_budget", "no money"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseBrowserRunBatch(ctx, id, 0); err != nil {
		t.Fatal(err)
	}
	if again, err := s.ClaimBrowserRunBatch(ctx, time.Minute, []string{agents.RunKindBrowser}); err != nil || again.ID != id {
		t.Fatalf("a released batch = %+v, %v", again, err)
	}
	list, err := s.BrowserRunBatches(ctx, account, agents.RunKindBrowser, id, "", 1)
	if err != nil || list[0].Counts != (api.SandboxBrowserRunBatchCounts{Waiting: 1, Active: 1, Failed: 1}) {
		t.Fatalf("batch = %+v, %v", list, err)
	}
	if _, err := s.BrowserRunBatches(ctx, other, agents.RunKindBrowser, id, "", 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account read it: %v", err)
	}
	if _, err := s.CancelBrowserRunBatch(ctx, other, agents.RunKindBrowser, id); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account cancelled it: %v", err)
	}
	active, err := s.CancelBrowserRunBatch(ctx, account, agents.RunKindBrowser, id)
	if err != nil || len(active) != 1 || active[0].ID == "" {
		t.Fatalf("cancel = %+v, %v", active, err)
	}
	if err := start(3, 5); !errors.Is(err, agents.ErrBrowserRunItemGone) {
		t.Fatalf("a cancelled item started: %v", err)
	}
	page, err := s.BrowserRunItems(ctx, id, 1, 5)
	if err != nil || len(page) != 2 || page[0].State != "failed" || page[0].ErrorCode != "over_budget" || page[1].State != "cancelled" {
		t.Fatalf("items = %+v, %v", page, err)
	}
	first, err := s.BrowserRunItems(ctx, id, 0, 1)
	if err != nil || len(first) != 1 || first[0].State != api.SandboxDesktopRunQueued || first[0].RunID != active[0].ID {
		t.Fatalf("a started item = %+v, %v", first, err)
	}
	// ADR-20261215080439 amendment 12: a succeeded run may have missed its goal.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_desktop_runs SET state = 'succeeded', answer = 'none', finished_at = now(), goal_reached = false,
		goal_problem = 'out of stock' WHERE id = $1::uuid`, active[0].ID); err != nil {
		t.Fatal(err)
	}
	if first, err = s.BrowserRunItems(ctx, id, 0, 1); err != nil || first[0].GoalReached == nil || *first[0].GoalReached || first[0].GoalProblem != "out of stock" {
		t.Fatalf("an item off its goal = %+v, %v", first, err)
	}
	if list, err = s.BrowserRunBatches(ctx, account, agents.RunKindBrowser, id, "", 1); err != nil || list[0].Counts.Succeeded != 1 || list[0].Counts.GoalNotReached != 1 {
		t.Fatalf("batch with a run off its goal = %+v, %v", list, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_browser_run_batches SET created_at = now() - interval '31 days'`); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneBrowserRunBatches(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BrowserRunBatches(ctx, account, agents.RunKindBrowser, id, "", 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("an old batch stays: %v", err)
	}
}

// adr: 20261226110000 §2 — a due slot records one run, once; a slot during
// the run before it records none.
func TestBrowserRunSchedules(t *testing.T) {
	pool, s := agentdFixture(t)
	kinds := []string{agents.RunKindBrowser}
	ctx := context.Background()
	next := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	sc := agents.BrowserRunSchedule{AccountID: account, Kind: agents.RunKindBrowser, Name: "daily", Cron: "0 9 * * *", Timezone: "UTC", NextAt: &next,
		Request: json.RawMessage(`{"goal":"Read the price"}`), Key: agents.BrowserRunKey{AccountID: account, ID: batchRunKeyID}}
	saved, err := s.SaveBrowserRunSchedule(ctx, sc, 1)
	if err != nil || saved.NextAt == nil || !saved.NextAt.Equal(next) || saved.Paused {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	second := sc
	second.Name = "weekly"
	if _, err := s.SaveBrowserRunSchedule(ctx, second, 1); !errors.As(err, new(*agents.LimitError)) {
		t.Fatalf("past the cap = %v", err)
	}
	if _, err := s.ClaimBrowserRunSchedule(ctx, time.Minute, []string{agents.RunKindBrowser}); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("claimed before it is due: %v", err)
	}
	due := func() agents.BrowserRunDue {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE sandbox_browser_run_schedules SET next_at = now() - interval '1 minute', try_at = now() - interval '1 minute'`); err != nil {
			t.Fatal(err)
		}
		d, err := s.ClaimBrowserRunSchedule(ctx, time.Minute, []string{agents.RunKindBrowser})
		if err != nil || d.Name != "daily" || d.Key != sc.Key || d.Late < 59*time.Second {
			t.Fatalf("due = %+v, %v", d, err)
		}
		return d
	}
	slot := due()
	if err := s.FireBrowserRunSchedule(ctx, slot, next, "busy", 5, kinds); err != nil {
		t.Fatal(err)
	}
	if err := s.FireBrowserRunSchedule(ctx, slot, next, "busy", 5, kinds); err != nil && !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("the slot again = %v", err)
	}
	if err := s.FireBrowserRunSchedule(ctx, due(), next, "busy", 5, kinds); err != nil {
		t.Fatal(err)
	}
	batches, err := s.BrowserRunBatches(ctx, account, agents.RunKindBrowser, "", "daily", 10)
	if err != nil || len(batches) != 1 || batches[0].Counts.Waiting != 1 {
		t.Fatalf("batches = %+v, %v", batches, err)
	}
	list, err := s.BrowserRunSchedules(ctx, account, agents.RunKindBrowser, "daily", 1)
	if err != nil || list[0].LastError != "busy" || !list[0].NextAt.Equal(next) {
		t.Fatalf("schedule = %+v, %v", list, err)
	}
	if err := s.PauseBrowserRunSchedule(ctx, due(), "ended"); err != nil {
		t.Fatal(err)
	}
	if list, err := s.BrowserRunSchedules(ctx, account, agents.RunKindBrowser, "", 5); err != nil || len(list) != 1 || !list[0].Paused || list[0].NextAt != nil {
		t.Fatalf("paused = %+v, %v", list, err)
	}
	if saved, err := s.SaveBrowserRunSchedule(ctx, sc, 1); err != nil || saved.Paused || saved.LastError != "" {
		t.Fatalf("saving again = %+v, %v", saved, err)
	}
	if err := s.DeleteBrowserRunSchedule(ctx, other, agents.RunKindBrowser, "daily"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account deleted it: %v", err)
	}
	if err := s.DeleteBrowserRunSchedule(ctx, account, agents.RunKindBrowser, "daily"); err != nil {
		t.Fatal(err)
	}
}

// adr: 20261215080439 amendment 10 — browser and desktop batches and schedules
// share tables: each kind's reads, claims and deletes leave the other's alone,
// and they share an account's schedule names.
func TestRunBatchKinds(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	key := agents.BrowserRunKey{AccountID: account, ID: batchRunKeyID}
	browser, desktop := []string{agents.RunKindBrowser}, []string{agents.RunKindDesktop}
	id, err := s.CreateBrowserRunBatch(ctx, account, agents.RunKindDesktop, key, json.RawMessage(`{"goal":"Enter {{f}}"}`), json.RawMessage(`[{"f":"a"}]`), 3, desktop)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BrowserRunBatches(ctx, account, agents.RunKindBrowser, id, "", 1); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("read as a browser batch: %v", err)
	}
	if _, err := s.CancelBrowserRunBatch(ctx, account, agents.RunKindBrowser, id); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("cancelled as a browser batch: %v", err)
	}
	if _, err := s.ClaimBrowserRunBatch(ctx, time.Minute, browser); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("claimed as a browser batch: %v", err)
	}
	if c, err := s.ClaimBrowserRunBatch(ctx, time.Minute, append(desktop, browser...)); err != nil || c.ID != id || c.Kind != agents.RunKindDesktop {
		t.Errorf("claim = %+v, %v", c, err)
	}
	// While desktop runs are off, their waiting items take no browser place,
	// and one that waited its day can be ended.
	one := json.RawMessage(`[{"f":"a"}]`)
	if _, err := s.CreateBrowserRunBatch(ctx, account, agents.RunKindBrowser, key, json.RawMessage(`{"goal":"g"}`), one, 1, append(desktop, browser...)); !errors.As(err, new(*agents.LimitError)) {
		t.Errorf("both kinds share the places: %v", err)
	}
	other, err := s.CreateBrowserRunBatch(ctx, account, agents.RunKindBrowser, key, json.RawMessage(`{"goal":"g"}`), one, 1, browser)
	if err != nil {
		t.Errorf("desktop items took a browser place while switched off: %v", err)
	}
	if _, err := s.CancelBrowserRunBatch(ctx, account, agents.RunKindBrowser, other); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_browser_run_batches SET created_at = now() - interval '25 hours', next_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if c, err := s.ClaimBrowserRunBatch(ctx, time.Minute, browser); err != nil || c.ID != id || c.Age <= 24*time.Hour {
		t.Errorf("a day-old batch of a kind that is off = %+v, %v", c, err)
	}

	next := time.Now().Add(time.Hour)
	sc := agents.BrowserRunSchedule{AccountID: account, Kind: agents.RunKindDesktop, Name: "daily", Cron: "0 9 * * *", Timezone: "UTC", NextAt: &next,
		Request: json.RawMessage(`{"goal":"Export the leads"}`), Key: key}
	if _, err := s.SaveBrowserRunSchedule(ctx, sc, 5); err != nil {
		t.Fatal(err)
	}
	taken := sc
	taken.Kind = agents.RunKindBrowser
	if _, err := s.SaveBrowserRunSchedule(ctx, taken, 5); !errors.Is(err, agents.ErrRunScheduleKind) {
		t.Errorf("a browser schedule took the name: %v", err)
	}
	if err := s.DeleteBrowserRunSchedule(ctx, account, agents.RunKindBrowser, "daily"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("deleted as a browser schedule: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_browser_run_schedules SET next_at = now(), try_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimBrowserRunSchedule(ctx, time.Minute, browser); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("claimed as a browser schedule: %v", err)
	}
	due, err := s.ClaimBrowserRunSchedule(ctx, time.Minute, desktop)
	if err != nil || due.Kind != agents.RunKindDesktop || !strings.Contains(string(due.Request), "Export the leads") {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if err := s.FireBrowserRunSchedule(ctx, due, next, "busy", 5, desktop); err != nil {
		t.Fatal(err)
	}
	if list, err := s.BrowserRunBatches(ctx, account, agents.RunKindDesktop, "", "daily", 5); err != nil || len(list) != 1 {
		t.Errorf("the schedule's batches = %+v, %v", list, err)
	}
}
