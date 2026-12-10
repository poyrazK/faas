package agents_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobPersistsProvisioningFailure(t *testing.T) {
	pool, store := agentdFixture(t)

	for _, tc := range []struct {
		name, outcome, code, message, action string
		expireSnapshot                       bool
	}{
		{"expired source", "workspace_unavailable", api.CodeSandboxWorkspaceUnavailable,
			"The sandbox could not restore its source snapshot.", "Upload the source again and submit a new job.", true},
		{"VM lost", "vm_lost", api.SandboxJobFailureVMLost,
			"The sandbox VM became unavailable before the command started.", "Rerun this job while its source is retained.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			snapshot, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
				AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: 100, QuotaBytes: 1000, ExpiresAt: time.Now().Add(time.Hour),
			}, digest)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.CompleteSandboxSnapshot(ctx, snapshot.ID, 10, digest); err != nil {
				t.Fatal(err)
			}
			job, err := store.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{WorkspaceSnapshotID: snapshot.ID}), uuid.NewString(),
				agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
					SnapshotID: snapshot.ID, Command: []string{"true"},
				}}, time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if tc.expireSnapshot {
				if _, err := pool.Exec(ctx, `UPDATE sandbox_workspace_snapshots SET expires_at = now() WHERE id=$1`, snapshot.ID); err != nil {
					t.Fatal(err)
				}
			}
			claim, found, err := store.ClaimSandbox(ctx, "test-agentd", uuid.NewString(), ttl, maxLive(5))
			if err != nil || !found || claim.ID != job.SandboxID || claim.WorkspaceMissing != tc.expireSnapshot {
				t.Fatalf("sandbox claim = %+v, %t, %v", claim, found, err)
			}
			if !tc.expireSnapshot {
				// The VM can become ready and be lost before the job worker observes it.
				if err := store.MarkSandboxReady(ctx, claim.ID, claim.LeaseToken, "test-node", "test-instance"); err != nil {
					t.Fatal(err)
				}
			}
			const private = "private runtime detail"
			if err := store.FinishSandbox(ctx, claim.ID, claim.LeaseToken, agents.SandboxFailed, tc.outcome, private); err != nil {
				t.Fatal(err)
			}
			h := &sandboxes.Handler{Store: store, Jobs: store}
			for range 2 {
				if err := h.ProcessJob(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `UPDATE sandbox_jobs SET next_at = now() WHERE id=$1`, job.ID); err != nil {
					t.Fatal(err)
				}
			}

			// Reconnect through the public receipt after cleanup and reread from PostgreSQL.
			req := httptest.NewRequest(http.MethodGet, "/v1/sandbox-jobs/"+job.ID, nil)
			req.SetPathValue("id", job.ID)
			res := httptest.NewRecorder()
			h.GetJob(res, req, state.Account{ID: account, Plan: api.PlanPro})
			var receipt api.SandboxJob
			err = json.Unmarshal(res.Body.Bytes(), &receipt)
			want := api.SandboxJobFailure{Phase: api.SandboxJobPhaseProvisioning, Code: tc.code, Message: tc.message, NextAction: tc.action}
			if res.Code != http.StatusOK || err != nil || !receipt.Done() || receipt.State != api.SandboxJobFailed ||
				receipt.Phase != "" || receipt.ExitCode != nil || receipt.Failure == nil || *receipt.Failure != want ||
				strings.Contains(res.Body.String(), private) {
				t.Fatalf("job receipt = %d %s, %v", res.Code, res.Body.String(), err)
			}
			wantOutcome := api.SandboxJobOutcome{
				Category: api.SandboxJobOutcomeInfrastructure, CommandStatus: api.SandboxJobCommandNotStarted,
				RetryDisposition: api.SandboxJobRetryIfSourceRetained,
			}
			if tc.expireSnapshot {
				wantOutcome.Category = api.SandboxJobOutcomeSetup
				wantOutcome.RetryDisposition = api.SandboxJobRetryReviewRequired
			}
			if receipt.Outcome == nil || *receipt.Outcome != wantOutcome {
				t.Fatalf("persisted outcome = %+v, want %+v", receipt.Outcome, wantOutcome)
			}
			if len(receipt.Timeline) != 2 || receipt.Timeline[0].Outcome != api.SandboxJobFailed ||
				receipt.Timeline[1].Name != api.SandboxJobPhaseCleanup || receipt.Timeline[1].Outcome != api.SandboxJobSucceeded {
				t.Fatalf("failure should survive cleanup: %+v", receipt.Timeline)
			}
		})
	}
}
