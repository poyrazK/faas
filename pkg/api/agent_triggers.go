package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/eventfilter"
)

// Agent triggers (ADR-20261223120000 §4). Each trigger of an agent in
// gregale.yaml is one generated workflow with a single agent step. It is part
// of the agent's version, so releasing or rolling back the app releases or
// rolls back its triggers too.

// AgentTriggerWorkflowPrefix starts the name of every generated workflow.
// Customers cannot use it. The agent_trigger_workflows migration has it too.
const AgentTriggerWorkflowPrefix = "gregale.agent."

// agentTriggerStep is the only step of a generated workflow.
const agentTriggerStep = "agent"

// Kinds of agent triggers.
const (
	AgentTriggerSchedule = "schedule"
	AgentTriggerGitHub   = "github"
	AgentTriggerWebhook  = "webhook"
	AgentTriggerEvent    = "event"
)

// AgentTeamTriggerWorkflowPrefix starts the name of every workflow generated
// for a trigger of an agent team (ADR-20261229103500 §4).
const AgentTeamTriggerWorkflowPrefix = "gregale.team."

// GeneratedWorkflowPrefixes returns the prefixes of all generated workflows.
func GeneratedWorkflowPrefixes() []string {
	return []string{AgentTriggerWorkflowPrefix, AgentTeamTriggerWorkflowPrefix}
}

// ErrWorkflowNameReserved is a customer workflow named like a generated one.
var ErrWorkflowNameReserved = errors.New("workflow: names starting with " + AgentTriggerWorkflowPrefix + " or " + AgentTeamTriggerWorkflowPrefix + " are reserved")

// AgentTrigger is one generated workflow as an agent version stores it.
type AgentTrigger struct {
	Kind string `json:"kind"`
	// Endpoint is the inbound endpoint's name, which the deploy replaces with
	// its event source in Workflow.
	Endpoint string `json:"endpoint,omitempty"`
	// EventTypes are the patterns that start the workflow, any of them. The
	// workflow's own event_type covers all of them.
	EventTypes []string     `json:"event_types,omitempty"`
	Workflow   WorkflowSpec `json:"workflow"`
}

// IsAgentTriggerWorkflow reports the name of a workflow generated for a
// trigger of an agent or of an agent team.
func IsAgentTriggerWorkflow(name string) bool {
	return strings.HasPrefix(name, AgentTriggerWorkflowPrefix) || strings.HasPrefix(name, AgentTeamTriggerWorkflowPrefix)
}

// AgentTriggerWorkflowName names the nth trigger of one kind of an agent,
// counted from 1. Triggers of other kinds do not change it, so adding one
// leaves a schedule's history in place.
func AgentTriggerWorkflowName(agent, kind string, n int) string {
	name := AgentTriggerWorkflowPrefix + agent + "." + kind
	if n > 1 {
		name = fmt.Sprintf("%s-%d", name, n)
	}
	return name
}

// AgentTriggerAgent is the agent a generated workflow belongs to; empty for
// any other workflow.
func AgentTriggerAgent(workflow string) string {
	rest, ok := strings.CutPrefix(workflow, AgentTriggerWorkflowPrefix)
	if !ok {
		return ""
	}
	agent, _, _ := strings.Cut(rest, ".")
	return agent
}

func agentTriggerWorkflow(agent, kind string, n int, trigger *WorkflowTriggerSpec, input json.RawMessage) WorkflowSpec {
	return WorkflowSpec{Name: AgentTriggerWorkflowName(agent, kind, n), Trigger: trigger,
		Steps: []WorkflowStepSpec{{Name: agentTriggerStep, Agent: agent, Input: input}}}
}

