package gregalemanifest

import (
	"strings"
	"testing"
)

func TestManifestReleaseEventHandlerCheck(t *testing.T) {
	const yaml = `event_triggers: []
event_handler_check:
  timeout_seconds: 180
  subscriber:
    app: accounting
    deployment_id: 83403ab6-aff2-4a92-a53c-a1bef81b1843
  fixtures:
    - name: invoice-paid
      source: billing.us
      type: invoice.paid
      data: '{"amount":150}'
      require_ack: true
      expect_event:
        source: ledger
        type: invoice.recorded
        data: '{"invoice_id":"invoice-42"}'
`
	const toml = `[triggers]
event = []
[event_handler_check]
timeout_seconds = 180
[event_handler_check.subscriber]
app = 'accounting'
deployment_id = '83403ab6-aff2-4a92-a53c-a1bef81b1843'
[[event_handler_check.fixtures]]
name = 'invoice-paid'
source = 'billing.us'
type = 'invoice.paid'
data = '{"amount":150}'
require_ack = true
[event_handler_check.fixtures.expect_event]
source = 'ledger'
type = 'invoice.recorded'
data = '{"invoice_id":"invoice-42"}'
`
	for _, tt := range []struct {
		name, input, wantError string
		parse                  func([]byte) (*Manifest, error)
	}{
		{"yaml", yaml, "", ParseBytes},
		{"toml", toml, "", ParseTOMLBytes},
		{"missing subscriptions", strings.TrimPrefix(yaml, "event_triggers: []\n"), "explicit event subscription declaration", ParseBytes},
		{"invalid fixture", strings.Replace(yaml, `{"amount":150}`, `{amount}`, 1), "valid JSON", ParseBytes},
		{"empty expected data", strings.Replace(yaml, `{"invoice_id":"invoice-42"}`, `{}`, 1), "nonempty JSON object", ParseBytes},
		{"invalid subscriber release", strings.Replace(yaml, "83403ab6-aff2-4a92-a53c-a1bef81b1843", "latest", 1), "deployment UUID", ParseBytes},
		{"subscriber without output", yaml[:strings.Index(yaml, "      expect_event:")], "at least one expect_event", ParseBytes},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, err := tt.parse([]byte(tt.input))
			if err == nil {
				err = m.Validate()
			}
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("manifest = %v, want %q", err, tt.wantError)
				}
				return
			}
			if err != nil || m.EventHandlerCheck == nil || m.EventHandlerCheck.TimeoutSeconds != 180 ||
				len(m.EventHandlerCheck.Fixtures) != 1 || !m.EventHandlerCheck.Fixtures[0].RequireAck {
				t.Fatalf("manifest = %+v, %v", m, err)
			}
			if event := m.EventHandlerCheck.Fixtures[0].ExpectEvent; event == nil || event.Type != "invoice.recorded" || event.Data != `{"invoice_id":"invoice-42"}` {
				t.Fatalf("expected event = %+v", event)
			}
			if sub := m.EventHandlerCheck.Subscriber; sub == nil || sub.App != "accounting" || sub.DeploymentID != "83403ab6-aff2-4a92-a53c-a1bef81b1843" {
				t.Fatalf("subscriber = %+v", sub)
			}
		})
	}
}
