// adr: 20261231100000
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	kafkaTriggerConfig  = `{"brokers":["b:9092"],"topic":"orders","group":"g"}`
	orderCreatedFilter  = `{"payload":[{"op":"eq","path":"$.type","value":"order.created"}]}`
	unsupportedPathRule = `{"payload":[{"op":"eq","path":"$.items[*]","value":1}]}`
)

func createTriggerBody(appID, slug, extra string) json.RawMessage {
	return json.RawMessage(`{"app_id":"` + appID + `","kind":"kafka","slug":"` + slug + `","config":` + kafkaTriggerConfig + extra + `}`)
}

func decodeTrigger(t *testing.T, body []byte) api.Trigger {
	t.Helper()
	var out api.Trigger
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode trigger: %v: %s", err, body)
	}
	return out
}

// A filter given at creation was dropped without a word, so the app received
// every record. It is now stored before the trigger is enabled, shown in
// responses, and refused when the scheduler could not evaluate it.
func TestCreateTriggerStoresFilter(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "filter-app")

	rec := e.Do(t, http.MethodPost, "/v1/triggers", createTriggerBody(appID, "orders", `,"filter_criteria":`+orderCreatedFilter), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	created := decodeTrigger(t, rec.Body.Bytes())
	if !created.Enabled || created.FilterCriteria == nil || created.FilterCriteria.Payload[0].Path != "$.type" {
		t.Fatalf("created = %+v, want an enabled trigger with its filter", created)
	}
	stored, err := (*e.Store()).TriggerByID(t.Context(), created.ID)
	if err != nil || !stored.Enabled || !strings.Contains(string(stored.FilterCriteria), "order.created") {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	for _, c := range []struct {
		name, method, path string
		body               json.RawMessage
		want               int
	}{
		{"unsupported path on create", http.MethodPost, "/v1/triggers", createTriggerBody(appID, "other", `,"filter_criteria":`+unsupportedPathRule), 422},
		{"unsupported path on update", http.MethodPatch, "/v1/triggers/" + created.ID, json.RawMessage(`{"filter_criteria":` + unsupportedPathRule + `}`), 422},
	} {
		if rec := e.Do(t, c.method, c.path, c.body, nil); rec.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.name, rec.Code, rec.Body, c.want)
		}
	}

	rec = e.Do(t, http.MethodPatch, "/v1/triggers/"+created.ID, json.RawMessage(`{"filter_criteria":{}}`), nil)
	if rec.Code != http.StatusOK || decodeTrigger(t, rec.Body.Bytes()).FilterCriteria != nil {
		t.Fatalf("clear the filter = %d %s", rec.Code, rec.Body)
	}
}

func TestBatchCreateTriggerStoresFilter(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "filter-app")
	entry := func(slug, enabled string) string {
		return `  - kind: kafka
    app: filter-app
    slug: ` + slug + `
    enabled: ` + enabled + `
    config: {brokers: ["b:9092"], topic: orders, group: g}
    filter_criteria:
      payload:
        - {op: eq, path: $.type, value: order.created}
`
	}
	rec := e.Do(t, http.MethodPost, "/v1/triggers:batch_create", api.CreateTriggerBatchRequest{
		AppID: appID, ManifestYAML: "triggers:\n" + entry("orders", "true") + entry("paused", "false"),
	}, nil)
	var out apidserver.BatchCreateResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Created) != 2 {
		t.Fatalf("batch create = %d %s", rec.Code, rec.Body)
	}
	for _, trigger := range out.Created {
		if trigger.FilterCriteria == nil || trigger.Enabled != (trigger.Slug == "orders") {
			t.Errorf("created = %+v, want its filter and enabled as declared", trigger)
		}
	}
}

// Values the triggers table refuses were answered as "Briefly at capacity",
// 4294967297 attempts were stored as 1, and any slug was accepted.
func TestTriggerInputProblems(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "input-app")
	rec := e.Do(t, http.MethodPost, "/v1/triggers", createTriggerBody(appID, "orders", ""), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	id := decodeTrigger(t, rec.Body.Bytes()).ID

	for _, c := range []struct {
		name string
		slug string
		set  string
		want int
	}{
		{"slug taken", "orders", "", http.StatusConflict},
		{"bad slug", "Bad Slug/../x", "", http.StatusBadRequest},
		{"small payload", "a", `"payload_max_bytes":5`, http.StatusBadRequest},
		{"payload past int32", "b", `"payload_max_bytes":4294967396`, http.StatusForbidden},
		{"attempts past int32", "c", `"max_attempts":4294967297`, http.StatusForbidden},
		{"negative batch", "d", `"batch_size_max":-1`, http.StatusBadRequest},
		{"short window", "e", `"batch_window_ms":1`, http.StatusBadRequest},
		{"window past int32", "f", `"batch_window_ms":4294967396`, http.StatusForbidden},
		{"unknown strategy", "g", `"broker_poison_strategy":"skip"`, http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			extra := ""
			if c.set != "" {
				extra = "," + c.set
			}
			rec := e.Do(t, http.MethodPost, "/v1/triggers", createTriggerBody(appID, c.slug, extra), nil)
			if rec.Code != c.want {
				t.Errorf("create = %d %s, want %d", rec.Code, rec.Body, c.want)
			}
			if c.set == "" {
				return
			}
			if rec := e.Do(t, http.MethodPatch, "/v1/triggers/"+id, json.RawMessage("{"+c.set+"}"), nil); rec.Code != c.want {
				t.Errorf("update = %d %s, want %d", rec.Code, rec.Body, c.want)
			}
		})
	}
	if rec := e.Do(t, http.MethodPatch, "/v1/triggers/"+id, json.RawMessage(`{"max_attempts":0}`), nil); rec.Code != http.StatusBadRequest {
		t.Errorf("update to 0 attempts = %d %s, want 400", rec.Code, rec.Body)
	}
}

