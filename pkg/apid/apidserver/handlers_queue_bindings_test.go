package apidserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestQueueBindingHTTPRetirementRetainsEvidenceAndRejectsNewWork(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "queue-http-retire", Type: state.AppTypeApp, WorkloadClass: state.WorkloadClassWorker})
	if err != nil {
		t.Fatal(err)
	}
	request := api.CreateQueueBindingRequest{Name: "orders", QueueName: "orders", Mode: "push", WorkloadClass: "worker", MaxConcurrency: 2}
	base := "/v1/apps/queue-http-retire/queue-bindings"
	rec := e.Do(t, http.MethodPost, base, request, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var binding api.QueueBindingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	triggerID, err := apidserver.QueueBindingTriggerID(ctx, (*e.Store()), app.ID, binding.ID)
	if err != nil {
		t.Fatal(err)
	}
	receiptID, err := (*e.Store()).InsertTriggerRecord(ctx, triggerID, "receipt", []byte(`{}`), []byte(`{}`), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	inv, err := (*e.Store()).EnqueueInvocation(ctx, state.Invocation{AccountID: (*e.Acct()).ID, AppID: app.ID, Source: state.InvocationQueue, QueueName: "orders", DueAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, http.MethodGet, base+"/"+binding.ID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("active binding read: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, http.MethodDelete, base+"/"+binding.ID, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("retire: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, http.MethodGet, base+"/"+binding.ID, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("retired binding remained active: %d %s", rec.Code, rec.Body.String())
	}
	if row, err := (*e.Store()).InvocationByID(ctx, inv.ID); err != nil || row.State != state.InvocationPending || row.Attempts != 0 {
		t.Fatalf("retirement changed backlog: %+v %v", row, err)
	}
	if trigger, err := (*e.Store()).TriggerByID(ctx, triggerID); err != nil || trigger.Enabled {
		t.Fatalf("retired consumer lost or enabled: %v %v", trigger.Enabled, err)
	}
	if id, err := (*e.Store()).TriggerRecordIDByItemIdentifier(ctx, triggerID, "receipt"); err != nil || id != receiptID {
		t.Fatalf("retirement lost receipt: %q %v", id, err)
	}
	rec = e.Do(t, http.MethodPost, "/v1/apps/queue-http-retire/queues/send", map[string]any{"queue_name": "orders", "payload": map[string]any{"new": "work"}}, nil)
	apidserver.AssertProblem(t, rec, http.StatusConflict, "queue_binding_retired")
	// ADR-20261112200000: another binding still cannot take the retired
	// queue name, but re-creating the same binding revives it.
	other := request
	other.Name = "orders-2"
	rec = e.Do(t, http.MethodPost, base, other, nil)
	apidserver.AssertProblem(t, rec, http.StatusConflict, api.CodeValidation)
	rec = e.Do(t, http.MethodPost, base, request, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("re-create retired binding: %d %s", rec.Code, rec.Body.String())
	}
	var revived api.QueueBindingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &revived); err != nil {
		t.Fatal(err)
	}
	if revived.ID != binding.ID || !revived.Enabled {
		t.Fatalf("revived binding = %+v; want %s enabled", revived, binding.ID)
	}
	if row, err := (*e.Store()).InvocationByID(ctx, inv.ID); err != nil || row.State != state.InvocationPending {
		t.Fatalf("revive lost held backlog: %+v %v", row, err)
	}
}

// adr: 231 — an HTTP function can consume push deliveries, but an HTTP app
// or pull binding cannot borrow the function-only trigger contract.
// A binding that omits mode and workload class takes the app's: push/http
// for an HTTP function app. It used to default to pull/worker for every app,
// so the command the CLI and the queue setup error suggest for a function
// failed with `workload_class "worker" does not match app workload class
// "http"` (production-us 2026-11-07).
func TestQueueBindingDefaultsFollowTheFunctionApp(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	if _, err := (*e.Store()).CreateApp(context.Background(), state.App{
		AccountID: (*e.Acct()).ID, Slug: "queue-function-defaults", Type: state.AppTypeFunction,
		Runtime: "node22", WorkloadClass: state.WorkloadClassHTTP,
	}); err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/queue-function-defaults/queue-bindings",
		api.CreateQueueBindingRequest{Name: "labq", QueueName: "labq", MaxConcurrency: 1}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create without mode or class = %d: %s", rec.Code, rec.Body.String())
	}
	var binding api.QueueBindingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	if binding.Mode != "push" || binding.WorkloadClass != "http" {
		t.Fatalf("function binding defaults = %s/%s, want push/http", binding.Mode, binding.WorkloadClass)
	}
}

// adr: 20261214193800 amendment 1 — a function's hosted agent threads claim
// jobs from a pull/worker binding. It has no push trigger.
func TestFunctionPullQueueBindingForHostedAgents(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app, err := (*e.Store()).CreateApp(context.Background(), state.App{
		AccountID: (*e.Acct()).ID, Slug: "agent-lead", Type: state.AppTypeFunction,
		Runtime: "node22", WorkloadClass: state.WorkloadClassHTTP,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/agent-lead/queue-bindings",
		api.CreateQueueBindingRequest{Name: "jobs", QueueName: "jobs", Mode: "pull", WorkloadClass: "worker", MaxConcurrency: 4}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	triggers, err := (*e.Store()).ListTriggersForApp(context.Background(), app.ID)
	if err != nil || len(triggers) != 0 {
		t.Fatalf("pull binding made triggers %v, %v", triggers, err)
	}
	rec = e.Do(t, http.MethodPost, "/v1/apps/agent-lead/queue-bindings",
		api.CreateQueueBindingRequest{Name: "other", QueueName: "other", Mode: "push", WorkloadClass: "worker", MaxConcurrency: 4}, nil)
	apidserver.AssertProblem(t, rec, http.StatusBadRequest, api.CodeValidation)
}

func TestHTTPFunctionPushQueueBinding(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app, err := (*e.Store()).CreateApp(context.Background(), state.App{
		AccountID: (*e.Acct()).ID, Slug: "queue-function", Type: state.AppTypeFunction,
		Runtime: "node22", WorkloadClass: state.WorkloadClassHTTP,
	})
	if err != nil {
		t.Fatal(err)
	}
	create := api.CreateQueueBindingRequest{
		Name: "default", QueueName: "default", Mode: "push",
		WorkloadClass: "http", MaxConcurrency: 1,
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/queue-function/queue-bindings", create, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var binding api.QueueBindingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	if binding.WorkloadClass != "http" || binding.Mode != "push" {
		t.Fatalf("created binding = %+v", binding)
	}
	triggers, err := (*e.Store()).ListTriggersForApp(context.Background(), app.ID)
	if err != nil || len(triggers) != 1 {
		t.Fatalf("push trigger count = %d, err = %v", len(triggers), err)
	}
	pull := "pull"
	rec = e.Do(t, http.MethodPatch, "/v1/apps/queue-function/queue-bindings/"+binding.ID,
		api.UpdateQueueBindingRequest{Mode: &pull}, nil)
	apidserver.AssertProblem(t, rec, http.StatusBadRequest, api.CodeValidation)
	create.Name, create.QueueName, create.Mode = "pull", "pull", "pull"
	rec = e.Do(t, http.MethodPost, "/v1/apps/queue-function/queue-bindings", create, nil)
	apidserver.AssertProblem(t, rec, http.StatusBadRequest, api.CodeValidation)

	_, err = (*e.Store()).CreateApp(context.Background(), state.App{
		AccountID: (*e.Acct()).ID, Slug: "queue-http-app", Type: state.AppTypeApp,
		WorkloadClass: state.WorkloadClassHTTP,
	})
	if err != nil {
		t.Fatal(err)
	}
	create.Mode = "push"
	rec = e.Do(t, http.MethodPost, "/v1/apps/queue-http-app/queue-bindings", create, nil)
	apidserver.AssertProblem(t, rec, http.StatusBadRequest, api.CodeValidation)
}

func TestQueueBindingConsumerLifecycle(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "queue-worker", WorkloadClass: state.WorkloadClassWorker})
	if err != nil {
		t.Fatal(err)
	}
	result, err := (*e.Store()).CreateQueueBindingWithConsumer(ctx, state.QueueBinding{
		AccountID: (*e.Acct()).ID, AppID: app.ID, Name: "orders",
		QueueName: "orders", Mode: "push", WorkloadClass: state.WorkloadClassWorker,
		Enabled: true, MaxConcurrency: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	binding := result.Binding
	triggers, err := (*e.Store()).ListTriggersForApp(ctx, app.ID)
	if err != nil || len(triggers) != 1 {
		t.Fatalf("triggers after create = %d, err=%v", len(triggers), err)
	}
	if triggers[0].Slug != "orders" || !triggers[0].Enabled || triggers[0].Source.String != string(state.InvocationQueue) {
		t.Fatalf("unexpected queue consumer: %+v", triggers[0])
	}

	binding.QueueName = "payments"
	binding.Enabled = false
	if _, err := (*e.Store()).UpdateQueueBindingWithConsumer(ctx, (*e.Acct()).ID, app.ID, binding.ID, state.UpdateQueueBindingParams{QueueName: &binding.QueueName, Enabled: &binding.Enabled}); err != nil {
		t.Fatalf("update projection: %v", err)
	}
	triggers, err = (*e.Store()).ListTriggersForApp(ctx, app.ID)
	if err != nil || len(triggers) != 1 {
		t.Fatalf("triggers after update = %d, err=%v", len(triggers), err)
	}
	if triggers[0].Slug != "payments" || triggers[0].Enabled {
		t.Fatalf("updated queue consumer = %+v", triggers[0])
	}

	binding.Mode = "pull"
	if _, err := (*e.Store()).UpdateQueueBindingWithConsumer(ctx, (*e.Acct()).ID, app.ID, binding.ID, state.UpdateQueueBindingParams{Mode: &binding.Mode}); err != nil {
		t.Fatalf("delete projection: %v", err)
	}
	triggers, err = (*e.Store()).ListTriggersForApp(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(triggers) != 1 || triggers[0].Enabled {
		t.Fatalf("pull transition must retain a disabled consumer: %+v", triggers)
	}
}

func TestQueueBindingHTTPConflictPreservesConsumer(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "queue-http-conflict", WorkloadClass: state.WorkloadClassWorker})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/queue-http-conflict/queue-bindings", api.CreateQueueBindingRequest{
		Name: "jobs", QueueName: "jobs", Mode: "push", WorkloadClass: "worker", MaxConcurrency: 1,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var binding api.QueueBindingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	triggerID, err := apidserver.QueueBindingTriggerID(ctx, (*e.Store()), app.ID, binding.ID)
	if err != nil || triggerID == "" {
		t.Fatalf("consumer identity = %q, err=%v", triggerID, err)
	}
	receiptID, err := (*e.Store()).InsertTriggerRecord(ctx, triggerID, "receipt", []byte(`{}`), []byte(`{}`), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (*e.Store()).CreateTriggerIfUnderQuota(ctx, app.ID, "nats", "reserved", false, []byte(`{}`), "", 1, 1000, 3, 1024, "commit", api.MustLimitsFor(api.PlanPro)); err != nil {
		t.Fatal(err)
	}
	reserved := "reserved"
	rec = e.Do(t, http.MethodPatch, "/v1/apps/queue-http-conflict/queue-bindings/"+binding.ID, api.UpdateQueueBindingRequest{QueueName: &reserved}, nil)
	apidserver.AssertProblem(t, rec, http.StatusConflict, api.CodeValidation)
	stored, err := (*e.Store()).QueueBindingByID(ctx, (*e.Acct()).ID, app.ID, binding.ID)
	if err != nil || stored.QueueName != "jobs" {
		t.Fatalf("failed update changed binding: queue=%q err=%v", stored.QueueName, err)
	}
	trigger, err := (*e.Store()).TriggerByID(ctx, triggerID)
	if err != nil || trigger.Slug != "jobs" {
		t.Fatalf("failed update changed consumer: slug=%q err=%v", trigger.Slug, err)
	}
	if id, err := (*e.Store()).TriggerRecordIDByItemIdentifier(ctx, triggerID, "receipt"); err != nil || id != receiptID {
		t.Fatalf("failed update lost receipt: id=%q err=%v", id, err)
	}
}

func TestQueueBindingHTTPQuotaFailureLeavesNoBinding(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	ctx := context.Background()
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "queue-http-quota", WorkloadClass: state.WorkloadClassWorker})
	if err != nil {
		t.Fatal(err)
	}
	limits := api.MustLimitsFor(api.PlanHobby)
	for i := 0; i < limits.TriggerLimitPerApp; i++ {
		if _, err := (*e.Store()).CreateTriggerIfUnderQuota(ctx, app.ID, "nats", fmt.Sprintf("reserved-%d", i), false, []byte(`{}`), "", 1, 1000, 3, 1024, "commit", limits); err != nil {
			t.Fatal(err)
		}
	}
	enabled := false
	rec := e.Do(t, http.MethodPost, "/v1/apps/queue-http-quota/queue-bindings", api.CreateQueueBindingRequest{
		Name: "jobs", QueueName: "jobs", Mode: "push", WorkloadClass: "worker", Enabled: &enabled, MaxConcurrency: 1,
	}, nil)
	apidserver.AssertProblem(t, rec, http.StatusForbidden, api.CodePlanTriggerQuota)
	bindings, err := (*e.Store()).ListQueueBindingsForApp(ctx, (*e.Acct()).ID, app.ID)
	if err != nil || len(bindings) != 0 {
		t.Fatalf("quota failure left bindings=%d err=%v", len(bindings), err)
	}
	triggers, err := (*e.Store()).ListTriggersForApp(ctx, app.ID)
	if err != nil || len(triggers) != limits.TriggerLimitPerApp {
		t.Fatalf("quota failure changed trigger count=%d err=%v", len(triggers), err)
	}
}

func TestQueueBindingConsumerRejectsDirectTriggerMutation(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "queue-private-consumer", WorkloadClass: state.WorkloadClassWorker})
	if err != nil {
		t.Fatal(err)
	}
	result, err := (*e.Store()).CreateQueueBindingWithConsumer(ctx, state.QueueBinding{AccountID: (*e.Acct()).ID, AppID: app.ID,
		Name: "jobs", QueueName: "jobs", Mode: "push", WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	id := result.Changes[0].TriggerID
	enabled := false
	for _, tc := range []struct {
		name, method, suffix string
		body                 any
	}{
		{"patch", http.MethodPatch, "", api.UpdateTriggerRequest{Enabled: &enabled}},
		{"delete", http.MethodDelete, "", nil},
		{"pause", http.MethodPost, "/pause", nil},
		{"resume", http.MethodPost, "/resume", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.Do(t, tc.method, "/v1/triggers/"+id+tc.suffix, tc.body, nil)
			apidserver.AssertProblem(t, rec, http.StatusConflict, api.CodeValidation)
		})
	}
	trigger, err := (*e.Store()).TriggerByID(ctx, id)
	if err != nil || !trigger.Enabled || !trigger.QueueBindingID.Valid {
		t.Fatalf("private consumer changed: enabled=%v err=%v", trigger.Enabled, err)
	}
	// The ordinary trigger endpoint cannot impersonate an owned projection.
	rec := e.Do(t, http.MethodPost, "/v1/triggers", api.CreateTriggerRequest{AppID: app.ID,
		Kind: api.TriggerKindQueue, Slug: "forged", Config: json.RawMessage(`{"mode":"queue","queue_binding_id":null}`)}, nil)
	apidserver.AssertProblem(t, rec, http.StatusUnprocessableEntity, "trigger_invalid_config")
}

