package sandboxes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobDebugAdmitsPinnedSource(t *testing.T) {
	const snapshotID = "32a6b2af-907b-43bd-8f3b-9750223ba526"
	const buildID = "c6ba8450-325d-4223-8a1d-e79d8e42973f"
	const templateID = "3576f5a6-f5a6-4d95-b241-c898f29a8d74"
	const oldSession = "7f459480-eefe-48f3-9d5a-9da6c1dca887"
	for _, tc := range []struct {
		name             string
		snapshot         bool
		expired          bool
		noCommit         bool
		noBuild          bool
		unavailableBuild bool
		code             string
	}{
		{name: "repository and pinned build"},
		{name: "workspace snapshot", snapshot: true},
		{name: "expired snapshot", snapshot: true, expired: true, code: api.CodeSandboxSnapshotNotFound},
		{name: "unresolved commit", noCommit: true, code: api.CodeSandboxNotReady},
		{name: "unpinned template", noBuild: true, code: api.CodeSandboxTemplateBuildUnavailable},
		{name: "unavailable build", unavailableBuild: true, code: api.CodeSandboxTemplateBuildUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.h.JobTemplates = true
			f.h.WebNetwork, f.h.EgressPolicy = true, true
			f.store.egress = agentstore.SandboxEgressPolicy{Deny: []string{"blocked.example.net"}}
			if tc.unavailableBuild {
				f.store.err = agentstore.ErrSandboxTemplateBuildUnavailable
			}
			expiry := f.now.Add(time.Hour)
			if tc.expired {
				expiry = f.now.Add(-time.Second)
			}
			digest := strings.Repeat("a", 64)
			unpackedBytes := int64(1024)
			f.store.snapshots = []agentstore.SandboxSnapshot{{
				ID: snapshotID, AccountID: account, SandboxID: uuid.Nil.String(), State: agentstore.SandboxSnapshotReady,
				StorageKey: agentstore.SandboxSnapshotKey(account, snapshotID), Bytes: 512, SHA256: digest,
				UnpackedBytes: &unpackedBytes, ExpiresAt: expiry,
			}}
			var checked api.SandboxCheckoutRequest
			f.h.CheckJobCheckout = func(_ context.Context, acct state.Account, req api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, *api.Problem) {
				if acct.ID != account {
					t.Error("checkout lost its account")
				}
				checked = req
				return req, nil
			}
			f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
				t.Error("debug admission fetched the repository synchronously")
				return sandboxes.CheckoutArchive{}, nil
			}
			f.h.PublishCheckout = func(context.Context, string, string, string, io.Reader) error {
				t.Error("debug admission published contents into the guest")
				return nil
			}
			input := agentstore.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
				SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "octocat/private", Ref: "moving-branch", InstallationID: 41},
				Command:                []string{"original-command-canary"},
				Secrets:                []api.SandboxJobSecretRef{{Env: "SECRET", Reference: "demo/test/PROVIDER_TOKEN"}},
				Template:               "dev", Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, Allow: []string{"packages.example.com"}},
			}, TemplateID: templateID, TemplateBuild: &agentstore.SandboxJobTemplateBuild{BuildID: buildID}}
			progress := agentstore.SandboxJobProgress{
				Checkout: &api.SandboxCheckout{CommitSHA: checkoutSHA},
				Archive:  &api.PersistSandboxWorkspaceResponse{SnapshotID: "old-result-archive"},
			}
			if tc.snapshot {
				input.SandboxCheckoutRequest = api.SandboxCheckoutRequest{}
				input.SnapshotID = snapshotID
				input.SourceSnapshot = &api.SandboxSnapshot{ID: snapshotID, SHA256: digest}
				progress.Checkout = nil
			}
			if tc.noCommit {
				progress.Checkout = nil
			}
			if tc.noBuild {
				input.TemplateBuild = nil
			}
			jobs := &sandboxJobFixtureStore{sessions: f.store, job: agentstore.SandboxJob{
				ID: jobID, AccountID: account, SandboxID: oldSession, State: api.SandboxJobFailed, Request: input, Progress: progress,
			}}
			f.h.Jobs = jobs

			req := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs/"+jobID+"/debug", nil)
			req.SetPathValue("id", jobID)
			req.Header.Set("Idempotency-Key", "debug-local")
			rec := httptest.NewRecorder()
			f.h.DebugJob(rec, req, pro())
			if tc.code != "" {
				var problem api.Problem
				if json.Unmarshal(rec.Body.Bytes(), &problem) != nil || problem.Code != tc.code || len(f.store.sessions) != 0 {
					t.Fatalf("expected %s with no session, got status %d %s, %d sessions", tc.code, rec.Code, rec.Body, len(f.store.sessions))
				}
				return
			}
			var result api.SandboxJobDebugSession
			if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &result) != nil ||
				result.JobID != jobID || result.SandboxID == "" || result.SandboxID == oldSession ||
				result.TemplateBuildID != buildID || result.State != agentstore.SandboxQueued || result.Ready ||
				!result.ExpiresAt.Equal(f.now.Add(15*time.Minute)) {
				t.Fatalf("debug receipt %d %s", rec.Code, rec.Body)
			}
			admission := f.store.admitted
			if admission.TemplateBuild == nil || admission.TemplateBuild.BuildID != buildID || admission.TemplateID != templateID ||
				admission.Kind != agentstore.SandboxEphemeral || admission.NetworkMode != api.SandboxNetworkWeb ||
				strings.Join(admission.EgressDeny, ",") != "blocked.example.net" {
				t.Fatalf("unexpected admission %+v", admission)
			}
			if tc.snapshot {
				if result.Checkout != nil || result.SnapshotID != snapshotID || admission.WorkspaceSnapshotID != snapshotID {
					t.Fatalf("debug snapshot selection %+v", result)
				}
			} else if result.Checkout == nil || result.Checkout.Ref != checkoutSHA || checked.Ref != checkoutSHA ||
				checked.InstallationID != 41 || checked.Repository != "octocat/private" || admission.WorkspaceSnapshotID != "" {
				t.Fatalf("debug repository selection %+v, checked %+v", result, checked)
			}
			for _, forbidden := range []string{"moving-branch", "original-command-canary", "PROVIDER_TOKEN", "old-result-archive", `"token"`} {
				if bytes.Contains(rec.Body.Bytes(), []byte(forbidden)) {
					t.Errorf("debug receipt disclosed %q", forbidden)
				}
			}
			if jobs.job.SandboxID != oldSession || jobs.job.State != api.SandboxJobFailed || len(f.store.sessions) != 1 {
				t.Fatal("debug admission modified the original job or created extra sessions")
			}
		})
	}
}
