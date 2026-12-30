//go:build !no_pg

package state_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261229210000
func TestVisualChecks(t *testing.T) {
	pg, ctx, _ := pgWithPool(t)
	mem := state.NewMemStore()
	for name, s := range map[string]contractTestStore{"mem": mem, "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "visual-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "visual-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			release := func(digest string) state.Deployment {
				t.Helper()
				d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: digest,
					Status: state.DeployPending, Scope: "default"})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
					t.Fatal(err)
				}
				return d
			}
			early := release("sha256:early")
			on := time.Now().Add(-time.Millisecond)
			if _, err := s.VisualCheck(ctx, app.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("before it is on: %v", err)
			}
			in := state.VisualCheck{AppID: app.ID, AccountID: account.ID, Paths: []string{"/"}, Width: 1280, MaxDifference: 2, UpdatedBy: "me"}
			first, err := s.SetVisualCheck(ctx, in, true, on)
			if err != nil || first.HoldSince == nil {
				t.Fatalf("turned on = %+v, %v", first, err)
			}
			in.Paths = []string{"/", "/pricing"}
			again, err := s.SetVisualCheck(ctx, in, true, on.Add(time.Hour))
			if err != nil || !again.EnabledAt.Equal(first.EnabledAt) || !again.HoldSince.Equal(*first.HoldSince) || len(again.Paths) != 2 {
				t.Fatalf("changed pages = %+v, %v; want the first times kept", again, err)
			}
			if off, err := s.SetVisualCheck(ctx, in, false, on.Add(time.Hour)); err != nil || off.HoldSince != nil {
				t.Fatalf("hold off = %+v, %v", off, err)
			}

			d := release("sha256:late")
			now := time.Now().Add(time.Second)
			for range 2 {
				if _, err := s.RecordReleaseVisualChecks(ctx, now, now.Add(-time.Hour), 100); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.ReleaseVisualCheck(ctx, early.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("a release from before it was on: %v", err)
			}
			if _, err := s.AcceptReleaseVisualCheck(ctx, d.ID, "me", "", now); !errors.Is(err, state.ErrVisualCheckPending) {
				t.Fatalf("accepted a check that still runs: %v", err)
			}
			var busy []string
			claim := func(at time.Time) (state.ReleaseVisualCheck, bool) {
				t.Helper()
				all, err := s.ClaimReleaseVisualChecks(ctx, at, at.Add(time.Minute), 100, busy)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range all {
					if c.DeploymentID == d.ID {
						return c, true
					}
				}
				return state.ReleaseVisualCheck{}, false
			}
			busy = []string{account.ID}
			if _, ok := claim(now); ok {
				t.Fatal("claimed a check of a busy account")
			}
			busy = nil
			stale, ok := claim(now)
			if !ok || stale.Attempts != 1 || len(stale.Paths) != 2 {
				t.Fatalf("claimed %+v, %t", stale, ok)
			}
			if _, ok := claim(now); ok {
				t.Fatal("claimed twice under one lease")
			}
			c, ok := claim(now.Add(2 * time.Minute))
			if !ok || c.Attempts != 2 {
				t.Fatalf("after the lease = %+v, %t", c, ok)
			}
			stale.State = api.VisualCheckUnchanged
			if err := s.FinishReleaseVisualCheck(ctx, stale, now); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("the worker that lost the lease finished it: %v", err)
			}
			if err := s.RetryReleaseVisualCheck(ctx, c, now, "busy"); err != nil {
				t.Fatal(err)
			}
			if c, ok = claim(now); !ok || c.Detail != "busy" {
				t.Fatalf("retried = %+v, %t", c, ok)
			}
			percent := 12.5
			c.State, c.Detail = api.VisualCheckChanged, ""
			c.Pages = []api.VisualCheckPage{{Path: "/", State: api.VisualCheckChanged, ChangedPercent: &percent, Pictures: []string{"after"}}}
			if err := s.FinishReleaseVisualCheck(ctx, c, now); err != nil {
				t.Fatal(err)
			}
			for _, by := range []string{"ada", "zoe"} {
				got, err := s.AcceptReleaseVisualCheck(ctx, d.ID, by, "fine", now)
				if err != nil || got.AcceptedBy != "ada" || got.AcceptedAt == nil || got.FinishedAt == nil || *got.Pages[0].ChangedPercent != 12.5 {
					t.Fatalf("accepted by %s = %+v, %v", by, got, err)
				}
			}

			old := func() bool {
				t.Helper()
				all, err := s.ReleaseVisualChecksWithOldPictures(ctx, now.Add(time.Hour), 100)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range all {
					if c.DeploymentID == d.ID {
						return true
					}
				}
				return false
			}
			if old() {
				t.Fatal("a serving release's pictures count as old")
			}
			if err := s.MarkDeploymentSuperseded(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			if !old() {
				t.Fatal("a replaced release's pictures are kept for ever")
			}
			if err := s.MarkVisualCheckPicturesDeleted(ctx, d.ID, now); err != nil || old() {
				t.Fatalf("after deleting them: %v", err)
			}
			if err := s.DeleteVisualCheck(ctx, app.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteVisualCheck(ctx, app.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("turned off twice: %v", err)
			}
		})
	}
}

