package gregalemanifest

import (
	"slices"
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
		`{` + model + `,"harness":{"preset":"codex"}}`:                                "field harness not found",
		`{` + model + `,"code":"x.ts"}`:                                               "field code not found",
		`{` + model + `} hello`:                                                       "followed by other output",
		`{` + model + "}\n---\nhello":                                                 "followed by other output",
		`{"version":2,"model":{"provider":"anthropic","model":"m"},"agent_tools":[]}`: "another @gregale/sdk-node version",
		`{"version":1,"model":{"provider":"custom","model":"m"},"agent_tools":[]}`:    "provider \"custom\"",
		`{"version":1,"model":{"provider":"openai","model":"m"},"agent_tools":[{"name":"web_fetch","description":""}]}`:                       "name of a Gregale tool",
		`{"version":1,"model":{"provider":"openai","model":"m"},"agent_tools":[{"name":"gregale_admit","description":""}]}`:                   "name of a Gregale tool",
		`{"version":1,"model":{"provider":"openai","model":"m"},"agent_tools":[{"name":"a b","description":""}]}`:                             "letters, digits",
		`{"version":1,"model":{"provider":"openai","model":"m"},"agent_tools":[{"name":"a","description":""},{"name":"a","description":""}]}`: "named twice",
		`{"version":1,"model":{"provider":"openai","model":"m"},"agent_tools":[{"name":"a","description":"","mode":"allow"}]}`:                "field mode not found",
		`{` + model + `,"tests":[{"name":"one","allow_tools":["refund"]}]}`:                                                                   "not a tool the agent may use",
		`{` + model + `,"taint_mode":"allow"}`:                                                     "taint_mode must be",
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

// adr: 20261226200000 §6 — an agent without network and secrets has none; a
// secret names its hosts, and its test value is another value.
func TestAgentDefinitionEgress(t *testing.T) {
	const model = `"version":1,"model":{"provider":"anthropic","model":"m"},"agent_tools":[]`
	parse := func(more string) (*api.AgentEgress, error) {
		a, _, err := ParseAgentDefinition("support", "agents/support.ts", []byte(`{`+model+more+`}`), api.PlanPro)
		return a.Egress, err
	}
	if e, err := parse(""); err != nil || e != nil {
		t.Fatalf("no settings = %+v, %v", e, err)
	}
	e, err := parse(`,"network":{"allow":["docs.example.com"]},"secrets":{"STRIPE_KEY":{"from":"payments/STRIPE_KEY","test_from":"payments-test/STRIPE_KEY","hosts":["api.stripe.com"],"headers":["x-key"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if e.AppID != "" || len(e.Secrets) != 1 || e.Secrets[0].Env != "STRIPE_KEY" || e.Secrets[0].TestFrom.Group != "payments-test" ||
		!slices.Equal(e.AllowRules(), []string{"api.stripe.com", "docs.example.com"}) {
		t.Fatalf("egress = %+v, rules %v", e, e.AllowRules())
	}
	const exposed = `,"network":{"allow":["db.example.com:5432"]},"secrets":{"DATABASE_URL":{"from":"payments/DB","exposed":true}}`
	if e, err = parse(exposed); err != nil || !e.Secrets[0].Exposed || !slices.Equal(e.AllowRules(), []string{"db.example.com:5432"}) {
		t.Fatalf("exposed = %+v, %v", e, err)
	}
	if _, _, err := ParseAgentDefinition("support", "agents/support.ts", []byte(`{`+model+exposed+`}`), api.PlanFree); err == nil || !strings.Contains(err.Error(), "paid plan") {
		t.Fatalf("a database port on the free plan: %v", err)
	}
	for more, want := range map[string]string{
		`,"secrets":{"K":{"from":"p/K","exposed":true,"hosts":["a.com"]}}`:    "is exposed",
		`,"network":{"allow":["10.0.0.1"]}`:                                   "public domain name",
		`,"network":{"allow":["*"]}`:                                          "public domain name",
		`,"network":{"deny":["a.com"]}`:                                       "field deny not found",
		`,"secrets":{"K":{"from":"STRIPE_KEY","hosts":["a.com"]}}`:            "secrets.K.from",
		`,"secrets":{"K":{"from":"p/K"}}`:                                     "secrets.K",
		`,"secrets":{"K":{"from":"p/K","test_from":"p/K","hosts":["a.com"]}}`: "must not be the live value",
		`,"secrets":{"K":{"from":"p/K","hosts":["a.com"],"app_id":"x"}}`:      "field app_id not found",
	} {
		if _, err := parse(more); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", more, err, want)
		}
	}
}

// adr: 20261226200000 §5 — what the code says about its tools decides what a
// call needs, and a test case can name one.
func TestAgentDefinitionTools(t *testing.T) {
	a, _, err := ParseAgentDefinition("support", "agents/support.ts", []byte(`{"version":1,"model":{"provider":"openai","model":"m"},"taint_mode":"deny",
		"agent_tools":[{"name":"find","description":"d","read_only":true,"untrusted":true},{"name":"refund","description":"d","requires_approval":true}],
		"tests":[{"name":"one","allow_tools":["refund"]}]}`), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	want := []api.AgentCodeTool{{Name: "find", ReadOnly: true, Untrusted: true}, {Name: "refund", Mode: api.AgentCapabilityApprove}}
	if !slices.Equal(a.CodeTools, want) || a.TaintMode != api.AgentCapabilityDeny {
		t.Fatalf("tools %+v, taint_mode %q", a.CodeTools, a.TaintMode)
	}
}
