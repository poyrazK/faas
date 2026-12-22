package agents_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestAgentConnectionsPolicy(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	connection := func(name, rest string) string {
		return fmt.Sprintf(`{"connections":[{"name":%q,%s}]}`, name, rest)
	}
	good := connection("billing", `"integration":"`+id+`","path":"/mcp","trusted":true,"tools":[{"name":"lookup","read_only":true},{"name":"refund"},{"name":"note","mode":"allow"}]`)
	tools := func(s string) string {
		return connection("billing", `"integration":"`+id+`","path":"/mcp","tools":`+s)
	}
	for _, tc := range []struct {
		name, data, want string
		off              bool
	}{
		{name: "accepted", data: good},
		{name: "switched off", data: good, off: true, want: "not available yet"},
		{name: "unknown data", data: `{"databases":["x"]}`, want: "databases"},
		{name: "unknown provider", data: connection("jira", `"provider":"jira","tools":[{"name":"get_issue"}]`), want: ".provider must be one of"},
		{name: "provider and integration", data: connection("linear", `"provider":"linear","integration":"`+id+`","tools":[{"name":"a"}]`), want: "takes no integration"},
		{name: "provider and path", data: connection("linear", `"provider":"linear","path":"/mcp","tools":[{"name":"a"}]`), want: "no path"},
		{name: "trusted provider", data: connection("linear", `"provider":"linear","trusted":true,"tools":[{"name":"a"}]`), want: ".trusted is only for"},
		{name: "provider without tools", data: connection("linear", `"provider":"linear","tools":[]`), want: ".tools must list"},
		{name: "underscore in the name", data: connection("my_server", `"integration":"`+id+`","path":"/mcp","tools":[{"name":"a"}]`), want: ".name must be"},
		{name: "not an integration ID", data: connection("billing", `"integration":"billing","path":"/mcp","tools":[{"name":"a"}]`), want: ".integration must be"},
		{name: "path with a query", data: connection("billing", `"integration":"`+id+`","path":"/mcp?x=1","tools":[{"name":"a"}]`), want: ".path must be"},
		{name: "path that climbs", data: connection("billing", `"integration":"`+id+`","path":"/mcp/../admin","tools":[{"name":"a"}]`), want: ".path must be"},
		{name: "no tools", data: tools(`[]`), want: ".tools must list"},
		{name: "tool twice", data: tools(`[{"name":"a"},{"name":"a"}]`), want: "named twice"},
		{name: "tool mode", data: tools(`[{"name":"a","mode":"yes"}]`), want: ".mode must be"},
		{name: "tool name", data: tools(`[{"name":"a b"}]`), want: ".name must be"},
		{name: "joined name too long", data: tools(`[{"name":"` + strings.Repeat("a", 56) + `"}]`), want: "longer than 64"},
		{name: "too many tools", data: tools(`[` + strings.TrimSuffix(strings.Repeat(`{"name":"a"},`, 33), ",") + `]`), want: "at most 32"},
		{name: "too many connections", data: `{"connections":[` + strings.TrimSuffix(strings.Repeat(`{"name":"a","tools":[]},`, 9), ",") + `]}`, want: "at most 8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			h := newHandler(store)
			h.ConnectionsEnabled = !tc.off
			body := `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","capability_policy":{"data":` + tc.data + `}}`
			rec := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", body, nil)
			if tc.want != "" {
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) || store.spec.CapabilityPolicy != nil {
					t.Fatalf("%d %s", rec.Code, rec.Body)
				}
				return
			}
			if rec.Code != http.StatusCreated {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			p := store.spec.CapabilityPolicy
			for tool, mode := range map[string]string{"billing__lookup": "allow", "billing__refund": "approve", "billing__note": "allow", "billing__other": "deny"} {
				if got := p.Mode(tool); got != mode {
					t.Errorf("%s runs under %s, want %s", tool, got, mode)
				}
			}
		})
	}
}

func TestConnectionIntegrationProblem(t *testing.T) {
	store := &fakeStore{err: fmt.Errorf("%w: billing", agentstore.ErrConnectionIntegration)}
	h := newHandler(store)
	rec := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p"}`, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), api.CodeAgentIntegrationInvalid) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestPolicyNamesAProvider(t *testing.T) {
	store := &fakeStore{}
	h := newHandler(store)
	h.ConnectionsEnabled = true
	rec := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p",
		"capability_policy":{"data":{"connections":[{"name":"tasks","provider":"linear","tools":[{"name":"list_issues","read_only":true},{"name":"save_issue"}]}]}}}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	p := store.spec.CapabilityPolicy
	if c := p.Connections()[0]; c.Provider != "linear" || c.Integration != "" || c.Path != "" || p.Mode("tasks__list_issues") != "allow" || p.Mode("tasks__save_issue") != "approve" {
		t.Errorf("stored %+v", c)
	}
}
