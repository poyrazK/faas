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

// adr: 20270101170000
func TestPreviewComments(t *testing.T) {
	pg, ctx, _ := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "comments-"+uuid.NewString()+"@example.com", api.PlanPro)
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
			d, err := s.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, Kind: state.DeploymentKindPreview, ImageDigest: "sha256:" + uuid.NewString(),
				Status: state.DeployPending, Scope: "default"})
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Truncate(time.Millisecond)
			digest := func() string { return uuid.NewString()[:32] + uuid.NewString()[:32] }
			newLink := func(external bool, author string, expires time.Time) state.PreviewCommentLink {
				t.Helper()
				l, err := s.CreatePreviewCommentLink(ctx, state.PreviewCommentLink{AppID: app.ID, AccountID: account.ID, DeploymentID: d.ID, PullRequest: 42,
					TokenDigest: digest(), External: external, Author: author, CreatedBy: "ada@example.com", CreatedByAccountID: account.ID, ExpiresAt: expires}, now)
				if err != nil {
					t.Fatal(err)
				}
				return l
			}
			link := newLink(false, "ada", now.Add(time.Hour))
			if link.PreviewAppID != preview.ID {
				t.Fatalf("link = %+v, want the release's app", link)
			}
			works := func(l state.PreviewCommentLink, at time.Time) error {
				_, err := s.AuthorizePreviewCommentLink(ctx, preview.ID, d.ID, l.TokenDigest, at)
				return err
			}
			if err := works(link, now); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("before the release serves: %v", err)
			}
			if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			if err := works(link, now); err != nil {
				t.Fatalf("a serving release: %v", err)
			}
			if err := works(link, now.Add(2*time.Hour)); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("an expired link: %v", err)
			}
			if _, err := s.AuthorizePreviewCommentLink(ctx, app.ID, d.ID, link.TokenDigest, now); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("on another app: %v", err)
			}

			place := state.PreviewCommentPlace{Page: "/cart", Selector: "#pay", ElementText: "Pay", X: 10000, Y: 1, ViewportWidth: 1280}
			c, err := s.CreatePreviewComment(ctx, link, place, "ada", "Too red", now)
			if err != nil || c.PreviewCommentPlace != place || c.State != api.PreviewCommentOpen || c.PullRequest != 42 || c.DeploymentID != d.ID || !c.ChangedAt.Equal(now) {
				t.Fatalf("comment = %+v, %v", c, err)
			}
			list := func(number int, commentState string) int {
				t.Helper()
				all, err := s.PreviewComments(ctx, app.ID, number, commentState, 1000)
				if err != nil {
					t.Fatal(err)
				}
				return len(all)
			}
			if list(0, "") != 1 || list(42, api.PreviewCommentOpen) != 1 || list(7, "") != 0 || list(42, api.PreviewCommentResolved) != 0 {
				t.Fatal("the list does not follow its filters")
			}

			claim := func(at time.Time) (state.PreviewComment, bool) {
				t.Helper()
				all, err := s.ClaimPreviewComments(ctx, at, at.Add(time.Minute), 1000, 1000)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range all {
					if c.AppID == app.ID {
						return c, true
					}
				}
				return state.PreviewComment{}, false
			}
			held, ok := claim(now)
			if !ok {
				t.Fatal("the new comment was not claimed")
			}
			if _, ok := claim(now.Add(time.Second)); ok {
				t.Fatal("claimed a held comment")
			}
			// Resolved while the pull request comment is written: that answer
			// is out of date.
			later := now.Add(10 * time.Second)
			resolved, err := s.SetPreviewCommentState(ctx, app.ID, c.ID, api.PreviewCommentResolved, "grace@example.com", later)
			if err != nil || resolved.ResolvedBy != "grace@example.com" || resolved.ResolvedAt == nil || !resolved.ChangedAt.Equal(later) {
				t.Fatalf("resolved = %+v, %v", resolved, err)
			}
			if _, err := s.SetPreviewCommentState(ctx, app.ID, c.ID, api.PreviewCommentResolved, "x", later); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("resolved twice: %v", err)
			}
			if err := s.FinishPreviewCommentGitHub(ctx, held, false, later); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("finished with an old claim: %v", err)
			}
			if held, ok = claim(later); !ok || held.State != api.PreviewCommentResolved {
				t.Fatalf("the resolved comment is not due: %+v", held)
			}
			held.GitHubURL = "https://github.com/c/1"
			if err := s.FinishPreviewCommentGitHub(ctx, held, false, later); err != nil {
				t.Fatal(err)
			}
			if _, ok := claim(later.Add(time.Hour)); ok {
				t.Fatal("claimed a comment that is done")
			}
			if got, err := s.PreviewComment(ctx, app.ID, c.ID); err != nil || got.GitHubURL != held.GitHubURL {
				t.Fatalf("read back = %+v, %v", got, err)
			}
			if open, err := s.SetPreviewCommentState(ctx, app.ID, c.ID, api.PreviewCommentOpen, "x", later); err != nil || open.ResolvedBy != "" || open.ResolvedAt != nil {
				t.Fatalf("reopened = %+v, %v", open, err)
			}
			if _, err := s.PreviewComment(ctx, preview.ID, c.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("read through another app: %v", err)
			}

			for range api.PreviewCommentsPerLinkMax - 1 {
				if _, err := s.CreatePreviewComment(ctx, link, place, "ada", "More", now); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.CreatePreviewComment(ctx, link, place, "ada", "More", now); !errors.Is(err, state.ErrPreviewCommentsFull) {
				t.Fatalf("past the link's limit: %v", err)
			}
			some, err := s.ClaimPreviewComments(ctx, now, now.Add(time.Minute), 1000, 3)
			ofApp := 0
			for _, c := range some {
				if c.AppID == app.ID {
					ofApp++
				}
			}
			if err != nil || ofApp != 3 {
				t.Fatalf("claimed %d notes of one app, %v; want 3", ofApp, err)
			}
			old := newLink(true, "", now.Add(-time.Hour))
			if n, err := s.DeleteExpiredPreviewCommentLinks(ctx, now); err != nil || n < 1 {
				t.Fatalf("deleted %d expired links, %v", n, err)
			}
			if n, err := s.DeletePreviewCommentLinks(ctx, app.ID, 7); err != nil || n != 0 {
				t.Fatalf("revoked %d links of another pull request, %v; %s is gone", n, err, old.ID)
			}
			if n, err := s.DeletePreviewCommentLinks(ctx, app.ID, 0); err != nil || n != 1 {
				t.Fatalf("revoked %d links, %v", n, err)
			}
			if err := works(link, now); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("a revoked link: %v", err)
			}
			if _, err := s.DeleteOldPreviewComments(ctx, now.Add(-time.Hour)); err != nil || list(0, "") != api.PreviewCommentsPerLinkMax {
				t.Fatalf("comments do not outlive their link: %d, %v", list(0, ""), err)
			}
			if n, err := s.DeleteOldPreviewComments(ctx, now.Add(time.Second)); err != nil || n < api.PreviewCommentsPerLinkMax || list(0, "") != 0 {
				t.Fatalf("deleted %d old comments, %v", n, err)
			}
		})
	}
}

