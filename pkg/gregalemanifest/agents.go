package gregalemanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
)

// AgentConfig is one hosted agent of the `agents` section
// (ADR-20261223120000 §1). A deployment pins the version it resolves to, so
// the agent is released and rolled back with its app.
type AgentConfig struct {
	Name string `yaml:"name"`
	// Code is the TypeScript file that defines the agent and all its other
	// settings (ADR-20261226200000), relative to the manifest.
	Code        string             `yaml:"code,omitempty"`
	Description string             `yaml:"description,omitempty"`
	Harness     AgentHarnessConfig `yaml:"harness"`
	// Prompt is the prompt template's path, relative to the manifest.
	Prompt string `yaml:"prompt"`
	RAMMB  int    `yaml:"ram_mb,omitempty"`
	// Timeout is a Go duration; empty takes the plan's default.
	Timeout string `yaml:"timeout,omitempty"`
	// Models maps a model provider to one of the account's AI integrations,
	// by name.
	Models map[string]string `yaml:"models,omitempty"`
	// BudgetUSD caps one run's model spend. It keeps the text of the YAML
	// value, so the amount never passes through a float.
	BudgetUSD string `yaml:"budget_usd,omitempty"`
	// Tools maps a capability tool to allow, approve or deny. A tool that is
	// not named is denied.
	Tools                 map[string]string     `yaml:"tools,omitempty"`
	Sensitive             []string              `yaml:"sensitive,omitempty"`
	ToolCalls             int                   `yaml:"tool_calls,omitempty"`
	Deliver               []AgentDeliveryConfig `yaml:"deliver,omitempty"`
	PauseDuringModelCalls *bool                 `yaml:"pause_during_model_calls,omitempty"`
	// TaintMode is what happens to a sensitive tool once the run has read
	// untrusted content: approve, the default, or deny.
	TaintMode   string                  `yaml:"taint_mode,omitempty"`
	WebSearch   *AgentWebSearchConfig   `yaml:"web_search,omitempty"`
	Connections []AgentConnectionConfig `yaml:"connections,omitempty"`
	// CallerTools are tools your own code answers (ADR-20261227160000 §2).
	CallerTools []AgentCallerToolConfig `yaml:"caller_tools,omitempty"`
	// CodeTools are the tools in the agent's own code, which its definition
	// names (ADR-20261226200000 §5).
	CodeTools []api.AgentCodeTool `yaml:"-"`
	// Egress is the network and the secrets of an agent in code.
	Egress *api.AgentEgress `yaml:"-"`
	// Private is what runs call directly, outside the tools: internal apps
	// and services behind a connector (ADR-20261230130000).
	Private *AgentPrivateConfig `yaml:"private,omitempty"`
	// ToolRules decide a call from its arguments, and ToolLimits bound a
	// tool's use in one run (ADR-20261228090000).
	ToolRules  []AgentToolRuleConfig  `yaml:"tool_rules,omitempty"`
	ToolLimits []AgentToolLimitConfig `yaml:"tool_limits,omitempty"`
	// Memory has runs remember facts for later runs (ADR-20261224201500).
	Memory *AgentMemoryConfig `yaml:"memory,omitempty"`
	// Scoring has a model grade a sample of the succeeded runs
	// (ADR-20261222121500 amendment 8).
	Scoring *AgentScoringConfig `yaml:"scoring,omitempty"`
	// RecordContent keeps what runs read and wrote, redacted.
	RecordContent bool `yaml:"record_content,omitempty"`
	// KeepWorkspace keeps each finished run's files, so a new run can continue
	// one (ADR-20261223080000).
	KeepWorkspace bool `yaml:"keep_workspace,omitempty"`
	// LoopLimit stops a run that made the same tool calls this many times in
	// a row (ADR-20261222121500 amendment 5).
	LoopLimit int `yaml:"loop_limit,omitempty"`
	// Checkpoints also keeps the run as it was before each model call, so a
	// new run can start from any of them (ADR-20261224211500).
	Checkpoints bool `yaml:"checkpoints,omitempty"`
	// ResultSchema is a JSON Schema, written as YAML, that a run's
	// result.json must match (ADR-20261224190100).
	ResultSchema map[string]any `yaml:"result_schema,omitempty"`
	// OutcomeChecks are what must be true after a run for it to succeed.
	OutcomeChecks []AgentOutcomeCheckConfig `yaml:"outcome_checks,omitempty"`
	// Triggers start the released version of the agent (§4).
	Triggers []AgentTriggerConfig `yaml:"triggers,omitempty"`
	// Tests run before a new version of the agent is released (§5).
	Tests []AgentTestConfig `yaml:"tests,omitempty"`
	// Fanout has each run try the task several times and keep the best
	// result (ADR-20261224162000).
	Fanout *AgentFanoutConfig `yaml:"fanout,omitempty"`
	// Rollout gives a new version a share of the runs first (§11).
	Rollout *AgentRolloutConfig `yaml:"rollout,omitempty"`
	// Offer sells the agent to the account's platform tenants.
	Offer *AgentOfferConfig `yaml:"offer,omitempty"`

	// CodeSource is Code in the deployed source (ResolveAgentCode). Never
	// parsed.
	CodeSource agentimage.Code `yaml:"-" json:"-"`
	// PromptText is the prompt file's content (ResolveAgents). Never parsed.
	PromptText string `yaml:"-" json:"-"`
}

