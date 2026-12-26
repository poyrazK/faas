//go:build !no_pg

package state_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261225190000
func TestReleaseNoteSummaries(t *testing.T) {
	pg, ctx, pool := pgWithPool(t)
	mem := state.NewMemStore()
	for name, s := range map[string]contractTestStore{"mem": mem, "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "notes-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "notes-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, digest := range []string{"sha256:a", "sha256:b"} {
				d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: digest,
					Status: state.DeployPending, Scope: "default"})
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, d.ID)
			}
			if _, err := s.LatestReleaseNoteSummary(ctx, ids[1], ids[0], false); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("before any request: %v", err)
			}
			in := state.ReleaseNoteSummary{AccountID: account.ID, DeploymentID: ids[1], BaselineID: ids[0], IntegrationID: uuid.NewString(),
				Facts: "Commit: x", ReleaseNotesSummary: api.ReleaseNotesSummary{Model: "m"}}
			first, created, err := s.RequestReleaseNoteSummary(ctx, in, false, 1)
			if err != nil || !created || first.State != api.ReleaseNotesSummaryWriting || first.Facts != "Commit: x" || first.FinishedAt != nil {
				t.Fatalf("first request = %+v created=%t, %v", first, created, err)
			}
			again, created, err := s.RequestReleaseNoteSummary(ctx, in, true, 1)
			if err != nil || created || again.ID != first.ID {
				t.Fatalf("while one is written = %+v created=%t, %v", again, created, err)
			}
			if got, err := s.LatestReleaseNoteSummary(ctx, ids[1], ids[0], false); err != nil || got.ID != first.ID {
				t.Fatalf("latest = %+v, %v", got, err)
			}
			other := in
			other.DeploymentID, other.BaselineID = ids[0], ids[1]
			if _, _, err := s.RequestReleaseNoteSummary(ctx, other, false, 1); !errors.Is(err, state.ErrReleaseNoteSummaryLimit) {
				t.Fatalf("over the day's limit: %v", err)
			}
			if name != "pg" {
				return
			}
			if _, err := pool.Exec(ctx, `UPDATE release_note_summaries SET status='ready', summary='Done.', facts='', finished_at=now() WHERE id=$1`, first.ID); err != nil {
				t.Fatal(err)
			}
			if got, created, err := s.RequestReleaseNoteSummary(ctx, in, false, 9); err != nil || created || got.Text != "Done." || got.FinishedAt == nil {
				t.Fatalf("a ready summary = %+v created=%t, %v", got, created, err)
			}
			second, created, err := s.RequestReleaseNoteSummary(ctx, in, true, 9)
			if err != nil || !created || second.ID == first.ID {
				t.Fatalf("regenerate = %+v created=%t, %v", second, created, err)
			}
			finished := func(when string) {
				t.Helper()
				if got, err := s.LatestReleaseNoteSummary(ctx, ids[1], ids[0], true); err != nil || got.ID != first.ID {
					t.Fatalf("%s the notes show %+v, %v; want the finished summary", when, got, err)
				}
				if got, err := s.LatestReleaseNoteSummary(ctx, ids[1], ids[0], false); err != nil || got.ID != second.ID {
					t.Fatalf("%s the newest is %+v, %v", when, got, err)
				}
			}
			finished("while another is written")
			if _, err := pool.Exec(ctx, `UPDATE release_note_summaries SET status='failed', error_code='x', facts='', finished_at=now() WHERE id=$1`, second.ID); err != nil {
				t.Fatal(err)
			}
			finished("after another failed")
			if got, created, err := s.RequestReleaseNoteSummary(ctx, in, false, 9); err != nil || created || got.ID != first.ID {
				t.Fatalf("a request after a failed rewrite = %+v created=%t, %v; want the finished summary", got, created, err)
			}
			if ok, err := s.ReleaseNoteIntegrationUsable(ctx, account.ID, uuid.NewString()); err != nil || ok {
				t.Fatalf("an unknown integration is usable=%t, %v", ok, err)
			}
		})
	}
}
