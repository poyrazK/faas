package gregalemanifest

// adr: 20261229103500
import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const teamAgentsYAML = `
agents:
  - {name: lead, prompt: agents/lead.md, harness: {preset: codex}, timeout: 5m, models: {openai: ai}}
  - {name: writer, prompt: agents/writer.md, harness: {preset: codex}, timeout: 5m, models: {openai: ai}}
`

const teamYAML = teamAgentsYAML + `
teams:
  - name: release-notes
    budget_usd: 5
    deadline: 6h
    members:
      - {agent: lead}
      - {agent: writer, max: 3}
      - {agent: checker, shared: true}
    tasks:
      - {key: plan, agent: lead, brief: teams/plan.md, plan: {agents: [writer], max_tasks: 5}}
      - {key: write, title: Write it, agent: writer, brief: teams/write.md, needs: [plan.tasks]}
      - {key: check, agent: checker, brief: teams/check.md, reviews: write, approve: {pointer: /approved, equals: true}}
`

func parseTeams(t *testing.T, yaml string, plan api.Plan) (*Manifest, error) {
	t.Helper()
	m, err := ParseBytes([]byte(yaml))
	if err != nil {
		return nil, err
	}
	return m, m.ValidateForPlan(plan)
}

const outsideTeamYAML = teamAgentsYAML + `
teams:
  - name: try
    budget_usd: 5
    members: [{agent: lead}, {agent: writer}, {outside: tester}]
    tasks:
      - {key: plan, agent: lead, brief: teams/plan.md, plan: {agents: [writer, tester], max_tasks: 5}}
      - {key: fix, agent: writer, brief: teams/fix.md, needs: [plan.tasks]}
      - {key: test, agent: tester, brief: teams/test.md, reviews: fix, approve: {pointer: /ok, equals: true}}
`

func TestTeamOutsideRoles(t *testing.T) {
	m, err := parseTeams(t, outsideTeamYAML+"    deliver: [{type: email}]\n", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	def, err := m.Teams[0].Definition(m.Agents)
	if err != nil || len(def.Members) != 3 || def.Members[2] != (api.AgentTeamMember{Agent: "tester", Outside: true}) || def.Members[0].Outside || def.Tasks[2].Agent != "tester" {
		t.Fatalf("%+v, %v", def, err)
	}
	for _, tc := range []struct{ old, with, want string }{
		{"{outside: tester}", "{outside: Tester}", "outside must be"},
		{"{outside: tester}", "{outside: tester-}", "outside must be"},
		{"{outside: tester}", "{outside: " + strings.Repeat("a", api.AgentTeamRoleMaxLen+1) + "}", "outside must be"},
		{"{outside: tester}", "{outside: tester, max: 2}", "stands alone"},
		{"{outside: tester}", "{outside: tester, agent: lead}", "stands alone"},
		{"{outside: tester}", "{outside: tester, shared: true}", "stands alone"},
		{"{outside: tester}", "{outside: writer}", `"writer" is listed twice`},
		{"{outside: tester}", "{outside: tester}, {outside: spare}", `no task is for "spare"`},
		{"{outside: tester}", "{max: 1}", "name a role with outside"},
		{"  - name: try\n", "  - name: try\n    result: test\n    deliver: [{type: email}]\n", "only a hosted agent's result"},
	} {
		if _, err := parseTeams(t, strings.Replace(outsideTeamYAML, tc.old, tc.with, 1), api.PlanPro); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.with, err, tc.want)
		}
	}
}