// NewAgentScheduleTrigger runs the agent on a cron schedule with the given
// inputs, a JSON object or nothing, and the head of checkout's branch when
// there is one. A run still going skips the next one unless overlap is allow.
func NewAgentScheduleTrigger(agent string, n int, schedule, timezone, overlap string, inputs json.RawMessage, checkout *AgentCheckout) (AgentTrigger, error) {
	if overlap == "" {
		overlap = "skip"
	}
	// The run's input becomes the agent's inputs as they are: with a step
	// input, text in them that looks like a template would be replaced.
	trigger := &WorkflowTriggerSpec{Type: "schedule", Schedule: schedule, Timezone: timezone, Overlap: overlap, Input: inputs}
	if err := (&WorkflowAgentRunInput{Inputs: inputs, Checkout: checkout}).Validate(); err != nil {
		return AgentTrigger{}, err
	}
	var step json.RawMessage
	if checkout != nil {
		fields := map[string]any{}
		if len(inputs) > 0 {
			fields["inputs"] = "{{input}}" // replaced once: what it holds is no template
		}
		var err error
		if step, err = withAgentCheckout(fields, checkout); err != nil {
			return AgentTrigger{}, err
		}
	}
	return AgentTrigger{Kind: AgentTriggerSchedule,
		Workflow: agentTriggerWorkflow(agent, AgentTriggerSchedule, n, trigger, step)}, ValidateWorkflowTrigger(trigger)
}

// withAgentCheckout is a step input with a fixed checkout. A valid checkout
// holds no braces, so nothing in it is read as a template.
func withAgentCheckout(input map[string]any, checkout *AgentCheckout) (json.RawMessage, error) {
	if checkout != nil {
		if err := (&WorkflowAgentRunInput{Checkout: checkout}).Validate(); err != nil {
			return nil, err
		}
		fixed := map[string]any{"repository": checkout.Repository}
		if checkout.Branch != "" {
			fixed["branch"] = checkout.Branch
		}
		if checkout.Commit != "" {
			fixed["commit"] = checkout.Commit
		}
		input["checkout"] = fixed
	}
	return json.Marshal(input)
}

// AgentPullRequestFilter narrows a github trigger. Every list that is set
// must have one value that matches.
type AgentPullRequestFilter struct {
	// Forks lets pull requests from forks start the agent.
	Forks bool
	// Branches are the pull request's base: names, or a prefix as "release/*".
	Branches []string
	Labels   []string
	// Authors are GitHub logins as GitHub spells them, such as
	// "dependabot[bot]".
	Authors []string
	// SkipDrafts leaves draft pull requests out.
	SkipDrafts bool
}

// pullRequest is the filter on the event's pull request.
func (f AgentPullRequestFilter) pullRequest() (map[string]any, error) {
	pr := map[string]any{}
	if !f.Forks {
		pr["fork"] = false
	}
	if f.SkipDrafts {
		pr["draft"] = false
	}
	branches, err := agentFilterValues("branches", f.Branches, branchFilterValue)
	if err != nil {
		return nil, err
	}
	if branches != nil {
		pr["base"] = map[string]any{"ref": branches}
	}
	labels, err := agentFilterValues("labels", f.Labels, exactFilterValue(GitHubEventLabelMaxBytes))
	if err != nil {
		return nil, err
	}
	if labels != nil {
		pr["labels"] = map[string]any{"$has": labels}
	}
	authors, err := agentFilterValues("authors", f.Authors, exactFilterValue(gitHubEventNameMaxBytes))
	if err != nil {
		return nil, err
	}
	if authors != nil {
		pr["author"] = authors
	}
	return pr, nil
}

// branchFilterValue matches a branch, or a prefix written as "release/*".
func branchFilterValue(branch string) (any, bool) {
	prefix, wild := strings.CutSuffix(branch, "*")
	if wild {
		return map[string]any{"$prefix": prefix}, prefix != "" && ValidAgentCheckoutBranch(prefix+"x")
	}
	return branch, ValidAgentCheckoutBranch(branch)
}

// exactFilterValue matches text of at most limit bytes.
func exactFilterValue(limit int) func(string) (any, bool) {
	return func(s string) (any, bool) { return s, strings.TrimSpace(s) != "" && gitHubEventText(s, limit) }
}

// agentFilterValues matches any of the listed values; nil for no list.
func agentFilterValues(field string, values []string, one func(string) (any, bool)) (map[string]any, error) {
	if values == nil {
		return nil, nil
	}
	if len(values) == 0 || len(values) > AgentTriggerFilterValuesMax {
		return nil, fmt.Errorf("%s must list 1 to %d values, or be omitted", field, AgentTriggerFilterValuesMax)
	}
	alternatives := make([]any, 0, len(values))
	for _, value := range values {
		match, ok := one(value)
		if !ok {
			return nil, fmt.Errorf("%s: %q cannot match", field, value)
		}
		alternatives = append(alternatives, match)
	}
	return map[string]any{"$or": alternatives}, nil
}

