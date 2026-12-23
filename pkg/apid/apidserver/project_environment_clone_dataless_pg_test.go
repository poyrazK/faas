//go:build !no_pg

// adr: 590
package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

const fullCloneAdmissionKey = "full_environment_clone_admission_enabled"

type fullCloneFixture struct {
	t       *testing.T
	f       apidserver.CloneCoordinatorFixture
	acct    state.Account
	project state.Project
}

// The source has two live HTTP workloads with environment values and, with
// postgres, a point-in-time-restorable managed database bound to both. The
// configuration write fence stays off, as in production.
func newFullCloneFixture(t *testing.T, postgres bool) fullCloneFixture {
	f := apidserver.NewCloneSourceFixture(t, postgres)
	*(*f.Srv()).CloneDataPointSettle() = 0
	return fullCloneFixture{t: t, f: f, acct: *f.Account(), project: *f.Project()}
}

// open turns switches on as the admin API does: stored, then applied to this
// replica's cache.
func (d fullCloneFixture) open(keys ...string) {
	d.t.Helper()
	for _, key := range keys {
		if _, err := (*d.f.Store()).UpsertRuntimeConfig(d.t.Context(), state.RuntimeConfigUpdate{Key: key, Scope: state.RuntimeConfigScopeGlobal,
			DesiredValue: json.RawMessage("true"), ApplyMode: state.RuntimeConfigApplyHot, ActorID: d.acct.ID, Reason: "full clone test"}); err != nil {
			d.t.Fatal(err)
		}
		if err := (*(*d.f.Srv()).RuntimeConfig()).Apply(key, json.RawMessage("true")); err != nil {
			d.t.Fatal(err)
		}
	}
}

func (d fullCloneFixture) admit(target, key string) *httptest.ResponseRecorder {
	d.t.Helper()
	req, rec := apidserver.ProjectRequest(http.MethodPost, "/v1/projects/"+d.project.Slug+"/environment-clones", d.project.Slug,
		[]byte(`{"slug":"`+target+`","from_environment":"production","full":true}`))
	req.Header.Set("Idempotency-Key", key)
	(*d.f.Srv()).CreateFullProjectEnvironmentClone(rec, req, d.acct)
	return rec
}

func (d fullCloneFixture) admitted(target, key string) api.ProjectEnvironmentCloneOperationResponse {
	d.t.Helper()
	rec := d.admit(target, key)
	var env api.ProjectEnvironmentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusAccepted || env.Slug != target || env.CloneOperation == nil ||
		env.CloneOperation.Status != state.CloneOperationPending || env.CloneOperation.TargetEnvironment != target ||
		rec.Header().Get("Location") != "/v1/projects/"+d.project.Slug+"/environment-clones/"+env.CloneOperation.OperationID {
		d.t.Fatalf("admission = %d %s, %v", rec.Code, rec.Body.String(), err)
	}
	return *env.CloneOperation
}

// step runs one coordinator pass for the operation, ignoring retryable errors.
func (d fullCloneFixture) step(operationID string) state.ProjectEnvironmentCloneOperation {
	d.t.Helper()
	ctx := d.t.Context()
	if _, err := (*d.f.Pool()).Exec(ctx, "update project_environment_clone_operations set next_attempt_at=clock_timestamp() where id=$1 and lease_token is null", operationID); err != nil {
		d.t.Fatal(err)
	}
	if err := (*d.f.Srv()).ProcessNextProjectEnvironmentClone(ctx, *d.f.Store()); err != nil {
		d.t.Logf("clone step: %v", err)
	}
	op, err := (*d.f.Store()).ProjectEnvironmentCloneOperationByID(ctx, d.acct.ID, d.project.ID, operationID)
	if err != nil {
		d.t.Fatal(err)
	}
	return op
}

func (d fullCloneFixture) targets(operationID string) []state.ProjectEnvironmentCloneWorkload {
	d.t.Helper()
	views, err := (*d.f.Store()).ProjectEnvironmentCloneWorkloads(d.t.Context(), d.acct.ID, d.project.ID, operationID)
	if err != nil {
		d.t.Fatal(err)
	}
	return views
}