// AgentHarnessConfig is what runs the agent: a preset, or an image built from
// the repository. Run and Models replace the preset's command and base-URL
// variables; an image has no defaults for them.
type AgentHarnessConfig struct {
	Preset string `yaml:"preset,omitempty"`
	// Build is the folder whose Dockerfile builds the agent's image, relative
	// to the manifest (§6).
	Build  string            `yaml:"build,omitempty"`
	Run    []string          `yaml:"run,omitempty"`
	Models map[string]string `yaml:"models,omitempty"`

	// BuildDigest names the content of Build (ResolveAgentBuilds). Never
	// parsed.
	BuildDigest string `yaml:"-" json:"-"`
}

// AgentDeliveryConfig is one destination of a succeeded run's result. Bucket
// is the name of one of the app's buckets.
type AgentDeliveryConfig struct {
	Type   string `yaml:"type"`
	Field  string `yaml:"field,omitempty"`
	Bucket string `yaml:"bucket,omitempty"`
	Prefix string `yaml:"prefix,omitempty"`
}

// AgentTriggerConfig is one trigger. Exactly one of Schedule, GitHub and
// Webhook says which kind it is; the other fields belong to one kind.
type AgentTriggerConfig struct {
	// Schedule is a cron expression in Timezone, UTC when empty.
	Schedule string         `yaml:"schedule,omitempty"`
	Timezone string         `yaml:"timezone,omitempty"`
	Overlap  string         `yaml:"overlap,omitempty"`
	Inputs   map[string]any `yaml:"inputs,omitempty"`
	// GitHub is pull_request or issues, for the Actions of Repository; push,
	// for its Branches; or comment, for "@gregale <agent> <request>" on its
	// pull requests. Pull requests from forks are ignored unless Forks is
	// set, and issues of people without a role in it unless Outsiders is.
	GitHub     string   `yaml:"github,omitempty"`
	Repository string   `yaml:"repository,omitempty"`
	Actions    []string `yaml:"actions,omitempty"`
	Forks      bool     `yaml:"forks,omitempty"`
	Outsiders  bool     `yaml:"outsiders,omitempty"`
	// Branches (the base), Labels and Authors each need one value that
	// matches the pull request. SkipDrafts leaves drafts out.
	Branches   []string `yaml:"branches,omitempty"`
	Labels     []string `yaml:"labels,omitempty"`
	Authors    []string `yaml:"authors,omitempty"`
	SkipDrafts bool     `yaml:"skip_drafts,omitempty"`
	// Webhook names one of the app's inbound endpoints. Event names a source
	// of the account's event bus, such as gregale.issues, and Filter matches
	// what its events hold. Events narrows either to some event types.
	Webhook string         `yaml:"webhook,omitempty"`
	Event   string         `yaml:"event,omitempty"`
	Filter  map[string]any `yaml:"filter,omitempty"`
	Events  []string       `yaml:"events,omitempty"`
	// Checkout is owner/name@branch: each run gets the branch's head. A
	// github trigger checks out its pull request instead.
	Checkout string `yaml:"checkout,omitempty"`
}