// agentPullRequestData is what an event about a pull request must match.
func agentPullRequestData(repository string, f AgentPullRequestFilter) (map[string]any, error) {
	data := map[string]any{"repository": map[string]any{"full_name": repository}}
	pr, err := f.pullRequest()
	if err != nil {
		return nil, err
	}
	if len(pr) > 0 {
		data["pull_request"] = pr
	}
	return data, nil
}

// agentGitHubTriggerInput fills the checkout, the comment target and the
// inputs from the event. Every value it reads is always in the event.
const agentGitHubTriggerInput = `{"input_untrusted":true,` +
	`"inputs":{"action":"{{input.data.action}}","repository":"{{input.data.repository.full_name}}",` +
	`"number":"{{input.data.pull_request.number}}","title":"{{input.data.pull_request.title}}","draft":"{{input.data.pull_request.draft}}",` +
	`"head_ref":"{{input.data.pull_request.head.ref}}","head_sha":"{{input.data.pull_request.head.sha}}",` +
	`"base_ref":"{{input.data.pull_request.base.ref}}","base_sha":"{{input.data.pull_request.base.sha}}"},` +
	`"github":{"repository":"{{input.data.repository.full_name}}","number":"{{input.data.pull_request.number}}"},` +
	`"checkout":{"repository":"{{input.data.repository.full_name}}","commit":"{{input.data.pull_request.head.sha}}"}}`

// NewAgentPullRequestTrigger runs the agent on a repository's pull request
// actions that the filter lets through.
func NewAgentPullRequestTrigger(agent string, n int, repository string, actions []string, only AgentPullRequestFilter) (AgentTrigger, error) {
	if !validAgentRepository(repository) {
		return AgentTrigger{}, fmt.Errorf("repository %q must be owner/name", repository)
	}
	types, err := agentGitHubActions(actions, GitHubPullRequestEventPrefix, GitHubPullRequestEventAction, GitHubPullRequestEventActions())
	if err != nil {
		return AgentTrigger{}, err
	}
	data, err := agentPullRequestData(repository, only)
	if err != nil {
		return AgentTrigger{}, err
	}
	return newAgentGitHubTrigger(agent, n, GitHubPullRequestEventPrefix+"*", types, data, agentGitHubTriggerInput)
}

// agentIssueTriggerInput gives the run the issue, the newest code of the
// default branch, and the issue to answer on.
const agentIssueTriggerInput = `{"input_untrusted":true,` +
	`"inputs":{"action":"{{input.data.action}}","repository":"{{input.data.repository.full_name}}",` +
	`"number":"{{input.data.issue.number}}","title":"{{input.data.issue.title}}","body":"{{input.data.issue.body}}","author":"{{input.data.issue.author}}"},` +
	`"github":{"repository":"{{input.data.repository.full_name}}","number":"{{input.data.issue.number}}"},` +
	`"checkout":{"repository":"{{input.data.repository.full_name}}","branch":"{{input.data.repository.default_branch}}"}}`

// AgentIssueFilter narrows a github issues trigger.
type AgentIssueFilter struct {
	// Outsiders lets issues of people without a role in the repository start
	// the agent.
	Outsiders bool
	// Labels are matched against the label that was added, or for other
	// actions against all of the issue's.
	Labels  []string
	Authors []string
}

// NewAgentIssueTrigger runs the agent on a repository's issues. Anyone can open
// an issue on a public repository, and a run spends the owner's money, so by
// default only people with a role in it start one.
func NewAgentIssueTrigger(agent string, n int, repository string, actions []string, only AgentIssueFilter) (AgentTrigger, error) {
	if !validAgentRepository(repository) {
		return AgentTrigger{}, fmt.Errorf("repository %q must be owner/name", repository)
	}
	types, err := agentGitHubActions(actions, GitHubIssueEventPrefix, GitHubIssueEventAction, GitHubIssueEventActions())
	if err != nil {
		return AgentTrigger{}, err
	}
	if slices.Contains(actions, "opened") && slices.Contains(actions, "labeled") {
		return AgentTrigger{}, errors.New("actions takes opened or labeled, not both: GitHub sends both for an issue opened with a label, so the agent would run twice")
	}
	data := map[string]any{"repository": map[string]any{"full_name": repository}}
	if !only.Outsiders {
		data["by_member"] = true
	}
	labels, err := agentFilterValues("labels", only.Labels, exactFilterValue(GitHubEventLabelMaxBytes))
	if err != nil {
		return AgentTrigger{}, err
	}
	if labels != nil {
		data["new_labels"] = map[string]any{"$has": labels}
	}
	authors, err := agentFilterValues("authors", only.Authors, exactFilterValue(gitHubEventNameMaxBytes))
	if err != nil {
		return AgentTrigger{}, err
	}
	if authors != nil {
		data["issue"] = map[string]any{"author": authors}
	}
	return newAgentGitHubTrigger(agent, n, GitHubIssueEventPrefix+"*", types, data, agentIssueTriggerInput)
}

