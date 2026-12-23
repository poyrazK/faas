package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 — status reads an app's maintenance windows of any
// scope that overlap the span, a cancelled one only up to its cancellation.
func TestListAPIStatusMaintenance(t *testing.T) {
	check := func(t *testing.T, s state.Store) {
		ctx := t.Context()
		account, err := s.CreateAccount(ctx, "status-maint@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "status-maint", Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		other, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "status-maint-other", Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Truncate(time.Second)
		windows := s.(state.MCPReadinessMaintenanceStore)
		create := func(appID, scope string, start, end time.Time) api.MCPReadinessMaintenanceWindow {
			t.Helper()
			w, err := windows.CreateMCPReadinessMaintenance(ctx, account.ID, appID, api.CreateMCPReadinessMaintenanceRequest{Scope: scope, StartsAt: start, EndsAt: end, Reason: "planned upgrade"}, at)
			if err != nil {
				t.Fatal(err)
			}
			return w
		}
		create(app.ID, "production", at.Add(time.Hour), at.Add(2*time.Hour))
		cut := create(app.ID, "staging", at.Add(3*time.Hour), at.Add(6*time.Hour))
		never := create(app.ID, "production", at.Add(8*time.Hour), at.Add(9*time.Hour))
		create(other.ID, "production", at.Add(time.Hour), at.Add(2*time.Hour))
		create(app.ID, "production", at.Add(30*time.Hour), at.Add(31*time.Hour)) // after the span
		if _, err := windows.CancelMCPReadinessMaintenance(ctx, account.ID, app.ID, cut.ID, "done early", at.Add(4*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := windows.CancelMCPReadinessMaintenance(ctx, account.ID, app.ID, never.ID, "not needed", at.Add(5*time.Hour)); err != nil {
			t.Fatal(err)
		}
		got, err := s.(state.APIStatusMaintenanceStore).ListAPIStatusMaintenance(ctx, app.ID, at, at.Add(24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		want := []state.APIStatusMaintenance{
			{Start: at.Add(time.Hour), End: at.Add(2 * time.Hour)},
			{Start: at.Add(3 * time.Hour), End: at.Add(4 * time.Hour)},
		}
		if len(got) != len(want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		for i := range want {
			if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
				t.Fatalf("span %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	}
	t.Run("memory", func(t *testing.T) { check(t, state.NewMemStore()) })
	t.Run("postgres", func(t *testing.T) { check(t, state.NewPgStore(pgtest.OpenMigrated(t))) })
}
