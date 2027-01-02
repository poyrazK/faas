//go:build !no_pg

// adr: 20270101182500
package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPg_AnalyticsImports(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, _, _ := seedLiveDeploy(t, s, ctx)
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct, Slug: "imports"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := s.ProjectEnvironmentBySlug(ctx, acct, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	start := state.AnalyticsImportStart{Scope: state.FeatureFlagScope{AccountID: acct, ProjectID: project.ID, EnvironmentID: env.ID},
		Fingerprint: strings.Repeat("a", 64), Settings: strings.Repeat("b", 64), Name: "events.jsonl",
		From: now.AddDate(0, 0, -30), Until: now, Now: now, ForgetBefore: now.AddDate(0, 0, -90), MaxImports: 1}
	imp, err := s.StartAnalyticsImport(ctx, start)
	if err != nil || imp.Status != state.AnalyticsImportRunning || !imp.From.Equal(start.From) {
		t.Fatalf("start = %+v %v", imp, err)
	}
	if again, err := s.StartAnalyticsImport(ctx, start); err != nil || again.ID != imp.ID {
		t.Fatalf("start again = %+v %v; want the same import", again, err)
	}
	other := start
	other.Settings = strings.Repeat("c", 64)
	if _, err := s.StartAnalyticsImport(ctx, other); !errors.Is(err, state.ErrAnalyticsImportSettings) {
		t.Fatalf("other settings: %v", err)
	}
	other.Fingerprint = strings.Repeat("d", 64)
	if _, err := s.StartAnalyticsImport(ctx, other); !errors.Is(err, state.ErrAnalyticsImportLimit) {
		t.Fatalf("past the limit: %v", err)
	}

	ev := func(name, subject string) state.FlagConversionEvent {
		return state.FlagConversionEvent{Name: name, Subject: subject, At: now.AddDate(0, 0, -3), Properties: map[string]string{"path": "/"}}
	}
	batch := state.AnalyticsImportBatch{Scope: start.Scope, ImportID: imp.ID, Seq: 0, Quota: 3, MaxNames: 10, MaxPropertyKeys: 10, Now: now, Invalid: 1,
		Events: []state.FlagConversionEvent{ev("signup", "u1"), ev("signup", "u2"), ev("signup", "")}}
	res, err := s.AddAnalyticsImportBatch(ctx, batch)
	if err != nil || res.Accepted != 2 || res.DroppedUnknownCustomer != 1 || res.Import.NextSeq != 1 || res.Import.Dropped != 2 {
		t.Fatalf("batch = %+v %v", res, err)
	}
	if res, err = s.AddAnalyticsImportBatch(ctx, batch); err != nil || !res.Replayed || res.Import.Accepted != 2 {
		t.Fatalf("replay = %+v %v", res, err)
	}
	batch.Seq = 2
	if _, err := s.AddAnalyticsImportBatch(ctx, batch); !errors.Is(err, state.ErrAnalyticsImportSequence) {
		t.Fatalf("gap: %v", err)
	}
	batch.Seq = 1
	if _, err := s.AddAnalyticsImportBatch(ctx, batch); !errors.Is(err, state.ErrAnalyticsImportQuota) {
		t.Fatalf("past the allowance: %v", err)
	}
	batch.Events, batch.Last = batch.Events[:1], true
	if res, err = s.AddAnalyticsImportBatch(ctx, batch); err != nil || res.Import.Status != state.AnalyticsImportComplete || res.Import.CompletedAt == nil || res.Import.Accepted != 3 {
		t.Fatalf("last = %+v %v", res, err)
	}
	batch.Seq = 2
	if _, err := s.AddAnalyticsImportBatch(ctx, batch); !errors.Is(err, state.ErrAnalyticsImportState) {
		t.Fatalf("after the last: %v", err)
	}
	if used, err := s.AnalyticsImportUsage(ctx, acct, now); err != nil || used != 3 {
		t.Fatalf("usage = %d %v", used, err)
	}

	// Reports count imported events; experiments and cohorts do not.
	match := state.AnalyticsMatch{EnvironmentID: env.ID, Name: "signup", From: start.From, Until: now}
	for unit, want := range map[string]int{state.AnalyticsUnitSubject: 2, state.AnalyticsUnitExposureSubject: 0} {
		if got, err := s.AnalyticsEntries(ctx, match, unit, 10); err != nil || len(got) != want {
			t.Fatalf("%s entries = %d %v; want %d", unit, len(got), err, want)
		}
	}
	var conversions, live int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM flag_conversion_daily WHERE environment_id = $1),
		(SELECT COALESCE(sum(accepted), 0) FROM flag_event_usage WHERE account_id = $2)`, env.ID, acct).Scan(&conversions, &live); err != nil || conversions != 0 || live != 0 {
		t.Fatalf("conversions, live usage = %d %d %v; want none", conversions, live, err)
	}

	if n, done, err := s.DeleteAnalyticsImport(ctx, env.ID, imp.ID, 2); err != nil || n != 2 || done {
		t.Fatalf("undo = %d %t %v", n, done, err)
	}
	if _, err := s.StartAnalyticsImport(ctx, start); !errors.Is(err, state.ErrAnalyticsImportState) {
		t.Fatalf("start while deleting: %v", err)
	}
	// It took one of its events from the next month's allowance.
	if _, err := pool.Exec(ctx, `UPDATE analytics_import_months SET accepted = 2 WHERE import_id = $1`, imp.ID); err != nil {
		t.Fatal(err)
	}
	next := now.AddDate(0, 0, 35)
	if _, err := pool.Exec(ctx, `INSERT INTO analytics_import_months VALUES ($1, date_trunc('month', $2::timestamptz AT TIME ZONE 'UTC'), 1)`, imp.ID, next); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE analytics_import_usage SET accepted = 2 WHERE account_id = $1`, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO analytics_import_usage VALUES ($1, date_trunc('month', $2::timestamptz AT TIME ZONE 'UTC'), 5)`, acct, next); err != nil {
		t.Fatal(err)
	}
	if n, done, err := s.DeleteAnalyticsImport(ctx, env.ID, imp.ID, 2); err != nil || n != 1 || !done {
		t.Fatalf("undo the rest = %d %t %v", n, done, err)
	}
	if used, err := s.AnalyticsImportUsage(ctx, acct, now); err != nil || used != 0 {
		t.Fatalf("usage after undo = %d %v", used, err)
	}
	if used, err := s.AnalyticsImportUsage(ctx, acct, next); err != nil || used != 4 {
		t.Fatalf("next month's usage after undo = %d %v; want only its own event back", used, err)
	}
	if _, _, err := s.DeleteAnalyticsImport(ctx, env.ID, imp.ID, 2); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("undo twice: %v", err)
	}
	if list, err := s.ListAnalyticsImports(ctx, env.ID); err != nil || len(list) != 0 {
		t.Fatalf("list = %+v %v", list, err)
	}
}

func TestPg_AnalyticsImportFreesItsNames(t *testing.T) {
	pg, _, ctx := pgStoreWithPool(t)
	acct, _, _ := seedLiveDeploy(t, pg, ctx)
	project, err := pg.CreateProject(ctx, state.Project{AccountID: acct, Slug: "import-names"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := pg.ProjectEnvironmentBySlug(ctx, acct, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	scope := state.FeatureFlagScope{AccountID: acct, ProjectID: project.ID, EnvironmentID: env.ID}
	testAnalyticsImportFreesItsNames(t, pg, scope)
}

func TestMem_AnalyticsImportFreesItsNames(t *testing.T) {
	testAnalyticsImportFreesItsNames(t, state.NewMemStore(), state.FeatureFlagScope{AccountID: "acct", ProjectID: "project", EnvironmentID: "env"})
}

// testAnalyticsImportFreesItsNames: an undo frees the names nothing else
// uses: not a registered one, nor one another import still has events of.
func testAnalyticsImportFreesItsNames(t *testing.T, s interface {
	state.AnalyticsImportStore
	state.AnalyticsNameStore
}, scope state.FeatureFlagScope) {
	t.Helper()
	ctx, now := t.Context(), time.Now().UTC()
	names := func(want string) {
		t.Helper()
		events, _, err := s.AnalyticsRegisteredNames(ctx, scope.EnvironmentID)
		if got := strings.Join(events, " "); err != nil || got != want {
			t.Fatalf("names = %q %v; want %q", got, err, want)
		}
	}
	register := func(name string) {
		t.Helper()
		if err := s.RegisterAnalyticsNames(ctx, state.AnalyticsNameRegistration{Scope: scope, Events: []string{name}, MaxNames: 10, MaxPropertyKeys: 10}); err != nil {
			t.Fatal(err)
		}
	}
	add := func(fingerprint string, events ...string) string {
		t.Helper()
		imp, err := s.StartAnalyticsImport(ctx, state.AnalyticsImportStart{Scope: scope, Fingerprint: strings.Repeat(fingerprint, 64), Settings: strings.Repeat("b", 64),
			Name: "f", From: now.AddDate(0, 0, -30), Until: now, Now: now, ForgetBefore: now.AddDate(0, 0, -90), MaxImports: 5})
		if err != nil {
			t.Fatal(err)
		}
		batch := state.AnalyticsImportBatch{Scope: scope, ImportID: imp.ID, Quota: 100, MaxNames: 10, MaxPropertyKeys: 10, Now: now, Last: true}
		for _, name := range events {
			batch.Events = append(batch.Events, state.FlagConversionEvent{Name: name, Subject: "u1", At: now.AddDate(0, 0, -3)})
		}
		if res, err := s.AddAnalyticsImportBatch(ctx, batch); err != nil || res.Accepted != len(events) {
			t.Fatalf("batch = %+v %v", res, err)
		}
		return imp.ID
	}
	undo := func(id string) {
		t.Helper()
		if _, done, err := s.DeleteAnalyticsImport(ctx, scope.EnvironmentID, id, 100); err != nil || !done {
			t.Fatalf("undo = %t %v", done, err)
		}
	}
	register("before")
	first := add("1", "before", "after", "only_first", "shared")
	register("after")
	second := add("2", "shared")
	names("after before only_first shared")
	undo(first)
	names("after before shared")
	undo(second)
	names("after before")
}