const agentPushTriggerInput = `{"input_untrusted":true,` +
	`"inputs":{"repository":"{{input.data.repository.full_name}}","branch":"{{input.data.branch}}","head_sha":"{{input.data.head_sha}}"},` +
	`"checkout":{"repository":"{{input.data.repository.full_name}}","commit":"{{input.data.head_sha}}","branch":"{{input.data.branch}}"}}`

// NewAgentPushTrigger runs the agent on pushes to some branches of a
// repository. They must be named: an agent's own pull requests push too.
func NewAgentPushTrigger(agent string, n int, repository string, branches []string) (AgentTrigger, error) {
	if !validAgentRepository(repository) {
		return AgentTrigger{}, fmt.Errorf("repository %q must be owner/name", repository)
	}
	if len(branches) == 0 {
		return AgentTrigger{}, errors.New("branches is required for pushes, such as [main]")
	}
	match, err := agentFilterValues("branches", branches, branchFilterValue)
	if err != nil {
		return AgentTrigger{}, err
	}
	return newAgentGitHubTrigger(agent, n, GitHubPushAutomationEventType, []string{GitHubPushAutomationEventType},
		map[string]any{"repository": map[string]any{"full_name": repository}, "branch": match}, agentPushTriggerInput)
}

// newAgentGitHubTrigger is a trigger on GitHub events whose data matches.
func newAgentGitHubTrigger(agent string, n int, eventType string, types []string, data map[string]any, input string) (AgentTrigger, error) {
	filter, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return AgentTrigger{}, err
	}
	trigger := &WorkflowTriggerSpec{Type: "event", Source: GitHubEventSource, EventType: eventType, Filter: filter}
	return AgentTrigger{Kind: AgentTriggerGitHub, EventTypes: types,
		Workflow: agentTriggerWorkflow(agent, AgentTriggerGitHub, n, trigger, json.RawMessage(input))}, ValidateWorkflowTrigger(trigger)
}

// agentGitHubActions are the event types of a trigger's actions.
func agentGitHubActions(actions []string, prefix string, valid func(string) bool, all []string) ([]string, error) {
	if len(actions) == 0 {
		return nil, fmt.Errorf("actions is required, such as [opened]; one or more of %s", strings.Join(all, ", "))
	}
	types := make([]string, 0, len(actions))
	for _, action := range actions {
		if !valid(action) {
			return nil, fmt.Errorf("actions: %q is not one of %s", action, strings.Join(all, ", "))
		}
		types = append(types, prefix+action)
	}
	slices.Sort(types)
	return slices.Compact(types), nil
}

// agentCommentTriggerInput hands the agent the request as its prompt. The
// author may push to the repository, but the pull request's own text may be
// anyone's, so the run stays untrusted.
const agentCommentTriggerInput = `{"input_untrusted":true,"follow_up":true,` +
	`"prompt":"@{{input.data.comment.author}} asked this in a comment on the pull request:\n\n{{input.data.comment.request}}",` +
	`"inputs":{"action":"commented","repository":"{{input.data.repository.full_name}}",` +
	`"number":"{{input.data.pull_request.number}}","title":"{{input.data.pull_request.title}}","draft":"{{input.data.pull_request.draft}}",` +
	`"head_ref":"{{input.data.pull_request.head.ref}}","head_sha":"{{input.data.pull_request.head.sha}}",` +
	`"base_ref":"{{input.data.pull_request.base.ref}}","base_sha":"{{input.data.pull_request.base.sha}}",` +
	`"comment":{"id":"{{input.data.comment.id}}","author":"{{input.data.comment.author}}","request":"{{input.data.comment.request}}"}},` +
	`"github":{"repository":"{{input.data.repository.full_name}}","number":"{{input.data.pull_request.number}}"},` +
	`"checkout":{"repository":"{{input.data.repository.full_name}}","commit":"{{input.data.pull_request.head.sha}}"}}`

