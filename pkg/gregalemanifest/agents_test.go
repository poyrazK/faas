package gregalemanifest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

func oneAgent(extra string) string {
	return "agents:\n  - name: triage\n    harness: { preset: codex }\n    prompt: agents/triage.md\n" + extra
}

func TestAgentsSection(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		plan       api.Plan
		want       string // empty: valid
	}{
		{"minimal", oneAgent(""), api.PlanHobby, ""},
		{"full", oneAgent("    ram_mb: 1024\n    timeout: 90s\n    models: { openai: main }\n    budget_usd: \"0.50\"\n    tools: { web_fetch: allow }\n    sensitive: [web_fetch]\n    tool_calls: 5\n    deliver: [{ type: bucket, bucket: reports, prefix: runs/ }, { type: email }]\n"), api.PlanPro, ""},
		{"free plan", oneAgent(""), api.PlanFree, "limit of 0"},
		{"declared twice", oneAgent("  - name: triage\n    harness: { preset: codex }\n    prompt: b.md\n"), api.PlanPro, "declared twice"},
		{"bad name", strings.Replace(oneAgent(""), "triage\n", "Triage\n", 1), api.PlanPro, "agents[0].name"},
		{"image", strings.Replace(oneAgent(""), "preset: codex", "image: x:1", 1), api.PlanPro, "image"},
		{"unknown preset", strings.Replace(oneAgent(""), "codex", "aider", 1), api.PlanPro, "harness.preset"},
		{"no prompt", strings.Replace(oneAgent(""), "    prompt: agents/triage.md\n", "", 1), api.PlanPro, "prompt is required"},
		{"prompt escapes", strings.Replace(oneAgent(""), "agents/triage.md", "../triage.md", 1), api.PlanPro, "relative path"},
		{"absolute prompt", strings.Replace(oneAgent(""), "agents/triage.md", "/etc/passwd", 1), api.PlanPro, "relative path"},
		{"unclean prompt", strings.Replace(oneAgent(""), "agents/triage.md", "agents/../../x", 1), api.PlanPro, "relative path"},
		{"odd ram", oneAgent("    ram_mb: 700\n"), api.PlanPro, "ram_mb"},
		{"half seconds", oneAgent("    timeout: 1500ms\n"), api.PlanPro, "whole seconds"},
		{"long timeout", oneAgent("    timeout: 100h\n"), api.PlanPro, "limit of"},
		{"zero budget", oneAgent("    budget_usd: \"0\"\n"), api.PlanPro, "budget_usd"},
		{"fine budget", oneAgent("    budget_usd: \"0.000001\"\n"), api.PlanPro, "budget_usd"},
		{"exponent budget", oneAgent("    budget_usd: \"1e3\"\n"), api.PlanPro, "budget_usd"},
		{"unknown tool", oneAgent("    tools: { shell: allow }\n"), api.PlanPro, `"shell"`},
		{"caller tool", oneAgent("    sensitive: [find_order]\n    caller_tools:\n      - { name: find_order, description: Finds an order, read_only: true, timeout: 5m, input_schema: { type: object } }\n"), api.PlanPro, ""},
		{"caller tool twice", oneAgent("    caller_tools: [{ name: a, description: d }, { name: a, description: d }]\n"), api.PlanPro, "declared twice"},
		{"caller tool without a description", oneAgent("    caller_tools: [{ name: a }]\n"), api.PlanPro, "needs a name and a description"},
		{"caller tool half seconds", oneAgent("    caller_tools: [{ name: a, description: d, timeout: 1500ms }]\n"), api.PlanPro, "whole seconds"},
		{"private access", oneAgent("    private:\n      apps: [{ app: orders, environment: staging, read_only: true }]\n      connectors: [{ connector: office, services: [db], read_only: true }]\n"), api.PlanPro, ""},
		{"private app twice", oneAgent("    private: { apps: [{ app: orders }, { app: orders, environment: production }] }\n"), api.PlanPro, "private.apps names orders.internal twice"},
		{"private connector that says nothing", oneAgent("    private: { connectors: [{ connector: office, services: [db] }] }\n"), api.PlanPro, "must say read_only"},
		{"tool rules", oneAgent("    caller_tools: [{ name: refund, description: Refunds, mode: approve }]\n    tool_rules:\n      - { tool: refund, when: [{ argument: amount, op: at_most, value: 100 }], mode: allow }\n      - { tool: refund, when: [{ argument: order.country, op: not_in, value: [US, CA] }], mode: deny, reason: Not sold there }\n    tool_limits: [{ tool: refund, calls: 5, sum: { argument: amount, max: 500.5 }, over: approve }]\n"), api.PlanPro, ""},
		{"rule for a tool it has not", oneAgent("    tool_rules: [{ tool: refund, when: [{ argument: a, op: equals, value: 1 }], mode: deny }]\n"), api.PlanPro, "never offered"},
		{"rule without a condition", oneAgent("    tools: { web_fetch: allow }\n    tool_rules: [{ tool: web_fetch, mode: deny }]\n"), api.PlanPro, "needs a condition"},
		{"rule with an unknown op", oneAgent("    tools: { web_fetch: allow }\n    tool_rules: [{ tool: web_fetch, when: [{ argument: url, op: like, value: x }], mode: deny }]\n"), api.PlanPro, "op must be one of"},
		{"number compared as text", oneAgent("    tools: { web_fetch: allow }\n    tool_rules: [{ tool: web_fetch, when: [{ argument: n, op: at_most, value: \"5\" }], mode: deny }]\n"), api.PlanPro, "must be a number"},
		{"mixed list", oneAgent("    tools: { web_fetch: allow }\n    tool_rules: [{ tool: web_fetch, when: [{ argument: n, op: in, value: [1, a] }], mode: deny }]\n"), api.PlanPro, "only text or only numbers"},
		{"two limits for a tool", oneAgent("    tools: { web_fetch: allow }\n    tool_limits: [{ tool: web_fetch, calls: 1 }, { tool: web_fetch, calls: 2 }]\n"), api.PlanPro, "has a limit already"},
		{"limit of nothing", oneAgent("    tools: { web_fetch: allow }\n    tool_limits: [{ tool: web_fetch }]\n"), api.PlanPro, "set calls, sum, or both"},
		{"limit with a word", oneAgent("    tools: { web_fetch: allow }\n    tool_limits: [{ tool: web_fetch, sum: { argument: n, max: many } }]\n"), api.PlanPro, "sum.max must be a number"},
		{"memory", oneAgent("    record_content: true\n    models: { openai: main }\n    memory: { model: gpt-5-mini }\n"), api.PlanPro, ""},
		{"memory without content", oneAgent("    models: { openai: main }\n    memory: { model: gpt-5-mini }\n"), api.PlanPro, "record_content"},
		{"memory of another provider", oneAgent("    record_content: true\n    models: { openai: main }\n    memory: { model: m, provider: anthropic }\n"), api.PlanPro, "is not under models"},
		{"unknown mode", oneAgent("    tools: { web_fetch: maybe }\n"), api.PlanPro, "tools.web_fetch"},
		{"sensitive without the tool", oneAgent("    sensitive: [web_fetch]\n"), api.PlanPro, "sensitive"},
		{"provider the harness does not read", oneAgent("    models: { acme: main }\n"), api.PlanPro, "models.acme"},
		{"provider of another preset, which a fan-out may run", oneAgent("    models: { openai: main, anthropic: second }\n"), api.PlanPro, ""},
		{"provider of another preset only", oneAgent("    models: { anthropic: main }\n"), api.PlanPro, "add one for openai"},
		{"fan-out judge without a model", oneAgent("    fanout: { count: 2, pick: judge }\n"), api.PlanPro, "codex needs a model integration"},
		{"delivery twice", oneAgent("    deliver: [{ type: email }, { type: email }]\n"), api.PlanPro, "once"},
		{"result schema", oneAgent("    result_schema:\n      type: object\n      required: [verdict]\n      properties: { verdict: { enum: [ok, bad] } }\n"), api.PlanPro, ""},
		{"schema does not compile", oneAgent("    result_schema: { type: nonsense }\n"), api.PlanPro, "schema"},
		{"GitHub results", oneAgent("    deliver: [{ type: github_review }, { type: github_check, field: gate }, { type: github_pull_request }]\n"), api.PlanPro, ""},
		{"check into a bucket", oneAgent("    deliver: [{ type: github_check, bucket: reports }]\n"), api.PlanPro, "bucket"},
		{"unknown delivery", oneAgent("    deliver: [{ type: fax }]\n"), api.PlanPro, "deliver[0].type"},
		{"bucket without a name", oneAgent("    deliver: [{ type: bucket }]\n"), api.PlanPro, "bucket"},
		{"triggers", oneAgent("    triggers:\n      - { schedule: \"0 6 * * 1\", timezone: Europe/Istanbul, inputs: { depth: 2 } }\n      - { github: pull_request, repository: acme/shop, actions: [opened, synchronize] }\n      - { webhook: crm, events: [\"deal.*\"] }\n"), api.PlanPro, ""},
		{"trigger of two kinds", oneAgent("    triggers: [{ schedule: \"0 6 * * 1\", webhook: crm }]\n"), api.PlanPro, "triggers[0]: set exactly one"},
		{"event trigger", oneAgent("    triggers: [{ event: gregale.issues, events: [issue.created], filter: { data: { level: error } }, checkout: acme/shop@main }]\n"), api.PlanPro, ""},
		{"event trigger on a schedule's field", oneAgent("    triggers: [{ event: gregale.issues, inputs: { a: 1 } }]\n"), api.PlanPro, "takes only events, filter and checkout"},
		{"event trigger for every source", oneAgent("    triggers: [{ event: \"*\" }]\n"), api.PlanPro, "must name one source"},
		{"event trigger with a bad filter", oneAgent("    triggers: [{ event: shop.orders, filter: { data: { $regex: x } } }]\n"), api.PlanPro, "$regex"},
		{"schedule with a checkout", oneAgent("    triggers: [{ schedule: \"0 6 * * *\", checkout: acme/shop@main }]\n"), api.PlanPro, ""},
		{"checkout without a branch", oneAgent("    triggers: [{ schedule: \"0 6 * * *\", checkout: acme/shop }]\n"), api.PlanPro, "owner/name@branch"},
		{"github with a checkout", oneAgent("    triggers: [{ github: pull_request, repository: acme/shop, actions: [opened], checkout: acme/shop@main }]\n"), api.PlanPro, "a github trigger takes only"},
		{"github filters", oneAgent("    triggers: [{ github: pull_request, repository: acme/shop, actions: [opened], branches: [main, \"release/*\"], labels: [bug], authors: [ada], skip_drafts: true }]\n"), api.PlanPro, ""},
		{"github empty filter", oneAgent("    triggers: [{ github: pull_request, repository: acme/shop, actions: [opened], labels: [] }]\n"), api.PlanPro, "labels must list"},
		{"push with a comment", oneAgent("    deliver: [{ type: github_comment }]\n    triggers: [{ github: push, repository: acme/shop, branches: [main] }]\n"), api.PlanPro, "needs an issue or a pull request"},
		{"event with a pull request", oneAgent("    deliver: [{ type: github_pull_request }]\n    triggers: [{ event: gregale.issues, checkout: acme/shop@main }]\n"), api.PlanPro, ""},
		{"event with a pull request of nothing", oneAgent("    deliver: [{ type: github_pull_request }]\n    triggers: [{ event: gregale.issues }]\n"), api.PlanPro, "needs a checkout"},
		{"storage trigger", oneAgent("    triggers: [{ event: gregale.storage, events: [object.created] }]\n"), api.PlanPro, ""},
		{"storage trigger that feeds itself", oneAgent("    deliver: [{ type: bucket, bucket: files }]\n    triggers: [{ event: gregale.storage }]\n"), api.PlanPro, "could start it again"},
		{"storage trigger inside its output", oneAgent("    deliver: [{ type: bucket, bucket: files, prefix: out/ }]\n    triggers: [{ event: gregale.storage, filter: { data: { key: { $prefix: out/a } } } }]\n"), api.PlanPro, "could start it again"},
		{"storage trigger beside its output", oneAgent("    deliver: [{ type: bucket, bucket: files, prefix: out/ }]\n    triggers: [{ event: gregale.storage, filter: { data: { key: { $prefix: in/ } } } }]\n"), api.PlanPro, ""},
		{"trigger of no kind", oneAgent("    triggers: [{ timezone: UTC }]\n"), api.PlanPro, "set exactly one"},
		{"field of another kind", oneAgent("    triggers: [{ webhook: crm, timezone: UTC }]\n"), api.PlanPro, "takes only events"},
		{"bad cron", oneAgent("    triggers: [{ schedule: daily }]\n"), api.PlanPro, "triggers[0]"},
		{"bad timezone", oneAgent("    triggers: [{ schedule: \"0 6 * * 1\", timezone: Mars/Base }]\n"), api.PlanPro, "timezone"},
		{"github without a repository", oneAgent("    triggers: [{ github: pull_request, actions: [opened] }]\n"), api.PlanPro, "owner/name"},
		{"github without actions", oneAgent("    triggers: [{ github: pull_request, repository: acme/shop }]\n"), api.PlanPro, "actions is required"},
		{"github action", oneAgent("    triggers: [{ github: pull_request, repository: acme/shop, actions: [labeled] }]\n"), api.PlanPro, `"labeled"`},
		{"github other", oneAgent("    triggers: [{ github: release, repository: acme/shop, actions: [opened] }]\n"), api.PlanPro, "must be pull_request, comment, issues or push"},
		{"github push", oneAgent("    triggers: [{ github: push, repository: acme/shop, branches: [main] }]\n"), api.PlanPro, ""},
		{"github push to any branch", oneAgent("    triggers: [{ github: push, repository: acme/shop }]\n"), api.PlanPro, "branches is required"},
		{"github push with actions", oneAgent("    triggers: [{ github: push, repository: acme/shop, branches: [main], actions: [opened] }]\n"), api.PlanPro, "only repository and branches"},
		{"github issues", oneAgent("    triggers: [{ github: issues, repository: acme/shop, actions: [labeled], labels: [agent], outsiders: true }]\n"), api.PlanPro, ""},
		{"github issues with a review", oneAgent("    deliver: [{ type: github_review }]\n    triggers: [{ github: issues, repository: acme/shop, actions: [opened] }]\n"), api.PlanPro, "needs a pull request"},
		{"github issues with a check", oneAgent("    deliver: [{ type: github_check }]\n    triggers: [{ github: issues, repository: acme/shop, actions: [opened] }]\n"), api.PlanPro, "needs a pull request"},
		{"github issues with a pull request", oneAgent("    deliver: [{ type: github_pull_request }, { type: github_comment }]\n    triggers: [{ github: issues, repository: acme/shop, actions: [opened] }]\n"), api.PlanPro, ""},
		{"github issues twice", oneAgent("    triggers: [{ github: issues, repository: acme/shop, actions: [opened, labeled] }]\n"), api.PlanPro, "opened or labeled, not both"},
		{"github issues with branches", oneAgent("    triggers: [{ github: issues, repository: acme/shop, actions: [opened], branches: [main] }]\n"), api.PlanPro, "no branches"},
		{"github issues with drafts", oneAgent("    triggers: [{ github: issues, repository: acme/shop, actions: [opened], skip_drafts: true }]\n"), api.PlanPro, "for pull requests"},
		{"github issues action", oneAgent("    triggers: [{ github: issues, repository: acme/shop, actions: [synchronize] }]\n"), api.PlanPro, "not one of labeled, opened, reopened"},
		{"github comment", oneAgent("    triggers: [{ github: comment, repository: acme/shop, forks: true }]\n"), api.PlanPro, ""},
		{"github comment with actions", oneAgent("    triggers: [{ github: comment, repository: acme/shop, actions: [opened] }]\n"), api.PlanPro, "takes no actions"},
		{"endpoint used twice", oneAgent("    triggers: [{ webhook: crm }, { webhook: crm }]\n"), api.PlanPro, "starts one trigger"},
		{"too many triggers", oneAgent("    triggers: [{ webhook: a }, { webhook: b }, { webhook: c }, { webhook: d }, { webhook: e }, { webhook: f }]\n"), api.PlanScale, "limit of 5 per agent"},
		{"over the plan's workflows", oneAgent("    triggers: [{ webhook: a }, { webhook: b }, { webhook: c }, { webhook: d }]\n"), api.PlanHobby, "limit of 3 per app"},
		{"fan-out", oneAgent("    models: { openai: main, anthropic: second }\n    fanout:\n      variants: [codex, claude-code]\n      test: npm test\n      budget_usd: \"2\"\n      checks: [{ pointer: /ok, equals: true }]\n      pick: judge\n      judge: { instructions: Prefer small patches }\n"), api.PlanPro, ""},
		{"fan-out retry", oneAgent("    fanout: { count: 2, pick: escalate, retry: fresh }\n"), api.PlanPro, ""},
		{"fan-out retry side by side", oneAgent("    fanout: { count: 2, retry: fresh }\n"), api.PlanPro, "needs pick: escalate"},
		{"fan-out over the plan", oneAgent("    fanout: { count: 4 }\n"), api.PlanPro, "limit of 3"},
		{"fan-out without a size", oneAgent("    fanout: { test: npm test }\n"), api.PlanPro, "set count"},
		{"fan-out variant without its model", oneAgent("    models: { openai: main }\n    fanout: { variants: [codex, claude-code] }\n"), api.PlanPro, "claude-code needs a model integration"},
		{"fan-out budget", oneAgent("    fanout: { count: 2, budget_usd: \"0\" }\n"), api.PlanPro, "fanout.budget_usd"},
		{"fan-out key", oneAgent("    fanout: { runs: 2 }\n"), api.PlanPro, `"runs"`},
		{"rollout", oneAgent("    rollout: { share: 20, runs: 10, max_spend_increase: 50 }\n"), api.PlanPro, ""},
		{"rollout without a share", oneAgent("    rollout: { runs: 10 }\n"), api.PlanPro, "rollout.share"},
		{"rollout of everything", oneAgent("    rollout: { share: 100, runs: 10 }\n"), api.PlanPro, "rollout.share"},
		{"rollout with too few runs", oneAgent("    rollout: { share: 20, runs: 4 }\n"), api.PlanPro, "rollout.runs"},
		{"rollout without spend growth", oneAgent("    rollout: { share: 20, runs: 10, max_spend_increase: 0 }\n"), api.PlanPro, "max_spend_increase"},
		{"scoring", oneAgent("    models: { openai: main }\n    scoring: { model: m, monthly_budget_usd: \"5\", criteria: [{ name: accuracy, rubric: \"Right?\" }] }\n    rollout: { share: 20, runs: 10, max_score_drop: 10 }\n"), api.PlanPro, ""},
		{"scoring without a budget", oneAgent("    scoring: { model: m, criteria: [{ name: accuracy, rubric: \"Right?\" }] }\n"), api.PlanPro, "monthly_budget_usd is required"},
		{"scoring without criteria", oneAgent("    scoring: { model: m, monthly_budget_usd: \"5\" }\n"), api.PlanPro, "criteria"},
		{"score drop without scoring", oneAgent("    rollout: { share: 20, runs: 10, max_score_drop: 10 }\n"), api.PlanPro, "needs scoring"},
		{"score drop of nothing", oneAgent("    rollout: { share: 20, runs: 10, max_score_drop: 0 }\n"), api.PlanPro, "from 1 to 100"},
		{"record and keep", oneAgent("    record_content: true\n    keep_workspace: true\n    taint_mode: deny\n"), api.PlanPro, ""},
		{"checkpoints", oneAgent("    keep_workspace: true\n    checkpoints: true\n"), api.PlanPro, ""},
		{"checkpoints alone", oneAgent("    checkpoints: true\n"), api.PlanPro, "needs keep_workspace"},
		{"checkpoints of an own command", "agents: [{ name: a, harness: { preset: codex, run: [sh] }, prompt: p.md, keep_workspace: true, checkpoints: true }]\n", api.PlanPro, "omit harness.run"},
		{"checkpoints of an own image", "agents: [{ name: a, harness: { build: agent, run: [sh] }, prompt: p.md, keep_workspace: true, checkpoints: true }]\n", api.PlanPro, "harness.preset"},
		{"unknown taint mode", oneAgent("    taint_mode: allow\n"), api.PlanPro, "taint_mode"},
		{"web search", oneAgent("    tools: { web_search: allow }\n    web_search: { provider: tavily, integration: search, max_results: 5, deny_domains: [example.com], fallback: { provider: exa, integration: spare } }\n    sensitive: [web_search]\n"), api.PlanPro, ""},
		{"web search tool alone", oneAgent("    tools: { web_search: allow }\n"), api.PlanPro, "needs web_search"},
		{"web search without the tool", oneAgent("    web_search: { provider: tavily, integration: search }\n"), api.PlanPro, "does nothing"},
		{"web search denied", oneAgent("    tools: { web_search: deny }\n    web_search: { provider: tavily, integration: search }\n"), api.PlanPro, "does nothing"},
		{"web search without a key", oneAgent("    tools: { web_search: allow }\n    web_search: { provider: tavily }\n"), api.PlanPro, "needs a provider"},
		{"connections", oneAgent("    connections:\n      - { name: billing, integration: billing-mcp, path: /mcp, trusted: true, tools: [{ name: lookup, read_only: true }, { name: refund, mode: approve }] }\n      - { name: tasks, provider: linear, tools: [{ name: save_issue }] }\n    sensitive: [billing__lookup]\n"), api.PlanPro, ""},
		{"connection of two kinds", oneAgent("    connections: [{ name: a, provider: linear, integration: b, tools: [{ name: x }] }]\n"), api.PlanPro, "connections.a: set provider"},
		{"connection without tools", oneAgent("    connections: [{ name: a, provider: linear }]\n"), api.PlanPro, "connections.a.tools"},
		{"connection twice", oneAgent("    connections: [{ name: a, provider: linear, tools: [{ name: x }] }, { name: a, provider: linear, tools: [{ name: x }] }]\n"), api.PlanPro, "declared twice"},
		{"sensitive tool of no connection", oneAgent("    sensitive: [billing__lookup]\n"), api.PlanPro, "sensitive"},
		{"unknown key of a connection", oneAgent("    connections: [{ name: a, provider: linear, token: x, tools: [{ name: x }] }]\n"), api.PlanPro, "token"},
		{"unknown key", oneAgent("    schedule: daily\n"), api.PlanPro, `unknown key "schedule"`},
		{"with functions", oneAgent("") + "functions:\n  - name: api\n    handler: a.mjs\n    runtime: node22\n", api.PlanPro, "cannot be combined with agents"},
		{"with a function", oneAgent("") + "function:\n  runtime: node22\n", api.PlanPro, "function's manifest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := gregalemanifest.ParseBytes([]byte(tc.yaml))
			if err == nil {
				err = m.ValidateForPlan(tc.plan)
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
		})
	}
}