var (
	manifestAgentName = regexp.MustCompile(fmt.Sprintf(`^[a-z][a-z0-9-]{0,%d}$`, api.AgentNameMaxLen-1))
	agentBudgetAmount = regexp.MustCompile(`^[0-9]{1,8}(\.[0-9]{1,5})?$`)
)

// validateAgents checks what the file alone can show. Whether a named
// integration or bucket exists is checked by the deploy.
func (m *Manifest) validateAgents(plan api.Plan) error {
	if err := m.validateAgentsOnly(); err != nil {
		return err
	}
	if len(m.Agents) == 0 {
		return nil
	}
	if m.Function != nil || len(m.Functions) > 0 {
		return errors.New("agents: a function's manifest cannot declare agents; declare them with an app")
	}
	if limit := api.AgentsPerManifest[plan.PlanIndex()]; len(m.Agents) > limit {
		return fmt.Errorf("agents: %d agents exceed the %s plan's limit of %d", len(m.Agents), plan, limit)
	}
	seen := map[string]bool{}
	endpoints := map[string]string{}
	workflows := len(m.Workflows)
	for i := range m.Agents {
		a := &m.Agents[i]
		if !manifestAgentName.MatchString(a.Name) {
			return fmt.Errorf("agents[%d].name must be 1-%d characters of a-z, 0-9 and '-', starting with a letter", i, api.AgentNameMaxLen)
		}
		if seen[a.Name] {
			return fmt.Errorf("agents: %q is declared twice", a.Name)
		}
		seen[a.Name] = true
		if err := a.validate(plan); err != nil {
			return fmt.Errorf("agents.%s: %w", a.Name, err)
		}
		for _, t := range a.Triggers {
			if t.Webhook == "" {
				continue
			}
			// An endpoint accepts each event for one workflow.
			if other, taken := endpoints[t.Webhook]; taken {
				return fmt.Errorf("agents.%s: webhook %q already starts agent %s; an endpoint starts one trigger", a.Name, t.Webhook, other)
			}
			endpoints[t.Webhook] = a.Name
		}
		workflows += len(a.Triggers)
	}
	if limit := plan.WorkflowMaxPerApp(); workflows > limit {
		return fmt.Errorf("agents: %d workflows, counting each trigger as one, exceed the %s plan's limit of %d per app", workflows, plan, limit)
	}
	return nil
}

func (a *AgentConfig) validate(plan api.Plan) error {
	if a.Code != "" {
		return a.validateCode()
	}
	if err := a.validateHarness(); err != nil {
		return err
	}
	if err := a.validateCheckpoints(); err != nil {
		return err
	}
	if err := validAgentFilePath(a.Prompt); err != nil {
		return fmt.Errorf("prompt %w", err)
	}
	return a.validateSettings(plan)
}

