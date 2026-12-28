package api

import (
	"fmt"
	"reflect"
	"testing"
)

func TestNormalizeSandboxConnectors(t *testing.T) {
	got, problem := NormalizeSandboxPrivate(&SandboxPrivate{Connectors: []SandboxPrivateConnector{{Connector: "office", Services: []string{"orders-db", "wiki"}, Hosts: []string{"ignored"}}}})
	want := []SandboxPrivateConnector{{Connector: "office", Services: []string{"orders-db", "wiki"},
		Hosts: []string{"orders-db.office.connector.internal", "wiki.office.connector.internal"}}}
	if problem != nil || !reflect.DeepEqual(got.Connectors, want) {
		t.Fatalf("got %+v, %v", got, problem)
	}
	many := make([]string, SandboxPrivateServicesMax+1)
	for i := range many {
		many[i] = fmt.Sprintf("s%d", i)
	}
	for name, in := range map[string][]SandboxPrivateConnector{
		"no services":     {{Connector: "office"}},
		"bad connector":   {{Connector: "Office", Services: []string{"db"}}},
		"address":         {{Connector: "office", Services: []string{"10.0.0.1:22"}}},
		"service twice":   {{Connector: "office", Services: []string{"db", "db"}}},
		"connector twice": {{Connector: "office", Services: []string{"db"}}, {Connector: "office", Services: []string{"wiki"}}},
		"too many in all": {{Connector: "office", Services: many[:SandboxPrivateServicesMax]}, {Connector: "lab", Services: []string{"db"}}},
		"too many in one": {{Connector: "office", Services: many}},
	} {
		if _, problem := NormalizeSandboxPrivate(&SandboxPrivate{Connectors: in}); problem == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
