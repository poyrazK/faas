package alerts_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// cronMissedStore answers the app's crons and their last successes from
// fixed values.
type cronMissedStore struct {
	MemStore  *state.MemStore
	crons     []state.Cron
	successes map[string]time.Time
}

func (s *cronMissedStore) ListCronsForApp(context.Context, string) ([]state.Cron, error) {
	return s.crons, nil
}

func (s *cronMissedStore) CronLastSuccesses(context.Context, string) (map[string]time.Time, error) {
	return s.successes, nil
}

func at(hhmm string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", "2026-11-28 "+hhmm)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

// ADR-045 amendment 2: cron_missed_runs counts a cron's scheduled times since
// its last success that are past the grace a run gets, and fires on the
// latest watched cron of the app.
func TestEvaluatorCronMissedRuns(t *testing.T) {
	hourly := func(id string) state.Cron {
		return state.Cron{ID: id, Schedule: "0 * * * *", Path: "/" + id, Enabled: true, CreatedAt: at("06:30")}
	}
	for _, tc := range []struct {
		name      string
		now       string
		crons     func() []state.Cron
		successes map[string]time.Time
		wantFire  bool
		wantNote  string
	}{
		{name: "never succeeded", now: "12:00", crons: func() []state.Cron { return []state.Cron{hourly("bill")} }, wantFire: true,
			wantNote: "Cron /bill (0 * * * * UTC, bill) missed 5 scheduled times; no successful run on record"},
		{name: "recent success", now: "12:00", crons: func() []state.Cron { return []state.Cron{hourly("bill")} },
			successes: map[string]time.Time{"bill": at("11:00")}},
		{name: "a run inside its grace is not missed yet", now: "12:10", crons: func() []state.Cron { return []state.Cron{hourly("bill")} },
			successes: map[string]time.Time{"bill": at("09:00")}},
		{name: "last success named", now: "12:20", crons: func() []state.Cron { return []state.Cron{hourly("bill")} },
			successes: map[string]time.Time{"bill": at("09:00")}, wantFire: true,
			wantNote: "Cron /bill (0 * * * * UTC, bill) missed 3 scheduled times; last success 2026-11-28 09:00 UTC"},
		{name: "a cron the customer disabled is not late", now: "12:00", crons: func() []state.Cron {
			c := hourly("bill")
			c.Enabled = false
			return []state.Cron{c}
		}},
		{name: "a cron paused after failing runs is late", now: "12:00", crons: func() []state.Cron {
			c := hourly("bill")
			c.SuspendedReason = state.CronSuspendedFailing
			return []state.Cron{c}
		}, wantFire: true, wantNote: "paused after its recent runs all failed"},
		{name: "a stage's cron is not watched", now: "12:00", crons: func() []state.Cron {
			c := hourly("bill")
			c.DeploymentScope = "staging"
			return []state.Cron{c}
		}},
		{name: "a schedule change starts the count again", now: "12:00", crons: func() []state.Cron {
			c := hourly("bill")
			c.ScheduleAnchorAt = at("10:30")
			return []state.Cron{c}
		}},
		{name: "a command cron gets its timeout too", now: "12:00", crons: func() []state.Cron {
			c := hourly("export")
			c.Command, c.CommandTimeoutSeconds = []string{"bin/export", "--all"}, 3600
			return []state.Cron{c}
		}, wantFire: true, wantNote: "Cron bin/export --all (0 * * * * UTC, export) missed 4 scheduled times"},
		{name: "the latest cron of several", now: "12:00", crons: func() []state.Cron {
			late, fine := hourly("late"), hourly("fine")
			return []state.Cron{fine, late}
		}, successes: map[string]time.Time{"fine": at("11:00")}, wantFire: true,
			wantNote: "Cron /late (0 * * * * UTC, late) missed 5 scheduled times"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := state.NewMemStore()
			_, ident := seedFailureRule(t, mem, state.AlertMetricCronMissedRuns, func(r *state.AlertRule) {
				r.Comparison, r.Threshold = state.AlertGte, 3
			})
			store := &cronMissedStore{MemStore: mem, crons: tc.crons(), successes: tc.successes}
			stats, channels := runFailureCountEvaluator(t, statetest.NewMem(store), ident, at(tc.now))
			if fired := stats.Fired == 1 && len(channels.sent) == 1; fired != tc.wantFire {
				t.Fatalf("stats %+v sent %d, want fire %v", stats, len(channels.sent), tc.wantFire)
			}
			if !tc.wantFire {
				return
			}
			notes := channels.sent[0].msg.Notes
			if len(notes) == 0 || !strings.Contains(notes[0], tc.wantNote) {
				t.Fatalf("notes %q, want first containing %q", notes, tc.wantNote)
			}
		})
	}
}

