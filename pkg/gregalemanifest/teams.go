package gregalemanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// TeamConfig is one agent team of the `teams` section (ADR-20261229103500
// §1). Starting it creates a mission with its members and tasks.
type TeamConfig struct {
	Name      string             `yaml:"name"`
	BudgetUSD string             `yaml:"budget_usd"`
	Deadline  string             `yaml:"deadline,omitempty"`
	Members   []TeamMemberConfig `yaml:"members"`
	Tasks     []TeamTaskConfig   `yaml:"tasks"`
	// Result is the key of the task whose result is the team's. With one
	// last task it is that one, or the task it reviews.
	Result string `yaml:"result,omitempty"`
	// Triggers start the released team. They are an agent's triggers, but
	// each kind may set overlap, and comments start no team.
	Triggers []AgentTriggerConfig `yaml:"triggers,omitempty"`
	// Deliver sends the result when the team finishes, as an agent's deliver
	// does when a run succeeds.
	Deliver []AgentDeliveryConfig `yaml:"deliver,omitempty"`
}

// TeamMemberConfig is a hosted agent of the team. Shared is one this file
// doesn't declare: another app, or the API, releases it. Outside is a role
// instead of an agent: a person invites an agent that runs elsewhere for it.
type TeamMemberConfig struct {
	Agent   string `yaml:"agent,omitempty"`
	Shared  bool   `yaml:"shared,omitempty"`
	Max     int    `yaml:"max,omitempty"`
	Outside string `yaml:"outside,omitempty"`
}

// name is what the team's tasks call the member.
func (m TeamMemberConfig) name() string {
	if m.Outside != "" {
		return m.Outside
	}
	return m.Agent
}

// TeamTaskConfig is one task the team starts with.
type TeamTaskConfig struct {
	Key   string `yaml:"key"`
	Title string `yaml:"title,omitempty"`
	Agent string `yaml:"agent"`
	// Brief is a file, relative to the manifest.
	Brief string `yaml:"brief"`
	// Needs names tasks by key, or "<key>.tasks" for all a planner adds.
	Needs        []string        `yaml:"needs,omitempty"`
	ResultSchema map[string]any  `yaml:"result_schema,omitempty"`
	OutputFiles  []string        `yaml:"output_files,omitempty"`
	Plan         *TeamPlanConfig `yaml:"plan,omitempty"`
	// Reviews is the task this one checks; Approve is the check its result
	// must meet, and Rounds how often it may send the work back.
	Reviews string                 `yaml:"reviews,omitempty"`
	Approve *AgentTestExpectConfig `yaml:"approve,omitempty"`
	Rounds  int                    `yaml:"rounds,omitempty"`

	// BriefText is the brief file's content (ResolveAgents). Never parsed.
	BriefText string `yaml:"-" json:"-"`
}

// TeamPlanConfig lets a task add tasks for the named members.
type TeamPlanConfig struct {
	Agents   []string `yaml:"agents"`
	MaxTasks int      `yaml:"max_tasks"`
}

const plannedTasksSuffix = ".tasks"

// teamRole is always a valid name of a mission's participant.
var teamRole = regexp.MustCompile(fmt.Sprintf(`^[a-z]([a-z0-9-]{0,%d}[a-z0-9])?$`, api.AgentTeamRoleMaxLen-2))

var teamName = regexp.MustCompile(fmt.Sprintf(`^[a-z][a-z0-9-]{0,%d}$`, api.AgentTeamNameMaxLen-1))