// validateSettings checks what an agent's code can set too.
func (a *AgentConfig) validateSettings(plan api.Plan) error {
	if utf8.RuneCountInString(a.Description) > api.AgentDescriptionMaxLen {
		return fmt.Errorf("description must be at most %d characters", api.AgentDescriptionMaxLen)
	}
	if a.RAMMB < 0 || a.RAMMB%api.AgentRunRAMMBMin != 0 {
		return fmt.Errorf("ram_mb must be a multiple of %d MB, or omitted to size runs automatically", api.AgentRunRAMMBMin)
	}
	if limit := api.AgentRunRAMMBMax[plan.PlanIndex()]; a.RAMMB > limit {
		return fmt.Errorf("ram_mb %d exceeds the %s plan's limit of %d", a.RAMMB, plan, limit)
	}
	seconds, err := a.TimeoutSeconds()
	if err != nil {
		return err
	}
	if limit := api.AgentRunTimeoutMaxSec[plan.PlanIndex()]; seconds > limit {
		return fmt.Errorf("timeout %s exceeds the %s plan's limit of %s", a.Timeout, plan, time.Duration(limit)*time.Second)
	}
	if _, err := a.BudgetMillicents(); err != nil {
		return err
	}
	if err := a.validateTools(); err != nil {
		return err
	}
	if err := a.validFanout(plan); err != nil {
		return err
	}
	if err := a.validateAccess(); err != nil {
		return err
	}
	if _, err := a.AgentScoring(); err != nil {
		return err
	}
	if _, err := a.RolloutSettings(); err != nil {
		return err
	}
	if err := a.validateModels(); err != nil {
		return err
	}
	if err := validateDeliver(a.Deliver); err != nil {
		return err
	}
	if _, err := a.ResultSchemaJSON(); err != nil {
		return err
	}
	if err := a.validateOutcomeChecks(plan); err != nil {
		return err
	}
	if _, err = a.AgentTriggers(); err != nil {
		return err
	}
	if a.Offer != nil {
		if _, err := a.Offer.Request(); err != nil {
			return fmt.Errorf("offer: %w", err)
		}
	}
	return a.validateTests()
}

func (a *AgentConfig) validateHarness() error {
	h := a.Harness
	if h.Build != "" {
		if err := validAgentFilePath(strings.TrimPrefix(h.Build, "./")); err != nil {
			return fmt.Errorf("harness.build: %q must be a folder inside the project, without . or .. parts", h.Build)
		}
	}
	if h.Preset == "" {
		switch {
		case h.Build == "":
			return errors.New("harness.preset or harness.build is required")
		case len(h.Run) == 0:
			return errors.New("harness.run is required with build unless preset is set: the command that starts the agent")
		}
		return nil
	}
	if _, ok := agentpresets.Lookup(h.Preset); !ok {
		return fmt.Errorf("harness.preset %q is not one of %s", h.Preset, strings.Join(agentpresets.Names(), ", "))
	}
	return nil
}

// validateCheckpoints mirrors the API's rule: only a preset's own command has
// a session to go back to.
func (a *AgentConfig) validateCheckpoints() error {
	if !a.Checkpoints {
		return nil
	}
	if !a.KeepWorkspace {
		return errors.New("checkpoints needs keep_workspace")
	}
	preset, ok := agentpresets.Lookup(a.Harness.Preset)
	if !ok || len(a.Harness.Run) > 0 && !slices.Equal(a.Harness.Run, preset.Run) || len(preset.Continue) == 0 {
		return errors.New("checkpoints needs harness.preset with its own command; omit harness.run")
	}
	return nil
}

