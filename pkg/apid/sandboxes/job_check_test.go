package sandboxes_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestSandboxJobCheckSharesAdmissionWithoutWrites(t *testing.T) {
	f := newFixture(t)
	jobs := &sandboxJobFixtureStore{sessions: f.store}
	f.h.Jobs = jobs
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	f.h.SourceSnapshots = sandboxSourceFixtureStore{f.store}
	f.h.WebNetwork, f.h.EgressPolicy, f.h.JobTemplates = true, true, true
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"example.com"}, Deny: []string{"private.api.example.com"}}
	f.store.templates = map[string]agentstore.SandboxTemplate{
		"project-test": {ID: "template-id", LiveDeploymentID: "ready-build", LiveRootfsKey: "ready-rootfs"},
	}
	f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
		t.Error("preflight streamed a repository checkout")
		return sandboxes.CheckoutArchive{}, api.ErrCapacity("unexpected checkout")
	}
	f.h.PublishCheckout = func(context.Context, string, string, string, io.Reader) error {
		t.Error("preflight published a checkout")
		return errors.New("unexpected checkout")
	}
	f.h.CheckJobCheckout = func(_ context.Context, _ state.Account, req api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, *api.Problem) {
		if req.Repository != "acme/test" {
			t.Errorf("repository check = %+v", req)
		}
		req.Ref = "refs/heads/main"
		return req, nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sandbox-jobs/check", func(w http.ResponseWriter, r *http.Request) { f.h.CheckJob(w, r, pro()) })
	mux.HandleFunc("POST /v1/sandbox-jobs", func(w http.ResponseWriter, r *http.Request) { f.h.CreateJob(w, r, pro()) })
	server := httptest.NewServer(mux)
	defer server.Close()
	client := api.NewClient(server.URL, "test")
	f.h.JobClient = client
	ctx := t.Context()
	req := api.CreateSandboxJobRequest{Command: []string{"true"}, Template: "project-test", TimeoutSeconds: 30,
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, Allow: []string{"api.example.com"}}}
	out, err := client.CheckSandboxJob(ctx, api.SandboxJobCheckRequest{CreateSandboxJobRequest: req, LocalSourceBytes: 100})
	if err != nil || out.Source.Kind != api.SandboxJobSourceLocal || out.Source.Bytes != 100 ||
		out.TemplateBuildID != "ready-build" || out.RAMMB == 0 || out.TimeoutSeconds != 30 ||
		!slices.Equal(out.Network.Deny, []string{"private.api.example.com"}) {
		t.Fatalf("local preflight = %+v, %v", out, err)
	}
	limit := int64(api.SandboxWorkspaceArchiveMaxMB[pro().Plan.PlanIndex()]) << 20
	_, err = client.CheckSandboxJob(ctx, api.SandboxJobCheckRequest{CreateSandboxJobRequest: req, LocalSourceBytes: limit + 1})
	var tooLarge *api.APIError
	if !errors.As(err, &tooLarge) || tooLarge.Problem.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized source preflight = %v", err)
	}
	req.Repository = "acme/test"
	out, err = client.CheckSandboxJob(ctx, api.SandboxJobCheckRequest{CreateSandboxJobRequest: req})
	if err != nil || out.Source.Kind != api.SandboxJobSourceRepository || out.Source.Repository != "acme/test" || out.Source.Ref != "refs/heads/main" {
		t.Fatalf("repository preflight = %+v, %v", out, err)
	}
	req.Network.Allow = []string{"private.api.example.com"}
	_, err = client.CheckSandboxJob(ctx, api.SandboxJobCheckRequest{CreateSandboxJobRequest: req})
	var checkProblem *api.APIError
	if !errors.As(err, &checkProblem) || checkProblem.Problem.Code != api.CodeSandboxJobDomainDenied {
		t.Fatalf("denied preflight = %v", err)
	}
	_, err = client.CreateSandboxJob(ctx, "denied", req)
	var submitProblem *api.APIError
	if !errors.As(err, &submitProblem) || submitProblem.Problem.Code != checkProblem.Problem.Code ||
		submitProblem.Problem.Detail != checkProblem.Problem.Detail {
		t.Fatalf("denied submit differs from preflight = %v", err)
	}
	if len(f.store.sessions) != 0 || len(f.store.snapshots) != 0 || jobs.job.ID != "" {
		t.Fatal("preflight or denied submission created resources")
	}

	digest := strings.Repeat("a", 64)
	quota := api.SandboxSnapshotBytesPerAccount[pro().Plan.PlanIndex()]
	f.store.mu.Lock()
	f.store.snapshots = []agentstore.SandboxSnapshot{
		{ID: uuid.NewString(), AccountID: account, SandboxID: uuid.Nil.String(), State: agentstore.SandboxSnapshotReady,
			Bytes: 100, SHA256: digest, ExpiresAt: f.now.Add(time.Hour)},
		{ID: uuid.NewString(), AccountID: account, SandboxID: uuid.NewString(), State: agentstore.SandboxSnapshotReady, Bytes: quota - 100},
	}
	f.store.mu.Unlock()
	local := api.SandboxJobCheckRequest{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}},
		LocalSourceBytes:        100,
	}
	out, err = client.CheckSandboxJob(ctx, local)
	if err != nil || out.Source.QuotaChecked {
		t.Fatalf("preflight without checksum = %+v, %v", out, err)
	}
	local.LocalSourceSHA256 = strings.Repeat("b", 64)
	_, err = client.CheckSandboxJob(ctx, local)
	var quotaProblem *api.APIError
	if !errors.As(err, &quotaProblem) || quotaProblem.Problem.Code != api.CodeAgentLimit {
		t.Fatalf("new source at quota = %v", err)
	}
	local.LocalSourceSHA256 = digest
	out, err = client.CheckSandboxJob(ctx, local)
	if err != nil || !out.Source.QuotaChecked {
		t.Fatalf("reused source at quota = %+v, %v", out, err)
	}
	if len(f.store.sessions) != 0 || len(f.store.snapshots) != 2 || jobs.job.ID != "" {
		t.Fatal("quota check created resources")
	}
}
