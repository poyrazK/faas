// adr: 20261129210000 — data-api hooks on/off/actions deliver a table's row
// changes to an app webhook without code.
package main_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// webhooksAPI fakes the app's webhook routes; the hooks status routes 404,
// which the commands treat as "publishing unknown".
type webhooksAPI struct {
	mu      sync.Mutex
	hooks   []api.AppWebhookResponse
	created []api.CreateAppWebhookRequest
	updates map[string]api.UpdateAppWebhookRequest
	deleted []string
}

func newWebhooksClient(t *testing.T, fake *webhooksAPI) *api.Client {
	t.Helper()
	fake.updates = map[string]api.UpdateAppWebhookRequest{}
	const base = "/v1/apps/shop-data/webhooks"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, base), "/")
		switch {
		case r.URL.Path == base && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(fake.hooks)
		case r.URL.Path == base && r.Method == http.MethodPost:
			var req api.CreateAppWebhookRequest
			_ = json.Unmarshal(body, &req)
			fake.created = append(fake.created, req)
			row := api.AppWebhookResponse{ID: "new-hook", TargetURL: req.TargetURL, EventFilter: req.EventFilter, Enabled: true, DataChange: req.DataChange}
			fake.hooks = append(fake.hooks, row)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(row)
		case strings.HasPrefix(r.URL.Path, base+"/") && r.Method == http.MethodPatch:
			var req api.UpdateAppWebhookRequest
			_ = json.Unmarshal(body, &req)
			fake.updates[id] = req
			i := slices.IndexFunc(fake.hooks, func(h api.AppWebhookResponse) bool { return h.ID == id })
			if req.EventFilter != nil {
				fake.hooks[i].EventFilter = *req.EventFilter
				if !slices.Contains(*req.EventFilter, api.DataAPIChangeWebhookEvent) {
					fake.hooks[i].DataChange = nil
				}
			}
			if req.DataChange != nil {
				fake.hooks[i].DataChange = req.DataChange
			}
			_ = json.NewEncoder(w).Encode(fake.hooks[i])
		case strings.HasPrefix(r.URL.Path, base+"/") && r.Method == http.MethodDelete:
			fake.deleted = append(fake.deleted, id)
			fake.hooks = slices.DeleteFunc(fake.hooks, func(h api.AppWebhookResponse) bool { return h.ID == id })
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return api.NewClient(server.URL, "test-token")
}

func TestDataAPIHooksOnCreatesAWebhookForRowChanges(t *testing.T) {
	fake := &webhooksAPI{}
	client := newWebhooksClient(t, fake)
	rule := api.AppWebhookDataChangeRule{Table: "api.orders", Ops: []string{"update"}, Changed: []string{"status"}}
	receipt, err := main.DataAPIHooksOn(context.Background(), client, "shop-data", "https://example.com/orders", "", rule)
	if err != nil || len(fake.created) != 1 {
		t.Fatalf("on: %+v %v", receipt, err)
	}
	req := fake.created[0]
	if !slices.Equal(req.EventFilter, []string{api.DataAPIChangeWebhookEvent}) || len(req.DataChange.Rules) != 1 || req.WebhookSecret == "" || receipt.Secret != req.WebhookSecret {
		t.Fatalf("create request %+v receipt %+v", req, receipt)
	}
	text := main.DataAPIHookActionsText("on", receipt)
	for _, want := range []string{"https://example.com/orders", "api.orders: update (updates changing status)", "Signing secret (shown once)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text %q lacks %q", text, want)
		}
	}
}

func TestDataAPIHooksOnAddsARuleToTheWebhookForTheURL(t *testing.T) {
	fake := &webhooksAPI{hooks: []api.AppWebhookResponse{{ID: "h1", TargetURL: "https://example.com/hook", Enabled: true,
		EventFilter: []string{"deployment.live", api.DataAPIChangeWebhookEvent},
		DataChange:  &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: "api.orders"}, {Table: "api.users"}}}}}}
	client := newWebhooksClient(t, fake)
	_, err := main.DataAPIHooksOn(context.Background(), client, "shop-data", "https://example.com/hook", "", api.AppWebhookDataChangeRule{Table: "api.orders", Ops: []string{"delete"}})
	if err != nil || len(fake.created) != 0 {
		t.Fatalf("on: %v created %d", err, len(fake.created))
	}
	update := fake.updates["h1"]
	if update.DataChange == nil || len(update.DataChange.Rules) != 2 || update.DataChange.Rules[1].Table != "api.orders" || !slices.Equal(update.DataChange.Rules[1].Ops, []string{"delete"}) {
		t.Fatalf("a rule for the same table is replaced: %+v", update.DataChange)
	}
	if !slices.Equal(*update.EventFilter, []string{"deployment.live", api.DataAPIChangeWebhookEvent}) {
		t.Fatalf("filter %v", *update.EventFilter)
	}
}