// validateTeams checks what the file alone can show. Whether a shared agent
// exists is checked by the deploy.
func (m *Manifest) validateTeams(plan api.Plan) error {
	if len(m.Teams) == 0 {
		return nil
	}
	if m.Function != nil || len(m.Functions) > 0 {
		return errors.New("teams: a function's manifest cannot declare teams; declare them with an app")
	}
	if limit := api.AgentTeamsPerManifest[plan.PlanIndex()]; len(m.Teams) > limit {
		return fmt.Errorf("teams: %d teams exceed the %s plan's limit of %d", len(m.Teams), plan, limit)
	}
	seen, endpoints := map[string]bool{}, map[string]string{}
	workflows := len(m.Workflows)
	for _, a := range m.Agents {
		workflows += len(a.Triggers)
		for _, t := range a.Triggers {
			endpoints[t.Webhook] = "agent " + a.Name
		}
	}
	for i := range m.Teams {
		t := &m.Teams[i]
		workflows += len(t.Triggers)
		if !teamName.MatchString(t.Name) {
			return fmt.Errorf("teams[%d].name must be 1-%d characters of a-z, 0-9 and '-', starting with a letter", i, api.AgentTeamNameMaxLen)
		}
		if seen[t.Name] {
			return fmt.Errorf("teams: %q is declared twice", t.Name)
		}
		seen[t.Name] = true
		if _, err := t.Definition(m.Agents); err != nil {
			return fmt.Errorf("teams.%s: %w", t.Name, err)
		}
		for _, trigger := range t.Triggers {
			if trigger.Webhook == "" {
				continue
			}
			// An endpoint accepts each event for one workflow.
			if other, taken := endpoints[trigger.Webhook]; taken {
				return fmt.Errorf("teams.%s: webhook %q already starts %s; an endpoint starts one trigger", t.Name, trigger.Webhook, other)
			}
			endpoints[trigger.Webhook] = "team " + t.Name
		}
	}
	if limit := plan.WorkflowMaxPerApp(); workflows > limit {
		return fmt.Errorf("teams: %d workflows, counting each trigger as one, exceed the %s plan's limit of %d per app", workflows, plan, limit)
	}
	return nil
}

