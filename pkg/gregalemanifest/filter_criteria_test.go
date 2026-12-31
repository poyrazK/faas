// adr: 20261231100000
package gregalemanifest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A filter value in YAML never parsed: every type failed the whole manifest.
func TestFilterValueFromYAML(t *testing.T) {
	for _, c := range []struct{ yaml, want string }{
		{"order.created", `"order.created"`},
		{`"42"`, `"42"`},
		{"42", "42"},
		{"1.5", "1.5"},
		{"true", "true"},
		{"2026-12-31", `"2026-12-31"`},
		{"[a, 1]", `["a",1]`},
		{"{a: {b: 1}}", `{"a":{"b":1}}`},
	} {
		t.Run(c.yaml, func(t *testing.T) {
			m, err := ParseBytes([]byte(fmt.Sprintf(`triggers:
  - kind: nats
    app: my-api
    slug: orders
    config: {url: "nats://broker.example.com:4222", stream: ORDERS, durable: orders}
    filter_criteria:
      payload:
        - {op: eq, path: $.event.type, value: %s}
`, c.yaml)))
			if err != nil {
				t.Fatal(err)
			}
			filter := m.Triggers[0].FilterCriteria
			if got := string(filter.API().Payload[0].Value); got != c.want {
				t.Fatalf("value = %s, want %s", got, c.want)
			}
			for name, trip := range map[string]func(*FilterCriteria) error{
				"yaml": func(out *FilterCriteria) error {
					b, err := yaml.Marshal(filter)
					if err != nil {
						return err
					}
					return yaml.Unmarshal(b, out)
				},
				"json": func(out *FilterCriteria) error {
					b, err := json.Marshal(filter)
					if err != nil {
						return err
					}
					return json.Unmarshal(b, out)
				},
			} {
				var out FilterCriteria
				if err := trip(&out); err != nil {
					t.Fatalf("%s round trip: %v", name, err)
				}
				if got := string(out.Payload[0].Value); got != c.want {
					t.Fatalf("%s round trip = %s, want %s", name, got, c.want)
				}
			}
		})
	}
}

func TestFilterCriteriaRefusedInManifest(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{Kind: TriggerKindKafka, App: "my-api", Slug: "orders", Config: kafkaConfig,
		FilterCriteria: &FilterCriteria{Payload: []FilterClause{{Op: FilterOpEq, Field: "type", Value: FilterValue(`"a"`)}}}}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "trigger[0]: filter_criteria.payload[0]") {
		t.Fatalf("Validate() = %v, want the payload clause refused", err)
	}
}