func TestDataAPIHooksOnRefusesAWebhookOfEveryStandardEvent(t *testing.T) {
	fake := &webhooksAPI{hooks: []api.AppWebhookResponse{{ID: "h1", TargetURL: "https://example.com/hook", Enabled: true}}}
	client := newWebhooksClient(t, fake)
	_, err := main.DataAPIHooksOn(context.Background(), client, "shop-data", "https://example.com/hook", "", api.AppWebhookDataChangeRule{Table: "api.orders"})
	if err == nil || !strings.Contains(err.Error(), "every standard event") || len(fake.updates) != 0 {
		t.Fatalf("err %v updates %v", err, fake.updates)
	}
}

func TestDataAPIHooksOffRemovesRulesAndEmptyWebhooks(t *testing.T) {
	orders := api.AppWebhookDataChangeRule{Table: "api.orders"}
	fake := &webhooksAPI{hooks: []api.AppWebhookResponse{
		{ID: "only-changes", TargetURL: "https://a.example/", EventFilter: []string{api.DataAPIChangeWebhookEvent},
			DataChange: &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{orders}}},
		{ID: "with-deploys", TargetURL: "https://b.example/", EventFilter: []string{"deployment.live", api.DataAPIChangeWebhookEvent},
			DataChange: &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{orders}}},
		{ID: "two-tables", TargetURL: "https://c.example/", EventFilter: []string{api.DataAPIChangeWebhookEvent},
			DataChange: &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{orders, {Table: "api.users"}}}},
		{ID: "unrelated", TargetURL: "https://d.example/", EventFilter: []string{"deployment.live"}},
	}}
	client := newWebhooksClient(t, fake)
	receipt, err := main.DataAPIHooksOff(context.Background(), client, "shop-data", "api.orders", "")
	if err != nil || len(receipt.Actions) != 3 {
		t.Fatalf("off: %+v %v", receipt, err)
	}
	if !slices.Equal(fake.deleted, []string{"only-changes"}) {
		t.Fatalf("deleted %v", fake.deleted)
	}
	if f := fake.updates["with-deploys"].EventFilter; f == nil || !slices.Equal(*f, []string{"deployment.live"}) {
		t.Fatalf("with-deploys keeps its other events: %+v", fake.updates["with-deploys"])
	}
	if dc := fake.updates["two-tables"].DataChange; dc == nil || len(dc.Rules) != 1 || dc.Rules[0].Table != "api.users" {
		t.Fatalf("two-tables keeps its other rule: %+v", fake.updates["two-tables"])
	}
	if _, ok := fake.updates["unrelated"]; ok {
		t.Fatal("a webhook without rules was changed")
	}
	if _, err := main.DataAPIHooksOff(context.Background(), client, "shop-data", "api.orders", ""); err == nil {
		t.Fatal("removing a rule that no webhook has succeeded")
	}
}

func TestDataAPIHookActionsTextHintsWhenHooksAreOff(t *testing.T) {
	receipt := main.DataAPIHookActionsReceipt{App: "shop-data", Publishing: false}
	if text := main.DataAPIHookActionsText("actions", receipt); !strings.Contains(text, "no change actions") {
		t.Fatalf("empty: %q", text)
	}
	on := main.DataAPIHookActionsReceipt{App: "shop-data", Actions: []main.DataAPIHookAction{{TargetURL: "https://a.example/", Enabled: true,
		Rules: []api.AppWebhookDataChangeRule{{Table: "api.orders"}}}}}
	if text := main.DataAPIHookActionsText("on", on); !strings.Contains(text, "hooks enable shop-data") {
		t.Fatalf("hint missing: %q", text)
	}
}