// triggers generates the workflow of each trigger. A webhook trigger still
// names its endpoint; the deploy looks it up.
func (t *TeamConfig) triggers() ([]api.AgentTrigger, error) {
	if len(t.Triggers) > api.AgentTriggersPerTeam {
		return nil, fmt.Errorf("triggers: %d exceed the limit of %d per team", len(t.Triggers), api.AgentTriggersPerTeam)
	}
	var out []api.AgentTrigger
	kinds := map[string]int{}
	for i, c := range t.Triggers {
		overlap := c.Overlap
		// Every kind of team trigger has the rule, which looks at open
		// missions; for an agent only a schedule does.
		if c.Schedule == "" {
			c.Overlap = ""
		}
		kind, err := c.kind()
		if err == nil && c.GitHub == "comment" {
			err = errors.New("github must be pull_request; a comment starts an agent, not a team")
		}
		if err == nil && len(c.Inputs) > 0 {
			raw, jsonErr := json.Marshal(c.Inputs)
			if err = jsonErr; err == nil && len(raw) > api.AgentTeamInputsMaxBytes {
				err = fmt.Errorf("inputs have %d bytes; at most %d are allowed", len(raw), api.AgentTeamInputsMaxBytes)
			}
		}
		if err == nil {
			kinds[kind]++
			var trigger api.AgentTrigger
			if trigger, err = c.generate(t.Name, kind, kinds[kind]); err == nil {
				if trigger, err = api.NewAgentTeamTrigger(t.Name, kinds[kind], trigger, overlap); err == nil {
					out = append(out, trigger)
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("triggers[%d]: %w", i, err)
		}
	}
	return out, nil
}

// Definition checks the team against the file's agents and returns it as a
// release stores it.
func (t *TeamConfig) Definition(agents []AgentConfig) (api.AgentTeamDefinition, error) {
	var out api.AgentTeamDefinition
	var err error
	if out.BudgetCents, err = t.budgetCents(); err != nil {
		return out, err
	}
	if out.DeadlineSeconds, err = t.deadlineSeconds(); err != nil {
		return out, err
	}
	if out.Members, err = t.members(agents); err != nil {
		return out, err
	}
	if len(t.Tasks) == 0 || len(t.Tasks) > api.AgentTeamTasksMax {
		return out, fmt.Errorf("tasks: a team has 1 to %d tasks", api.AgentTeamTasksMax)
	}
	g := teamGraph{team: t, index: map[string]int{}}
	for i := range t.Tasks {
		k := t.Tasks[i].Key
		if !teamName.MatchString(k) {
			return out, fmt.Errorf("tasks[%d].key must be 1-%d characters of a-z, 0-9 and '-', starting with a letter", i, api.AgentTeamNameMaxLen)
		}
		if _, dup := g.index[k]; dup {
			return out, fmt.Errorf("tasks: key %q is used twice", k)
		}
		g.index[k] = i
	}
	used := map[string]bool{}
	for i := range t.Tasks {
		task, err := t.Tasks[i].definition(t.isMember, used)
		if err == nil {
			err = g.checks(&t.Tasks[i])
		}
		if err != nil {
			return out, fmt.Errorf("tasks.%s: %w", t.Tasks[i].Key, err)
		}
		out.Tasks = append(out.Tasks, task)
	}
	for i := range t.Tasks {
		if err := g.links(&t.Tasks[i]); err != nil {
			return out, fmt.Errorf("tasks.%s: %w", t.Tasks[i].Key, err)
		}
	}
	for _, m := range t.Members {
		if !used[m.name()] {
			return out, fmt.Errorf("members: no task is for %q", m.name())
		}
	}
	if err := g.acyclic(); err != nil {
		return out, err
	}
	if out.Result, err = g.result(); err != nil {
		return out, err
	}
	if out.Triggers, err = t.triggers(); err != nil {
		return out, err
	}
	if out.Deliver, err = t.deliver(); err != nil {
		return out, err
	}
	if by := t.Tasks[g.index[out.Result]].Agent; len(out.Deliver) > 0 && t.isOutside(by) {
		return out, fmt.Errorf("deliver: %s does the task %q, whose result would be sent; only a hosted agent's result can be", by, out.Result)
	}
	return out, nil
}

func (t *TeamConfig) deliver() ([]api.AgentTeamDelivery, error) {
	if len(t.Deliver) > api.AgentDeliveriesPerVersionMax {
		return nil, fmt.Errorf("deliver: %d exceed the limit of %d per team", len(t.Deliver), api.AgentDeliveriesPerVersionMax)
	}
	if err := validateDeliver(t.Deliver); err != nil {
		return nil, err
	}
	pullRequests := slices.ContainsFunc(t.Triggers, func(c AgentTriggerConfig) bool { return c.GitHub == "pull_request" })
	var out []api.AgentTeamDelivery
	for i, d := range t.Deliver {
		if api.AgentDeliveryNeedsPullRequest(d.Type) && !pullRequests {
			return nil, fmt.Errorf("deliver[%d]: %s needs a team that a pull request starts; add a github: pull_request trigger", i, d.Type)
		}
		out = append(out, api.AgentTeamDelivery{Type: d.Type, Field: d.Field, Bucket: d.Bucket, Prefix: d.Prefix})
	}
	return out, nil
}

func (t *TeamConfig) budgetCents() (int64, error) {
	millicents, err := AgentUSDMillicents("budget_usd", t.BudgetUSD)
	switch {
	case err != nil:
		return 0, err
	case millicents == 0:
		return 0, errors.New("budget_usd is required: the most the team may spend, such as 5 or 0.50")
	case millicents%api.MillicentsPerCent != 0:
		return 0, fmt.Errorf("budget_usd %q must be whole cents", t.BudgetUSD)
	case millicents/api.MillicentsPerCent > api.AgentMissionMaxBudgetCents:
		return 0, fmt.Errorf("budget_usd %q is more than a mission may have", t.BudgetUSD)
	}
	return millicents / api.MillicentsPerCent, nil
}

func (t *TeamConfig) deadlineSeconds() (int, error) {
	if t.Deadline == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(t.Deadline)
	if err != nil || d < time.Minute || d%time.Second != 0 || d > api.AgentMissionMaxSeconds*time.Second {
		return 0, fmt.Errorf("deadline %q must be a duration from 1m to %dh, such as 6h", t.Deadline, api.AgentMissionMaxSeconds/3600)
	}
	return int(d / time.Second), nil
}

func (t *TeamConfig) isMember(agent string) bool {
	return slices.ContainsFunc(t.Members, func(m TeamMemberConfig) bool { return m.name() == agent })
}

func (t *TeamConfig) isOutside(role string) bool {
	return slices.ContainsFunc(t.Members, func(m TeamMemberConfig) bool { return m.Outside == role })
}

func (t *TeamConfig) members(agents []AgentConfig) ([]api.AgentTeamMember, error) {
	if len(t.Members) == 0 || len(t.Members) > api.AgentTeamMembersMax {
		return nil, fmt.Errorf("members: a team has 1 to %d members", api.AgentTeamMembersMax)
	}
	out := make([]api.AgentTeamMember, 0, len(t.Members))
	for i, m := range t.Members {
		if m.Outside == "" && !manifestAgentName.MatchString(m.Agent) {
			return nil, fmt.Errorf("members[%d].agent must name an agent; for one that runs elsewhere, name a role with outside", i)
		}
		if slices.ContainsFunc(out, func(o api.AgentTeamMember) bool { return o.Agent == m.name() }) {
			return nil, fmt.Errorf("members: %q is listed twice", m.name())
		}
		if m.Outside != "" {
			if !teamRole.MatchString(m.Outside) {
				return nil, fmt.Errorf("members[%d].outside must be 1-%d characters of a-z, 0-9 and '-', starting with a letter and not ending with '-'", i, api.AgentTeamRoleMaxLen)
			}
			if m.Agent != "" || m.Shared || m.Max != 0 {
				return nil, fmt.Errorf("members.%s: outside stands alone; agent, shared and max are for hosted agents", m.Outside)
			}
			out = append(out, api.AgentTeamMember{Agent: m.Outside, Outside: true})
			continue
		}
		declared := slices.ContainsFunc(agents, func(a AgentConfig) bool { return a.Name == m.Agent })
		switch {
		case !declared && !m.Shared:
			return nil, fmt.Errorf("members: this file declares no agent %q; set shared: true if another app releases it", m.Agent)
		case declared && m.Shared:
			return nil, fmt.Errorf("members: this file declares agent %q; remove shared", m.Agent)
		case m.Max < 0 || m.Max > api.AgentMissionWorkerRunsMax:
			return nil, fmt.Errorf("members.%s: max must be between 1 and %d", m.Agent, api.AgentMissionWorkerRunsMax)
		}
		out = append(out, api.AgentTeamMember{Agent: m.Agent, Shared: m.Shared, MaxRuns: max(m.Max, 1)})
	}
	return out, nil
}

func (c *TeamTaskConfig) definition(member func(string) bool, used map[string]bool) (api.AgentTeamTask, error) {
	out := api.AgentTeamTask{Key: c.Key, Title: strings.TrimSpace(c.Title), Agent: c.Agent, Brief: c.BriefText, Needs: c.Needs, OutputFiles: c.OutputFiles, Reviews: c.Reviews}
	if out.Title == "" {
		out.Title = c.Key
	}
	if len(out.Title) > api.AgentMissionTitleMaxBytes || !utf8.ValidString(out.Title) || strings.ContainsAny(out.Title, "\r\n\x00") {
		return out, fmt.Errorf("title must be one line of at most %d bytes", api.AgentMissionTitleMaxBytes)
	}
	if !member(c.Agent) {
		return out, fmt.Errorf("agent: %q is not a member of the team", c.Agent)
	}
	used[c.Agent] = true
	if err := validAgentFilePath(c.Brief); err != nil {
		return out, fmt.Errorf("brief %w", err)
	}
	if err := validOutputFiles(c.OutputFiles); err != nil {
		return out, err
	}
	if c.ResultSchema != nil {
		raw, err := (&AgentConfig{ResultSchema: c.ResultSchema}).ResultSchemaJSON()
		if err != nil {
			return out, err
		}
		if len(raw) > api.AgentMissionTaskSchemaMaxBytes {
			return out, fmt.Errorf("result_schema has %d bytes; at most %d are allowed", len(raw), api.AgentMissionTaskSchemaMaxBytes)
		}
		out.ResultSchema = raw
	}
	var err error
	if out.Plan, err = c.plan(member, used); err != nil {
		return out, err
	}
	out.Approve, out.Rounds, err = c.review()
	return out, err
}

func validOutputFiles(names []string) error {
	if len(names) > api.AgentMissionFilesPerTask {
		return fmt.Errorf("output_files: at most %d", api.AgentMissionFilesPerTask)
	}
	for i, n := range names {
		if n == "" || len(n) > api.AgentArtifactMaxNameBytes || n == "result.json" || strings.ContainsAny(n, "/\\\x00") || strings.HasPrefix(n, ".") || slices.Contains(names[:i], n) {
			return fmt.Errorf("output_files[%d]: %q must be a file name, used once, and not result.json", i, n)
		}
	}
	return nil
}

func (c *TeamTaskConfig) plan(member func(string) bool, used map[string]bool) (*api.AgentTaskPlan, error) {
	p := c.Plan
	if p == nil {
		return nil, nil
	}
	if len(p.Agents) == 0 {
		return nil, errors.New("plan.agents must name the members that may get the added tasks")
	}
	for i, a := range p.Agents {
		if !member(a) || slices.Contains(p.Agents[:i], a) {
			return nil, fmt.Errorf("plan.agents: %q must be a member of the team, named once", a)
		}
		used[a] = true
	}
	if p.MaxTasks < 1 || p.MaxTasks > api.AgentTeamPlannedMax {
		return nil, fmt.Errorf("plan.max_tasks must be between 1 and %d", api.AgentTeamPlannedMax)
	}
	return &api.AgentTaskPlan{Agents: p.Agents, MaxTasks: p.MaxTasks}, nil
}

func (c *TeamTaskConfig) review() (*api.AgentTestExpect, int, error) {
	if c.Reviews == "" {
		if c.Approve != nil || c.Rounds != 0 {
			return nil, 0, errors.New("approve and rounds need reviews, the task this one checks")
		}
		return nil, 0, nil
	}
	if c.Approve == nil {
		return nil, 0, errors.New("reviews needs approve: what the result says when the work is good")
	}
	if c.Plan != nil {
		return nil, 0, errors.New("a task that reviews another cannot plan")
	}
	checks, err := agentExpectations("approve", []AgentTestExpectConfig{*c.Approve})
	if err != nil {
		return nil, 0, err
	}
	if c.Rounds < 0 || c.Rounds > api.AgentTeamRoundsMax {
		return nil, 0, fmt.Errorf("rounds must be between 1 and %d", api.AgentTeamRoundsMax)
	}
	rounds := c.Rounds
	if rounds == 0 {
		rounds = api.AgentTeamDefaultRounds
	}
	return &checks[0], rounds, nil
}

// teamGraph is how a team's tasks depend on each other.
type teamGraph struct {
	team  *TeamConfig
	index map[string]int
}

// waitsFor is the task a need names, and whether it means the tasks that one
// adds.
func (g *teamGraph) waitsFor(need string) (*TeamTaskConfig, bool, error) {
	key, planned := strings.CutSuffix(need, plannedTasksSuffix)
	i, ok := g.index[key]
	if !ok {
		return nil, false, fmt.Errorf("needs: the team has no task %q", key)
	}
	if planned && g.team.Tasks[i].Plan == nil {
		return nil, false, fmt.Errorf("needs: %q adds no tasks; it has no plan", key)
	}
	return &g.team.Tasks[i], planned, nil
}

// checkOf is the task that reviews key, or nil.
func (g *teamGraph) checkOf(key string) *TeamTaskConfig {
	if i := slices.IndexFunc(g.team.Tasks, func(t TeamTaskConfig) bool { return t.Reviews == key }); i >= 0 {
		return &g.team.Tasks[i]
	}
	return nil
}

func (g *teamGraph) links(c *TeamTaskConfig) error {
	if len(c.Needs) > api.AgentMissionTaskNeedsMax-1 {
		return fmt.Errorf("needs: at most %d tasks", api.AgentMissionTaskNeedsMax-1)
	}
	for i, need := range c.Needs {
		on, _, err := g.waitsFor(need)
		if err != nil {
			return err
		}
		if slices.Contains(c.Needs[:i], need) {
			return fmt.Errorf("needs: %q is listed twice", need)
		}
		// Work that may still be sent back is not done.
		if check := g.checkOf(on.Key); check != nil && check != c && !slices.Contains(c.Needs, check.Key) {
			return fmt.Errorf("needs: %s checks %q and may send it back; add %s to needs", check.Key, on.Key, check.Key)
		}
	}
	return nil
}

// checks refuses a check of a task that can't be sent back.
func (g *teamGraph) checks(c *TeamTaskConfig) error {
	if c.Reviews == "" {
		return nil
	}
	i, ok := g.index[c.Reviews]
	switch {
	case !ok || c.Reviews == c.Key:
		return fmt.Errorf("reviews: the team has no other task %q", c.Reviews)
	case g.team.Tasks[i].Plan != nil:
		return fmt.Errorf("reviews: %q plans tasks, which start before a check could send it back", c.Reviews)
	case g.team.Tasks[i].Reviews != "":
		return fmt.Errorf("reviews: %q is a check itself", c.Reviews)
	case g.checkOf(c.Reviews) != c:
		return fmt.Errorf("reviews: %q has another check already", c.Reviews)
	}
	return nil
}

// before lists the tasks c waits for.
func (g *teamGraph) before(c *TeamTaskConfig) []int {
	var out []int
	for _, need := range c.Needs {
		key, _ := strings.CutSuffix(need, plannedTasksSuffix)
		out = append(out, g.index[key])
	}
	if c.Reviews != "" {
		out = append(out, g.index[c.Reviews])
	}
	return out
}

func (g *teamGraph) acyclic() error {
	const visiting, done = 1, 2
	seen := make([]int, len(g.team.Tasks))
	var visit func(int) bool
	visit = func(i int) bool {
		if seen[i] != 0 {
			return seen[i] == done
		}
		seen[i] = visiting
		if slices.ContainsFunc(g.before(&g.team.Tasks[i]), func(j int) bool { return !visit(j) }) {
			return false
		}
		seen[i] = done
		return true
	}
	for i := range g.team.Tasks {
		if !visit(i) {
			return fmt.Errorf("tasks.%s: these tasks need each other in a circle", g.team.Tasks[i].Key)
		}
	}
	return nil
}

func (g *teamGraph) result() (string, error) {
	if key := g.team.Result; key != "" {
		if _, ok := g.index[key]; !ok {
			return "", fmt.Errorf("result: the team has no task %q", key)
		}
		return key, nil
	}
	needed := make([]bool, len(g.team.Tasks))
	for i := range g.team.Tasks {
		for _, j := range g.before(&g.team.Tasks[i]) {
			needed[j] = true
		}
	}
	var last []int
	for i := range needed {
		if !needed[i] {
			last = append(last, i)
		}
	}
	if len(last) != 1 {
		return "", errors.New("result is required: the team has more than one last task")
	}
	if c := g.team.Tasks[last[0]]; c.Reviews != "" {
		return c.Reviews, nil
	}
	return g.team.Tasks[last[0]].Key, nil
}

// resolveTeams loads every brief through read, as ResolveAgents does.
func (m *Manifest) resolveTeams(read func(file string, limit int) ([]byte, error)) error {
	for i := range m.Teams {
		t := &m.Teams[i]
		for j := range t.Tasks {
			c := &t.Tasks[j]
			b, err := read(c.Brief, api.AgentMissionTaskBriefMaxBytes)
			switch {
			case err != nil:
				return fmt.Errorf("teams.%s.%s: brief %s: %w", t.Name, c.Key, c.Brief, err)
			case b == nil:
				return fmt.Errorf("teams.%s.%s: brief %s is not a file in the deployed source", t.Name, c.Key, c.Brief)
			case len(b) > api.AgentMissionTaskBriefMaxBytes:
				return fmt.Errorf("teams.%s.%s: brief %s exceeds %d bytes", t.Name, c.Key, c.Brief, api.AgentMissionTaskBriefMaxBytes)
			case strings.TrimSpace(string(b)) == "":
				return fmt.Errorf("teams.%s.%s: brief %s is empty", t.Name, c.Key, c.Brief)
			case !utf8.Valid(b) || slices.Contains(b, 0):
				return fmt.Errorf("teams.%s.%s: brief %s must be UTF-8 text without NUL characters", t.Name, c.Key, c.Brief)
			}
			c.BriefText = string(b)
		}
	}
	return nil
}

// AgentTeams are the file's teams by name, as a release stores them. The
// file must have passed validation and have its files loaded.
func (m *Manifest) AgentTeams() (map[string]api.AgentTeamDefinition, error) {
	out := make(map[string]api.AgentTeamDefinition, len(m.Teams))
	for i := range m.Teams {
		def, err := m.Teams[i].Definition(m.Agents)
		if err != nil {
			return nil, fmt.Errorf("teams.%s: %w", m.Teams[i].Name, err)
		}
		out[m.Teams[i].Name] = def
	}
	return out, nil
}

// WithoutTeamTriggers is a copy of the manifest whose teams have no triggers,
// and none of the deliveries that need a pull request's.
func (m *Manifest) WithoutTeamTriggers() *Manifest {
	out := *m
	out.Teams = slices.Clone(m.Teams)
	for i := range out.Teams {
		out.Teams[i].Triggers = nil
		out.Teams[i].Deliver = slices.DeleteFunc(slices.Clone(out.Teams[i].Deliver), func(d AgentDeliveryConfig) bool { return api.AgentDeliveryNeedsPullRequest(d.Type) })
	}
	return &out
}
