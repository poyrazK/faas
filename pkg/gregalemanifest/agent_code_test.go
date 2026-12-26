package gregalemanifest

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentWithCodeTakesOnlyNameAndCode(t *testing.T) {
	for entry, want := range map[string]string{
		"{name: support, code: agents/support.ts}":                              "",
		"{name: support, code: agents/support.py}":                              "must be a .ts",
		"{name: support, code: ../support.ts}":                                  "relative path inside",
		"{name: support, code: agents/support.ts, timeout: 5m}":                 "only name and code",
		"{name: support, code: agents/support.ts, prompt: p.md}":                "only name and code",
		"{name: support, code: agents/support.ts, harness: { preset: codex } }": "only name and code",
	} {
		m, err := ParseBytes([]byte("agents_only: true\nagents:\n  - " + entry + "\n"))
		if err == nil {
			err = m.ValidateForPlan(api.PlanPro)
		}
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: %v", entry, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: error %v, want %q", entry, err, want)
		case want == "":
			if files := m.AgentFiles(); len(files) != 0 {
				t.Errorf("a code agent reads no prompt files, got %v", files)
			}
			if err := m.ResolveAgents(func(string, int) ([]byte, error) { t.Fatal("read a file"); return nil, nil }); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestParseAgentDefinition(t *testing.T) {
	const model = `"version":1,"model":{"provider":"anthropic","model":"claude-sonnet-5-5"},"agent_tools":[]`
	a, d, err := ParseAgentDefinition("support", "agents/support.ts", []byte(`{`+model+`,"tools":{"gregale_sandbox":"allow"},
		"timeout":"5m","budget_usd":"0.50","result_schema":{"type":"object","properties":{"n":{"type":"integer"}}},
		"triggers":[{"schedule":"0 7 * * 1"}],"tests":[{"name":"one","inputs":{"q":1},"expect":[{"pointer":"/n","equals":2}]}],
		"rollout":{"share":20,"runs":10}}`), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "support" || a.Timeout != "5m" || a.Harness.Models["anthropic"] != "ANTHROPIC_BASE_URL" || len(a.Harness.Run) != 3 || d.Model.Model != "claude-sonnet-5-5" {
		t.Fatalf("agent = %+v", a)
	}
	if triggers, err := a.AgentTriggers(); err != nil || len(triggers) != 1 {
		t.Fatalf("triggers = %v, %v", triggers, err)
	}
	if tests, err := a.AgentTests(); err != nil || len(tests) != 1 {
		t.Fatalf("tests = %v, %v", tests, err)
	}
	for raw, want := range map[string]string{
		`{` + model + `,"harness":{"preset":"codex"}}`: "field harness not found",
		`{` + model + `,"code":"x.ts"}`:                "field code not found",
		`{` + model + `} hello`:                        "followed by other output",
		`{` + model + "}\n---\nhello":                  "followed by other output",
		`{"version":2,"model":{"provider":"anthropic","model":"m"},"agent_tools":[]}`:              "another @gregale/sdk-node version",
		`{"version":1,"model":{"provider":"custom","model":"m"},"agent_tools":[]}`:                 "provider \"custom\"",
		`{` + model + `,"timeout":"9h"}`:                                                           "exceeds the pro plan's limit",
		`{` + model + `,"tools":{"shell":"allow"}}`:                                                "is not one of",
		`{` + model + `,"tests":[{"name":"one","inputs":"a.json"}]}`:                               "must be an object",
		`{` + model + `,"description":"` + strings.Repeat("x", api.AgentDefinitionMaxBytes) + `"}`: "at most",
	} {
		if _, _, err := ParseAgentDefinition("support", "agents/support.ts", []byte(raw), api.PlanPro); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.120s: error %v, want %q", raw, err, want)
		}
	}
}
