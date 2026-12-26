// adr: 20261226014200 — --network-rules reads a strict JSON list, and
// clearing the request rules says so on the wire without touching the
// session's domain rules.
package main_test

import (
	"encoding/json"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxNetworkRulesInput(t *testing.T) {
	for in, ok := range map[string]bool{
		`[{"hosts":["api.example.com"],"action":"block"}]`: true,
		`[]`: false,
		`{}`: false,
		`[{"hosts":["api.example.com"],"action":"block","method":["GET"]}]`: false,
	} {
		rules, err := main.SandboxNetworkRulesInput("-", strings.NewReader(in))
		if (err == nil) != ok || ok && len(rules) != 1 {
			t.Errorf("%s = %v, %v", in, rules, err)
		}
	}
	if rules, err := main.SandboxNetworkRulesInput("", nil); rules != nil || err != nil {
		t.Errorf("no file = %v, %v", rules, err)
	}
}

func TestSandboxNetworkRulesRequest(t *testing.T) {
	req, problem := main.SandboxNetworkRulesRequest(false, []api.SandboxRequestRule{})
	raw, _ := json.Marshal(req)
	if problem != "" || string(raw) != `{"network":{"mode":"","request_rules":[]}}` {
		t.Errorf("clear = %s %q", raw, problem)
	}
	if _, problem := main.SandboxNetworkRulesRequest(true, []api.SandboxRequestRule{}); problem == "" {
		t.Error("--clear-rules beside request rules would keep the domain rules")
	}
}
