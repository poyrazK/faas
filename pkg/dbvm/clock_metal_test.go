//go:build metal && linux

package dbvm

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

// adr: 1027 — a database VM has no network and so no NTP. PostgreSQL's
// commit times decide where a point-in-time restore stops, so the guest's
// clock must match its host's from the first commit and stay matched.
func TestMetalDatabaseClockFollowsTheHost(t *testing.T) {
	env := loadMetalEnv(t)
	rt := metalNodeRuntime(t, env, "a", &fakeLeaser{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	id := "5c9e1a7b-5d2f-4e8a-b6c4-9f0e1d2c3b4a"
	_ = rt.DeleteVolume(ctx, id)
	if err := rt.CreateVolume(ctx, id, 1<<30); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Stop(context.Background(), id); _ = rt.DeleteVolume(context.Background(), id) })
	if err := rt.Start(ctx, BootRequest{ID: id, Major: 17, VcpuCount: 1, MemSizeMiB: 384}); err != nil {
		t.Fatal(err)
	}
	if resp, err := rt.Control(ctx, id, dbguest.Request{Op: dbguest.OpBootstrap}); err != nil || resp.Error != "" {
		t.Fatalf("bootstrap: %+v %v", resp, err)
	}
	if _, err := rt.WaitState(ctx, id, dbguest.StateReady); err != nil {
		t.Fatal(err)
	}
	password := hex.EncodeToString([]byte("clock-metal-test-password-------"))
	createAppRole(t, func(req dbguest.Request) (dbguest.Response, error) { return rt.Control(ctx, id, req) }, password)
	conn := connectRuntime(ctx, t, rt, id, password)
	defer func() { _ = conn.Close(ctx) }()

	const tolerance = 5 * time.Millisecond
	boot := clockSkew(ctx, t, conn)
	// Longer than the guest's 30 s alignment, so one correction has run.
	time.Sleep(40 * time.Second)
	later := clockSkew(ctx, t, conn)
	t.Logf("database clock minus host clock: %v after boot, %v after 40 s", boot, later)
	if boot.Abs() > tolerance || later.Abs() > tolerance {
		t.Fatalf("database clock is off its host's by %v, then %v; want within %v", boot, later, tolerance)
	}
}

// clockSkew is the database's clock minus the host's, from the quickest of
// several round trips.
func clockSkew(ctx context.Context, t *testing.T, conn *pgx.Conn) time.Duration {
	t.Helper()
	best, skew := time.Hour, time.Duration(0)
	for range 20 {
		var guest time.Time
		asked := time.Now()
		if err := conn.QueryRow(ctx, "select clock_timestamp()").Scan(&guest); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(asked); took < best {
			best, skew = took, guest.Sub(asked.Add(took/2))
		}
	}
	return skew
}
