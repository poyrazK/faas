package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func storedWorkflowDraft(name, path, trigger string) json.RawMessage {
	if trigger == "" {
		trigger = `{"type":"manual"}`
	}
	return json.RawMessage(fmt.Sprintf(`{"name":%q,"trigger":%s,"steps":[{"name":"main","path":%q}]}`, name, trigger, path))
}
func mutateForTest(t *testing.T, store StoredWorkflowStore, appID, name, action string, version int64, raw json.RawMessage, takeOver bool) StoredWorkflow {
	t.Helper()
	result, err := store.MutateStoredWorkflow(context.Background(), appID, name, StoredWorkflowMutation{Action: action, ExpectedVersion: version, Draft: raw, TakeOverManifest: takeOver})
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return result
}
func TestStoredWorkflowAuthoring(t *testing.T) {
	workflowScheduleStores(t, func(t *testing.T, store Store) {
		app, dep := seedWorkflowSchedule(t, store, "allow")
		author := store.(StoredWorkflowStore)
		ctx := context.Background()
		raw := storedWorkflowDraft("nightly", "/dashboard", `{"type":"schedule","schedule":"* * * * *"}`)
		draft := mutateForTest(t, author, app.ID, "nightly", "save", 0, raw, false)
		effective, err := author.EffectiveWorkflowDefinitions(ctx, app.ID, dep.Workflows)
		if err != nil || string(effective) == string(raw) {
			t.Fatal("draft changed effective definitions", err)
		}
		var specs []api.WorkflowSpec
		_ = json.Unmarshal(effective, &specs)
		if len(specs) != 1 || specs[0].Steps[0].Path != "/report" {
			t.Fatalf("draft replaced YAML: %s", effective)
		}
		_, err = author.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "publish", ExpectedVersion: draft.Version})
		if !errors.Is(err, ErrStoredWorkflowOwnershipConflict) {
			t.Fatalf("takeover without confirmation: %v", err)
		}
		published := mutateForTest(t, author, app.ID, "nightly", "publish", draft.Version, nil, true)
		// Two writers use the same revision: exactly one can commit.
		var successes atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := author.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "save", ExpectedVersion: published.Version, Draft: raw})
				if err == nil {
					successes.Add(1)
				} else if !errors.Is(err, ErrStoredWorkflowVersionConflict) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if successes.Load() != 1 {
			t.Fatalf("concurrent saves=%d", successes.Load())
		}
		records, err := author.ListStoredWorkflows(ctx, app.ID)
		if err != nil || len(records) != 1 {
			t.Fatal(records, err)
		}
		current := records[0]
		if current.PublishedVersion != published.Version {
			t.Fatal("saving mutated publication revision")
		}
		// YAML changes never overwrite a dashboard publication for the same name.
		later := json.RawMessage(`[{"name":"nightly","steps":[{"name":"main","path":"/yaml-new"}]}]`)
		next, err := store.CreateDeployment(ctx, Deployment{AppID: app.ID, Kind: DeploymentKindImage, ImageDigest: "sha256:new", Status: DeployPending, Workflows: later})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, next.ID); err != nil {
			t.Fatal(err)
		}
		effective, err = author.EffectiveWorkflowDefinitions(ctx, app.ID, later)
		if err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal(effective, &specs)
		if len(specs) != 1 || specs[0].Steps[0].Path != "/dashboard" {
			t.Fatalf("YAML won: %s", effective)
		}
		// Pause affects automatic admission, while the definition stays present.
		paused, err := author.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "enable", ExpectedVersion: current.Version, Enabled: false})
		if err != nil {
			t.Fatal(err)
		}
		paused = mutateForTest(t, author, app.ID, "nightly", "publish", paused.Version, nil, false)
		if paused.Enabled {
			t.Fatal("republishing resumed a paused stored workflow")
		}
		at := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)
		cursor, changed, err := store.(WorkflowScheduleStore).AdmitScheduledWorkflow(ctx, app.ID, next.ID, "nightly", at)
		if err != nil || changed || cursor.LastRunID != "" {
			t.Fatalf("paused admitted: %+v/%v/%v", cursor, changed, err)
		}
		effective, _ = author.EffectiveWorkflowDefinitions(ctx, app.ID, later)
		_ = json.Unmarshal(effective, &specs)
		if len(specs) != 1 || specs[0].Trigger.Enabled == nil || *specs[0].Trigger.Enabled {
			t.Fatalf("paused missing: %s", effective)
		}
		_, err = author.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "delete", ExpectedVersion: paused.Version})
		if !errors.Is(err, ErrStoredWorkflowOwnershipConflict) {
			t.Fatalf("implicit restore: %v", err)
		}
		_, err = author.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "delete", ExpectedVersion: paused.Version, RestoreManifest: true})
		if err != nil {
			t.Fatal(err)
		}
		effective, _ = author.EffectiveWorkflowDefinitions(ctx, app.ID, later)
		_ = json.Unmarshal(effective, &specs)
		if specs[0].Steps[0].Path != "/yaml-new" {
			t.Fatalf("restore YAML: %s", effective)
		}
		recreated := mutateForTest(t, author, app.ID, "nightly", "save", 0, raw, false)
		if recreated.Version <= paused.Version {
			t.Fatalf("revision reused after deletion: %d <= %d", recreated.Version, paused.Version)
		}
	})
}

