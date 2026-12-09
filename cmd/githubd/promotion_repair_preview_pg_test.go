//go:build !no_pg

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPromotionRepairProofUpdatesExactPreviewCheck(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const repo, number = "octo/preview-repair", 54
	account, err := store.CreateAccount(ctx, "repair-check@example.test", api.PlanPro)
	must(err)
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: account.ID, InstallationID: 42,
		AuditGithubLogin: "octocat", SealedToken: []byte("sealed"), TokenExpiresAt: time.Now().Add(time.Hour)}))
	parent, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "repair-api", Type: state.AppTypeApp, RAMMB: 128, Status: state.AppActive})
	must(err)
	slug, err := api.PRPreviewSlug(parent.Slug, number)
	must(err)
	preview, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 128,
		Status: state.AppActive, PreviewOfSlug: parent.Slug, PreviewPrNumber: number, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	must(err)
	deploy := func(head string) string {
		t.Helper()
		must(store.PutPRPreviewSet(ctx, state.PRPreviewSet{InstallationID: 42, RepoFullName: repo, PRNumber: number,
			CommitSHA: head, RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}}))
		id := uuid.NewString()
		_, err := pool.Exec(ctx, `INSERT INTO deployments (id, app_id, image_digest, kind, status, commit_sha, pr_number)
			VALUES ($1, $2, 'sha256:fixture', 'preview', 'live', $3, $4)`, id, preview.ID, head, number)
		must(err)
		return id
	}

	var mu sync.Mutex
	runs := map[string]productionCheckRun{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+repo)
		switch {
		case path == "/deployments" || strings.Contains(path, "/comments"):
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/check-runs"):
			head := strings.TrimSuffix(strings.TrimPrefix(path, "/commits/"), "/check-runs")
			var selected []productionCheckRun
			if run, ok := runs[head]; ok {
				selected = append(selected, run)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(selected), "check_runs": selected})
		case r.Method == http.MethodPost && path == "/check-runs":
			var run productionCheckRun
			if err := json.NewDecoder(r.Body).Decode(&run); err != nil || runs[run.HeadSHA].ID != 0 || !strings.HasPrefix(run.Name, "gregale-preview / ") {
				t.Errorf("duplicate or invalid preview check: %+v (%v)", run, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			run.ID, run.App.ID = int64(300+len(runs)), 7
			runs[run.HeadSHA] = run
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(run)
		case r.Method == http.MethodPatch && strings.HasPrefix(path, "/check-runs/"):
			id, _ := strconv.ParseInt(strings.TrimPrefix(path, "/check-runs/"), 10, 64)
			for head, run := range runs {
				if run.ID == id {
					if err := json.NewDecoder(r.Body).Decode(&run); err != nil {
						t.Error(err)
					}
					runs[head] = run
					_ = json.NewEncoder(w).Encode(run)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	must(err)
	checks := &githubd.ChecksAPI{AppID: 7, Tokens: githubd.NewTokenCache(productionCheckToken{}, time.Minute),
		HTTP: productionCheckHTTP{client: server.Client(), server: target}}
	deliveryStore := githubd.NewPGWebhookDeliveryStore(pool)
	checks.WithCheckRunStore(deliveryStore).WithGitHubDeploymentStore(deliveryStore)
	read := func(head string) productionCheckRun {
		mu.Lock()
		defer mu.Unlock()
		return runs[head]
	}

	head := strings.Repeat("a", 40)
	fix := deploy(head)
	must(syncDeploymentCheck(ctx, pool, checks, fix))
	before := read(head)
	if before.ID == 0 || strings.Contains(before.Output.Summary, "repair verification") {
		t.Fatalf("unexpected preview check before verification: %+v", before)
	}
	attempt := strings.Repeat("b", 32)
	proof := state.PromotionRepairPreviewProof{App: parent.Slug, AttemptID: attempt, Response: api.PreviewVerificationResponse{
		RootSlug: slug, CommitSHA: head, DeploymentID: fix, HTTPStatus: http.StatusOK, Verified: true,
		CheckedAt: time.Now().UTC(), CheckedPath: "/catalog",
	}}
	raw, err := json.Marshal(proof)
	must(err)
	_, err = pool.Exec(ctx, `UPDATE deployments SET stage_state=jsonb_build_object('promotion_repair_preview', $2::jsonb) WHERE id=$1`, fix, raw)
	must(err)
	must(syncDeploymentCheck(ctx, pool, checks, fix))
	after := read(head)
	if after.ID != before.ID || !strings.Contains(after.Output.Summary, "repair verification passed (HTTP 200)") ||
		!strings.Contains(after.Output.Summary, api.ProductionRolloutAttemptPath(parent.Slug, attempt)) ||
		!strings.Contains(after.Output.Summary, api.PreviewDeploymentReviewURL(githubd.PlatformDomain(), slug, fix)) {
		t.Fatalf("existing GitHub check did not update with exact repair proof: %+v", after)
	}
	nextHead := strings.Repeat("c", 40)
	must(store.MarkDeploymentSuperseded(ctx, fix))
	next := deploy(nextHead)
	must(syncDeploymentCheck(ctx, pool, checks, fix))
	must(syncDeploymentCheck(ctx, pool, checks, next))
	if run := read(nextHead); run.ID == 0 || run.ID == after.ID || strings.Contains(run.Output.Summary, "repair verification") {
		t.Fatalf("the next head inherited an earlier repair verdict: %+v", run)
	}
}
