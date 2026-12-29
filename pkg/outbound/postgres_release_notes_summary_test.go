package outbound_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

// A summary that waited behind others is still tried, one that failed its
// tries ends, and one nobody started does not use up the day's limit.
//
// adr: 20261225190000
func TestPostgresReleaseNoteSummaryClaim(t *testing.T) {
	pool, ctx := pgtest.OpenMigrated(t), t.Context()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "summary-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "summary-" + uuid.NewString()[:8], Type: state.AppTypeApp,
		RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, digest := range []string{"sha256:a", "sha256:b"} {
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: digest,
			Status: state.DeployPending, Scope: "default"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	request := func(when string) string {
		t.Helper()
		out, created, err := store.RequestReleaseNoteSummary(ctx, state.ReleaseNoteSummary{AccountID: account.ID, DeploymentID: ids[1], BaselineID: ids[0],
			IntegrationID: uuid.NewString(), Facts: "Commit: x", ReleaseNotesSummary: api.ReleaseNotesSummary{Model: "m"}}, false, 2)
		if err != nil || !created {
			t.Fatalf("%s: request created=%t, %v", when, created, err)
		}
		return out.ID
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(when, want string) {
		t.Helper()
		job, ok, err := backend.ClaimReleaseNoteSummary(ctx)
		if err != nil || ok != (want != "") || job.ID != want {
			t.Fatalf("%s: claimed %q ok=%t, %v; want %q", when, job.ID, ok, err, want)
		}
	}
	code := func(when, want string) {
		t.Helper()
		if got, err := store.LatestReleaseNoteSummary(ctx, ids[1], ids[0], false); err != nil || got.ErrorCode != want {
			t.Fatalf("%s: error code = %q, %v; want %q", when, got.ErrorCode, err, want)
		}
	}
	const age = `UPDATE release_note_summaries SET created_at = created_at - make_interval(mins => $2) WHERE id = $1`

	waited := request("first")
	exec(age, waited, api.ReleaseNotesSummaryExpiryMinutes+1)
	claim("after a long queue", waited)
	claim("while it is leased", "")
	code("while it is leased", "")
	exec(`UPDATE release_note_summaries SET claimed_until = now() - interval '1 second' WHERE id = $1`, waited)
	claim("after its worker died", "")
	code("after its worker died", "release_notes_summary_expired")
	exec(`UPDATE release_note_summaries SET created_at = now() WHERE id = $1`, waited) // Counts today, whatever the hour.

	stuck := request("second")
	exec(age, stuck, api.ReleaseNotesSummaryQueueMinutes+1)
	claim("when no worker ran", "")
	exec(`UPDATE release_note_summaries SET created_at = now() WHERE id = $1`, stuck)
	code("when no worker ran", api.ReleaseNotesSummaryNotStarted)
	claim("a retry", request("third"))
}
