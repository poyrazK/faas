// ADR-20261217075549: an app webhook may name Product Control events only
// where Product Control releases the account.
package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func TestProductWebhookEventsFollowProductControl(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "product")
	hook := api.CreateAppWebhookRequest{TargetURL: "https://example.com/product", WebhookSecret: "shh-test",
		EventFilter: []string{api.ProductEventRunFinished, api.ProductEventCapReached}}
	if res := e.Do(t, http.MethodPost, "/v1/apps/product/webhooks", hook, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("product events offered before release: %d %s", res.Code, res.Body)
	}
	(*e.S()).WithProductControlEnabled(true)
	if res := e.Do(t, http.MethodPost, "/v1/apps/product/webhooks", hook, nil); res.Code != http.StatusCreated {
		t.Fatalf("released product webhook: %d %s", res.Code, res.Body)
	}
}
