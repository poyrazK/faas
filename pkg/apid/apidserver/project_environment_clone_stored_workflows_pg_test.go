//go:build !no_pg

// adr: 20261104120000
package apidserver_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

func manualWorkflowDraft(name, path string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"name":%q,"trigger":{"type":"manual"},"steps":[{"name":"main","path":%q}]}`, name, path))
}

// With stage workflow name reuse on, a full clone of a source holding a
// published stored workflow is admitted, copies the workflow into the stage
// disabled under its name with its own revision, and leaves production's
// workflow, its failure and publish policies, its inbound webhooks with their
// workflow bindings, its recovery policy and the project's GitHub deploy
// settings with production. The stage's copy publishes without production's
// publish checks (ADR-20261104120000 amendments 2026-11-29, 2026-12-09 and
// 2026-12-17).
func TestPGDatalessFullCloneCopiesStoredWorkflowsDisabled(t *testing.T) {
	d := newFullCloneFixture(t, false)
	ctx := t.Context()
	store := *d.f.Store()
	pool := *d.f.Pool()
	app := (*d.f.Apps())[0]
	d.open(runtimeconfig.KeyFullEnvironmentClones, fullCloneAdmissionKey, state.StageWorkflowNameReuseRuntimeKey)

	saved, err := store.MutateStoredWorkflow(ctx, app.ID, "nightly", state.StoredWorkflowMutation{Action: "save",
		Draft: manualWorkflowDraft("nightly", "/nightly")})
	if err != nil {
		t.Fatal(err)
	}
	// Publish as the store does. A production publish reads the workflow
	// manifest of a live `default`-scoped deployment, and this fixture's
	// production deployments are scoped `production`.
	if _, err := pool.Exec(ctx, `UPDATE stored_workflows SET published = draft, published_version = version, enabled = true
		WHERE app_id = $1 AND name = 'nightly' AND environment_id IS NULL`, app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO stored_workflow_revisions(app_id, name, version, definition, published_by_account_id)
		VALUES($1, 'nightly', $2, $3, $4)`, app.ID, saved.Version, saved.Draft, d.acct.ID); err != nil {
		t.Fatal(err)
	}
	published, err := store.ListStoredWorkflows(ctx, app.ID)
	if err != nil || len(published) != 1 || !published[0].Enabled || published[0].PublishedVersion != saved.Version {
		t.Fatalf("production workflows = %+v, %v", published, err)
	}
	prod := published[0]
	if _, err := store.SetStoredWorkflowPublishPolicy(ctx, app.ID, api.SetStoredWorkflowPublishPolicyRequest{Mode: "scenarios"}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO stored_workflow_failure_policies(app_id, name, version, enabled, failure_threshold, min_completed_runs, window_seconds) VALUES($1, 'nightly', 1, true, 3, 3, 3600)`,
		`INSERT INTO github_deploy_policies(project_id, account_id) SELECT project_id, account_id FROM apps WHERE id = $1`,
		`INSERT INTO github_deploy_branches(project_id, branch, scope) SELECT project_id, 'main', 'production' FROM apps WHERE id = $1`,
	} {
		if _, err := pool.Exec(ctx, stmt, app.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Inbound webhooks, their workflow bindings and the recovery policy stay
	// with production (ADR-20261104120000 amendment 2026-12-17).
	endpoint, err := store.CreateInboundWebhookEndpointIfUnderQuota(ctx, state.InboundWebhookEndpoint{AppID: app.ID, AccountID: d.acct.ID, Name: "payments",
		Provider: state.InboundWebhookProvider("stripe"), TokenHash: make([]byte, 32), SigningSecretSealed: []byte("sealed"), DeliveryPath: "/", Enabled: true}, api.MustLimitsFor(d.acct.Plan))
	if err != nil {
		t.Fatal("inbound webhook: ", err)
	}
	// Saving a binding through the store needs a live default-scoped target,
	// which this fixture's production-scoped deployments are not.
	if _, err := pool.Exec(ctx, `INSERT INTO workflow_webhook_bindings(endpoint_id, workflow_name, event_type, version) VALUES($1, 'nightly', 'invoice.paid', 1)`, endpoint.ID); err != nil {
		t.Fatal("webhook binding: ", err)
	}
	if _, err := store.SetWorkflowRecoveryPolicy(ctx, d.acct.ID, app.ID, api.SetWorkflowRecoveryPolicyRequest{Policy: api.WorkflowRecoveryPolicy{Enabled: true, Mode: "preview",
		WorkflowNames: []string{"nightly"}, Triggers: []string{"initial_failure"}, FailureStatuses: []string{"failed", "dead"}, MaxResumeCount: 3, CooldownSeconds: 60,
		HourlyActionBudget: 10, RatePerSecond: 1, Reason: "clone test"}}); err != nil {
		t.Fatal("recovery policy: ", err)
	}

	op := d.admitted("stage", "workflows")
	current := d.step(op.OperationID)
	for range 3 {
		if current.Status == state.CloneOperationReady {
			break
		}
		if current = d.step(op.OperationID); current.Status == state.CloneOperationReady {
			break
		}
	}
	if current.Status != state.CloneOperationReady || current.ErrorCode != "" {
		t.Fatalf("the clone did not publish: %+v", current)
	}
	stage, err := store.ProjectEnvironmentBySlug(ctx, d.acct.ID, d.project.ID, "stage")
	if err != nil {
		t.Fatal(err)
	}

	staged, err := store.ListStageStoredWorkflows(ctx, app.ID, stage.ID)
	if err != nil || len(staged) != 1 || staged[0].Name != "nightly" || staged[0].Enabled || staged[0].PublishedVersion == 0 || staged[0].PublishedVersion == prod.PublishedVersion {
		t.Fatalf("stage workflows = %+v, %v; want a disabled copy with its own published version", staged, err)
	}
	count := func(query string, arg any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query, arg).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The stage gets one revision for the published definition, not the
	// source's history.
	if n := count(`SELECT count(*) FROM stored_workflow_revisions WHERE environment_id = $1`, stage.ID); n != 1 {
		t.Fatalf("stage revisions = %d, want 1", n)
	}
	for query, want := range map[string]int{
		`SELECT count(*) FROM stored_workflow_failure_policies WHERE app_id = $1`:                                                       1,
		`SELECT count(*) FROM stored_workflow_publish_policies WHERE app_id = $1`:                                                       1,
		`SELECT count(*) FROM github_deploy_policies WHERE project_id = (SELECT project_id FROM apps WHERE id = $1)`:                    1,
		`SELECT count(*) FROM github_deploy_branches WHERE project_id = (SELECT project_id FROM apps WHERE id = $1)`:                    1,
		`SELECT count(*) FROM inbound_webhook_endpoints WHERE app_id = $1`:                                                              1,
		`SELECT count(*) FROM workflow_webhook_bindings b JOIN inbound_webhook_endpoints e ON e.id = b.endpoint_id WHERE e.app_id = $1`: 1,
		`SELECT count(*) FROM workflow_recovery_policies WHERE app_id = $1`:                                                             1,
	} {
		if n := count(query, app.ID); n != want {
			t.Fatalf("%s = %d, want %d: production-only settings stay with production", query, n, want)
		}
	}
	listed, err := store.ListStoredWorkflows(ctx, app.ID)
	if err != nil || len(listed) != 1 || !listed[0].Enabled || listed[0].PublishedVersion != prod.PublishedVersion {
		t.Fatalf("production workflows = %+v, %v; want untouched", listed, err)
	}

	// The stage's copy publishes without a receipt; production's still needs one.
	edited, err := store.MutateStoredWorkflow(ctx, app.ID, "nightly", state.StoredWorkflowMutation{Action: "save", ExpectedVersion: staged[0].Version,
		EnvironmentID: stage.ID, ReuseName: true, Draft: manualWorkflowDraft("nightly", "/stage-nightly")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MutateStoredWorkflow(ctx, app.ID, "nightly", state.StoredWorkflowMutation{Action: "publish", ExpectedVersion: edited.Version,
		EnvironmentID: stage.ID, ReuseName: true}); err != nil {
		t.Fatalf("stage publish under production's scenarios policy: %v", err)
	}
	if _, err := store.MutateStoredWorkflow(ctx, app.ID, "nightly", state.StoredWorkflowMutation{Action: "publish", ExpectedVersion: listed[0].Version}); !errors.Is(err, state.ErrStoredWorkflowPublishCheckRequired) {
		t.Fatalf("production publish without a receipt = %v, want %v", err, state.ErrStoredWorkflowPublishCheckRequired)
	}
}