// AgentTriggers generates the workflow of each trigger. A webhook trigger
// still names its endpoint; the deploy looks it up.
func (a *AgentConfig) AgentTriggers() ([]api.AgentTrigger, error) {
	if len(a.Triggers) > api.AgentTriggersPerAgent {
		return nil, fmt.Errorf("triggers: %d exceed the limit of %d per agent", len(a.Triggers), api.AgentTriggersPerAgent)
	}
	var out []api.AgentTrigger
	kinds := map[string]int{}
	for i, t := range a.Triggers {
		kind, err := t.kind()
		if err == nil {
			err = errors.Join(feedsItself(a.Deliver, &t), a.canDeliver(&t))
		}
		if err == nil {
			kinds[kind]++
			var trigger api.AgentTrigger
			if trigger, err = t.generate(a.Name, kind, kinds[kind]); err == nil {
				out = append(out, trigger)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("triggers[%d]: %w", i, err)
		}
	}
	return out, nil
}

// kind refuses fields another kind of trigger owns, which would otherwise do
// nothing.
func (t *AgentTriggerConfig) kind() (string, error) {
	schedule := t.Timezone != "" || t.Overlap != "" || t.Inputs != nil
	github := t.Repository != "" || t.Actions != nil || t.Forks || t.Outsiders || t.Branches != nil || t.Labels != nil || t.Authors != nil || t.SkipDrafts
	events, filter := t.Events != nil, t.Filter != nil
	kind := ""
	for name, set := range map[string]bool{api.AgentTriggerSchedule: t.Schedule != "", api.AgentTriggerGitHub: t.GitHub != "",
		api.AgentTriggerWebhook: t.Webhook != "", api.AgentTriggerEvent: t.Event != ""} {
		if set && kind != "" {
			return "", errOneTriggerKind
		}
		if set {
			kind = name
		}
	}
	switch {
	case kind == "":
		return "", errOneTriggerKind
	case kind == api.AgentTriggerSchedule && (github || events || filter):
		return "", errors.New("a schedule takes only timezone, overlap, inputs and checkout")
	case kind == api.AgentTriggerGitHub && (schedule || events || filter || t.Checkout != ""):
		return "", errors.New("a github trigger takes only repository, actions, forks, outsiders, branches, labels, authors and skip_drafts")
	case kind == api.AgentTriggerWebhook && (schedule || github || filter):
		return "", errors.New("a webhook trigger takes only events and checkout")
	case kind == api.AgentTriggerEvent && (schedule || github):
		return "", errors.New("an event trigger takes only events, filter and checkout")
	}
	return kind, nil
}

var errOneTriggerKind = errors.New("set exactly one of schedule, github, webhook and event")

func (t *AgentTriggerConfig) generate(agent, kind string, n int) (api.AgentTrigger, error) {
	var checkout *api.AgentCheckout
	if t.Checkout != "" {
		parsed, err := api.ParseAgentCheckoutBranch(t.Checkout)
		if err != nil {
			return api.AgentTrigger{}, err
		}
		checkout = &parsed
	}
	switch kind {
	case api.AgentTriggerGitHub:
		only := api.AgentPullRequestFilter{Forks: t.Forks, Branches: t.Branches, Labels: t.Labels, Authors: t.Authors, SkipDrafts: t.SkipDrafts}
		pullRequest := t.GitHub == "pull_request" || t.GitHub == "comment"
		switch {
		case !pullRequest && (t.Forks || t.SkipDrafts):
			return api.AgentTrigger{}, errors.New("forks and skip_drafts are for pull requests")
		case t.GitHub != "issues" && t.Outsiders:
			return api.AgentTrigger{}, errors.New("outsiders is for issues; use forks for pull requests")
		case t.GitHub == "issues" && t.Branches != nil:
			return api.AgentTrigger{}, errors.New("an issue has no branches")
		case t.GitHub == "push" && (t.Actions != nil || t.Labels != nil || t.Authors != nil):
			return api.AgentTrigger{}, errors.New("a push trigger takes only repository and branches")
		}
		switch t.GitHub {
		case "issues":
			return api.NewAgentIssueTrigger(agent, n, t.Repository, t.Actions, api.AgentIssueFilter{Outsiders: t.Outsiders, Labels: t.Labels, Authors: t.Authors})
		case "push":
			return api.NewAgentPushTrigger(agent, n, t.Repository, t.Branches)
		case "pull_request":
			return api.NewAgentPullRequestTrigger(agent, n, t.Repository, t.Actions, only)
		case "comment":
			if t.Actions != nil {
				return api.AgentTrigger{}, errors.New("a comment trigger takes no actions")
			}
			return api.NewAgentCommentTrigger(agent, n, t.Repository, only)
		}
		return api.AgentTrigger{}, fmt.Errorf("github %q must be pull_request, comment, issues or push", t.GitHub)
	case api.AgentTriggerWebhook:
		return api.NewAgentWebhookTrigger(agent, n, t.Webhook, t.Events, checkout)
	case api.AgentTriggerEvent:
		filter, err := jsonObject("filter", t.Filter)
		if err != nil {
			return api.AgentTrigger{}, err
		}
		return api.NewAgentEventTrigger(agent, n, t.Event, t.Events, filter, checkout)
	}
	inputs, err := jsonObject("inputs", t.Inputs)
	if err != nil {
		return api.AgentTrigger{}, err
	}
	return api.NewAgentScheduleTrigger(agent, n, t.Schedule, t.Timezone, t.Overlap, inputs, checkout)
}

// jsonObject is a YAML object as JSON; nil when it is not set.
func jsonObject(field string, object map[string]any) (json.RawMessage, error) {
	if object == nil {
		return nil, nil
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	return raw, nil
}

// canDeliver refuses an issue, push or event trigger whose runs could never
// deliver: each of them would be paid for and fail.
func (a *AgentConfig) canDeliver(t *AgentTriggerConfig) error {
	if t.Event == "" && t.GitHub != "push" && t.GitHub != "issues" {
		return nil
	}
	for _, d := range a.Deliver {
		if t.GitHub == "issues" {
			if d.Type == api.AgentDeliveryGitHubReview || d.Type == api.AgentDeliveryGitHubCheck {
				return fmt.Errorf("a %s delivery needs a pull request, and this trigger starts on issues; use github_comment or another agent", d.Type)
			}
			continue
		}
		if api.AgentDeliveryNeedsGitHubTarget(d.Type) {
			return fmt.Errorf("a %s delivery needs an issue or a pull request, which this trigger has not; use another agent", d.Type)
		}
		if d.Type == api.AgentDeliveryGitHubPullRequest && t.GitHub == "" && t.Checkout == "" {
			return fmt.Errorf("a %s delivery needs a checkout", d.Type)
		}
	}
	return nil
}

// feedsItself refuses a storage trigger that the bucket delivery of the same
// agent or team could start again, run after run.
func feedsItself(deliver []AgentDeliveryConfig, t *AgentTriggerConfig) error {
	i := slices.IndexFunc(deliver, func(d AgentDeliveryConfig) bool { return d.Type == api.AgentDeliveryBucket })
	if t.Event != api.ObjectEventSource || i < 0 {
		return nil
	}
	data, _ := t.Filter["data"].(map[string]any)
	key, _ := data["key"].(map[string]any)
	prefix, _ := key["$prefix"].(string)
	if out := deliver[i].Prefix; prefix == "" || out == "" || strings.HasPrefix(prefix, out) || strings.HasPrefix(out, prefix) {
		return errors.New("its own bucket delivery could start it again; give deliver a prefix, and filter data.key by a $prefix outside it")
	}
	return nil
}

func (a *AgentConfig) validateModels() error {
	variables := a.Harness.Models
	if len(variables) == 0 {
		preset, _ := agentpresets.Lookup(a.Harness.Preset)
		variables = preset.Models
	}
	for provider, name := range a.Models {
		if _, ok := variables[provider]; !ok && (a.Harness.Preset == "" || !agentpresets.Reads(provider)) {
			return fmt.Errorf("models.%s: the harness reads no base URL for %q (harness.models)", provider, provider)
		}
		if name == "" {
			return fmt.Errorf("models.%s must name an AI integration", provider)
		}
	}
	if len(a.Models) > 0 && !agentpresets.ReadsOne(variables, a.Models) {
		return fmt.Errorf("models: the harness reads none of these providers; add one for %s", strings.Join(slices.Sorted(maps.Keys(variables)), " or "))
	}
	return nil
}

// ResultSchemaJSON is the result schema as JSON, checked; nil when the agent
// has none.
func (a *AgentConfig) ResultSchemaJSON() (json.RawMessage, error) {
	if a.ResultSchema == nil {
		return nil, nil
	}
	raw, err := json.Marshal(a.ResultSchema)
	if err != nil {
		return nil, fmt.Errorf("result_schema: %w", err)
	}
	if len(raw) > api.AgentResultSchemaMaxBytes {
		return nil, fmt.Errorf("result_schema has %d bytes; at most %d are allowed", len(raw), api.AgentResultSchemaMaxBytes)
	}
	if _, err := executionworkflow.CompileResultSchema(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func validateDeliver(deliver []AgentDeliveryConfig) error {
	seen := map[string]bool{}
	for i, d := range deliver {
		bucket := d.Type == api.AgentDeliveryBucket
		switch {
		case !api.ValidAgentDeliveryType(d.Type):
			return fmt.Errorf("deliver[%d].type must be one of %s", i, strings.Join(api.AgentDeliveryTypes, ", "))
		case seen[d.Type]:
			return fmt.Errorf("deliver[%d]: declare each delivery type once", i)
		case bucket && d.Bucket == "":
			return fmt.Errorf("deliver[%d].bucket must name one of the app's buckets", i)
		case bucket && d.Field != "" || !bucket && (d.Bucket != "" || d.Prefix != ""):
			return fmt.Errorf("deliver[%d]: a bucket takes bucket and prefix, and every other type field", i)
		}
		seen[d.Type] = true
	}
	return nil
}

func (a *AgentConfig) validateTools() error {
	for tool, mode := range a.Tools {
		if tool != api.AgentCapabilityWebSearch && !slices.Contains(api.AgentCapabilityTools, tool) {
			return fmt.Errorf("tools: %q is not one of %s, %s", tool, strings.Join(api.AgentCapabilityTools, ", "), api.AgentCapabilityWebSearch)
		}
		switch mode {
		case api.AgentCapabilityAllow, api.AgentCapabilityApprove, api.AgentCapabilityDeny:
		default:
			return fmt.Errorf("tools.%s must be %s, %s or %s", tool, api.AgentCapabilityAllow, api.AgentCapabilityApprove, api.AgentCapabilityDeny)
		}
	}
	for _, tool := range a.Sensitive {
		if !a.usable(tool) {
			return fmt.Errorf("sensitive: %q is not a tool the agent may use", tool)
		}
	}
	if a.ToolCalls < 0 {
		return errors.New("tool_calls must be positive, or omitted for the plan's limit")
	}
	return nil
}

// validAgentFilePath accepts a clean relative path below the manifest.
func validAgentFilePath(p string) error {
	switch {
	case p == "":
		return errors.New("is required: the path of the file that holds the prompt")
	case strings.ContainsAny(p, "\\\x00") || path.IsAbs(p) || path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return fmt.Errorf("%q must be a relative path inside the project, without . or .. parts", p)
	}
	return nil
}

// TimeoutSeconds is the declared timeout, or 0 for the plan's default.
func (a *AgentConfig) TimeoutSeconds() (int, error) {
	if a.Timeout == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(a.Timeout)
	if err != nil || d < time.Second || d%time.Second != 0 {
		return 0, fmt.Errorf("timeout %q must be a duration of whole seconds, such as 90s or 20m", a.Timeout)
	}
	return int(d / time.Second), nil
}

// BudgetMillicents is the declared budget, or 0 for the plan's default. One
// USD is 100,000 millicents.
func (a *AgentConfig) BudgetMillicents() (int64, error) {
	return AgentUSDMillicents("budget_usd", a.BudgetUSD)
}

// AgentUSDMillicents reads a USD amount of field exactly; "" is 0.
func AgentUSDMillicents(field, usd string) (int64, error) {
	if usd == "" {
		return 0, nil
	}
	amount, ok := new(big.Rat).SetString(usd)
	if !agentBudgetAmount.MatchString(usd) || !ok || amount.Sign() == 0 {
		return 0, fmt.Errorf("%s %q must be a positive amount with at most 5 decimals, such as 0.50", field, usd)
	}
	amount.Mul(amount, big.NewRat(100_000, 1))
	if amount.Cmp(new(big.Rat).SetInt64(api.MaxOutboundAICostMillicents)) > 0 {
		return 0, fmt.Errorf("%s %q is too large", field, usd)
	}
	return amount.Num().Int64(), nil
}

// AgentFiles lists the files the agents section reads, relative to the
// manifest.
func (m *Manifest) AgentFiles() []string {
	if m == nil {
		return nil
	}
	var files []string
	for _, a := range m.Agents {
		if a.Code != "" {
			continue
		}
		if !slices.Contains(files, a.Prompt) {
			files = append(files, a.Prompt)
		}
		for i := range a.Tests {
			if file, ok := a.Tests[i].inputsFile(); ok && !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	}
	for _, t := range m.Teams {
		for _, c := range t.Tasks {
			if !slices.Contains(files, c.Brief) {
				files = append(files, c.Brief)
			}
		}
	}
	return files
}

// ResolveAgents loads every prompt, and every team's briefs, through read, which returns nil for a
// file that is missing or is not a regular file. The section must have
// passed validation.
func (m *Manifest) ResolveAgents(read func(file string, limit int) ([]byte, error)) error {
	if m == nil {
		return nil
	}
	for i := range m.Agents {
		a := &m.Agents[i]
		if a.Code != "" {
			continue
		}
		b, err := read(a.Prompt, api.AgentPromptTemplateMaxBytes)
		if err != nil {
			return fmt.Errorf("agents.%s: prompt %s: %w", a.Name, a.Prompt, err)
		}
		switch {
		case b == nil:
			return fmt.Errorf("agents.%s: prompt %s is not a file in the deployed source", a.Name, a.Prompt)
		case len(b) > api.AgentPromptTemplateMaxBytes:
			return fmt.Errorf("agents.%s: prompt %s exceeds %d bytes", a.Name, a.Prompt, api.AgentPromptTemplateMaxBytes)
		case strings.TrimSpace(string(b)) == "":
			return fmt.Errorf("agents.%s: prompt %s is empty", a.Name, a.Prompt)
		case !utf8.Valid(b) || slices.Contains(b, 0):
			return fmt.Errorf("agents.%s: prompt %s must be UTF-8 text without NUL characters", a.Name, a.Prompt)
		}
		a.PromptText = string(b)
		if err := a.resolveTests(read); err != nil {
			return fmt.Errorf("agents.%s: %w", a.Name, err)
		}
	}
	return m.resolveTeams(read)
}

// AgentSource is the source archive the agents section was read from, for the
// builds of its images. Dir is the manifest's folder in it.
type AgentSource struct{ Archive, Dir string }

// Path is a folder of AgentBuilds inside the archive.
func (s AgentSource) Path(build string) string { return path.Join(s.Dir, build) }

// AgentBuilds lists the folders the agents section builds images from,
// relative to the manifest.
func (m *Manifest) AgentBuilds() []string {
	if m == nil {
		return nil
	}
	var dirs []string
	for i := range m.Agents {
		if dir := m.Agents[i].BuildDir(); dir != "" && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// BuildDir is the cleaned folder of harness.build; "" for a preset.
func (a *AgentConfig) BuildDir() string { return strings.TrimPrefix(a.Harness.Build, "./") }

// ResolveAgentBuilds records the content digest of every build folder.
// digests maps each folder of AgentBuilds to its digest.
func (m *Manifest) ResolveAgentBuilds(digests map[string]string) error {
	if m == nil {
		return nil
	}
	for i := range m.Agents {
		a := &m.Agents[i]
		dir := a.BuildDir()
		if dir == "" {
			continue
		}
		if a.Harness.BuildDigest = digests[dir]; a.Harness.BuildDigest == "" {
			return fmt.Errorf("agents.%s: harness.build %s is not a folder with a Dockerfile in the source", a.Name, a.Harness.Build)
		}
	}
	return nil
}
