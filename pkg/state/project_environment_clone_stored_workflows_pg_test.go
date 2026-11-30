//go:build !no_pg

package state

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// adr: 20261104120000 — while stage_workflow_name_reuse_enabled is on,
// Postgres copies production's stored workflows into the stage disabled
// under the same names, a published one with its own stage revision;
// production's workflow is untouched, its live data still references it,
// and publication proves the copy (amendment 2026-11-29).
func TestPgCloneCopiesStoredWorkflowsDisabled(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := NewPgStore(pool)
	suffix := uuid.NewString()[:8]
	account, err := s.CreateAccount(ctx, "clone-workflows-"+suffix+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, Project{AccountID: account.ID, Slug: "clone-workflows-" + suffix})
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, App{AccountID: account.ID, ProjectID: project.ID, Slug: "clone-workflows-" + suffix,
		Type: AppTypeApp, Status: AppActive, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := s.CreateDeployment(ctx, Deployment{AppID: app.ID, Kind: DeploymentKindImage, ImageDigest: "sha256:abc", Status: DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	stage, err := s.CreateProjectEnvironment(ctx, ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	schedule := `{"type":"schedule","schedule":"0 3 * * *"}`
	saved, err := s.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "save", Draft: StoredWorkflowDraft("nightly", "/n", schedule)})
	if err != nil {
		t.Fatal(err)
	}
	prod, err := s.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "publish", ExpectedVersion: saved.Version})
	if err != nil || !prod.Enabled {
		t.Fatalf("production publish = %+v, %v", prod, err)
	}
	if _, err := s.MutateStoredWorkflow(ctx, app.ID, "draft", StoredWorkflowMutation{Action: "save", Draft: StoredWorkflowDraft("draft", "/d", "")}); err != nil {
		t.Fatal(err)
	}

	production := pgtype.UUID{}
	if on, err := resolveCloneStoredWorkflowCopyDB(ctx, pool, nil); err != nil || on {
		t.Fatalf("copy decision with name reuse off = %v, %v; want off", on, err)
	}
	if captured, err := captureCloneStoredWorkflowsDB(ctx, pool, app.ID, production, false); err != nil || captured != nil {
		t.Fatalf("capture without copying = %+v, %v; want none", captured, err)
	}
	if _, err := s.UpsertRuntimeConfig(ctx, RuntimeConfigUpdate{Key: StageWorkflowNameReuseRuntimeKey, Scope: RuntimeConfigScopeGlobal,
		DesiredValue: json.RawMessage("true"), ApplyMode: RuntimeConfigApplyHot, Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	if on, err := resolveCloneStoredWorkflowCopyDB(ctx, pool, nil); err != nil || !on {
		t.Fatalf("copy decision with name reuse on = %v, %v; want on", on, err)
	}
	frozenOff := false
	if on, err := resolveCloneStoredWorkflowCopyDB(ctx, pool, &frozenOff); err != nil || on {
		t.Fatalf("a re-capture follows the frozen decision, not the key: %v, %v", on, err)
	}
	captured, err := captureCloneStoredWorkflowsDB(ctx, pool, app.ID, production, true)
	if err != nil || captured == nil || len(captured.Workflows) != 2 {
		t.Fatalf("capture = %+v, %v; want draft and nightly", captured, err)
	}
	if err := requireCloneStoredWorkflowsCapturedDB(ctx, pool, project.ID, production, nil, true); !errors.Is(err, ErrProjectEnvironmentCloneStoredWorkflowCaptureUnavailable) {
		t.Fatalf("uncaptured app = %v", err)
	}
	if err := requireCloneStoredWorkflowsCapturedDB(ctx, pool, project.ID, production, []string{app.ID}, true); err != nil {
		t.Fatalf("captured app: %v", err)
	}
	record := projectCloneWorkloadRecord{snapshot: projectCloneWorkloadSnapshot{StoredWorkflows: captured}}
	record.AppID, record.WorkloadSlug = app.ID, "web"
	clone := ProjectEnvironmentClone{AccountID: account.ID, ProjectID: project.ID, capturedStoredWorkflows: capturedCloneStoredWorkflows([]projectCloneWorkloadRecord{record})}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var quota *StoredWorkflowQuotaError
	if err := checkCloneStoredWorkflowQuotaTx(ctx, tx, clone.capturedStoredWorkflows, api.Limits{Plan: api.PlanPro, WorkflowMaxPerApp: 3}); !errors.As(err, &quota) || quota.Observed != 4 {
		t.Fatalf("over-cap copy = %v", err)
	}
	_ = tx.Rollback(ctx)
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkCloneStoredWorkflowQuotaTx(ctx, tx, clone.capturedStoredWorkflows, api.Limits{Plan: api.PlanPro, WorkflowMaxPerApp: 4}); err != nil {
		t.Fatal(err)
	}
	var result ProjectEnvironmentCloneResult
	if err := copyCapturedStoredWorkflowsTx(ctx, tx, clone, stage, &result); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if result.StoredWorkflowsCopied != 2 {
		t.Fatalf("result = %+v", result)
	}

	staged, err := s.ListStageStoredWorkflows(ctx, app.ID, stage.ID)
	if err != nil || len(staged) != 2 || staged[1].Name != "nightly" || staged[1].Enabled || staged[1].PublishedVersion == 0 || staged[1].PublishedVersion == prod.PublishedVersion {
		t.Fatalf("stage workflows = %+v, %v; want disabled copies with their own published version", staged, err)
	}
	if held, err := s.StoredWorkflowEnvironments(ctx, app.ID, "nightly"); err != nil || len(held) != 2 {
		t.Fatalf("environments holding nightly = %q, %v", held, err)
	}
	listed, err := s.ListStoredWorkflows(ctx, app.ID)
	if err != nil || len(listed) != 2 || listed[1].Name != "nightly" || listed[1].Version != prod.Version || !listed[1].Enabled {
		t.Fatalf("production workflows = %+v, %v; want untouched", listed, err)
	}
	revision, err := s.GetStoredWorkflowRevision(ctx, app.ID, "nightly", staged[1].PublishedVersion)
	if err != nil || revision.EnvironmentID != stage.ID || revision.PublishedByAccountID != account.ID {
		t.Fatalf("stage revision = %+v, %v", revision, err)
	}
	if err := verifyCloneStoredWorkflowRecordDB(ctx, pool, record, mustPgUUID(stage.ID)); err != nil {
		t.Fatalf("publication of the copy: %v", err)
	}

	// Runs are counted per environment: a running stage run of "nightly"
	// is no overlap for production's schedule, and the reverse.
	stageDep, err := s.CreateDeployment(ctx, Deployment{AppID: app.ID, Kind: DeploymentKindImage, ImageDigest: "sha256:def", Status: DeployPending, Scope: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeploymentLive(ctx, stageDep.ID); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New()
	if _, err := q.InsertScheduledWorkflowRun(ctx, pool, sqlc.InsertScheduledWorkflowRunParams{ID: mustPgUUID(uuid.NewString()), AppID: mustPgUUID(app.ID),
		DeploymentID: mustPgUUID(stageDep.ID), WorkflowName: "nightly", Input: json.RawMessage(`{}`), DefinitionSnapshot: json.RawMessage(`{}`),
		ScheduledFor: pgtype.Timestamptz{Time: time.Now(), Valid: true}}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.CountActiveWorkflowRunsForAdmission(ctx, pool, sqlc.CountActiveWorkflowRunsForAdmissionParams{AppID: mustPgUUID(app.ID), WorkflowName: "nightly"}); err != nil || n != 0 {
		t.Fatalf("production's nightly overlap = %d, %v; want the stage's run ignored", n, err)
	}
	if n, err := q.CountActiveWorkflowRunsForAdmission(ctx, pool, sqlc.CountActiveWorkflowRunsForAdmissionParams{AppID: mustPgUUID(app.ID), WorkflowName: "nightly",
		LaneDeploymentID: mustPgUUID(stageDep.ID)}); err != nil || n != 1 {
		t.Fatalf("the stage's nightly overlap = %d, %v; want its own run", n, err)
	}

	// Production's live suites reference production's workflow only: the
	// stage's copy can be deleted and production's still takes one.
	if _, err := s.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "delete", ExpectedVersion: staged[1].Version, EnvironmentID: stage.ID}); err != nil {
		t.Fatalf("delete the stage's copy: %v", err)
	}
	if listed, err := s.ListStoredWorkflows(ctx, app.ID); err != nil || len(listed) != 2 || !listed[1].Enabled {
		t.Fatalf("production after the stage's copy was deleted = %+v, %v", listed, err)
	}
	var key string
	if err := pool.QueryRow(ctx, `select environment_key::text from stored_workflows where app_id = $1 and name = 'nightly'`, app.ID).Scan(&key); err != nil || key != "00000000-0000-0000-0000-000000000000" {
		t.Fatalf("production environment_key = %q, %v", key, err)
	}
}