// Deleting a release, with its app or account, leaves its pictures to be
// deleted from storage.
func TestVisualCheckPicturesOutliveTheirRelease(t *testing.T) {
	s, ctx, pool := pgWithPool(t)
	account, err := s.CreateAccount(ctx, "orphans-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "orphans-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	on := time.Now().Add(-time.Second)
	if _, err := s.SetVisualCheck(ctx, state.VisualCheck{AppID: app.ID, AccountID: account.ID, Paths: []string{"/"}, Width: 1280, UpdatedBy: "me"}, false, on); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 3)
	for i := range ids {
		d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployPending,
			Scope: "default", TrafficPercentExplicit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		ids[i] = d.ID
	}
	now := time.Now().Add(time.Second)
	if _, err := s.RecordReleaseVisualChecks(ctx, now, now.Add(-time.Hour), 1000); err != nil {
		t.Fatal(err)
	}
	// One at a time for an account; the last one stays unfinished.
	for i := range 2 {
		claimed, err := s.ClaimReleaseVisualChecks(ctx, now, now.Add(time.Hour), 1000, nil)
		if err != nil {
			t.Fatal(err)
		}
		mine := 0
		for _, c := range claimed {
			if c.AppID != app.ID {
				continue
			}
			mine++
			c.State, c.Pages = api.VisualCheckFirst, []api.VisualCheckPage{{Path: "/", State: api.VisualCheckFirst, Pictures: []string{"after"}}}
			if err := s.FinishReleaseVisualCheck(ctx, c, now); err != nil {
				t.Fatal(err)
			}
			if i == 0 { // The first one's pictures were deleted before.
				if err := s.MarkVisualCheckPicturesDeleted(ctx, c.DeploymentID, now); err != nil {
					t.Fatal(err)
				}
			}
		}
		if mine != 1 {
			t.Fatalf("claimed %d checks of one account at once", mine)
		}
	}
	orphaned := func() (out []state.ReleaseVisualCheck) {
		t.Helper()
		all, err := s.OrphanedVisualCheckPictures(ctx, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range all {
			if slices.Contains(ids, c.DeploymentID) {
				out = append(out, c)
			}
		}
		return out
	}
	if left := orphaned(); len(left) != 0 {
		t.Fatalf("orphaned while the release exists: %+v", left)
	}
	if _, err := pool.Exec(ctx, "delete from deployments where app_id = $1", app.ID); err != nil {
		t.Fatal(err)
	}
	left := orphaned()
	if len(left) != 1 || left[0].AccountID != account.ID || len(left[0].Pages) != 1 || !slices.Equal(left[0].Pages[0].Pictures, []string{"after"}) {
		t.Fatalf("orphaned = %+v; want the one check whose pictures were kept", left)
	}
	if err := s.ForgetOrphanedVisualCheckPictures(ctx, left[0].DeploymentID); err != nil {
		t.Fatal(err)
	}
	if left := orphaned(); len(left) != 0 {
		t.Fatalf("still there: %+v", left)
	}
}
