package state_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

type historyStore interface {
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateApp(context.Context, state.App) (state.App, error)
	CreateDeployment(context.Context, state.Deployment) (state.Deployment, error)
	UpdateDeploymentStatus(context.Context, string, state.DeploymentStatus, string) error
	ClearDeployment(context.Context, string, string) error
	state.DeploymentHistoryStore
	state.VisibleAccountDeploymentHistoryStore
}

func TestMemDeploymentHistoryTies(t *testing.T) {
	exerciseDeploymentHistoryTies(t, state.NewMemStore(), nil)
}

func exerciseDeploymentHistoryTies(t *testing.T, s historyStore, setTime func(string, time.Time)) {
	t.Helper()
	ctx := t.Context()
	account, err := s.CreateAccount(ctx, "history-ties@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	create := func(slug string) state.App {
		a, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b := create("ties-one"), create("ties-two")
	stamp := time.Date(2026, 11, 7, 10, 0, 0, 123456000, time.UTC)
	var app, all []state.Deployment
	for i, owner := range []string{a.ID, b.ID, a.ID, b.ID, a.ID, a.ID, a.ID} {
		at := stamp
		if i == 0 {
			at = at.Add(time.Microsecond)
		}
		if i == 6 {
			at = at.Add(-time.Microsecond)
		}
		d, err := s.CreateDeployment(ctx, state.Deployment{AppID: owner, ImageDigest: fmt.Sprintf("sha256:%064x", i+1), Kind: state.DeploymentKindImage, Status: state.DeployBuilding, CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		if setTime != nil {
			setTime(d.ID, at)
		}
		d.CreatedAt = at
		if owner == a.ID {
			app = append(app, d)
		}
		all = append(all, d)
	}
	check := func(scope string, want []state.Deployment, id string, read func(context.Context, string, cursor.Key, int) ([]state.Deployment, error)) {
		t.Helper()
		slices.SortFunc(want, func(a, b state.Deployment) int {
			if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
				return c
			}
			return strings.Compare(b.ID, a.ID)
		})
		for _, limit := range []int{1, 2, 3, 7} {
			var before cursor.Key
			i := 0
			for {
				rows, err := read(ctx, id, before, limit)
				if err != nil || len(rows) > limit {
					t.Fatalf("%s page length %d: %v", scope, len(rows), err)
				}
				for _, row := range rows {
					if i >= len(want) || row.ID != want[i].ID || !row.CreatedAt.Equal(want[i].CreatedAt) {
						t.Fatalf("%s limit %d: unexpected row %d (%s)", scope, limit, i, row.ID)
					}
					before = cursor.Key{CreatedAt: row.CreatedAt, ID: row.ID}
					i++
				}
				if len(rows) < limit {
					break
				}
			}
			if i != len(want) {
				t.Fatalf("%s limit %d: got %d, want %d", scope, limit, i, len(want))
			}
		}
		rows, err := read(ctx, id, cursor.Key{CreatedAt: stamp}, 10)
		if err != nil || len(rows) != 1 || !rows[0].CreatedAt.Before(stamp) {
			t.Fatalf("legacy %s timestamp: %d rows, %v", scope, len(rows), err)
		}
		// Only the first row is at the following microsecond. All ties at
		// stamp precede this cutoff, regardless of the optional ID.
		for _, tie := range []string{"", want[len(want)-1].ID} {
			key := cursor.Key{CreatedAt: stamp.Add(789 * time.Nanosecond), ID: tie}
			rows, err := read(ctx, id, key, 10)
			if err != nil || len(rows) != len(want)-1 {
				t.Fatalf("%s between microseconds: %d rows, %v", scope, len(rows), err)
			}
			for i, row := range rows {
				if row.ID != want[i+1].ID {
					t.Fatalf("%s between microseconds: unexpected row %d (%s)", scope, i, row.ID)
				}
			}
		}
	}
	check("app", app, a.ID, s.ListAppDeploymentPage)
	check("account", all, account.ID, s.ListAccountDeploymentPage)
	check("visible account", app, account.ID, func(ctx context.Context, id string, before cursor.Key, limit int) ([]state.Deployment, error) {
		return s.ListVisibleAccountDeploymentPage(ctx, id, []string{a.ID}, before, limit)
	})
	for _, ids := range [][]string{nil, {}} {
		rows, err := s.ListVisibleAccountDeploymentPage(ctx, account.ID, ids, cursor.Key{}, 1)
		if err != nil || len(rows) != 0 {
			t.Fatalf("empty app selection: got %d deployments, %v", len(rows), err)
		}
	}
}

func TestMemDeploymentHistorySnapshot(t *testing.T) {
	s := state.NewMemStore()
	ctx := t.Context()
	acct, app := snapshotOwner(t, s)
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	create := func(id string, stamp time.Time) string {
		d, err := s.CreateDeployment(ctx, state.Deployment{ID: strings.Repeat(id, 32), AppID: app, ImageDigest: "sha256:" + strings.Repeat("b", 64), Kind: state.DeploymentKindImage, Status: state.DeployBuilding, CreatedAt: stamp})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	first, last := create("f", at), create("b", at)
	exerciseHistorySnapshot(t, s, acct, app, first, last, func() {
		create("c", at) // tie below the first boundary
		create("a", at.Add(-time.Hour))
		create("d", at.Add(time.Hour))
	})
}

func snapshotOwner(t *testing.T, s historyStore) (string, string) {
	t.Helper()
	account, err := s.CreateAccount(t.Context(), "history-snapshot@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(t.Context(), state.App{AccountID: account.ID, Slug: "history-snapshot", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	return account.ID, app.ID
}

func exerciseHistorySnapshot(t *testing.T, s interface {
	historyStore
	state.DeploymentSnapshotStore
}, account, app, first, last string, insert func()) {
	t.Helper()
	ctx := t.Context()
	reader, token, err := s.DeploymentHistorySnapshot(ctx, "")
	if err != nil || token == "" {
		t.Fatalf("capture snapshot: %v", err)
	}
	rows, err := reader.ListAppDeploymentPage(ctx, app, cursor.Key{}, 1)
	if err != nil || len(rows) != 1 || rows[0].ID != first {
		t.Fatalf("initial page: %d rows, %v", len(rows), err)
	}
	before := cursor.Key{CreatedAt: rows[0].CreatedAt, ID: first}
	insert()
	if err := s.UpdateDeploymentStatus(ctx, last, state.DeployFailed, "changed after capture"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		resumed, echoed, err := s.DeploymentHistorySnapshot(ctx, token)
		if err != nil || echoed != token {
			t.Fatalf("resume: %v", err)
		}
		check := func(rows []state.Deployment, err error) {
			t.Helper()
			if err != nil || len(rows) != 1 || rows[0].ID != last || rows[0].Status != state.DeployFailed {
				t.Fatalf("expected only the updated original deployment, got %d rows, %v", len(rows), err)
			}
		}
		check(resumed.ListAppDeploymentPage(ctx, app, before, 10))
		check(resumed.ListAccountDeploymentPage(ctx, account, before, 10))
		scoped, ok := resumed.(state.VisibleAccountDeploymentHistoryStore)
		if !ok {
			t.Fatal("snapshot lost account visibility filtering")
		}
		check(scoped.ListVisibleAccountDeploymentPage(ctx, account, []string{app}, before, 10))
	}
	fresh, _, err := s.DeploymentHistorySnapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	all, err := fresh.ListAccountDeploymentPage(ctx, account, cursor.Key{}, 10)
	if err != nil || len(all) != 5 {
		t.Fatalf("fresh history: got %d rows, want 5, %v", len(all), err)
	}
}

func TestMemDeploymentCommitHistory(t *testing.T) {
	exerciseDeploymentCommitHistory(t, state.NewMemStore(), nil)
}

func exerciseDeploymentCommitHistory(t *testing.T, s interface {
	historyStore
	state.DeploymentSnapshotStore
	state.DeploymentCommitHistoryStore
}, setTime func(string, time.Time)) {
	t.Helper()
	ctx := t.Context()
	owner, app := snapshotOwner(t, s)
	other, err := s.CreateApp(ctx, state.App{AccountID: owner, Slug: "other-history", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	sha := strings.Repeat("c", 40)
	create := func(appID, commit string, stamp time.Time) string {
		t.Helper()
		d, err := s.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64), Status: state.DeployBuilding, CreatedAt: stamp, CommitSHA: commit})
		if err != nil {
			t.Fatal(err)
		}
		if setTime != nil {
			setTime(d.ID, stamp)
		}
		return d.ID
	}
	create(other.ID, sha, at.Add(3*time.Second))
	for _, commit := range []string{sha[:39] + "d", "", sha[:7], sha + "a"} {
		create(app, commit, at.Add(2*time.Second))
	}
	want := []string{create(app, sha, at), create(app, sha, at), create(app, sha, at)}
	slices.Sort(want)
	slices.Reverse(want)
	want = append(want, create(app, sha, at.Add(-time.Second)))
	_, token, err := s.DeploymentHistorySnapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	create(app, sha, at.Add(-time.Minute))
	reader, _, err := s.DeploymentHistorySnapshot(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	pinned := reader.(state.DeploymentCommitHistoryStore)
	var got []string
	var before cursor.Key
	for range 2 {
		rows, err := pinned.ListAppDeploymentCommitPage(ctx, app, sha, before, 2)
		if err != nil || len(rows) != 2 {
			t.Fatalf("expected two matches, got %d, %v", len(rows), err)
		}
		for _, row := range rows {
			if row.AppID != app || row.CommitSHA != sha {
				t.Fatal("unexpected app or commit")
			}
			got = append(got, row.ID)
			before = cursor.Key{CreatedAt: row.CreatedAt, ID: row.ID}
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if rows, err := pinned.ListAppDeploymentCommitPage(ctx, app, sha, before, 2); err != nil || len(rows) != 0 {
		t.Fatalf("late insert leaked: %d, %v", len(rows), err)
	}
	if rows, err := pinned.ListAppDeploymentCommitPage(ctx, app, sha, cursor.Key{CreatedAt: at}, 10); err != nil || len(rows) != 1 || rows[0].ID != want[3] {
		t.Fatalf("legacy cutoff: %d, %v", len(rows), err)
	}
	if rows, err := s.ListAppDeploymentCommitPage(ctx, app, sha, cursor.Key{}, 10); err != nil || len(rows) != 5 {
		t.Fatalf("fresh history: %d, %v", len(rows), err)
	}
}

func TestMemDeploymentHistoryFilters(t *testing.T) {
	exerciseDeploymentHistoryFilters(t, state.NewMemStore(), nil)
}

func exerciseDeploymentHistoryFilters(t *testing.T, s interface {
	historyStore
	state.DeploymentSnapshotStore
	state.FilteredDeploymentHistoryStore
}, setStatus func(string, state.DeploymentStatus)) {
	t.Helper()
	ctx := t.Context()
	account, app := snapshotOwner(t, s)
	at := time.Date(2026, 12, 1, 12, 0, 0, 123456000, time.UTC)
	end := at.Add(2 * time.Microsecond)
	sha := strings.Repeat("a", 40)
	insert := func(scope, commit string, status state.DeploymentStatus, stamp time.Time) string {
		t.Helper()
		d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("a", 64), Status: status, CreatedAt: stamp, CommitSHA: commit, Scope: scope})
		if err != nil {
			t.Fatal(err)
		}
		if setStatus != nil {
			// The PostgreSQL insert always starts pending.
			setStatus(d.ID, status)
		}
		return d.ID
	}
	failed := func(stamp time.Time) string { return insert("production", sha, state.DeployFailed, stamp) }
	first := failed(end)
	last := failed(at)
	mid := at.Add(time.Microsecond)
	ties := []string{failed(mid), failed(mid)}
	slices.Sort(ties)
	failed(at.Add(-time.Microsecond))
	failed(end.Add(time.Microsecond))
	legacy := insert("", sha, state.DeployFailed, mid)
	insert("staging", sha, state.DeployFailed, mid)
	insert("production", sha, state.DeployBuilding, mid)
	insert("production", strings.Repeat("b", 40), state.DeployFailed, mid)
	h, _, err := s.DeploymentHistorySnapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	pinned := h.(state.FilteredDeploymentHistoryStore)
	failed(mid)
	f := api.DeploymentHistoryFilter{Status: "failed", Environment: "production", CommitSHA: sha, Since: at, Until: end}
	var key cursor.Key
	for _, id := range []string{first, ties[1], ties[0], last} {
		rows, err := pinned.ListFilteredAppDeploymentPage(ctx, app, f, key, 1)
		if err != nil || len(rows) != 1 || rows[0].ID != id {
			t.Fatalf("expected %s, got %d rows, %v", id, len(rows), err)
		}
		key = cursor.Key{CreatedAt: rows[0].CreatedAt, ID: rows[0].ID}
	}
	if rows, err := pinned.ListFilteredAppDeploymentPage(ctx, app, f, key, 1); err != nil || len(rows) != 0 {
		t.Fatalf("terminal page: %d, %v", len(rows), err)
	}
	// Clearing is live even though the insert set is pinned. The next
	// visible match must fill the page, including at a one-row limit.
	if err := s.ClearDeployment(ctx, first, "history-test"); err != nil {
		t.Fatal(err)
	}
	before := cursor.Key{CreatedAt: end.Add(time.Microsecond)}
	for _, reader := range []state.DeploymentHistoryStore{s, h} {
		check := func(rows []state.Deployment, err error) {
			t.Helper()
			if err != nil || len(rows) != 1 || !rows[0].CreatedAt.Equal(mid) {
				t.Fatalf("expected a visible row at %s after clear, got %d rows, %v", mid, len(rows), err)
			}
		}
		check(reader.ListAccountDeploymentPage(ctx, account, before, 1))
		check(reader.ListAppDeploymentPage(ctx, app, before, 1))
		check(reader.(state.FilteredDeploymentHistoryStore).ListFilteredAppDeploymentPage(ctx, app, f, before, 1))
	}
	f.Since, f.Until = at.Add(time.Nanosecond), end.Add(-time.Nanosecond)
	if rows, err := s.ListFilteredAppDeploymentPage(ctx, app, f, cursor.Key{}, 10); err != nil || len(rows) != 3 {
		t.Fatalf("sub-microsecond bounds: %d, %v", len(rows), err)
	}
	f = api.DeploymentHistoryFilter{Environment: api.DefaultEnvScope}
	if rows, err := s.ListFilteredAppDeploymentPage(ctx, app, f, cursor.Key{}, 10); err != nil || len(rows) != 1 || rows[0].ID != legacy {
		t.Fatalf("default scope: %d, %v", len(rows), err)
	}
}
