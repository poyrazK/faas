package managedpostgres

// adr: 20261203140817

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

// The Postgres store enforces the live-login limit per app in SQL, moves
// logins through revocation, and lists what the reaper must drop.
func TestPostgresLocalLoginStore(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	app, err := state.NewPgStore(pool).CreateApp(ctx, state.App{AccountID: accountID, Slug: "dev-local-" + uuid.NewString()[:8], Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	login := func(id string, created time.Time) LocalLogin {
		return LocalLogin{ID: id, AccountID: accountID, DatabaseID: uuid.NewString(), AppID: app.ID, WorkspaceID: "ws-1",
			State: LocalLoginIssuing, ExpiresAt: created.Add(time.Hour), RetryAt: created, CreatedAt: created}
	}
	first, second, third := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, id := range []string{first, second} {
		if ok, err := store.InsertLocalLogin(ctx, login(id, now), 2); err != nil || !ok {
			t.Fatalf("insert %s: %v %v", id, ok, err)
		}
	}
	if ok, err := store.InsertLocalLogin(ctx, login(third, now), 2); err != nil || ok {
		t.Fatalf("insert past the limit: %v %v", ok, err)
	}
	if err := store.OpenLocalLogin(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := store.OpenLocalLogin(ctx, first); err == nil {
		t.Fatal("opened an open login twice")
	}
	revoking, err := store.RequestLocalLoginRevoke(ctx, accountID, first, now)
	if err != nil || revoking.State != LocalLoginRevoking {
		t.Fatalf("request revoke: %+v %v", revoking, err)
	}
	if _, err := store.RequestLocalLoginRevoke(ctx, uuid.NewString(), first, now); err == nil {
		t.Fatal("another account requested the revoke")
	}
	due, err := store.DueLocalLogins(ctx, now, now.Add(-10*time.Minute), 10)
	if err != nil || len(due) != 1 || due[0].ID != first {
		t.Fatalf("due = %+v %v, want only the revoking login", due, err)
	}
	if err := store.MarkLocalLoginRevoked(ctx, first, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.InsertLocalLogin(ctx, login(third, now), 2); err != nil || !ok {
		t.Fatalf("insert after a revoke: %v %v", ok, err)
	}
	// The abandoned issuing login and the app-wide revoke.
	due, err = store.DueLocalLogins(ctx, now.Add(time.Minute), now, 10)
	if err != nil || len(due) != 2 {
		t.Fatalf("due issuing = %+v %v, want the two issuing logins", due, err)
	}
	if err := store.RequestAppLocalLoginRevokes(ctx, accountID, app.ID, now); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetLocalLogin(ctx, accountID, third)
	if err != nil || got.State != LocalLoginRevoking {
		t.Fatalf("after app revoke: %+v %v", got, err)
	}
	if err := store.RetryLocalLogin(ctx, third, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if due, _ := store.DueLocalLogins(ctx, now.Add(time.Minute), now, 10); len(due) != 1 || due[0].ID != second {
		t.Fatalf("due after a retry delay = %+v, want only %s", due, second)
	}
}
