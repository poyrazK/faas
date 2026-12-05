package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func TestEventRoutingImpactAPIProvidesReceiptLinks(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "preview-impact")
	if _, _, err := (*e.Store()).UpsertEventSubscription(context.Background(), (*e.Acct()).ID, app, "billing.*", "invoice.paid", nil); err != nil {
		t.Fatal(err)
	}
	from := time.Now().Add(-time.Hour)
	rec := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
		ID: "retained-invoice", Source: "billing.us", Type: "invoice.paid", Data: json.RawMessage(`{"private":"body-stays-server-side"}`),
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("publish %d %s", rec.Code, rec.Body)
	}
	path := "/v1/apps/preview-impact/event-subscriptions/impact-preview"
	req := api.EventRoutingImpactRequest{From: from, Until: time.Now().Add(time.Hour), EventSubscriptions: []api.EventSubscriptionSpec{}}
	rec = e.Do(t, http.MethodPost, path, req, nil)
	var report api.EventRoutingImpactResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &report) != nil || rec.Header().Get("Cache-Control") != "no-store" ||
		report.ExaminedCount != 1 || report.LossReasons["subscription_removed"] != 1 || len(report.Examples) != 1 || strings.Contains(rec.Body.String(), "body-stays-server-side") {
		t.Fatalf("impact %d %s", rec.Code, rec.Body)
	}
	link, err := url.Parse(report.Examples[0].ReceiptURL)
	if err != nil || link.Path != "/v1/events/receipt" || link.Query().Get("source") != "billing.us" || link.Query().Get("id") != "retained-invoice" {
		t.Fatalf("receipt URL %v, %v", link, err)
	}
	req.EventSubscriptions = nil
	if rec := e.Do(t, http.MethodPost, path, req, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing proposed subscription set %d %s", rec.Code, rec.Body)
	}
}

func TestEventRoutingImpactAPIReadScopes(t *testing.T) {
	for _, tc := range []struct {
		scope string
		want  int
	}{{api.ScopeAppsRead, http.StatusOK}, {api.ScopeEventsPublish, http.StatusForbidden}} {
		t.Run(tc.scope, func(t *testing.T) {
			e := apidserver.SetupWithScopes(t, []string{tc.scope})
			apidserver.MustSeedApp(t, e, "impact-scope")
			req := api.EventRoutingImpactRequest{From: time.Now().Add(-time.Hour), Until: time.Now(), EventSubscriptions: []api.EventSubscriptionSpec{}}
			rec := e.Do(t, http.MethodPost, "/v1/apps/impact-scope/event-subscriptions/impact-preview", req, nil)
			if rec.Code != tc.want {
				t.Fatalf("impact scope %s gave %d, want %d: %s", tc.scope, rec.Code, tc.want, rec.Body)
			}
		})
	}
}