// A cron filter watches only its cron, and a filter whose cron is gone
// degrades the rule.
func TestEvaluatorCronMissedRunsFilter(t *testing.T) {
	mem := state.NewMemStore()
	var watched state.Cron
	rule, ident := seedFailureRule(t, mem, state.AlertMetricCronMissedRuns, func(r *state.AlertRule) {
		c, err := mem.CreateCron(context.Background(), r.AppID, "0 * * * *", "/watched", true)
		if err != nil {
			t.Fatal(err)
		}
		watched = c
		r.Comparison, r.Threshold, r.CronID = state.AlertGte, 3, c.ID
	})
	ctx := context.Background()
	watched.CreatedAt = at("06:30")
	other := state.Cron{ID: "other", AppID: rule.AppID, Schedule: "* * * * *", Path: "/other", Enabled: true, CreatedAt: at("06:30")}
	store := &cronMissedStore{MemStore: mem, crons: []state.Cron{other, watched}, successes: map[string]time.Time{watched.ID: at("11:00")}}
	if stats, _ := runFailureCountEvaluator(t, statetest.NewMem(store), ident, at("12:00")); stats.Fired != 0 {
		t.Fatalf("stats %+v: another cron's misses fired a filtered rule", stats)
	}
	if got, err := mem.AlertRuleByID(ctx, rule.ID); err != nil || got.State == state.AlertStateDegraded {
		t.Fatalf("state %q, %v; want the live cron evaluated", got.State, err)
	}
	if err := mem.DeleteCron(ctx, watched.ID, rule.AppID); err != nil {
		t.Fatal(err)
	}
	if stats, _ := runFailureCountEvaluator(t, statetest.NewMem(store), ident, at("13:00")); stats.Fired != 0 {
		t.Fatalf("stats %+v, want no fire", stats)
	}
	if got, err := mem.AlertRuleByID(ctx, rule.ID); err != nil || got.State != state.AlertStateDegraded {
		t.Fatalf("state %q, %v; want degraded", got.State, err)
	}
}

// The MemStore mirrors alert_rules_cron_missed_runs_chk: production app
// rules, gt or gte, webhook only.
func TestMemStoreCronMissedRunsShape(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*state.AlertRule)
		ok     bool
	}{
		{"gte on an app", func(r *state.AlertRule) { r.Comparison = state.AlertGte }, true},
		{"lt refused", func(r *state.AlertRule) { r.Comparison = state.AlertLt }, false},
		{"stage refused", func(r *state.AlertRule) { r.EnvironmentID = "env-1" }, false},
		{"rollback refused", func(r *state.AlertRule) { r.Action = state.AlertActionRollback }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := state.NewMemStore()
			rule, _ := seedFailureRule(t, mem, state.AlertMetricJobFailures, func(*state.AlertRule) {})
			ctx := context.Background()
			if err := mem.DeleteAlertRule(ctx, rule.ID); err != nil {
				t.Fatal(err)
			}
			rule.ID, rule.Metric = "", state.AlertMetricCronMissedRuns
			tc.mutate(&rule)
			_, err := mem.CreateAlertRule(ctx, rule)
			if (err == nil) != tc.ok {
				t.Fatalf("create err %v, want ok %v", err, tc.ok)
			}
		})
	}
}
