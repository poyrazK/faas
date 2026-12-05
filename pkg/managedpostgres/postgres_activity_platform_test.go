package managedpostgres

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

// A platform boot of a bound app (a snapshot refresh after a node roll)
// explains a start although the boot's instance is dated after it and no
// wake.admitted is written (ADR-20261125231222 amendment 1). A request in the
// same window still wins, and other boot triggers or a boot too long before
// explain nothing.
func TestComputeActivityPGAttributesPlatformBoots(t *testing.T) {
	s, pool, ctx, accountID := postgresStoreFixture(t)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	database := postgresReadyDatabase(t, s, accountID, "plat-"+uuid.NewString()[:8], base.Add(-time.Hour))
	app, err := state.NewPgStore(pool).CreateApp(ctx, state.App{AccountID: accountID, Slug: "plat-" + uuid.NewString()[:8], MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveBinding(ctx, testBinding(accountID, database.ID, app.ID, uuid.NewString(), base.Add(-10*time.Minute))); err != nil {
		t.Fatal(err)
	}
	event := func(kind string, at time.Time, data string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO events(at,actor,kind,data) VALUES($1,'test',$2,jsonb_build_object('app_id',$3::text) || $4::jsonb)`,
			at, kind, app.ID, data); err != nil {
			t.Fatal(err)
		}
	}
	at := func(minutes int) time.Time { return base.Add(time.Duration(minutes) * time.Minute) }
	event("wake.boot_started", at(0).Add(-2*time.Second), `{"trigger":"platform.snapshot_refresh"}`)
	event("wake.boot_started", at(10).Add(-2*time.Second), `{"trigger":"platform.snapshot_refresh"}`)
	event("wake.admitted", at(10).Add(-1*time.Second), `{"request_id":"req-1"}`)
	event("wake.boot_started", at(20).Add(-2*time.Second), `{"trigger":"gateway"}`)
	event("wake.boot_started", at(30).Add(-45*time.Second), `{"trigger":"platform.snapshot_refresh"}`)

	events := []ComputeEvent{
		{OperationID: "op-1", Kind: ComputeEventStart, At: at(0)},
		{OperationID: "op-2", Kind: ComputeEventStart, At: at(10)},
		{OperationID: "op-3", Kind: ComputeEventStart, At: at(20)},
		{OperationID: "op-4", Kind: ComputeEventStart, At: at(30)},
	}
	if n, err := s.RecordComputeEvents(ctx, database.ID, events); err != nil || n != 4 {
		t.Fatalf("recorded %d, %v; want 4", n, err)
	}
	starts, err := s.ComputeStarts(ctx, database.ID, at(-1), 100)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ id, cause, app, detail string }{
		{"op-4", CauseExternal, "", ""}, // a boot 45 s before did not connect
		{"op-3", CauseExternal, "", ""}, // only platform.* triggers are Gregale's
		{"op-2", CauseRequest, app.ID, ""},
		{"op-1", CausePlatform, app.ID, "snapshot_refresh"},
	}
	if len(starts) != len(want) {
		t.Fatalf("starts = %+v", starts)
	}
	for i, w := range want {
		if got := starts[i]; got.OperationID != w.id || got.Cause != w.cause || got.AppID != w.app || got.Detail != w.detail {
			t.Fatalf("start %d = %+v, want %+v", i, got, w)
		}
	}
}