func TestStoredWorkflowRevisionHistoryAndRestore(t *testing.T) {
	workflowScheduleStores(t, func(t *testing.T, store Store) {
		app, _ := seedWorkflowSchedule(t, store, "allow")
		author := store.(StoredWorkflowStore)
		ctx := context.Background()
		firstDraft := mutateForTest(t, author, app.ID, "receipt", "save", 0, storedWorkflowDraft("receipt", "/v1", ""), false)
		first := mutateForTest(t, author, app.ID, "receipt", "publish", firstDraft.Version, nil, false)
		secondDraft := mutateForTest(t, author, app.ID, "receipt", "save", first.Version, storedWorkflowDraft("receipt", "/v2", ""), false)
		second := mutateForTest(t, author, app.ID, "receipt", "publish", secondDraft.Version, nil, false)

		revisions, total, err := author.ListStoredWorkflowRevisions(ctx, app.ID, "receipt", StoredWorkflowRevisionListOptions{Limit: 1})
		if err != nil || total != 2 || len(revisions) != 1 || revisions[0].Version != second.PublishedVersion {
			t.Fatalf("newest revision page=%+v total=%d err=%v", revisions, total, err)
		}
		older, err := author.GetStoredWorkflowRevision(ctx, app.ID, "receipt", first.PublishedVersion)
		var olderDefinition api.WorkflowSpec
		if err != nil || json.Unmarshal(older.Definition, &olderDefinition) != nil || olderDefinition.Steps[0].Path != "/v1" {
			t.Fatalf("first revision=%+v err=%v", older, err)
		}
		if older.PublishedByAccountID != app.AccountID || older.Version != first.PublishedVersion {
			t.Fatalf("revision actor/version=%+v", older)
		}

		// Restoring is a draft write. The current publication and its revision
		// stay unchanged until the restored draft is explicitly published.
		restored := mutateForTest(t, author, app.ID, "receipt", "save", second.Version, older.Definition, false)
		var restoredPublished, restoredDraft api.WorkflowSpec
		if json.Unmarshal(restored.Published, &restoredPublished) != nil || json.Unmarshal(restored.Draft, &restoredDraft) != nil || restoredPublished.Steps[0].Path != "/v2" || restoredDraft.Steps[0].Path != "/v1" {
			t.Fatalf("restore changed publication or missed draft: %+v", restored)
		}
		publishedAgain := mutateForTest(t, author, app.ID, "receipt", "publish", restored.Version, nil, false)
		if publishedAgain.PublishedVersion == first.PublishedVersion || publishedAgain.PublishedVersion == second.PublishedVersion {
			t.Fatalf("restore overwrote history instead of creating a revision: %+v", publishedAgain)
		}
		revisions, total, err = author.ListStoredWorkflowRevisions(ctx, app.ID, "receipt", StoredWorkflowRevisionListOptions{Limit: 10})
		if err != nil || total != 3 || len(revisions) != 3 || revisions[0].Version != publishedAgain.PublishedVersion {
			t.Fatalf("restored history=%+v total=%d err=%v", revisions, total, err)
		}
		if _, _, err := author.ListStoredWorkflowRevisions(ctx, app.ID, "receipt", StoredWorkflowRevisionListOptions{Limit: 0}); !errors.Is(err, ErrWorkflowInvalidPagination) {
			t.Fatalf("invalid history pagination: %v", err)
		}
		if _, _, err := author.ListStoredWorkflowRevisions(ctx, app.ID, "receipt", StoredWorkflowRevisionListOptions{Limit: 10, Offset: maxStoredWorkflowRevisionOffset + 1}); !errors.Is(err, ErrWorkflowInvalidPagination) {
			t.Fatalf("out-of-range history offset: %v", err)
		}
		if _, err := author.GetStoredWorkflowRevision(ctx, app.ID, "receipt", 999999); !errors.Is(err, ErrStoredWorkflowRevisionNotFound) {
			t.Fatalf("missing revision: %v", err)
		}
	})
}