// NewAgentCommentTrigger runs the agent when a person who may push to the
// repository writes "@gregale <agent> <request>" on one of its open pull
// requests (ADR-20261225190000).
func NewAgentCommentTrigger(agent string, n int, repository string, only AgentPullRequestFilter) (AgentTrigger, error) {
	if !validAgentRepository(repository) {
		return AgentTrigger{}, fmt.Errorf("repository %q must be owner/name", repository)
	}
	if agent == GitHubCommentRepairCommand {
		return AgentTrigger{}, fmt.Errorf("an agent named %q cannot take comments: %q asks Gregale for a repair", agent, GitHubCommentMention+" "+agent)
	}
	data, err := agentPullRequestData(repository, only)
	if err != nil {
		return AgentTrigger{}, err
	}
	data["comment"] = map[string]any{"agent": agent}
	return newAgentGitHubTrigger(agent, n, GitHubPullRequestCommentEventType, []string{GitHubPullRequestCommentEventType}, data, agentCommentTriggerInput)
}

// agentWebhookTriggerInput is kept as it was stored first, so that an agent
// that did not change keeps its version.
const agentWebhookTriggerInput = `{"input_untrusted":true,` +
	`"inputs":{"event_id":"{{input.id}}","event_type":"{{input.type}}","data":"{{input.data}}"}}`

// agentEventInput hands the agent an event. Its data may be anyone's text.
func agentEventInput(source bool, checkout *AgentCheckout) (json.RawMessage, error) {
	if !source && checkout == nil {
		return json.RawMessage(agentWebhookTriggerInput), nil
	}
	inputs := map[string]any{"event_id": "{{input.id}}", "event_type": "{{input.type}}", "data": "{{input.data}}"}
	if source {
		inputs["event_source"] = "{{input.source}}"
	}
	return withAgentCheckout(map[string]any{"input_untrusted": true, "inputs": inputs}, checkout)
}

// AgentWebhookSourcePending is the event source of a webhook trigger until
// the deploy has looked up its endpoint. No event has this source.
const AgentWebhookSourcePending = "gregale.inbound.unresolved"

// NewAgentWebhookTrigger runs the agent on the verified events of an inbound
// endpoint, named here and looked up by the deploy. Without events, every
// event starts it.
func NewAgentWebhookTrigger(agent string, n int, endpoint string, events []string, checkout *AgentCheckout) (AgentTrigger, error) {
	types, err := agentEventTypes(events, ValidInboundWebhookEventType)
	if err != nil {
		return AgentTrigger{}, err
	}
	input, err := agentEventInput(false, checkout)
	if err != nil {
		return AgentTrigger{}, err
	}
	trigger := &WorkflowTriggerSpec{Type: "event", Source: AgentWebhookSourcePending, EventType: "*"}
	return AgentTrigger{Kind: AgentTriggerWebhook, Endpoint: endpoint, EventTypes: types,
		Workflow: agentTriggerWorkflow(agent, AgentTriggerWebhook, n, trigger, input)}, nil
}

// validBusEventType is the event bus's own rule for the type of an event.
func validBusEventType(typ string) bool {
	return typ != "" && len(typ) <= WorkflowWebhookEventMaxBytes && utf8.ValidString(typ) && !strings.ContainsFunc(typ, unicode.IsControl)
}

// agentEventTypes checks the event types that start a trigger; none is all.
// Without its wildcards, each must be valid: an inbound endpoint has stricter
// types than the event bus.
func agentEventTypes(events []string, valid func(string) bool) ([]string, error) {
	if len(events) == 0 {
		return []string{"*"}, nil
	}
	types := slices.Clone(events)
	slices.Sort(types)
	types = slices.Compact(types)
	for _, event := range types {
		if err := eventfilter.ValidatePattern(event); err != nil {
			return nil, fmt.Errorf("events: %w", err)
		}
		if event != "*" && !valid(strings.Trim(event, "*")) {
			return nil, fmt.Errorf("events: %q is not an event type or a pattern of one", event)
		}
	}
	return types, nil
}