// A data-less full clone is admitted only with both switches on, then
// captured, copied and published by the coordinator: the stage runs the
// source's artifacts with its own copy of the values, and production keeps
// its own (ADR-20261024123122).
func TestPGDatalessFullCloneAdmitsCopiesAndPublishes(t *testing.T) {
	d := newFullCloneFixture(t, false)
	ctx := t.Context()
	store := *d.f.Store()
	for _, keys := range [][]string{nil, {runtimeconfig.KeyFullEnvironmentClones}} {
		d.open(keys...)
		if rec := d.admit("stage", "closed"); rec.Code != http.StatusConflict {
			t.Fatalf("admission opened with %v: %d %s", keys, rec.Code, rec.Body.String())
		}
	}
	// A replica whose cache trails the stored switch cannot admit: admission
	// decides on the stored rows it share-locks, not on the cache.
	if err := (*(*d.f.Srv()).RuntimeConfig()).Apply(fullCloneAdmissionKey, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	if rec := d.admit("stage", "stale-cache"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeFullEnvironmentCloneUnavailable) {
		t.Fatalf("a stale cache admitted: %d %s", rec.Code, rec.Body.String())
	}
	d.open(fullCloneAdmissionKey)
	op := d.admitted("stage", "stage-key")
	if replay := d.admitted("stage", "stage-key"); replay.OperationID != op.OperationID {
		t.Fatalf("an idempotent retry created a second clone: %s != %s", replay.OperationID, op.OperationID)
	}

	current := d.step(op.OperationID)
	// Preparation makes each copied workload live dark itself; nothing waits
	// on a snapshot prime (ADR-590 amendment 2026-12-09).
	for _, view := range d.targets(op.OperationID) {
		if view.TargetDeploymentID == "" {
			t.Fatalf("workload %s has no target deployment", view.WorkloadSlug)
		}
		target, err := store.DeploymentByID(ctx, view.TargetDeploymentID)
		if err != nil || target.Status != state.DeployLive || target.TrafficPercent != 0 || !target.TrafficPercentExplicit {
			t.Fatalf("workload %s is not live dark: %+v, %v", view.WorkloadSlug, target, err)
		}
	}
	for range 3 {
		if current = d.step(op.OperationID); current.Status == state.CloneOperationReady {
			break
		}
	}
	if current.Status != state.CloneOperationReady || current.TargetReleaseSetID == "" || current.ErrorCode != "" {
		t.Fatalf("the clone did not publish: %+v", current)
	}
	if _, err := store.ProjectEnvironmentBySlug(ctx, d.acct.ID, d.project.ID, "stage"); err != nil {
		t.Fatal(err)
	}
	for _, view := range d.targets(op.OperationID) {
		source, err := store.DeploymentByID(ctx, view.SourceDeploymentID)
		if err != nil {
			t.Fatal(err)
		}
		target, err := store.DeploymentByID(ctx, view.TargetDeploymentID)
		if err != nil || target.Scope != "stage" || target.Status != state.DeployLive || target.ImageDigest != source.ImageDigest || target.RootfsPath != source.RootfsPath {
			t.Fatalf("target deployment %+v does not run the source artifact %+v: %v", target, source, err)
		}
		if err := store.UpsertAppEnvInScope(ctx, d.acct.ID, view.AppID, "stage", "CAPTURED", "stage-edit"); err != nil {
			t.Fatal(err)
		}
		production, err := store.ListAppEnvInScope(ctx, d.acct.ID, view.AppID, "production")
		if err != nil || len(production) != 1 || production[0].Value != "original" {
			t.Fatalf("a stage edit reached production: %+v, %v", production, err)
		}
		if source, err = store.DeploymentByID(ctx, view.SourceDeploymentID); err != nil || source.Status != state.DeployLive {
			t.Fatalf("the source deployment changed: %+v, %v", source, err)
		}
	}
}

// A source that uses a table the clone cannot copy is refused with that table
// named, and nothing is created.
func TestPGDatalessFullCloneRefusesUncopyableSource(t *testing.T) {
	d := newFullCloneFixture(t, false)
	d.open(runtimeconfig.KeyFullEnvironmentClones, fullCloneAdmissionKey)
	app := (*d.f.Apps())[0]
	// Crons are copied paused (ADR-20261104120000); outbound app webhooks
	// still have no clone strategy.
	if _, err := (*d.f.Store()).CreateAppWebhook(d.t.Context(), state.AppWebhook{AppID: app.ID, AccountID: d.acct.ID,
		TargetURL: "https://hooks.example.test/deploys", SecretSealed: []byte("sealed"), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	rec := d.admit("stage", "webhook")
	var problem api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || rec.Code != http.StatusConflict || problem.Code != api.CodeFullEnvironmentCloneUnavailable ||
		len(problem.Errors) != 1 || problem.Errors[0].Field != "resource_coverage.app_webhooks" || problem.Errors[0].Got != state.CloneBlockerStrategyUnavailable {
		t.Fatalf("refusal = %d %s, %v", rec.Code, rec.Body.String(), err)
	}
	if _, err := (*d.f.Store()).ProjectEnvironmentBySlug(d.t.Context(), d.acct.ID, d.project.ID, "stage"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("a refused clone created its target: %v", err)
	}
}

// A target deployment that fails ends the clone: its deployments are
// cancelled, the target environment is removed and the slug is free again.
// The stage's activation is refused first, so its target stays pending.
func TestPGDatalessFullCloneCompensatesFailedTarget(t *testing.T) {
	d := newFullCloneFixture(t, false)
	ctx := t.Context()
	store := *d.f.Store()
	d.refuseStageActivation()
	d.open(runtimeconfig.KeyFullEnvironmentClones, fullCloneAdmissionKey)
	op := d.admitted("stage", "failing")
	if current := d.step(op.OperationID); current.Status != state.CloneOperationCopying {
		t.Fatalf("capture and copy: %+v", current)
	}
	// The refused activation stops the pass at the first workload, which keeps
	// its attached, still-pending target.
	var attached string
	for _, view := range d.targets(op.OperationID) {
		if view.TargetDeploymentID == "" {
			continue
		}
		if target, err := store.DeploymentByID(ctx, view.TargetDeploymentID); err != nil || target.Status != state.DeployPending {
			t.Fatalf("refused activation changed the target: %+v, %v", target, err)
		}
		attached = view.TargetDeploymentID
	}
	if attached == "" {
		t.Fatal("no target deployment was attached")
	}
	if err := store.UpdateDeploymentStatus(ctx, attached, state.DeployFailed, "target failed"); err != nil {
		t.Fatal(err)
	}
	current := d.step(op.OperationID)
	if current.Status != state.CloneOperationCompensating || current.ErrorCode != "target_deployment_failed" {
		t.Fatalf("a failed target deployment must end the clone: %+v", current)
	}
	if current = d.step(op.OperationID); current.Status != state.CloneOperationCompensated || current.ErrorCode != "target_deployment_failed" {
		t.Fatalf("compensation did not finish: %+v", current)
	}
	if _, err := store.ProjectEnvironmentBySlug(ctx, d.acct.ID, d.project.ID, "stage"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("the failed target environment remains: %v", err)
	}
	if target, err := store.DeploymentByID(ctx, attached); err != nil || target.Status != state.DeployFailed && target.Status != state.DeployCancelled {
		t.Fatalf("failed target deployment still runnable: %+v, %v", target, err)
	}
	for _, view := range d.targets(op.OperationID) {
		if view.TargetDeploymentID == "" {
			continue
		}
		target, err := store.DeploymentByID(ctx, view.TargetDeploymentID)
		if err != nil || (target.Status != state.DeployFailed && target.Status != state.DeployCancelled) {
			t.Fatalf("target deployment still runnable: %+v, %v", target, err)
		}
	}
	if again := d.admitted("stage", "retry"); again.OperationID == op.OperationID {
		t.Fatal("a retry replayed the compensated clone")
	}
}

// Most apps never opt into revision pins. Their clone still publishes: the
// stage's first release is recorded unpinned (ADR-590 amendment 2026-12-14).
func TestPGDatalessFullClonePublishesWithoutRevisionPins(t *testing.T) {
	d := newFullCloneFixture(t, false)
	ctx := t.Context()
	store := *d.f.Store()
	if _, err := (*d.f.Pool()).Exec(ctx, `update apps set manifest = manifest - 'revision_pin_ttl_seconds' where project_id = $1`, d.project.ID); err != nil {
		t.Fatal(err)
	}
	d.open(runtimeconfig.KeyFullEnvironmentClones, fullCloneAdmissionKey)
	op := d.admitted("stage", "unpinned")
	current := d.step(op.OperationID)
	for range 3 {
		if current.Status == state.CloneOperationReady {
			break
		}
		current = d.step(op.OperationID)
	}
	if current.Status != state.CloneOperationReady || current.TargetReleaseSetID == "" || current.ErrorCode != "" {
		t.Fatalf("an unpinned clone must publish: %+v", current)
	}
	var ttl int
	if err := (*d.f.Pool()).QueryRow(ctx, `select ttl_seconds from project_release_sets where id = $1`, current.TargetReleaseSetID).Scan(&ttl); err != nil {
		t.Fatal(err)
	}
	if ttl != state.UnpinnedCloneReleaseTTLSeconds {
		t.Fatalf("unpinned clone release ttl = %d, want %d", ttl, state.UnpinnedCloneReleaseTTLSeconds)
	}
	if _, err := store.ProjectEnvironmentBySlug(ctx, d.acct.ID, d.project.ID, "stage"); err != nil {
		t.Fatal(err)
	}
}

// refuseStageActivation keeps the stage's target deployments pending: copied
// workloads go live dark in the pass that prepares them (ADR-590 amendment
// 2026-12-09), so a test that fails a target must stop that activation.
func (d fullCloneFixture) refuseStageActivation() {
	d.t.Helper()
	ctx := d.t.Context()
	pool := *d.f.Pool()
	t := d.t
	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION clone_test_refuse_stage_activation() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.scope = 'stage' AND OLD.status = 'pending' AND NEW.status = 'live' THEN
				RAISE EXCEPTION 'stage activation refused by test';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER clone_test_refuse_stage_activation BEFORE UPDATE OF status ON deployments
			FOR EACH ROW EXECUTE FUNCTION clone_test_refuse_stage_activation();`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.WithoutCancel(ctx), `DROP TRIGGER IF EXISTS clone_test_refuse_stage_activation ON deployments;
			DROP FUNCTION IF EXISTS clone_test_refuse_stage_activation();`)
	})
}
