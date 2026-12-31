package actionsimport

import (
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

type event struct {
	Branches       stringList `yaml:"branches"`
	BranchesIgnore stringList `yaml:"branches-ignore"`
	Tags           stringList `yaml:"tags"`
	Paths          stringList `yaml:"paths"`
	PathsIgnore    stringList `yaml:"paths-ignore"`
	Types          stringList `yaml:"types"`
}

// convertTrigger maps the workflow's events. It leaves the trigger nil when
// none of them can start a saved job.
func (c *converter) convertTrigger(on *yaml.Node, matrix api.SandboxJobMatrix) {
	trigger := api.SandboxJobTrigger{Matrix: matrix, SkipPullRequests: true, AllowSecrets: len(c.Spec.Secrets) > 0}
	var filters []*api.SandboxChanges
	for _, e := range eventsOf(on) {
		var spec event
		if e.name != "schedule" && !e.node.IsZero() && e.node.Decode(&spec) != nil {
			c.note("The event %s could not be read, so it is left out", e.name)
			continue
		}
		switch e.name {
		case "pull_request":
			if trigger.AllowSecrets {
				c.note("Pull requests do not start this job, because they never get secrets. To test them, import the job a second time under another name and without --secrets. The steps that need a secret are then left out")
				continue
			}
			trigger.SkipPullRequests = false
			// GitHub runs a pull request's workflow on its merge result.
			trigger.MergeResult = true
			trigger.BaseBranches = c.branches("pull_request", spec)
			if len(spec.Types) > 0 {
				c.note("pull_request types are not converted. The job runs when a pull request opens, reopens, is ready for review or gets commits")
			}
			filters = append(filters, c.changes(spec))
		case "push":
			trigger.PushBranches = c.branches("push", spec)
			if len(spec.Tags) > 0 {
				c.note("Pushes of tags do not start a saved job")
			}
			if len(trigger.PushBranches) > 0 {
				filters = append(filters, c.changes(spec))
			} else if len(spec.Tags) == 0 {
				c.note("Pushes are left out, because a trigger needs exact branch names. Add them with --push")
			}
		case "schedule":
			trigger.Schedule = c.schedule(e.node)
		case "workflow_dispatch":
			// "definition run" does this for every saved job.
		default:
			c.note("The event %s does not start a saved job", e.name)
		}
	}
	if len(filters) > 0 {
		trigger.Changes = filters[0]
		for _, other := range filters[1:] {
			if !sameChanges(filters[0], other) {
				c.note("Pull requests and pushes have different path filters, and a trigger has one. The job runs for every change")
				trigger.Changes = nil
				break
			}
		}
	}
	if trigger.SkipPullRequests && len(trigger.PushBranches) == 0 && trigger.Schedule == nil {
		if len(matrix) > 0 {
			c.note("Only a trigger sets the matrix values, and this job has none. Add them to \"trigger set\": %s", matrixFlags(matrix))
		}
		if trigger.AllowSecrets {
			c.note("A trigger for this job needs its branches, and also --no-pull-requests and --allow-secrets")
		}
		return
	}
	c.Trigger = &trigger
}

func matrixFlags(matrix api.SandboxJobMatrix) string {
	var flags []string
	for _, name := range slices.Sorted(maps.Keys(matrix)) {
		flags = append(flags, "--matrix "+name+"="+strings.Join(matrix[name], ","))
	}
	return strings.Join(flags, " ")
}

type namedEvent struct {
	name string
	node *yaml.Node
}

func eventsOf(on *yaml.Node) []namedEvent {
	var out []namedEvent
	switch on.Kind {
	case yaml.ScalarNode:
		out = append(out, namedEvent{on.Value, &yaml.Node{}})
	case yaml.SequenceNode:
		for _, n := range on.Content {
			out = append(out, namedEvent{n.Value, &yaml.Node{}})
		}
	case yaml.MappingNode:
		for i := 0; i < len(on.Content); i += 2 {
			out = append(out, namedEvent{on.Content[i].Value, on.Content[i+1]})
		}
	}
	return out
}

func (c *converter) branches(name string, e event) []string {
	if len(e.BranchesIgnore) > 0 {
		c.note("%s: branches-ignore is not converted. A trigger names the branches that count", name)
	}
	var out []string
	for _, branch := range e.Branches {
		probe := api.SandboxJobTrigger{Repository: "owner/name", PushBranches: []string{branch}}
		if strings.ContainsAny(branch, "!+") || probe.Validate() != nil || slices.Contains(out, branch) {
			c.note("%s: the branch pattern %q is not converted. A trigger takes exact names", name, branch)
			continue
		}
		out = append(out, branch)
	}
	if name == "pull_request" && len(e.Branches) > 0 && len(out) == 0 {
		c.note("pull_request: no exact branch is left, so the job runs on pull requests into every branch")
	}
	return out
}

func (c *converter) changes(e event) *api.SandboxChanges {
	if len(e.Paths)+len(e.PathsIgnore) == 0 {
		return nil
	}
	out := api.SandboxChanges{Exclude: slices.Clone(e.PathsIgnore)}
	reordered := false
	for _, pattern := range e.Paths {
		if excluded, ok := strings.CutPrefix(pattern, "!"); ok {
			out.Exclude = append(out.Exclude, excluded)
			continue
		}
		// GitHub lets a later pattern take a file back in.
		reordered = reordered || len(out.Exclude) > 0
		out.Include = append(out.Include, pattern)
	}
	probe := api.SandboxJobTrigger{Repository: "owner/name", Changes: &out}
	if prob := probe.Validate(); prob != nil || reordered {
		c.note("The path filter is not converted, so the job runs for every change")
		return nil
	}
	return &out
}

func sameChanges(a, b *api.SandboxChanges) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.Equal(a.Include, b.Include) && slices.Equal(a.Exclude, b.Exclude)
}

func (c *converter) schedule(node *yaml.Node) *api.SandboxJobSchedule {
	var entries []struct {
		Cron     string `yaml:"cron"`
		Timezone string `yaml:"timezone"`
	}
	if node.Decode(&entries) != nil || len(entries) == 0 {
		c.note("The schedule could not be read, so it is left out")
		return nil
	}
	schedule := api.SandboxJobSchedule{Cron: entries[0].Cron, Timezone: entries[0].Timezone, Branch: scheduleBranch}
	if prob := schedule.Validate(); prob != nil {
		c.note("The schedule %q is left out: %s", entries[0].Cron, prob.Detail)
		return nil
	}
	for _, extra := range entries[1:] {
		c.note("The schedule %q is left out: a trigger has one. Save the job under a second name for it", extra.Cron)
	}
	c.note("The schedule tests the branch %s. If your default branch has another name, change --schedule-branch", scheduleBranch)
	return &schedule
}