func TestStoredWorkflowValidationQuotaAndEvents(t *testing.T) {
	workflowScheduleStores(t, func(t *testing.T, store Store) {
		app, dep := seedWorkflowSchedule(t, store, "allow")
		author := store.(StoredWorkflowStore)
		ctx := context.Background()
		invalid := mutateForTest(t, author, app.ID, "invalid", "save", 0, json.RawMessage(`{"name":"invalid","steps":[]}`), false)
		_, err := author.MutateStoredWorkflow(ctx, app.ID, "invalid", StoredWorkflowMutation{Action: "publish", ExpectedVersion: invalid.Version})
		if !errors.Is(err, ErrStoredWorkflowInvalid) {
			t.Fatalf("invalid published: %v", err)
		}
		raw := storedWorkflowDraft("invoice", "/invoice", `{"type":"event","source":"billing","event_type":"invoice.paid"}`)
		event := mutateForTest(t, author, app.ID, "invoice", "save", 0, raw, false)
		event = mutateForTest(t, author, app.ID, "invoice", "publish", event.Version, nil, false)
		_, err = author.MutateStoredWorkflow(ctx, app.ID, "overflow", StoredWorkflowMutation{Action: "save", Draft: storedWorkflowDraft("overflow", "/x", "")})
		var quota *StoredWorkflowQuotaError
		if !errors.As(err, &quota) || quota.Observed != 4 || quota.Limit != 3 {
			t.Fatalf("quota: %v", err)
		}
		recipients, err := store.(EventWorkflowStore).ListMatchingEventWorkflows(ctx, app.AccountID, "billing", "invoice.paid", "", 100)
		if err != nil || len(recipients) != 1 || recipients[0].DeploymentID != dep.ID {
			t.Fatalf("event recipients=%+v err=%v", recipients, err)
		}
		var definition api.WorkflowSpec
		_ = json.Unmarshal(recipients[0].Workflow, &definition)
		if definition.Steps[0].Path != "/invoice" {
			t.Fatalf("event snapshot=%s", recipients[0].Workflow)
		}
		_, err = author.MutateStoredWorkflow(ctx, app.ID, "invoice", StoredWorkflowMutation{Action: "enable", ExpectedVersion: event.Version, Enabled: false})
		if err != nil {
			t.Fatal(err)
		}
		recipients, err = store.(EventWorkflowStore).ListMatchingEventWorkflows(ctx, app.AccountID, "billing", "invoice.paid", "", 100)
		if err != nil || len(recipients) != 0 {
			t.Fatalf("paused event recipients=%+v err=%v", recipients, err)
		}
	})
}

func TestStoredWorkflowDeploymentQuota(t *testing.T) {
	workflowScheduleStores(t, func(t *testing.T, store Store) {
		app, _ := seedWorkflowSchedule(t, store, "allow")
		author := store.(StoredWorkflowStore)
		ctx := context.Background()
		// A build starts with two YAML names; then two dashboard drafts reserve
		// additional names before it is ready. Cutover must reject the union of four.
		raw := json.RawMessage(`[{"name":"nightly","steps":[{"name":"main","path":"/"}]},{"name":"from-build","steps":[{"name":"main","path":"/"}]}]`)
		pending, err := store.CreateDeployment(ctx, Deployment{AppID: app.ID, Kind: DeploymentKindImage, ImageDigest: "sha256:pending", Status: DeployPending, Workflows: raw})
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"draft-a", "draft-b"} {
			mutateForTest(t, author, app.ID, name, "save", 0, storedWorkflowDraft(name, "/", ""), false)
		}
		err = store.MarkDeploymentLive(ctx, pending.ID)
		if problem := api.AsProblem(err); problem == nil || problem.Code != api.CodePlanWorkflowsQuota {
			t.Fatalf("cutover bypassed quota: %v", err)
		}
		_, err = store.CreateDeployment(ctx, Deployment{AppID: app.ID, Kind: DeploymentKindImage, ImageDigest: "sha256:new", Status: DeployPending, Workflows: raw})
		if problem := api.AsProblem(err); problem == nil || problem.Code != api.CodePlanWorkflowsQuota {
			t.Fatalf("deploy bypassed quota: %v", err)
		}
	})
}
func TestStoredWorkflowPublicationRollback(t *testing.T) {
	workflowScheduleStores(t, func(t *testing.T, store Store) {
		pg, ok := store.(*PgStore)
		if !ok {
			t.Skip("Postgres transactional fault injection")
		}
		app, dep := seedWorkflowSchedule(t, store, "allow")
		ctx := context.Background()
		author := store.(StoredWorkflowStore)
		draft := mutateForTest(t, author, app.ID, "nightly", "save", 0, storedWorkflowDraft("nightly", "/dashboard", `{"type":"schedule","schedule":"* * * * *"}`), false)
		_, _, err := store.(WorkflowScheduleStore).AdmitScheduledWorkflow(ctx, app.ID, dep.ID, "nightly", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, err = pg.pool.Exec(ctx, `CREATE FUNCTION reject_stored_workflow_cursor_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected cursor delete failure'; END $$; CREATE TRIGGER reject_stored_workflow_cursor_delete BEFORE DELETE ON workflow_schedule_cursors FOR EACH ROW EXECUTE FUNCTION reject_stored_workflow_cursor_delete()`)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = pg.pool.Exec(ctx, `DROP TRIGGER IF EXISTS reject_stored_workflow_cursor_delete ON workflow_schedule_cursors; DROP FUNCTION IF EXISTS reject_stored_workflow_cursor_delete()`)
		})
		_, err = author.MutateStoredWorkflow(ctx, app.ID, "nightly", StoredWorkflowMutation{Action: "publish", ExpectedVersion: draft.Version, TakeOverManifest: true})
		if err == nil {
			t.Fatal("publication committed after cursor failure")
		}
		rows, err := author.ListStoredWorkflows(ctx, app.ID)
		if err != nil || len(rows) != 1 || rows[0].Version != draft.Version || len(rows[0].Published) != 0 {
			t.Fatalf("publication leaked: %+v/%v", rows, err)
		}
		if revisions, total, err := author.ListStoredWorkflowRevisions(ctx, app.ID, "nightly", StoredWorkflowRevisionListOptions{Limit: 10}); err != nil || total != 0 || len(revisions) != 0 {
			t.Fatalf("failed publication leaked revision: %+v/%d/%v", revisions, total, err)
		}
	})
}

