package journeys

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// productWebhookPath is where the journey points the owner's webhook. The
// starter answers it 404, so deliveries retry: the journey checks what was
// queued for the hook, not the receiver.
const productWebhookPath = "/journey/product-events"

// ownerWebhook registers a webhook on the product app that names the
// customer, run and billing document events. Product Control events are refused while Product
// Control is off for the account; the catalog step has already skipped then.
func (r *productControlRun) ownerWebhook(t *testing.T) {
	tg := r.ops.tg
	doc := object(t, tg.ok(t, time.Minute, "webhook", "create", "--app", r.ops.slug,
		"--target-url", tg.appURL(r.ops.slug)+productWebhookPath,
		"--event", "product.customer.created", "--event", "product.run.finished",
		"--event", "product.statement.issued", "--event", "product.credit.issued", "--retry-policy", "none").stdout)
	if r.webhookID = str(doc, "id"); r.webhookID == "" {
		t.Fatalf("webhook create printed no id: %s", compact(doc))
	}
	if secret := str(doc, "webhook_secret"); secret != "" {
		tg.addSensitive(secret)
	}
}

// ownerWebhookEvents waits for the webhook's deliveries: the customer's
// creation and the run's verified success at the quoted price.
func (r *productControlRun) ownerWebhookEvents(t *testing.T) {
	if r.webhookID == "" {
		t.Skip("the owner webhook was not created")
	}
	eventually(t, "the owner webhook got the product events", 3*time.Minute, 5*time.Second, func() (bool, string) {
		events := productWebhookEvents(t, r.ops.tg, r.ops.slug, r.webhookID)
		created, finished := events["product.customer.created"], events["product.run.finished"]
		if len(created) > 1 || len(finished) > 1 {
			t.Fatalf("an event was queued more than once: %v", events)
		}
		if len(created) == 0 || len(finished) == 0 {
			return false, compact(events)
		}
		c, f := created[0], finished[0]
		if str(c, "tenant_id") != r.tenantID || str(c, "plan") != "starter" {
			t.Fatalf("product.customer.created = %s; want tenant %s on starter", compact(c), r.tenantID)
		}
		if str(f, "operation_id") != r.operationID || str(f, "outcome") != "succeeded" || str(f, "feature") != "export" ||
			int64(num(f, "charge_millicents")) != productControlPrice {
			t.Fatalf("product.run.finished = %s; want %s succeeded, charged %d", compact(f), r.operationID, productControlPrice)
		}
		return true, ""
	})
}

// productWebhookEvents lists a webhook's deliveries as event -> payloads.
func productWebhookEvents(t *testing.T, tg *target, app, webhookID string) map[string][]map[string]any {
	t.Helper()
	var page struct {
		Deliveries []struct {
			Event   string `json:"event"`
			Payload string `json:"payload"`
		} `json:"deliveries"`
	}
	out := tg.ok(t, time.Minute, "webhook", "deliveries", "--app", app, webhookID, "--all", "--json").stdout
	if err := json.Unmarshal(out, &page); err != nil {
		t.Fatalf("webhook deliveries: %v: %s", err, tail(string(out), 500))
	}
	events := map[string][]map[string]any{}
	for _, d := range page.Deliveries {
		if !strings.HasPrefix(d.Event, "product.") {
			t.Fatalf("a webhook naming product events got %s", d.Event)
		}
		raw, err := base64.StdEncoding.DecodeString(d.Payload)
		if err != nil {
			raw = []byte(d.Payload)
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("%s payload: %v", d.Event, err)
		}
		events[d.Event] = append(events[d.Event], data)
	}
	return events
}
