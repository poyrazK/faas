//go:build !no_pg

package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101160000
func TestPreviewTests(t *testing.T) {
	pg, ctx, _ := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "tester-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			newApp := func(a state.App) state.App {
				t.Helper()
				a.AccountID, a.Type, a.RAMMB, a.MaxConcurrency, a.IdleTimeoutS = account.ID, state.AppTypeApp, 128, 1, 60
				app, err := s.CreateApp(ctx, a)
				if err != nil {
					t.Fatal(err)
				}
				return app
			}
			slug := "shop-" + uuid.NewString()[:8]
			app := newApp(state.App{Slug: slug})
			preview := newApp(state.App{Slug: "pr-42-" + slug, PreviewOfSlug: slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen})
			push := func() state.Deployment {
				t.Helper()
				d, err := s.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, Kind: state.DeploymentKindPreview, ImageDigest: "sha256:" + uuid.NewString(),
					Status: state.DeployPending, Scope: "default"})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
					t.Fatal(err)
				}
				return d
			}
			now := time.Now()
			if _, err := s.LatestPullRequestPreview(ctx, app.ID, 42, now); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("before the first push: %v", err)
			}
			in := state.PreviewTester{AppID: app.ID, AccountID: account.ID, IntegrationID: uuid.NewString(), Model: "m", Tasks: []string{"Buy"},
				Automatic: api.PreviewTesterPush, MaxSteps: 30, UpdatedBy: "me", Logins: []api.PreviewTesterLogin{{Name: "a", Secret: api.SandboxCredentialSecret{Group: "g", Key: "k"}}}}
			if _, err := s.SetPreviewTester(ctx, in, now.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			if got, err := s.SetPreviewTester(ctx, in, now); err != nil || !got.EnabledAt.Before(got.UpdatedAt) || len(got.Logins) != 1 || got.Logins[0].Secret.Key != "k" {
				t.Fatalf("settings = %+v, %v; want the first time kept", got, err)
			}

			tests := func() []state.PreviewTest {
				t.Helper()
				// Recording twice adds nothing twice.
				for range 2 {
					if _, err := s.RecordPreviewTests(ctx, time.Now().Add(time.Second), now.Add(-time.Hour), 1000); err != nil {
						t.Fatal(err)
					}
				}
				out, err := s.PreviewTests(ctx, app.ID, 42, 10)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			first := push()
			queued := tests()
			if len(queued) != 1 || queued[0].DeploymentID != first.ID || queued[0].State != api.PreviewTestQueued {
				t.Fatalf("queued = %+v", queued)
			}
			again := state.PreviewTest{AppID: app.ID, AccountID: account.ID, PullRequest: 42, DeploymentID: first.ID, RequestedBy: "me"}
			if _, err := s.CreatePreviewTest(ctx, again, now); !errors.Is(err, state.ErrPreviewTestActive) {
				t.Fatalf("second test at once: %v", err)
			}

			claim := func(at time.Time) (state.PreviewTest, bool) {
				t.Helper()
				all, err := s.ClaimPreviewTests(ctx, at, at.Add(time.Minute), 1000)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range all {
					if c.AppID == app.ID {
						return c, true
					}
				}
				return state.PreviewTest{}, false
			}
			later := time.Now().Add(2 * time.Second)
			held, ok := claim(later)
			if !ok {
				t.Fatal("the queued test was not claimed")
			}
			if _, ok := claim(later.Add(time.Second)); ok {
				t.Fatal("claimed a held test")
			}
			took, ok := claim(later.Add(2 * time.Minute))
			if !ok {
				t.Fatal("an expired claim was not taken over")
			}
			if err := s.SavePreviewTest(ctx, held, later); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("saved with an old claim: %v", err)
			}
			took.State, took.FinishedAt, took.CommentDue, took.SandboxID, took.RunID = api.PreviewTestPassed, &later, true, "s", "r"
			took.Report.Summary = "Fine"
			if err := s.SavePreviewTest(ctx, took, later); err != nil {
				t.Fatal(err)
			}
			if c, ok := claim(later.Add(time.Hour)); !ok || c.Report.Summary != "Fine" || c.RunID != "r" {
				t.Fatalf("a test that owes its comment = %+v, %v", c, ok)
			}
			if _, err := s.CancelPreviewTest(ctx, app.ID, took.ID, "x", later); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("cancelled a test that ended: %v", err)
			}

			second := push()
			if got, err := s.LatestPullRequestPreview(ctx, app.ID, 42, time.Now()); err != nil || got.DeploymentID != second.ID {
				t.Fatalf("latest = %+v, %v", got, err)
			}
			if got := tests(); len(got) != 2 || got[0].DeploymentID != second.ID {
				t.Fatalf("after a push = %+v", got)
			} else if c, err := s.CancelPreviewTest(ctx, app.ID, got[0].ID, "cancelled by me", later); err != nil || c.State != api.PreviewTestCancelled || c.Detail != "cancelled by me" {
				t.Fatalf("cancelled = %+v, %v", c, err)
			}
			if _, err := s.PreviewTest(ctx, preview.ID, took.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("read through another app: %v", err)
			}
			if err := s.DeletePreviewTester(ctx, app.ID); err != nil {
				t.Fatal(err)
			}
			push()
			if got := tests(); len(got) != 2 {
				t.Fatalf("a test started with the tester off: %+v", got)
			}
		})
	}
}