func TestStoredWorkflowAcceptedEventSnapshot(t *testing.T) {
	workflowScheduleStores(t, func(t *testing.T, store Store) {
		app, _ := seedEventWorkflow(t, store)
		author := store.(StoredWorkflowStore)
		ctx := context.Background()
		raw := storedWorkflowDraft("paid", "/dashboard-old", `{"type":"event","source":"billing.*","event_type":"invoice.paid"}`)
		saved := mutateForTest(t, author, app.ID, "paid", "save", 0, raw, false)
		published := mutateForTest(t, author, app.ID, "paid", "publish", saved.Version, nil, true)
		work := publishWorkflowEvent(t, store, app, "before-republication")
		if len(work.RecipientSnapshot) != 1 {
			t.Fatalf("captured recipients=%+v", work.RecipientSnapshot)
		}
		saved = mutateForTest(t, author, app.ID, "paid", "save", published.Version, storedWorkflowDraft("paid", "/dashboard-new", `{"type":"event","source":"billing.*","event_type":"invoice.paid"}`), false)
		published = mutateForTest(t, author, app.ID, "paid", "publish", saved.Version, nil, false)
		_, err := author.MutateStoredWorkflow(ctx, app.ID, "paid", StoredWorkflowMutation{Action: "enable", ExpectedVersion: published.Version, Enabled: false})
		if err != nil {
			t.Fatal(err)
		}
		id, err := store.(EventWorkflowStore).AdmitEventWorkflow(ctx, work.ID, work.ClaimToken, work.RecipientSnapshot[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		run, err := store.GetWorkflowRun(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var definition api.WorkflowSpec
		if err := json.Unmarshal(run.DefinitionSnapshot, &definition); err != nil || definition.Steps[0].Path != "/dashboard-old" {
			t.Fatalf("accepted event changed: %s/%v", run.DefinitionSnapshot, err)
		}
	})
}

// Prod hunt r160: publishing a workflow that does not exist told the customer
// to reload a draft that was never there.
func TestStoredWorkflowChangeToAMissingWorkflowIsNotFound(t *testing.T) {
	for _, action := range []string{"publish", "enable", "disable", "delete"} {
		_, err := mutateStoredWorkflow("app", "nightly", StoredWorkflowMutation{Action: action, ExpectedVersion: 3}, nil, nil, nil, nil, api.PlanPro, true)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s = %v, want ErrNotFound", action, err)
		}
	}
	// A save that expects a version still conflicts: the draft went away.
	if _, err := mutateStoredWorkflow("app", "nightly", StoredWorkflowMutation{Action: "save", ExpectedVersion: 3,
		Draft: storedWorkflowDraft("nightly", "/n", "")}, nil, nil, nil, nil, api.PlanPro, true); !errors.Is(err, ErrStoredWorkflowVersionConflict) {
		t.Errorf("save = %v, want a version conflict", err)
	}
}
