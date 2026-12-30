// adr: 20261223120000
package gregalemanifest_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

func TestAgentTestCases(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	const tools = "    tools: { gregale_browse: allow }\n"
	const connection = "    connections: [{ name: billing, integration: billing-mcp, path: /mcp, tools: [{ name: refund }, { name: drop, mode: deny }] }]\n"
	for name, tc := range map[string]struct{ yaml, want string }{
		"file and checks":      {yaml: "    tests:\n      - name: one\n        inputs: agents/tests/one.json\n        expect:\n          - { pointer: /a, equals: 1 }\n          - { pointer: /b, contains: x }\n          - { pointer: /c, exists: false }\n"},
		"inline inputs":        {yaml: "    tests: [{ name: one, inputs: { pr: 7 }, advisory: true }]\n"},
		"allowed tool":         {yaml: tools + "    tests: [{ name: one, allow_tools: [gregale_browse] }]\n"},
		"checkout":             {yaml: "    tests: [{ name: one, checkout: acme/shop@" + commit + " }]\n"},
		"managed user":         {yaml: "    tests: [{ name: one, checkout: jane_acme/.github@" + commit + " }]\n"},
		"checkout of dots":     {yaml: "    tests: [{ name: one, checkout: ../shop@" + commit + " }]\n", want: "checkout"},
		"checkout of a branch": {yaml: "    tests: [{ name: one, checkout: acme/shop@main }]\n", want: "checkout"},
		"pull request":         {yaml: "    tests: [{ name: one, checkout: acme/shop@" + commit + ", pull_request: 12 }]\n"},
		"pull request alone":   {yaml: "    tests: [{ name: one, pull_request: 12 }]\n", want: "needs checkout"},
		"bad pull request":     {yaml: "    tests: [{ name: one, checkout: acme/shop@" + commit + ", pull_request: -1 }]\n", want: "pull_request"},
		"tool not declared":    {yaml: tools + "    tests: [{ name: one, allow_tools: [gregale_sandbox] }]\n", want: "allow_tools"},
		"connection tool":      {yaml: connection + "    tests: [{ name: one, allow_tools: [billing__refund] }]\n"},
		"denied connection":    {yaml: connection + "    tests: [{ name: one, allow_tools: [billing__drop] }]\n", want: "allow_tools"},
		"unlisted connection":  {yaml: connection + "    tests: [{ name: one, allow_tools: [billing__other] }]\n", want: "allow_tools"},
		"bad name":             {yaml: "    tests: [{ name: One }]\n", want: "tests[0].name"},
		"same name twice":      {yaml: "    tests: [{ name: one }, { name: one }]\n", want: "declared twice"},
		"file outside":         {yaml: "    tests: [{ name: one, inputs: ../x.json }]\n", want: "inputs"},
		"inputs not object":    {yaml: "    tests: [{ name: one, inputs: [1] }]\n", want: "JSON object"},
		"no check in expect":   {yaml: "    tests: [{ name: one, expect: [{ pointer: /a }] }]\n", want: "exactly one"},
		"two checks in one":    {yaml: "    tests: [{ name: one, expect: [{ pointer: /a, equals: 1, exists: true }] }]\n", want: "exactly one"},
		"pointer not rooted":   {yaml: "    tests: [{ name: one, expect: [{ pointer: a, exists: true }] }]\n", want: "pointer"},
		"unknown key in case":  {yaml: "    tests: [{ name: one, tool: x }]\n", want: "tool"},
		"too many": {yaml: "    tests:\n" + strings.Repeat("      - { name: x }\n", api.AgentTestsPerAgent+1),
			want: "exceed the limit"},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := gregalemanifest.ParseBytes([]byte(oneAgent(tc.yaml)))
			if err == nil {
				err = m.ValidateForPlan(api.PlanPro)
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestResolveAgentTestInputs(t *testing.T) {
	parse := func() *gregalemanifest.Manifest {
		m, err := gregalemanifest.ParseBytes([]byte(oneAgent("    tests:\n      - { name: one, inputs: agents/tests/one.json, expect: [{ pointer: /ok, equals: true }] }\n      - { name: two, inputs: { pr: 7 }, checkout: acme/shop@0123456789abcdef0123456789abcdef01234567, pull_request: 12 }\n")))
		if err != nil {
			t.Fatal(err)
		}
		if err := m.ValidateForPlan(api.PlanPro); err != nil {
			t.Fatal(err)
		}
		return m
	}
	files := map[string]string{"agents/triage.md": "Triage.", "agents/tests/one.json": "{\n \"pr\": 9\n}\n"}
	read := func(file string, _ int) ([]byte, error) {
		if body, ok := files[file]; ok {
			return []byte(body), nil
		}
		return nil, nil
	}
	m := parse()
	if got := m.AgentFiles(); len(got) != 2 || got[1] != "agents/tests/one.json" {
		t.Fatalf("files = %v", got)
	}
	if err := m.ResolveAgents(read); err != nil {
		t.Fatal(err)
	}
	cases, err := m.Agents[0].AgentTests()
	if err != nil || len(cases) != 2 || string(cases[0].Inputs) != `{"pr":9}` || string(cases[1].Inputs) != `{"pr":7}` || string(cases[0].Expect[0].Equals) != "true" {
		t.Fatalf("cases = %+v, %v", cases, err)
	}
	if c := cases[1].Checkout; cases[0].Checkout != nil || c == nil || c.Repository != "acme/shop" || c.Commit != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("checkouts = %+v, %+v", cases[0].Checkout, c)
	}
	if g := cases[1].GitHubTarget(); cases[0].GitHubTarget() != nil || g == nil || g.Repository != "acme/shop" || g.Number != 12 {
		t.Fatalf("pull requests = %+v, %+v", cases[0].GitHubTarget(), g)
	}
	for _, body := range []string{"", "[1]", "not json"} {
		files["agents/tests/one.json"] = body
		if err := parse().ResolveAgents(read); err == nil {
			t.Fatalf("inputs %q were accepted", body)
		}
	}
	delete(files, "agents/tests/one.json")
	if err := parse().ResolveAgents(read); err == nil {
		t.Fatal("a missing inputs file was accepted")
	}
}