// NewAgentEventTrigger runs the agent on events of one source of the
// account's event bus: a gregale.* source, or one the customer's own code
// publishes to. The filter narrows them by their contents.
func NewAgentEventTrigger(agent string, n int, source string, events []string, filter json.RawMessage, checkout *AgentCheckout) (AgentTrigger, error) {
	if err := validAgentEventSource(source); err != nil {
		return AgentTrigger{}, err
	}
	types, err := agentEventTypes(events, validBusEventType)
	if err != nil {
		return AgentTrigger{}, err
	}
	if err := eventfilter.ValidateBoundedFilter(filter, EventSubscriptionFilterMaxBytes, EventSubscriptionFilterMaxDepth); err != nil {
		return AgentTrigger{}, fmt.Errorf("filter: %w", err)
	}
	input, err := agentEventInput(true, checkout)
	if err != nil {
		return AgentTrigger{}, err
	}
	trigger := &WorkflowTriggerSpec{Type: "event", Source: source, EventType: "*", Filter: filter}
	return AgentTrigger{Kind: AgentTriggerEvent, EventTypes: types,
		Workflow: agentTriggerWorkflow(agent, AgentTriggerEvent, n, trigger, input)}, ValidateWorkflowTrigger(trigger)
}

// validAgentEventSource refuses sources with a trigger of their own, and
// patterns: one that covers more than was meant starts paid runs.
func validAgentEventSource(source string) error {
	switch {
	case source == GitHubEventSource:
		return errors.New("event: use a github trigger for " + GitHubEventSource)
	case strings.HasPrefix(source, "gregale.inbound."):
		return errors.New("event: use a webhook trigger for an inbound endpoint")
	case strings.Contains(source, "*"):
		return fmt.Errorf("event %q must name one source, without *", source)
	case strings.HasPrefix(source, "gregale.") && !PlatformEventDropsUnreceived(source):
		return fmt.Errorf("event %q is not a source Gregale publishes to", source)
	}
	return nil
}

// What a trigger of a team does while an earlier mission is still open.
const (
	// AgentTeamOverlapSkip starts nothing.
	AgentTeamOverlapSkip = "skip"
	// AgentTeamOverlapReplace cancels the mission of the same pull request.
	AgentTeamOverlapReplace = "replace"
	// AgentTeamOverlapAllow starts another.
	AgentTeamOverlapAllow = "allow"
)

// WorkflowTeamStep starts an agent team and ends. Only the generated
// workflows of a team's triggers have it.
type WorkflowTeamStep struct {
	Name    string `json:"name"`
	Overlap string `json:"overlap"`
}

// NewAgentTeamTrigger makes a team's trigger from one generated for an agent
// of the same name: the same event or schedule starts the team instead.
func NewAgentTeamTrigger(team string, n int, trigger AgentTrigger, overlap string) (AgentTrigger, error) {
	switch {
	case overlap == "" && trigger.Kind == AgentTriggerSchedule:
		overlap = AgentTeamOverlapSkip
	case overlap == "" && trigger.Kind == AgentTriggerGitHub:
		overlap = AgentTeamOverlapReplace
	case overlap == "":
		overlap = AgentTeamOverlapAllow
	case overlap == AgentTeamOverlapReplace && trigger.Kind != AgentTriggerGitHub:
		return trigger, errors.New("overlap: only a github trigger can replace, by pull request; use skip or allow")
	case overlap != AgentTeamOverlapSkip && overlap != AgentTeamOverlapReplace && overlap != AgentTeamOverlapAllow:
		return trigger, fmt.Errorf("overlap %q must be skip, replace or allow", overlap)
	}
	name := AgentTeamTriggerWorkflowPrefix + team + "." + trigger.Kind
	if n > 1 {
		name = fmt.Sprintf("%s-%d", name, n)
	}
	trigger.Workflow.Name = name
	trigger.Workflow.Steps = []WorkflowStepSpec{{Name: "team", Team: &WorkflowTeamStep{Name: team, Overlap: overlap}, Input: trigger.Workflow.Steps[0].Input}}
	return trigger, nil
}

// AgentTeamTriggerKind is the kind of trigger a team's generated workflow
// stands for; empty for any other workflow.
func AgentTeamTriggerKind(workflow string) string {
	rest, ok := strings.CutPrefix(workflow, AgentTeamTriggerWorkflowPrefix)
	if !ok {
		return ""
	}
	_, kind, _ := strings.Cut(rest, ".")
	kind, _, _ = strings.Cut(kind, "-")
	return kind
}
