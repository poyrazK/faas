package previewcomments

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/previewtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101170000
func TestWorkerWritesEachNoteOnItsPullRequest(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "ada@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	link, err := store.CreatePreviewCommentLink(ctx, state.PreviewCommentLink{AppID: app.ID, AccountID: account.ID, DeploymentID: d.ID, PullRequest: 42,
		TokenDigest: "d", Author: "ada", CreatedBy: "ada@example.com", ExpiresAt: now.Add(time.Hour)}, now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.CreatePreviewComment(ctx, link, state.PreviewCommentPlace{Page: "/", ViewportWidth: 1280}, "ada", "Too red", now)
	if err != nil {
		t.Fatal(err)
	}
	var answer error
	bodies := []string{}
	w := &Worker{Store: store, Account: func(context.Context, state.App) (state.Account, error) { return account, nil }, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now },
		Comment: func(_ context.Context, _ state.Account, _ state.App, number int, marker, body string) (string, error) {
			if number != 42 || marker != "preview-comment-"+c.ID {
				t.Errorf("wrote on #%d with %q", number, marker)
			}
			bodies = append(bodies, body)
			return "https://github.com/c/1", answer
		}}
	// tick moves past any retry and says how many comments were written.
	tick := func() int {
		before := len(bodies)
		now = now.Add(2 * api.PreviewCommentRetrySecs * time.Second)
		w.Tick(ctx)
		return len(bodies) - before
	}
	answer = errors.New("GitHub is down")
	if tick() != 1 || tick() != 1 {
		t.Fatal("a failed comment is not tried again")
	}
	answer = nil
	if tick() != 1 || tick() != 0 {
		t.Fatal("a written comment is written once more")
	}
	if got, err := store.PreviewComment(ctx, app.ID, c.ID); err != nil || got.GitHubURL == "" {
		t.Fatalf("comment = %+v, %v", got, err)
	}
	if _, err := store.SetPreviewCommentState(ctx, app.ID, c.ID, api.PreviewCommentResolved, "grace@example.com", now); err != nil {
		t.Fatal(err)
	}
	if tick() != 1 {
		t.Fatal("the resolved state is not written")
	}
	if last := bodies[len(bodies)-1]; !strings.Contains(last, "Resolved by grace") || strings.Contains(last, "example.com") {
		t.Errorf("the pull request shows:\n%s", last)
	}

	again := func() {
		t.Helper()
		if _, err := store.CreatePreviewComment(ctx, link, state.PreviewCommentPlace{Page: "/", ViewportWidth: 1280}, "ada", "Again", now); err != nil {
			t.Fatal(err)
		}
	}
	w.Comment = func(context.Context, state.Account, state.App, int, string, string) (string, error) {
		bodies = append(bodies, "")
		return "", answer
	}
	again()
	answer = previewtest.ErrNoRepository
	if tick() != 1 || tick() != 0 {
		t.Error("an app without a repository is tried again")
	}
	again()
	answer = errors.New("gone")
	now = now.Add(api.PreviewCommentGitHubHours * time.Hour)
	if tick() != 1 || tick() != 0 {
		t.Error("a comment is tried forever")
	}
}

func TestDisplayName(t *testing.T) {
	for in, want := range map[string]string{"ada@example.com": "ada", "api_key:1": "an API key", "account:1": "a team member", "": "a team member", "@x": "a team member"} {
		if got := DisplayName(in); got != want {
			t.Errorf("DisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}
