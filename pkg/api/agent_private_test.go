package api_test

// adr: 20261230130000 §1

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestNormalizeAgentPrivate(t *testing.T) {
	apps := func(a ...api.AgentPrivateApp) *api.AgentPrivateAccess { return &api.AgentPrivateAccess{Apps: a} }
	connector := func(c api.AgentPrivateConnector) *api.AgentPrivateAccess {
		return &api.AgentPrivateAccess{Connectors: []api.AgentPrivateConnector{c}}
	}
	many := make([]api.AgentPrivateApp, api.SandboxPrivateAppsMax+1)
	for _, tc := range []struct {
		name string
		in   *api.AgentPrivateAccess
		want *api.AgentPrivateAccess
		err  string
	}{
		{name: "none"},
		{name: "empty", in: &api.AgentPrivateAccess{}},
		{name: "production is stored empty", in: apps(api.AgentPrivateApp{App: "orders", Environment: "production", ReadOnly: true}),
			want: apps(api.AgentPrivateApp{App: "orders", ReadOnly: true})},
		{name: "one app in two environments", in: apps(api.AgentPrivateApp{App: "orders"}, api.AgentPrivateApp{App: "orders", Environment: "staging"}),
			want: apps(api.AgentPrivateApp{App: "orders"}, api.AgentPrivateApp{App: "orders", Environment: "staging"})},
		{name: "twice", in: apps(api.AgentPrivateApp{App: "orders"}, api.AgentPrivateApp{App: "orders", Environment: "production", ReadOnly: true}), err: "names orders.internal twice"},
		{name: "not an app", in: apps(api.AgentPrivateApp{App: "Orders!"}), err: "is not an app name"},
		{name: "too many", in: apps(many...), err: "at most"},
		{name: "connector", in: connector(api.AgentPrivateConnector{Connector: "office", Services: []string{"orders-db"}, ReadOnly: true}),
			want: connector(api.AgentPrivateConnector{Connector: "office", Services: []string{"orders-db"}, ReadOnly: true})},
		{name: "connector that says nothing", in: connector(api.AgentPrivateConnector{Connector: "office", Services: []string{"orders-db"}}), err: "must say read_only"},
		{name: "connector without a service", in: connector(api.AgentPrivateConnector{Connector: "office", Trusted: true}), err: "capability_policy.private.connectors"},
	} {
		got, problem := api.NormalizeAgentPrivate(tc.in)
		if tc.err != "" {
			if problem == nil || !strings.Contains(problem.Detail, tc.err) {
				t.Errorf("%s: %v, want %q", tc.name, problem, tc.err)
			}
			continue
		}
		if problem != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, %v", tc.name, got, problem)
		}
	}
}

func TestAgentPrivateAccess(t *testing.T) {
	p := &api.AgentPrivateAccess{
		Apps: []api.AgentPrivateApp{{App: "orders"}, {App: "orders", Environment: "staging", Trusted: true}},
		Connectors: []api.AgentPrivateConnector{{Connector: "office", Services: []string{"db", "wiki"}, ReadOnly: true},
			{Connector: "lab", Services: []string{"printer"}, Trusted: true}},
	}
	want := []string{"orders.internal", "orders.staging.internal", "db.office.connector.internal", "wiki.office.connector.internal", "printer.lab.connector.internal"}
	if got := p.Hosts(); !reflect.DeepEqual(got, want) {
		t.Errorf("hosts %v", got)
	}
	for _, environment := range []string{"", "production", api.DefaultEnvScope} {
		if a, ok := p.App("orders", environment); !ok || a.Trusted {
			t.Errorf("orders in %q: %+v %v", environment, a, ok)
		}
	}
	if _, ok := p.App("orders", "qa"); ok {
		t.Error("an environment it does not name")
	}
	if c, ok := p.Service("wiki", "office"); !ok || !c.ReadOnly {
		t.Errorf("wiki: %+v %v", c, ok)
	}
	if _, ok := p.Service("printer", "office"); ok {
		t.Error("another connector's service")
	}
	reads := p.ReadsOnly()
	if len(reads.Apps) != 2 || !reads.Apps[0].ReadOnly || !reads.Apps[1].ReadOnly || !reads.Apps[1].Trusted || len(reads.Connectors) != 1 || reads.Connectors[0].Connector != "office" {
		t.Errorf("reads only: %+v", reads)
	}
	if p.Apps[0].ReadOnly {
		t.Error("the version's own access changed")
	}
	var none *api.AgentPrivateAccess
	if none.Hosts() != nil || none.ReadsOnly() != nil || (&api.AgentPrivateAccess{Connectors: p.Connectors[1:]}).ReadsOnly() != nil {
		t.Error("no access gave some")
	}
}
