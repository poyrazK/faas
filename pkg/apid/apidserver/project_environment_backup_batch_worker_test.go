package apidserver

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestBackupBatchWorkerChecksPreviewAfterResolvingOrganization(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	owner, err := store.CreateAccount(ctx, "batch-owner@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkAccountEmailVerified(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	org, err := store.CreateOrg(ctx, state.Org{Slug: "batch-team", Name: "Batch team", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, owner.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: owner.ID, OrgID: org.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.CreateSession(ctx, uuid.NewString(), owner.ID, "192.0.2.10", "batch-worker-test")
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	flag, _ := platformflags.CapabilityFlag(nativePostgresOperationsCapability)
	enabled := true
	claim := postgresexport.BackupBatchClaim{
		Scope:     postgresexport.BackupBatchScope{ID: uuid.NewString(), OwnerID: owner.ID, OrgID: org.ID},
		Authority: postgresexport.BackupBatchAuthority{SessionID: session.ID, ExpiresAt: time.Now().Add(time.Hour)},
	}
	batch := api.ProjectEnvironmentBackupBatch{
		Plan: api.ProjectEnvironmentBackupBatchPlan{ProjectID: project.ID, ProjectSlug: project.Slug, Environment: "production"},
	}
	for _, tc := range []struct {
		name, rolloutOrg, wantCode string
		wantRetry                  bool
	}{
		{"same organization", org.ID, "destination_check_unavailable", true},
		{"different organization", uuid.NewString(), "authorization_changed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := platformflags.NewSet(map[string]platformflags.Definition{flag: {
				Enabled: true, Rules: []platformflags.Rule{{ID: "team-preview", Orgs: []string{tc.rolloutOrg}, Value: &enabled}},
			}})
			s := &server{store: store, authMw: &authmw.Middleware{Authn: store}, capGate: capgate.New(catalog, flags.Snapshot)}
			// Backup services are deliberately absent. Reaching the destination
			// check confirms the live browser session passed the rollout check.
			code, started, retry := s.advanceClaimedEnvironmentBackupBatch(t.Context(), claim, batch, "")
			if code != tc.wantCode || started || retry != tc.wantRetry {
				t.Fatalf("batch turn = (%q, %t, %t), want (%q, false, %t)", code, started, retry, tc.wantCode, tc.wantRetry)
			}
		})
	}
}
