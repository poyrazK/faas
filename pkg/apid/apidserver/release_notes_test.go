package apidserver_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	notesOldCommit = "1111111111111111111111111111111111111111"
	notesNewCommit = "2222222222222222222222222222222222222222"
)

// notesFixture is an app of a project connected to acme/shop with two
// releases deployed from it.
func notesFixture(t *testing.T) (e apidserver.TestEnv, path string, app state.App) {
	t.Helper()
	e = apidserver.Setup(t, api.PlanPro)
	ctx, store := context.Background(), *e.Store()
	acct := *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop", RepoFullName: "acme/shop", ProductionBranch: "main", InstallID: 7})
	if err != nil {
		t.Fatal(err)
	}
	app, err = store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-api", Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	var last state.Deployment
	for i, commit := range []string{notesOldCommit, notesNewCommit} {
		last, err = store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: imageRef(byte('a' + i)),
			Status: state.DeployPending, CommitSHA: commit, SourceURL: "github://acme/shop@" + commit})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, last.ID); err != nil {
			t.Fatal(err)
		}
	}
	return e, "/v1/deployments/" + last.ID + "/release-notes", app
}

// adr: 20261225190000
func TestReleaseNotesAPI(t *testing.T) {
	e, path, _ := notesFixture(t)
	apidserver.SetReleaseNotesGitHub(e, func(_ context.Context, token, repository, base, head string) (githubd.CommitComparison, error) {
		if token != "install-token" || repository != "acme/shop" {
			t.Errorf("GitHub asked for %q with token %q", repository, token)
		}
		if base == notesNewCommit { // The reverse comparison names removed commits.
			return githubd.CommitComparison{Commits: []githubd.ComparedCommit{{SHA: strings.Repeat("4", 40), Message: "Dropped"}}}, nil
		}
		return githubd.CommitComparison{Total: 1, Behind: 1, Commits: []githubd.ComparedCommit{{SHA: notesNewCommit, Message: "Add gift cards (#12)", Author: "ada"}}}, nil
	})
	var notes api.ReleaseNotes
	if rec := guardDo(t, e, http.MethodGet, path, nil, &notes); rec.Code != http.StatusOK {
		t.Fatalf("notes = %d %s", rec.Code, rec.Body)
	}
	if !notes.CommitsKnown || notes.TotalCommits != 1 || len(notes.PullRequests) != 1 || notes.PullRequests[0].Title != "Add gift cards" ||
		len(notes.RemovedCommits) != 1 || notes.Changes.From == nil || notes.Summary != nil {
		t.Fatalf("notes = %+v", notes)
	}

	// Without a Gregale model or an integration there is nothing to write with.
	rec := guardDo(t, e, http.MethodPost, path+"/summary", api.CreateReleaseNotesSummaryRequest{}, nil)
	if rec.Code != http.StatusUnprocessableEntity || decodeProblem(t, rec.Body.Bytes()).Code != api.CodeReleaseNotesModel {
		t.Fatalf("summary without a model = %d %s", rec.Code, rec.Body)
	}
	if rec := guardDo(t, e, http.MethodGet, path+"/summary", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("summary before one exists = %d", rec.Code)
	}
	ask := api.CreateReleaseNotesSummaryRequest{IntegrationID: uuid.NewString(), Model: "gpt-test"}
	var first, again api.ReleaseNotesSummary
	if rec := guardDo(t, e, http.MethodPost, path+"/summary", ask, &first); rec.Code != http.StatusAccepted || first.State != api.ReleaseNotesSummaryWriting {
		t.Fatalf("summary = %d %s", rec.Code, rec.Body)
	}
	ask.Regenerate = true
	if rec := guardDo(t, e, http.MethodPost, path+"/summary", ask, &again); rec.Code != http.StatusOK || again.ID != first.ID {
		t.Fatalf("a second request while one is written = %d %s; want the same summary", rec.Code, rec.Body)
	}
	if rec := guardDo(t, e, http.MethodGet, path, nil, &notes); rec.Code != http.StatusOK || notes.Summary == nil || notes.Summary.ID != first.ID {
		t.Fatalf("notes with a summary = %d %s", rec.Code, rec.Body)
	}
}

func TestReleaseNotesSayWhyCommitsAreMissing(t *testing.T) {
	e, path, _ := notesFixture(t)
	for want, failure := range map[string]error{"no longer has": githubd.ErrCommitsNotFound, "could not be read": errors.New("down")} {
		apidserver.SetReleaseNotesGitHub(e, func(context.Context, string, string, string, string) (githubd.CommitComparison, error) {
			return githubd.CommitComparison{}, failure
		})
		var notes api.ReleaseNotes
		if rec := guardDo(t, e, http.MethodGet, path, nil, &notes); rec.Code != http.StatusOK || notes.CommitsKnown || !strings.Contains(notes.CommitsNote, want) {
			t.Errorf("notes = %d %+v; want a note with %q", rec.Code, notes, want)
		}
		rec := guardDo(t, e, http.MethodPost, path+"/summary", api.CreateReleaseNotesSummaryRequest{IntegrationID: uuid.NewString(), Model: "m"}, nil)
		if rec.Code != http.StatusConflict || decodeProblem(t, rec.Body.Bytes()).Code != api.CodeReleaseNotesCommitsUnavailable {
			t.Errorf("summary without commits = %d %s", rec.Code, rec.Body)
		}
	}
}