func TestTeamDefinition(t *testing.T) {
	m, err := parseTeams(t, teamYAML, api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.AgentFiles(), " "); got != "agents/lead.md agents/writer.md teams/plan.md teams/write.md teams/check.md" {
		t.Fatal(got)
	}
	if err := m.ResolveAgents(func(file string, _ int) ([]byte, error) { return []byte("text of " + file), nil }); err != nil {
		t.Fatal(err)
	}
	teams, err := m.AgentTeams()
	if err != nil {
		t.Fatal(err)
	}
	def := teams["release-notes"]
	if def.BudgetCents != 500 || def.DeadlineSeconds != 6*3600 || def.Result != "write" || len(def.Members) != 3 || !def.Members[2].Shared ||
		def.Members[0].MaxRuns != 1 || def.Members[1].MaxRuns != 3 {
		t.Fatalf("team: %+v", def)
	}
	plan, write, check := def.Tasks[0], def.Tasks[1], def.Tasks[2]
	if plan.Title != "plan" || plan.Brief != "text of teams/plan.md" || plan.Plan == nil || plan.Plan.MaxTasks != 5 || write.Title != "Write it" ||
		check.Reviews != "write" || check.Rounds != api.AgentTeamDefaultRounds || check.Approve == nil || string(check.Approve.Equals) != "true" {
		t.Fatalf("tasks: %+v", def.Tasks)
	}
}

