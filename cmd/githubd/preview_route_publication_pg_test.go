//go:build !no_pg

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

type routePublicationCheck struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	HeadSHA    string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Output     struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
		Text    string `json:"text"`
	} `json:"output"`
}

func TestPreviewRoutePublicationPreservesExactCheck(t *testing.T) {
	t.Run("retry after GitHub applied the write", func(t *testing.T) { testPreviewRoutePublication(t, false) })
	t.Run("GitHub advances before the write", func(t *testing.T) { testPreviewRoutePublication(t, true) })
}

func testPreviewRoutePublication(t *testing.T, moved bool) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.MigrateUp(ctx, pool))
	owner, err := store.CreateAccount(ctx, "route-publication@example.test", api.PlanPro)
	must(err)
	const repo, install, pr = "octo/route-comparison", 42, 42
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: owner.ID, InstallationID: install,
		AuditGithubLogin: "editor", SealedToken: []byte("fixture"), TokenExpiresAt: time.Now().Add(time.Hour)}))
	parent, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "route-api", Type: state.AppTypeApp,
		RAMMB: 128, Status: state.AppActive})
	must(err)
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AccountID: owner.ID, AppID: parent.ID,
		BindingID: "route-evidence", InstallID: install, RepoFullName: repo, ProductionBranch: "main"}))
	previewSlug, err := api.PRPreviewSlug(parent.Slug, pr)
	must(err)
	preview, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: previewSlug, Type: state.AppTypeApp,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: pr, PreviewPrState: state.PreviewPrStateOpen, RAMMB: 128, Status: state.AppActive})
	must(err)
	create := func(letter string, status state.DeploymentStatus) state.Deployment {
		t.Helper()
		deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, PRNumber: pr,
			Kind: state.DeploymentKindPreview, CommitSHA: strings.Repeat(letter, 40)})
		must(err)
		must(store.UpdateDeploymentStatus(ctx, deployment.ID, status, ""))
		return deployment
	}
	a, b := create("a", state.DeploySuperseded), create("b", state.DeployLive)
	const checkID int64 = 701
	cCommit := strings.Repeat("c", 40)
	set := state.PRPreviewSet{InstallationID: install, RepoFullName: repo, PRNumber: pr, CommitSHA: b.CommitSHA,
		RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}}
	must(store.PutPRPreviewSet(ctx, set))
	_, err = pool.Exec(ctx, "delete from github_check_updates")
	must(err)
	checksStore := githubd.NewPGWebhookDeliveryStore(pool)
	name := "gregale-preview / " + githubscope.Tag(githubscope.WithAccount(ctx, owner.ID))
	must(checksStore.SaveCheckRunID(ctx, repo, b.CommitSHA, name, checkID))
	must(checksStore.SaveCheckRunID(ctx, repo, cCommit, name, checkID+1))
	before := api.PreviewRequestLookup{App: parent.Slug, WorkloadApp: parent.Slug, DeploymentID: a.ID, RequestID: wire.NewRequestID()}
	after := api.PreviewRequestLookup{App: parent.Slug, WorkloadApp: parent.Slug, DeploymentID: b.ID, RequestID: wire.NewRequestID()}
	pair := api.PreviewRouteComparisonLookup{Before: before, After: after}
	comparison := api.PreviewRouteComparison{
		Before: api.PreviewRouteObservation{PreviewRequestLookup: before, CommitSHA: a.CommitSHA, HTTPStatus: 503},
		After:  api.PreviewRouteObservation{PreviewRequestLookup: after, CommitSHA: b.CommitSHA, HTTPStatus: 200}, Recovered: true,
	}

	var mu sync.Mutex
	remoteHead := b.CommitSHA
	if moved {
		remoteHead = cCommit
	}
	bCheck := routePublicationCheck{ID: checkID, HeadSHA: b.CommitSHA, Name: name, Status: "completed", Conclusion: "failure"}
	bCheck.Output.Title, bCheck.Output.Summary, bCheck.Output.Text = "Preview failed", "An independent check failed.", "Analysis from the existing check."
	cCheck := routePublicationCheck{ID: checkID + 1, HeadSHA: cCommit, Name: name, Status: "in_progress"}
	runs := map[int64]routePublicationCheck{checkID: bCheck, checkID + 1: cCheck}
	patches := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("GitHub request did not authenticate to the fixture installation")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/" + repo + "/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": pr, "state": "open", "head": map[string]any{
				"sha": remoteHead, "repo": map[string]string{"full_name": repo}}})
		case fmt.Sprintf("GET /repos/%s/check-runs/%d", repo, checkID):
			_ = json.NewEncoder(w).Encode(runs[checkID])
		case fmt.Sprintf("PATCH /repos/%s/check-runs/%d", repo, checkID):
			patches++
			var fields map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 1 || fields["output"] == nil {
				t.Error("publication must send only check output")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			run := runs[checkID]
			if json.Unmarshal(fields["output"], &run.Output) != nil {
				t.Error("invalid check output")
			}
			runs[checkID] = run
			if patches == 1 {
				http.Error(w, "lost acknowledgement after applying the update", http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(run)
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(remote.Close)
	base, err := url.Parse(remote.URL)
	must(err)
	checks := &githubd.ChecksAPI{Tokens: githubd.NewTokenCache(productionCheckToken{}, time.Minute),
		HTTP: productionCheckHTTP{client: remote.Client(), server: base}, CheckRuns: checksStore, Deployments: checksStore}
	outbox := githubd.NewPGCheckUpdateStore(pool)
	submit := func() { must(store.RecordPRPreviewRoutePublication(ctx, owner.ID, set, comparison)) }
	read := func(want string) *api.PreviewRoutePublication {
		t.Helper()
		deployment, err := store.DeploymentByID(ctx, b.ID)
		must(err)
		receipt := deployment.PreviewRoutePublication(pair)
		if receipt == nil || receipt.Status != want {
			t.Fatalf("wanted %s, got %+v", want, receipt)
		}
		return receipt
	}
	submit()
	read("queued")
	work, err := outbox.Claim(ctx)
	must(err)
	submit()
	if _, err := outbox.Claim(ctx); !errors.Is(err, githubd.ErrNoCheckUpdate) {
		t.Fatalf("duplicate approval created work: %v", err)
	}
	err = syncDeploymentCheckUpdate(ctx, pool, checks, work)
	if moved {
		must(err)
		must(outbox.Complete(ctx, work))
		read("superseded")
		mu.Lock()
		defer mu.Unlock()
		if patches != 0 || !reflect.DeepEqual(runs[checkID], bCheck) || !reflect.DeepEqual(runs[checkID+1], cCheck) {
			t.Fatal("the stale publication modified a check")
		}
		return
	}
	if err == nil {
		t.Fatal("the lost provider acknowledgement was treated as success")
	}
	must(outbox.Fail(ctx, work, err.Error(), time.Now().Add(time.Minute), false))
	read("retry_available")
	submit()
	work, err = outbox.Claim(ctx)
	must(err)
	must(syncDeploymentCheckUpdate(ctx, pool, checks, work))
	must(outbox.Complete(ctx, work))
	receipt := read("published")
	if receipt.GitHubCheckURL != fmt.Sprintf("https://github.com/%s/runs/%d", repo, checkID) || receipt.PublishedAt == nil {
		t.Fatalf("invalid acknowledgement: %+v", receipt)
	}
	submit()
	if _, err := outbox.Claim(ctx); !errors.Is(err, githubd.ErrNoCheckUpdate) {
		t.Fatalf("an acknowledged approval queued more work: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	got := runs[checkID]
	link := api.PreviewRouteComparisonURL(githubd.PlatformDomain(), pair)
	if patches != 2 || got.Status != bCheck.Status || got.Conclusion != bCheck.Conclusion || got.Output.Text != bCheck.Output.Text ||
		got.Output.Title != bCheck.Output.Title || !strings.HasPrefix(got.Output.Summary, bCheck.Output.Summary) ||
		strings.Count(got.Output.Summary, link) != 1 || !strings.Contains(got.Output.Summary, "HTTP 503 → 200") ||
		strings.Contains(got.Output.Summary, "/catalog") || !reflect.DeepEqual(runs[checkID+1], cCheck) {
		t.Fatalf("publication did not preserve B and C: %+v", got)
	}
}