// A second enabled queue trigger on the same source is refused by name, on
// create and on resume.
func TestQueueTriggerSourceConflict(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "queue-app")
	create := func(slug string, enabled bool) (int, string) {
		rec := e.Do(t, http.MethodPost, "/v1/triggers", api.CreateTriggerRequest{AppID: appID, Kind: api.TriggerKindQueue,
			Slug: slug, Enabled: &enabled, Config: json.RawMessage(`{"mode":"queue"}`),
			FilterCriteria: &api.FilterCriteria{AND: []api.FilterCriteriaClause{{Op: api.FilterCriteriaOpExists, Field: "x"}}}}, nil)
		if rec.Code != http.StatusCreated {
			return rec.Code, ""
		}
		return rec.Code, decodeTrigger(t, rec.Body.Bytes()).ID
	}
	if code, _ := create("first", true); code != http.StatusCreated {
		t.Fatalf("first = %d", code)
	}
	if code, _ := create("second", true); code != http.StatusConflict {
		t.Fatalf("second = %d, want 409", code)
	}
	code, paused := create("second", false) // the refused one left nothing behind
	if code != http.StatusCreated {
		t.Fatalf("paused = %d, want 201", code)
	}
	if rec := e.Do(t, http.MethodPost, "/v1/triggers/"+paused+"/resume", nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("resume = %d %s, want 409", rec.Code, rec.Body)
	}
}

// After a downgrade the scheduler does not poll the trigger, so enabling it is
// refused; pausing it still works.
func TestResumeTriggerOffPlan(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	appID := apidserver.MustSeedApp(t, e, "downgraded")
	trigger, err := (*e.Store()).CreateTriggerIfUnderQuota(t.Context(), appID, "kafka", "orders", true,
		[]byte(kafkaTriggerConfig), "", 10, 1000, 3, 1024, "commit", api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/triggers/" + trigger.ID.String()
	if rec := e.Do(t, http.MethodPost, path+"/pause", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("pause = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPost, path+"/resume", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("resume = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPatch, path, json.RawMessage(`{"enabled":true}`), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("enable = %d %s, want 403", rec.Code, rec.Body)
	}
}

// The state parameter was ignored, so --state dead_letter listed every record.
func TestListTriggerRecordsByState(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "records-app")
	store := *e.Store()
	trigger, err := store.CreateTriggerIfUnderQuota(t.Context(), appID, "kafka", "orders", true,
		[]byte(kafkaTriggerConfig), "", 10, 1000, 3, 1024, "commit", api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"waiting", "dead"} {
		id, err := store.InsertTriggerRecord(t.Context(), trigger.ID.String(), item, []byte(`{}`), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if item == "dead" {
			if err := store.MarkTriggerRecordDeadLetter(t.Context(), id, "max_attempts"); err != nil {
				t.Fatal(err)
			}
		}
	}
	for query, want := range map[string]int{"": 2, "?state=dead_letter": 1, "?state=pending": 1, "?state=succeeded": 0} {
		rec := e.Do(t, http.MethodGet, "/v1/triggers/"+trigger.ID.String()+"/records"+query, nil, nil)
		var out api.ListTriggerRecordsResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Records) != want {
			t.Errorf("records%s = %d %s, want %d", query, rec.Code, rec.Body, want)
		}
	}
	if rec := e.Do(t, http.MethodGet, "/v1/triggers/"+trigger.ID.String()+"/records?state=bogus", nil, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown state = %d, want 400", rec.Code)
	}
}

// A malformed cursor was a 500, and one whose event is gone read as the end of
// the list.
func TestDeadLetterAndDeliveryCursors(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "cursor-app")
	apidserver.SeedDeadLetterRow(t, e, appID, "only")
	rec := e.Do(t, http.MethodGet, "/v1/apps/cursor-app/dlq", nil, nil)
	var page api.DeadLetterEventsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Events) != 1 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	last := page.Events[0].ID
	for path, want := range map[string]int{
		"/v1/apps/cursor-app/dlq?before=" + last:                                           http.StatusOK, // the end
		"/v1/apps/cursor-app/dlq?before=garbage":                                           http.StatusBadRequest,
		"/v1/apps/cursor-app/dlq?before=" + uuid.NewString():                               http.StatusBadRequest,
		"/v1/apps/cursor-app/dlq?limit=0":                                                  http.StatusBadRequest,
		"/v1/apps/cursor-app/dlq?limit=201":                                                http.StatusBadRequest,
		"/v1/account/dlq?before=" + last:                                                   http.StatusOK,
		"/v1/account/dlq?before=garbage":                                                   http.StatusBadRequest,
		"/v1/account/dlq?before=" + uuid.NewString():                                       http.StatusBadRequest,
		"/v1/apps/cursor-app/event-deliveries?before=garbage":                              http.StatusBadRequest,
		"/v1/apps/cursor-app/event-deliveries?state=bogus":                                 http.StatusBadRequest,
		"/v1/apps/cursor-app/event-deliveries?state=" + string(state.InvocationDeadLetter): http.StatusOK,
	} {
		if rec := e.Do(t, http.MethodGet, path, nil, nil); rec.Code != want {
			t.Errorf("GET %s = %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}
}