func TestTeamRefusals(t *testing.T) {
	task := func(extra string) string {
		return "      - {key: more, agent: writer, brief: teams/more.md, " + extra + "}\n"
	}
	replace := func(old, with string) string {
		if !strings.Contains(teamYAML, old) {
			t.Fatalf("the sample has no %q", old)
		}
		return strings.Replace(teamYAML, old, with, 1)
	}
	for name, tc := range map[string]struct{ yaml, want string }{
		"free plan":             {teamYAML, "exceed the free plan's limit of 0"},
		"no budget":             {replace("    budget_usd: 5\n", ""), "budget_usd is required"},
		"part of a cent":        {replace("budget_usd: 5", "budget_usd: 0.001"), "whole cents"},
		"deadline":              {replace("deadline: 6h", "deadline: 90"), "must be a duration"},
		"bad name":              {replace("name: release-notes", "name: Release"), "teams[0].name must be"},
		"unknown agent":         {replace("agent: checker, shared: true", "agent: checker"), "set shared: true"},
		"own agent as shared":   {replace("{agent: lead}", "{agent: lead, shared: true}"), "remove shared"},
		"unused member":         {replace("agent: checker, brief", "agent: lead, brief"), `no task is for "checker"`},
		"not a member":          {replace("agent: writer, brief: teams/write.md", "agent: other, brief: teams/write.md"), "not a member"},
		"unknown need":          {replace("needs: [plan.tasks]", "needs: [nothing]"), `no task "nothing"`},
		"tasks of no planner":   {teamYAML + task("needs: [check, write.tasks]"), "it has no plan"},
		"unchecked work":        {teamYAML + task("needs: [write]"), "add check to needs"},
		"circle":                {replace("brief: teams/plan.md, ", "brief: teams/plan.md, needs: [write, check], "), "in a circle"},
		"two last tasks":        {teamYAML + task("needs: [plan]"), "more than one last task"},
		"no approve":            {replace(", approve: {pointer: /approved, equals: true}", ""), "needs approve"},
		"approve alone":         {replace("reviews: write, ", ""), "need reviews"},
		"check of a plan":       {replace("reviews: write", "reviews: plan"), "plans tasks"},
		"check of a check":      {teamYAML + task("reviews: check, approve: {pointer: /ok, exists: true}"), "is a check itself"},
		"two checks":            {teamYAML + task("reviews: write, approve: {pointer: /ok, exists: true}"), "has another check"},
		"too many rounds":       {replace("reviews: write", "rounds: 11, reviews: write"), "rounds must be"},
		"too many planned":      {replace("max_tasks: 5", "max_tasks: 21"), "max_tasks must be"},
		"brief outside":         {replace("teams/plan.md", "../plan.md"), "brief"},
		"key twice":             {replace("key: write", "key: plan"), "used twice"},
		"outside roles later":   {replace("{agent: lead}", "{agent: lead, outside: true}"), "outside"},
		"result file":           {teamYAML + task("needs: [check], output_files: [result.json]"), "output_files"},
		"unknown result":        {replace("    deadline: 6h\n", "    result: nothing\n"), `no task "nothing"`},
		"schema is not one":     {teamYAML + task("needs: [check], result_schema: {type: 5}"), "result_schema"},
		"without any agents ok": {strings.Replace(teamYAML, teamAgentsYAML, "", 1), "declares no agent"},
	} {
		t.Run(name, func(t *testing.T) {
			plan := api.PlanPro
			if name == "free plan" {
				plan = api.PlanFree
			}
			if _, err := parseTeams(t, tc.yaml, plan); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestTeamBriefFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		body []byte
		want string
	}{
		"missing": {nil, "not a file"}, "empty": {[]byte(" \n"), "is empty"}, "too long": {make([]byte, api.AgentMissionTaskBriefMaxBytes+1), "exceeds"}, "binary": {[]byte{'a', 0}, "UTF-8"},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := parseTeams(t, teamYAML, api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			err = m.ResolveAgents(func(file string, _ int) ([]byte, error) {
				if strings.HasPrefix(file, "teams/") {
					return tc.body, nil
				}
				return []byte("prompt"), nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "teams.release-notes.plan") {
				t.Fatal(err)
			}
		})
	}
}

// withTriggers is the sample team with the given lines under triggers.
func withTriggers(lines ...string) string {
	return strings.Replace(teamYAML, "    deadline: 6h\n", "    triggers:\n      - "+strings.Join(lines, "\n      - ")+"\n", 1)
}

func TestTeamTriggers(t *testing.T) {
	m, err := parseTeams(t, withTriggers(
		`{schedule: "0 6 * * 1", timezone: Europe/Istanbul, inputs: {tag: "{{x}}"}}`,
		`{schedule: "0 7 * * *", overlap: allow}`,
		`{github: pull_request, repository: acme/app, actions: [opened, synchronize]}`,
		`{webhook: crm, events: [deal.won], overlap: skip}`), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	def, err := m.Teams[0].Definition(m.Agents)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ workflow, overlap string }{
		{"gregale.team.release-notes.schedule", "skip"}, {"gregale.team.release-notes.schedule-2", "allow"},
		{"gregale.team.release-notes.github", "replace"}, {"gregale.team.release-notes.webhook", "skip"},
	}
	if len(def.Triggers) != len(want) {
		t.Fatalf("triggers: %+v", def.Triggers)
	}
	for i, w := range want {
		wf := def.Triggers[i].Workflow
		if wf.Name != w.workflow || len(wf.Steps) != 1 || wf.Steps[0].Agent != "" || wf.Steps[0].Team == nil ||
			*wf.Steps[0].Team != (api.WorkflowTeamStep{Name: "release-notes", Overlap: w.overlap}) {
			t.Errorf("trigger %d: %+v, want %+v", i, wf, w)
		}
	}
	if got := string(def.Triggers[0].Workflow.Trigger.Input); got != `{"tag":"{{x}}"}` {
		t.Errorf("schedule inputs %s", got)
	}
	if def.Triggers[3].Endpoint != "crm" {
		t.Errorf("webhook: %+v", def.Triggers[3])
	}
	if without := m.WithoutTeamTriggers(); without.Teams[0].Triggers != nil || len(m.Teams[0].Triggers) != 4 {
		t.Error("WithoutTeamTriggers must change only its copy")
	}
}

func TestTeamTriggerRefusals(t *testing.T) {
	hourly := `{schedule: "0 * * * *"}`
	webhook := `{webhook: crm}`
	many := make([]string, api.AgentTriggersPerTeam+1)
	for i := range many {
		many[i] = hourly
	}
	agentHook := strings.Replace(withTriggers(webhook), "timeout: 5m, models: {openai: ai}}", "timeout: 5m, models: {openai: ai}, triggers: [{webhook: crm}]}", 1)
	for name, tc := range map[string]struct{ yaml, want string }{
		"two kinds":              {withTriggers(`{schedule: "0 * * * *", webhook: crm}`), "triggers[0]"},
		"no kind":                {withTriggers(`{overlap: skip}`), "triggers[0]"},
		"comment":                {withTriggers(`{github: comment, repository: acme/app}`), "a comment starts an agent, not a team"},
		"replace of a schedule":  {withTriggers(`{schedule: "0 * * * *", overlap: replace}`), "triggers[0]"},
		"replace of a webhook":   {withTriggers(`{webhook: crm, overlap: replace}`), "only a github trigger can replace"},
		"unknown overlap":        {withTriggers(`{webhook: crm, overlap: queue}`), "must be skip, replace or allow"},
		"inputs too large":       {withTriggers(`{schedule: "0 * * * *", inputs: {a: ` + strings.Repeat("x", api.AgentTeamInputsMaxBytes) + `}}`), "inputs have"},
		"too many":               {withTriggers(many...), "exceed the limit"},
		"endpoint twice":         {withTriggers(webhook, webhook), "already starts team release-notes"},
		"endpoint of an agent":   {agentHook, "already starts agent lead"},
		"bad cron":               {withTriggers(`{schedule: "never"}`), "triggers[0]"},
		"github without actions": {withTriggers(`{github: pull_request, repository: acme/app}`), "actions is required"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseTeams(t, tc.yaml, api.PlanPro); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// withDeliver is the sample team, started by pull requests if pr is set, with
// the given deliveries.
func withDeliver(pr bool, deliveries ...string) string {
	deliver := "    deliver: [" + strings.Join(deliveries, ", ") + "]\n"
	if pr {
		deliver += "    triggers: [{github: pull_request, repository: acme/app, actions: [opened]}]\n"
	}
	return strings.Replace(teamYAML, "    deadline: 6h\n", deliver, 1)
}

func TestTeamDeliver(t *testing.T) {
	m, err := parseTeams(t, withDeliver(true, "{type: github_comment, field: text}", "{type: github_pull_request}", "{type: bucket, bucket: reports, prefix: notes/}", "{type: email}"), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	types := func(m *Manifest) string {
		t.Helper()
		def, err := m.Teams[0].Definition(m.Agents)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range def.Deliver {
			out = append(out, d.Type+":"+d.Field+d.Bucket+d.Prefix)
		}
		return strings.Join(out, " ")
	}
	if got := types(m); got != "github_comment:text github_pull_request: bucket:reportsnotes/ email:" {
		t.Fatal(got)
	}
	// A preview has no pull request, but still writes files and mail.
	if got := types(m.WithoutTeamTriggers()); got != "bucket:reportsnotes/ email:" || len(m.Teams[0].Deliver) != 4 {
		t.Fatalf("preview: %s; the manifest has %d", got, len(m.Teams[0].Deliver))
	}
}

func TestTeamDeliverRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"comment without a pull request": {withDeliver(false, "{type: github_comment}"), "add a github: pull_request trigger"},
		"pull request without one":       {withDeliver(false, "{type: github_pull_request}"), "add a github: pull_request trigger"},
		"twice":                          {withDeliver(false, "{type: email}", "{type: email, field: b}"), "declare each delivery type once"},
		"bucket without a name":          {withDeliver(false, "{type: bucket}"), "must name one of the app's buckets"},
		"field of a bucket":              {withDeliver(false, "{type: bucket, bucket: reports, field: a}"), "deliver[0]"},
		"unknown type":                   {withDeliver(false, "{type: slack}"), "must be one of"},
		"too many":                       {withDeliver(true, "{type: email}", "{type: bucket, bucket: a}", "{type: github_comment}", "{type: github_review}", "{type: github_check}"), "exceed the limit"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseTeams(t, tc.yaml, api.PlanPro); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}