// An app switched to worker mode keeps whatever class characterization
// observed. Its explicit execution mode must still let it bind a worker queue,
// as it already lets it declare a queue_depth scaling target.
func TestWorkerExecutionModeBindsWorkerQueue(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	for _, slug := range []string{"mode-worker-binding", "mode-worker-setup"} {
		if _, err := (*e.Store()).CreateApp(context.Background(), state.App{
			AccountID: (*e.Acct()).ID, Slug: slug, Type: state.AppTypeApp, WorkloadClass: state.WorkloadClassHTTP,
			Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeWorker},
		}); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/mode-worker-binding/queue-bindings", api.CreateQueueBindingRequest{
		Name: "jobs", QueueName: "jobs", Mode: "push", WorkloadClass: "worker", MaxConcurrency: 1,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("worker-mode binding = %d: %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, http.MethodPost, "/v1/apps/mode-worker-binding/queue-bindings", api.CreateQueueBindingRequest{
		Name: "batch", QueueName: "batch", Mode: "pull", WorkloadClass: "job", MaxConcurrency: 1,
	}, nil)
	apidserver.AssertProblem(t, rec, http.StatusBadRequest, api.CodeValidation)
	rec = e.Do(t, http.MethodPut, "/v1/apps/mode-worker-setup/queue-workload", api.QueueWorkloadProfileRequest{}, nil)
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("worker-mode queue setup = %d: %s", rec.Code, rec.Body.String())
	}
}
