package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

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
// inputs, a JSON object or nothing. A run still going skips the next one
// unless overlap is allow.
func NewAgentScheduleTrigger(agent string, n int, schedule, timezone, overlap string, inputs json.RawMessage) (AgentTrigger, error) {
	if overlap == "" {
		overlap = "skip"
	}
	// The run's input becomes the agent's inputs as they are: with a step
	// input, text in them that looks like a template would be replaced.
	trigger := &WorkflowTriggerSpec{Type: "schedule", Schedule: schedule, Timezone: timezone, Overlap: overlap, Input: inputs}
	if err := (&WorkflowAgentRunInput{Inputs: inputs}).Validate(); err != nil {
		return AgentTrigger{}, err
	}
	return AgentTrigger{Kind: AgentTriggerSchedule,
		Workflow: agentTriggerWorkflow(agent, AgentTriggerSchedule, n, trigger, nil)}, ValidateWorkflowTrigger(trigger)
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
// actions. Pull requests from forks start nothing unless forks is set.
func NewAgentPullRequestTrigger(agent string, n int, repository string, actions []string, forks bool) (AgentTrigger, error) {
	if !validAgentRepository(repository) {
		return AgentTrigger{}, fmt.Errorf("repository %q must be owner/name", repository)
	}
	if len(actions) == 0 {
		return AgentTrigger{}, errors.New("actions is required, such as [opened, synchronize]")
	}
	types := make([]string, 0, len(actions))
	for _, action := range actions {
		if !GitHubPullRequestEventAction(action) {
			return AgentTrigger{}, fmt.Errorf("actions: %q is not one of %s", action, strings.Join(GitHubPullRequestEventActions(), ", "))
		}
		if event := GitHubPullRequestEventPrefix + action; !slices.Contains(types, event) {
			types = append(types, event)
		}
	}
	slices.Sort(types)
	data := map[string]any{"repository": map[string]any{"full_name": repository}}
	if !forks {
		data["pull_request"] = map[string]any{"fork": false}
	}
	filter, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return AgentTrigger{}, err
	}
	trigger := &WorkflowTriggerSpec{Type: "event", Source: GitHubEventSource, EventType: GitHubPullRequestEventPrefix + "*", Filter: filter}
	return AgentTrigger{Kind: AgentTriggerGitHub, EventTypes: types,
		Workflow: agentTriggerWorkflow(agent, AgentTriggerGitHub, n, trigger, json.RawMessage(agentGitHubTriggerInput))}, ValidateWorkflowTrigger(trigger)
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
func NewAgentCommentTrigger(agent string, n int, repository string, forks bool) (AgentTrigger, error) {
	if !validAgentRepository(repository) {
		return AgentTrigger{}, fmt.Errorf("repository %q must be owner/name", repository)
	}
	if agent == GitHubCommentRepairCommand {
		return AgentTrigger{}, fmt.Errorf("an agent named %q cannot take comments: %q asks Gregale for a repair", agent, GitHubCommentMention+" "+agent)
	}
	data := map[string]any{"repository": map[string]any{"full_name": repository}, "comment": map[string]any{"agent": agent}}
	if !forks {
		data["pull_request"] = map[string]any{"fork": false}
	}
	filter, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return AgentTrigger{}, err
	}
	trigger := &WorkflowTriggerSpec{Type: "event", Source: GitHubEventSource, EventType: GitHubPullRequestCommentEventType, Filter: filter}
	return AgentTrigger{Kind: AgentTriggerGitHub, EventTypes: []string{GitHubPullRequestCommentEventType},
		Workflow: agentTriggerWorkflow(agent, AgentTriggerGitHub, n, trigger, json.RawMessage(agentCommentTriggerInput))}, ValidateWorkflowTrigger(trigger)
}

const agentWebhookTriggerInput = `{"input_untrusted":true,` +
	`"inputs":{"event_id":"{{input.id}}","event_type":"{{input.type}}","data":"{{input.data}}"}}`

// AgentWebhookSourcePending is the event source of a webhook trigger until
// the deploy has looked up its endpoint. No event has this source.
const AgentWebhookSourcePending = "gregale.inbound.unresolved"

// NewAgentWebhookTrigger runs the agent on the verified events of an inbound
// endpoint, named here and looked up by the deploy. Without events, every
// event starts it.
func NewAgentWebhookTrigger(agent string, n int, endpoint string, events []string) (AgentTrigger, error) {
	if len(events) == 0 {
		events = []string{"*"}
	}
	types := slices.Clone(events)
	slices.Sort(types)
	types = slices.Compact(types)
	for _, event := range types {
		if err := eventfilter.ValidatePattern(event); err != nil {
			return AgentTrigger{}, fmt.Errorf("events: %w", err)
		}
		if event != "*" && !ValidInboundWebhookEventType(strings.Trim(event, "*")) {
			return AgentTrigger{}, fmt.Errorf("events: %q is not an event type or a pattern of one", event)
		}
	}
	trigger := &WorkflowTriggerSpec{Type: "event", Source: AgentWebhookSourcePending, EventType: "*"}
	return AgentTrigger{Kind: AgentTriggerWebhook, Endpoint: endpoint, EventTypes: types,
		Workflow: agentTriggerWorkflow(agent, AgentTriggerWebhook, n, trigger, json.RawMessage(agentWebhookTriggerInput))}, nil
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
