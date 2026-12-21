package agents_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestSandboxJobTemplateBuildSurvivesRebuild(t *testing.T) {
	pool, store := agentdFixture(t)
	ctx := t.Context()

	const template = "project-test"
	const slug = "sbt-0123456789ab"
	var appID string
	if err := pool.QueryRow(ctx, `INSERT INTO apps (account_id, slug, sandbox_template)
		VALUES ($1, $2, true) RETURNING id::text`, account, slug).Scan(&appID); err != nil {
		t.Fatal(err)
	}
	bootA := agents.SandboxTemplateSpec{StartCmd: "serve-v1", ReadyCmd: "probe-v1", ReadyTimeoutSec: 20}
	if _, err := store.CreateSandboxTemplate(ctx, account, template, appID, bootA); err != nil {
		t.Fatal(err)
	}
	deploy := func(status string) (id, key string) {
		t.Helper()
		id = uuid.NewString()
		if status == "live" {
			key = storagekey.AppLayer(slug, id)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO deployments (id, app_id, status, rootfs_key)
			VALUES ($1, $2, $3, $4)`, id, appID, status, key); err != nil {
			t.Fatal(err)
		}
		return id, key
	}
	buildA, imageA := deploy("live")

	const size = 256
	digest := strings.Repeat("a", 64)
	source, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: size, QuotaBytes: size, ExpiresAt: time.Now().Add(time.Hour),
	}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSourceSnapshot(ctx, source.ID, source.StorageKey, size, digest, size); err != nil {
		t.Fatal(err)
	}

	tokens, err := sandboxtoken.NewIssuer(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	h := &sandboxes.Handler{Store: store, Jobs: store, Tokens: tokens, JobTemplates: true}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sandbox-jobs", func(w http.ResponseWriter, r *http.Request) {
		h.CreateJob(w, r, state.Account{ID: account, Plan: api.PlanPro})
	})
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun", func(w http.ResponseWriter, r *http.Request) {
		h.RerunJob(w, r, state.Account{ID: account, Plan: api.PlanPro})
	})
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/debug", func(w http.ResponseWriter, r *http.Request) {
		h.DebugJob(w, r, state.Account{ID: account, Plan: api.PlanPro})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	h.JobClient = api.NewClient(server.URL, "fixture")
	client := api.NewClient(server.URL, "fixture")
	request := api.CreateSandboxJobRequest{SnapshotID: source.ID, Template: template,
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkNone}, Command: []string{"tool", "--version"}}
	initial, err := client.CreateSandboxJob(ctx, "initial", request)
	if err != nil || initial.Template != template || initial.TemplateBuildID != buildA ||
		initial.SourceSnapshot == nil || initial.SourceSnapshot.ID != source.ID {
		t.Fatalf("initial job = %+v, %v", initial, err)
	}

	bootB := agents.SandboxTemplateSpec{ReadyTimeoutSec: 60}
	if err := store.UpdateSandboxTemplateSpec(ctx, account, template, bootB); err != nil {
		t.Fatal(err)
	}
	buildB, imageB := deploy("live")
	deploy("failed")
	if _, err := pool.Exec(ctx, `UPDATE deployments SET status='superseded' WHERE id=$1`, buildA); err != nil {
		t.Fatal(err)
	}
	retry, err := client.CreateSandboxJob(ctx, "initial", request)
	if err != nil || retry.ID != initial.ID || retry.TemplateBuildID != buildA {
		t.Fatalf("submission retry = %+v, %v", retry, err)
	}
	fresh, err := client.CreateSandboxJob(ctx, "fresh", request)
	if err != nil || fresh.TemplateBuildID != buildB {
		t.Fatalf("fresh job = %+v, %v", fresh, err)
	}
	rerun, err := client.RerunSandboxJob(ctx, initial.ID, "rerun")
	if err != nil || rerun.RerunOf != initial.ID || rerun.TemplateBuildID != buildA {
		t.Fatalf("rerun = %+v, %v", rerun, err)
	}

	for _, want := range []struct {
		job  api.SandboxJob
		key  string
		boot agents.SandboxTemplateSpec
	}{
		{initial, imageA, bootA}, {fresh, imageB, bootB}, {rerun, imageA, bootA},
	} {
		claim, found, err := store.ClaimSandbox(ctx, "agentd", uuid.NewString(), ttl, maxLive(10))
		if err != nil || !found || claim.ID != want.job.SandboxID || claim.ImageKey != want.key || claim.ImageMissing ||
			claim.TemplateBuildID != want.job.TemplateBuildID || claim.WorkspaceKey != source.StorageKey || claim.WorkspaceMissing ||
			claim.Network != api.SandboxNetworkNone || want.job.Network == nil || want.job.Network.Mode != claim.Network ||
			claim.StartCmd != want.boot.StartCmd || claim.ReadyCmd != want.boot.ReadyCmd ||
			claim.ReadyTimeout != time.Duration(want.boot.ReadyTimeoutSec)*time.Second {
			t.Fatalf("boot selection for %s = %+v, %v", want.job.ID, claim, err)
		}
	}

	debug, err := client.CreateSandboxJobDebugSession(ctx, initial.ID, "debug-retained-build")
	if err != nil || debug.TemplateBuildID != buildA || debug.SnapshotID != source.ID || debug.SandboxID == initial.SandboxID {
		t.Fatalf("debug session = %+v, %v", debug, err)
	}
	claim, found, err := store.ClaimSandbox(ctx, "agentd", uuid.NewString(), ttl, maxLive(10))
	if err != nil || !found || claim.ID != debug.SandboxID || claim.ImageKey != imageA || claim.ImageMissing ||
		claim.TemplateBuildID != buildA || claim.WorkspaceKey != source.StorageKey || claim.WorkspaceMissing ||
		claim.StartCmd != bootA.StartCmd || claim.ReadyCmd != bootA.ReadyCmd {
		t.Fatalf("boot selection for debug session = %+v, %v", claim, err)
	}

	queued, err := client.RerunSandboxJob(ctx, initial.ID, "queued-when-build-pruned")
	if err != nil {
		t.Fatal(err)
	}
	// The artifact may be pruned while the superseded deployment row still exists.
	if _, err := pool.Exec(ctx, `INSERT INTO layer_artifact_retention (storage_key, state) VALUES ($1, 'deleted')`, imageA); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.ClaimSandbox(ctx, "agentd", uuid.NewString(), ttl, maxLive(10)); err != nil || found {
		t.Fatalf("queued old build was allowed to claim, found=%v, err=%v", found, err)
	}
	if _, failed, _, err := store.ExpireSandboxLeases(ctx); err != nil || failed != 1 {
		t.Fatalf("sweep after pruning = %d failures, %v", failed, err)
	}
	sb, err := store.Sandbox(ctx, account, queued.SandboxID)
	if err != nil || sb.State != agents.SandboxFailed || sb.OutcomeCode != api.CodeSandboxTemplateBuildUnavailable {
		t.Fatalf("queued job sandbox = %+v, %v", sb, err)
	}
	_, err = client.RerunSandboxJob(ctx, initial.ID, "pruned")
	var problem *api.APIError
	if !errors.As(err, &problem) || problem.Problem.Status != http.StatusConflict ||
		problem.Problem.Code != api.CodeSandboxTemplateBuildUnavailable || !strings.Contains(problem.Problem.Detail, buildA) {
		t.Fatalf("rerun of a pruned build = %v", err)
	}

	_, err = client.CreateSandboxJobDebugSession(ctx, initial.ID, "debug-pruned-build")
	if !errors.As(err, &problem) || problem.Problem.Code != api.CodeSandboxTemplateBuildUnavailable ||
		!strings.Contains(problem.Problem.Detail, buildA) {
		t.Fatalf("debug of a pruned build = %v", err)
	}

	res := httptest.NewRecorder()
	bad := request
	bad.Template = "invalid/Name"
	body, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs", bytes.NewReader(body))
	req.Header.Set("Idempotency-Key", "invalid")
	mux.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid template status = %d: %s", res.Code, res.Body.String())
	}
}
