//go:build !no_pg

package apidserver_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubrepair"
)

func startGitHubRepairFixture(t *testing.T, pool *pgxpool.Pool, f *savedPreviewRepairFixture, pr int,
	appID, attempt string, advance func()) string {
	t.Helper()
	ctx := t.Context()
	inbox := githubd.NewPGWebhookDeliveryStore(pool)
	subscriptions := githubrepair.NewStore(pool)
	service := githubd.NewService(nil)
	service.RepairComments = subscriptions
	secret := []byte("github-repair-fixture-secret")
	webhook := (&githubd.Server{Service: service, Log: slog.Default(), WebhookSecret: secret, Deliveries: inbox}).WebhookLoopbackHandler()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	filter := func(id string, commentID, actorID int64, actor string, goodSignature bool) *httptest.ResponseRecorder {
		t.Helper()
		user := map[string]any{"id": actorID, "login": actor, "type": "User"}
		raw, err := json.Marshal(map[string]any{
			"action": "created", "installation": map[string]int64{"id": 77},
			"repository": map[string]any{"id": 8, "full_name": f.repository},
			"issue":      map[string]any{"number": pr, "pull_request": map[string]any{}},
			"comment":    map[string]any{"id": commentID, "body": "@gregale repair", "user": user},
			"sender":     user,
		})
		must(err)
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(raw)
		if !goodSignature {
			_, _ = mac.Write([]byte("modified"))
		}
		req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(raw))
		req.Header.Set("X-GitHub-Event", "issue_comment")
		req.Header.Set("X-GitHub-Delivery", id)
		req.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		rec := httptest.NewRecorder()
		webhook.ServeHTTP(rec, req)
		return rec
	}
	process := func(id string) {
		t.Helper()
		delivery, err := inbox.Claim(ctx)
		must(err)
		if delivery.DeliveryID != id || delivery.EventType != "issue_comment" {
			t.Fatalf("claimed a different GitHub delivery: %+v", delivery)
		}
		must(service.HandleWebhookDelivery(ctx, delivery))
		must(inbox.Complete(ctx, delivery.DeliveryID))
	}
	count := func(want int) string {
		t.Helper()
		var n int
		var run string
		must(pool.QueryRow(ctx, `
			select count(*), coalesce(max(id), '') from promotion_repair_patch_runs
			where app_id=$1 and attempt_id=$2`, appID, attempt).Scan(&n, &run))
		if n != want {
			t.Fatalf("got %d repair proposals, want %d", n, want)
		}
		return run
	}
	if res := filter(uuid.NewString(), 101, 24, "maintainer", false); res.Code != http.StatusUnauthorized {
		t.Fatalf("GitHub accepted a bad webhook signature: %d", res.Code)
	}

	denied := uuid.NewString()
	if res := filter(denied, 102, 25, "contributor", true); res.Code != http.StatusAccepted {
		t.Fatalf("GitHub did not acknowledge the contributor delivery: %d", res.Code)
	}
	process(denied)
	advance()
	count(0)
	if f.reply.Load() != nil {
		t.Fatal("a contributor without maintain access received a repair reply")
	}

	duplicateReview := uuid.NewString()
	_, err := pool.Exec(ctx, `
		insert into pr_preview_production_reviews
		  (id, app_id, account_id, org_id, installation_id, repository_id, repository, pr_number,
		   preview_app_id, preview_slug, preview_deployment_id, preview_commit_sha, production_branch,
		   binding_id, merge_commit_sha, candidate_deployment_id, candidate_revision)
		select $1, app_id, account_id, org_id, installation_id, repository_id, repository, pr_number+1000,
		       preview_app_id, preview_slug, preview_deployment_id, preview_commit_sha, production_branch,
		       binding_id, merge_commit_sha, candidate_deployment_id, candidate_revision
		  from pr_preview_production_reviews where app_id=$2 and pr_number=$3`, duplicateReview, appID, pr)
	must(err)
	ambiguous := uuid.NewString()
	if res := filter(ambiguous, 103, 24, "maintainer", true); res.Code != http.StatusAccepted {
		t.Fatalf("GitHub did not acknowledge the ambiguous delivery: %d", res.Code)
	}
	process(ambiguous)
	advance()
	count(0)
	if f.reply.Load() != nil {
		t.Fatal("an ambiguous original PR received a repair reply")
	}
	_, err = pool.Exec(ctx, "delete from pr_preview_production_reviews where id=$1", duplicateReview)
	must(err)

	id := uuid.NewString()
	for _, want := range []string{"accepted", "duplicate"} {
		res := filter(id, 104, 24, "maintainer", true)
		if res.Code != http.StatusAccepted || res.Body.String() != fmt.Sprintf(`{"status":%q}`, want) {
			t.Fatalf("GitHub webhook wanted %s: %d %s", want, res.Code, res.Body.String())
		}
	}
	process(id)
	advance()
	run := count(1)
	if !api.ValidDeploymentAttemptID(run) || f.replyCreates.Load() != 1 ||
		f.reply.Load() == nil || !strings.Contains(*f.reply.Load(), "queued a repair proposal") || !strings.Contains(*f.reply.Load(), run) {
		t.Fatalf("expected exactly one proposal and initial reply after an accepted redelivery, got run %q", run)
	}
	t.Logf("A signed maintainer comment and redelivery created proposal %s and one GitHub reply. A bad signature, contributor, and ambiguous PR created no proposal.", run)
	return run
}

func advanceGitHubRepairFixture(t *testing.T, pool *pgxpool.Pool, ctx context.Context, advance func()) {
	t.Helper()
	if _, err := pool.Exec(ctx, `update github_repair_requests set next_attempt_at=now() where next_attempt_at is not null`); err != nil {
		t.Fatal(err)
	}
	advance()
}