// A link ends when the person who made it leaves the app's organization.
func TestPreviewCommentLinkEndsWithItsMaker(t *testing.T) {
	pg, ctx, _ := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			suffix := uuid.NewString()[:8]
			newAccount := func(who string) state.Account {
				t.Helper()
				a, err := s.CreateAccount(ctx, who+"-"+suffix+"@example.com", api.PlanPro)
				if err != nil {
					t.Fatal(err)
				}
				return a
			}
			owner, member, stranger := newAccount("owner"), newAccount("member"), newAccount("stranger")
			org, err := s.CreateOrg(ctx, state.Org{Slug: "notes-" + suffix, Name: "Notes", Plan: api.PlanPro})
			if err != nil {
				t.Fatal(err)
			}
			for account, role := range map[string]state.OrgRole{owner.ID: state.OrgRoleOwner, member.ID: state.OrgRoleDeveloper} {
				if err := s.AddOrgMember(ctx, org.ID, account, role, nil); err != nil {
					t.Fatal(err)
				}
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: owner.ID, OrgID: org.ID, Slug: "notes-" + suffix, Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployPending, Scope: "default"})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			works := map[string]func() bool{}
			for _, maker := range []state.Account{owner, member, stranger} {
				digest := uuid.NewString()[:32] + uuid.NewString()[:32]
				if _, err := s.CreatePreviewCommentLink(ctx, state.PreviewCommentLink{AppID: app.ID, AccountID: owner.ID, DeploymentID: d.ID, PullRequest: 1, TokenDigest: digest,
					External: true, CreatedBy: "x", CreatedByAccountID: maker.ID, ExpiresAt: now.Add(time.Hour)}, now); err != nil {
					t.Fatal(err)
				}
				works[maker.ID] = func() bool {
					_, err := s.AuthorizePreviewCommentLink(ctx, app.ID, d.ID, digest, now)
					if err != nil && !errors.Is(err, state.ErrNotFound) {
						t.Fatal(err)
					}
					return err == nil
				}
			}
			if !works[owner.ID]() || !works[member.ID]() || works[stranger.ID]() {
				t.Fatal("only links of members work")
			}
			if err := s.RemoveOrgMember(ctx, org.ID, member.ID); err != nil {
				t.Fatal(err)
			}
			if works[member.ID]() || !works[owner.ID]() {
				t.Fatal("a removed member's link works on, or another one's ended")
			}
		})
	}
}