// The budget is exact: it never passes through a float.
func TestAgentBudgetMillicents(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "0.50": 50_000, "0.29": 29_000, "1": 100_000, "0.00001": 1, "12.34567": 1_234_567} {
		a := gregalemanifest.AgentConfig{BudgetUSD: in}
		if got, err := a.BudgetMillicents(); err != nil || got != want {
			t.Errorf("%q = %d, %v; want %d", in, got, err, want)
		}
	}
	// An unquoted YAML number keeps its text.
	m, err := gregalemanifest.ParseBytes([]byte(oneAgent("    budget_usd: 0.29\n")))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.Agents[0].BudgetMillicents(); err != nil || got != 29_000 {
		t.Errorf("unquoted 0.29 = %d, %v", got, err)
	}
}

func TestResolveAgents(t *testing.T) {
	for _, tc := range []struct {
		name string
		body []byte
		err  error
		want string
	}{
		{"text", []byte("Triage {{event.title}}"), nil, ""},
		{"missing", nil, nil, "is not a file"},
		{"blank", []byte(" \n"), nil, "is empty"},
		{"binary", []byte("a\x00b"), nil, "UTF-8"},
		{"too large", make([]byte, api.AgentPromptTemplateMaxBytes+1), nil, "exceeds"},
		{"unreadable", nil, errors.New("boom"), "boom"},
	} {
		m, err := gregalemanifest.ParseBytes([]byte(oneAgent("")))
		if err != nil {
			t.Fatal(err)
		}
		err = m.ResolveAgents(func(file string, _ int) ([]byte, error) {
			if file != "agents/triage.md" {
				t.Errorf("read %q", file)
			}
			return tc.body, tc.err
		})
		if tc.want == "" && (err != nil || m.Agents[0].PromptText != string(tc.body)) || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// adr: 20261223120000 §6 — an agent runs a preset or an image built from a
// folder of the project.
func TestAgentBuild(t *testing.T) {
	agent := func(harness string) string {
		return "agents:\n  - name: triage\n    harness: " + harness + "\n    prompt: agents/triage.md\n"
	}
	for name, tc := range map[string]struct{ yaml, want string }{
		"build": {agent("{ build: ./agents/triage, run: [node, agent.mjs] }"), ""},
		// ADR-20261231150500 §2: the preset runs in the image.
		"build and preset":         {agent("{ build: agents/triage, preset: codex }"), ""},
		"outside, with a preset":   {agent("{ build: ../triage, preset: codex }"), "inside the project"},
		"build and unknown preset": {agent("{ build: agents/triage, preset: aider }"), "is not one of"},
		"build without run":        {agent("{ build: agents/triage }"), "harness.run is required"},
		"outside the source":       {agent("{ build: ../triage, run: [node] }"), "inside the project"},
		"neither":                  {agent("{ run: [node] }"), "harness.preset or harness.build"},
	} {
		m, err := gregalemanifest.ParseBytes([]byte(tc.yaml))
		if err == nil {
			err = m.ValidateForPlan(api.PlanPro)
		}
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}

	m, err := gregalemanifest.ParseBytes([]byte(agent("{ build: ./agents/triage, run: [node, agent.mjs] }")))
	if err != nil {
		t.Fatal(err)
	}
	if dirs := m.AgentBuilds(); len(dirs) != 1 || dirs[0] != "agents/triage" {
		t.Fatalf("builds %v", dirs)
	}
	if err := m.ResolveAgentBuilds(nil); err == nil || !strings.Contains(err.Error(), "Dockerfile") {
		t.Fatalf("a folder that is not in the source: %v", err)
	}
	if err := m.ResolveAgentBuilds(map[string]string{"agents/triage": "d"}); err != nil || m.Agents[0].Harness.BuildDigest != "d" {
		t.Fatalf("digest %q, %v", m.Agents[0].Harness.BuildDigest, err)
	}
}
