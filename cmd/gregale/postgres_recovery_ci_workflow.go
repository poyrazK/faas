package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"gopkg.in/yaml.v3"
)

const postgresRecoveryCIActionPath = "/.github/actions/postgres-recovery-check"

type postgresRecoveryCIActionStep struct {
	job      string
	index    int
	uses     string
	jobYAML  map[string]any
	stepYAML map[string]any
}

func decodeRecoveryCIWorkflow(raw []byte) (map[string]any, bool) {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var workflow map[string]any
	if decoder.Decode(&workflow) != nil || len(workflow) == 0 || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, false
	}
	return workflow, true
}

func (r *postgresRecoveryCIPreflight) checkWorkflow(raw []byte, defaultBranch, job, mcpURL string, binding mcpmanagement.PostgresRecoveryCIBindingStatus, record postgresRecoveryReleaseRecord) {
	workflow, read := decodeRecoveryCIWorkflow(raw)
	if !read {
		r.check(recoveryCIBlock, "recovery_ci_workflow_invalid", "The reviewed file is not a single GitHub Actions workflow YAML object.", "Check the workflow file at the reviewed commit.")
		return
	}
	r.checkTrigger(workflow["on"], binding.GitHub, defaultBranch)

	jobs, _ := workflow["jobs"].(map[string]any)
	target, ok := r.selectActionStep(jobs, job, binding.BindingID)
	if !ok {
		return
	}
	r.Job, r.Step = target.job, target.index
	r.checkActionSource(target.uses)
	r.checkPermission(workflow, target.jobYAML)
	r.checkEnvironment(target.jobYAML["environment"], binding.GitHub.Environment)
	r.checkCondition(target.jobYAML["if"], "job")
	r.checkCondition(target.stepYAML["if"], "step")
	inputs, _ := target.stepYAML["with"].(map[string]any)
	if r.DispatchPlan != nil {
		inputs = r.resolveDispatchInputs(workflow, inputs, mcpURL, binding, record)
	}
	r.checkInput(inputs, "oidc-binding-id", func(value string) bool { return value == binding.BindingID }, "Set oidc-binding-id to this binding UUID.")
	r.checkInput(inputs, "project-id", func(value string) bool { return value == record.ProjectID }, "Use the project UUID in the saved release record.")
	r.checkInput(inputs, "project", func(value string) bool {
		return api.ValidProjectSlug(value) && (binding.Project == "" || value == binding.Project)
	}, "Use the project slug from the original promotion plan.")
	r.checkInput(inputs, "mcp-url", func(value string) bool { return value == mcpURL }, "Use the same management MCP endpoint that issued the binding.")
	r.checkInput(inputs, "release-record", func(value string) bool {
		var supplied postgresRecoveryReleaseRecord
		return json.Unmarshal([]byte(value), &supplied) == nil && supplied == record
	}, "Pass the version 1 release record used to register the binding.")
	if value := inputs["mcp-access-token"]; value != nil {
		r.checkInput(inputs, "mcp-access-token", func(value string) bool { return value == "" }, "Omit mcp-access-token when using oidc-binding-id.")
	}
	if value, exists := inputs["wait-seconds"]; exists {
		if seconds, ok := value.(int); ok {
			inputs["wait-seconds"] = strconv.Itoa(seconds)
		}
		r.checkInput(inputs, "wait-seconds", validRecoveryCIWaitSeconds, "Set wait-seconds to an integer between 0 and 180.")
	}
}

func validRecoveryCIWaitSeconds(value string) bool {
	seconds, err := strconv.Atoi(value)
	return err == nil && seconds >= 0 && seconds <= 180 && strings.Trim(value, "0123456789") == ""
}

func (r *postgresRecoveryCIPreflight) selectActionStep(jobs map[string]any, job, bindingID string) (postgresRecoveryCIActionStep, bool) {
	var empty postgresRecoveryCIActionStep
	if job != "" && jobs[job] == nil {
		r.check(recoveryCIBlock, "recovery_ci_job_not_found", "The requested job is missing from the reviewed workflow.", "Use the job ID under jobs in that workflow.")
		return empty, false
	}
	var candidates, exact []postgresRecoveryCIActionStep
	var reusable bool
	for _, name := range slices.Sorted(maps.Keys(jobs)) {
		if job != "" && job != name {
			continue
		}
		jobYAML, _ := jobs[name].(map[string]any)
		reusable = reusable || jobYAML["uses"] != nil
		steps, _ := jobYAML["steps"].([]any)
		for i, value := range steps {
			step, _ := value.(map[string]any)
			uses, _ := step["uses"].(string)
			source, _, _ := strings.Cut(uses, "@")
			if !strings.HasSuffix(source, postgresRecoveryCIActionPath) {
				continue
			}
			candidate := postgresRecoveryCIActionStep{job: name, index: i + 1, jobYAML: jobYAML, stepYAML: step, uses: uses}
			candidates = append(candidates, candidate)
			inputs, _ := step["with"].(map[string]any)
			if inputs["oidc-binding-id"] == bindingID {
				exact = append(exact, candidate)
			}
		}
	}
	switch {
	case len(exact) == 1:
		return exact[0], true
	case len(candidates) == 1:
		return candidates[0], true
	case len(candidates) > 1:
		r.check(recoveryCIRuntime, "recovery_ci_action_step_ambiguous", "Several recovery Action steps could use this binding.", "Select the recovery job with --job or check which step receives this binding ID on the runner.")
	case reusable:
		r.check(recoveryCIRuntime, "recovery_ci_reusable_workflow", "A reusable workflow may contain the recovery Action.", "Check the called job and its effective permissions on the runner.")
	default:
		r.check(recoveryCIBlock, "recovery_ci_action_missing", "No recovery Action step was found in the selected jobs.", "Add the Gregale postgres-recovery-check Action to the approved workflow.")
	}
	return empty, false
}

func (r *postgresRecoveryCIPreflight) checkActionSource(uses string) {
	source, ref, _ := strings.Cut(uses, "@")
	if !strings.EqualFold(strings.TrimSuffix(source, postgresRecoveryCIActionPath), "poyrazK/faas") {
		r.check(recoveryCIRuntime, "recovery_ci_action_source_runtime", "The recovery Action comes from a local checkout or a different repository.", "Verify that the runner uses the Gregale recovery Action and its bundled CLI.")
		return
	}
	if !validGitOpsPlanCommit(ref) {
		r.check(recoveryCIBlock, "recovery_ci_action_pin_invalid", "The recovery Action is missing a full commit pin.", "Pin the Action to a Gregale release bundle commit SHA.")
		return
	}
	r.check(recoveryCIPass, "recovery_ci_action_pinned", "The Gregale recovery Action is pinned to a full commit SHA.", "")
}

func (r *postgresRecoveryCIPreflight) checkTrigger(on any, github api.HostingOIDCTrustRules, defaultBranch string) {
	config, found := recoveryCIEventConfig(on, github.EventName)
	if !found {
		r.check(recoveryCIBlock, "recovery_ci_event_mismatch", "The workflow does not define the event approved by the binding.", "Use a workflow trigger that matches the binding's event.")
		return
	}
	branch := strings.TrimPrefix(github.Ref, "refs/heads/")
	if github.EventName == "schedule" && defaultBranch == "" {
		r.check(recoveryCIRuntime, "recovery_ci_default_branch_unverified", "The repository metadata omitted its default branch.", "Confirm that the scheduled workflow uses the bound branch.")
		return
	}
	if github.EventName == "schedule" && branch != defaultBranch {
		r.check(recoveryCIBlock, "recovery_ci_branch_mismatch", "Scheduled workflows run from the repository default branch.", "Register the schedule binding for the current default branch.")
		return
	}
	if github.EventName == "push" {
		matches, known := recoveryCIPushBranch(config, branch)
		if known && !matches {
			r.check(recoveryCIBlock, "recovery_ci_branch_mismatch", "The push trigger excludes the bound branch.", "Review the workflow push branch filters against the bound ref.")
			return
		}
		if !known || config["paths"] != nil || config["paths-ignore"] != nil {
			r.check(recoveryCIRuntime, "recovery_ci_push_filter_runtime", "GitHub must evaluate the push filters for the bound branch and changes.", "Confirm that the push event satisfies the workflow branch and path filters.")
			return
		}
	}
	r.check(recoveryCIPass, "recovery_ci_trigger_matches", "The reviewed workflow declares the approved trigger.", "")
}

func recoveryCIEventConfig(on any, event string) (map[string]any, bool) {
	switch trigger := on.(type) {
	case string:
		return nil, event != "schedule" && trigger == event
	case []any:
		return nil, event != "schedule" && slices.ContainsFunc(trigger, func(value any) bool { return value == event })
	case map[string]any:
		value, declared := trigger[event]
		if event == "schedule" {
			entries, ok := value.([]any)
			return nil, ok && len(entries) > 0 && !slices.ContainsFunc(entries, func(entry any) bool {
				settings, _ := entry.(map[string]any)
				cron, _ := settings["cron"].(string)
				return strings.TrimSpace(cron) == ""
			})
		}
		config, mapping := value.(map[string]any)
		return config, declared && (value == nil || mapping)
	default:
		return nil, false
	}
}

func recoveryCIPushBranch(config map[string]any, branch string) (matches, known bool) {
	name, value := "branches", config["branches"]
	if value != nil && config["branches-ignore"] != nil {
		return false, false
	}
	if value == nil {
		name, value = "branches-ignore", config["branches-ignore"]
	}
	if value == nil {
		// A push trigger with only tag filters excludes branch pushes.
		return config["tags"] == nil && config["tags-ignore"] == nil, true
	}
	patterns, ok := value.([]any)
	if !ok {
		return false, false
	}
	match := false
	for _, value := range patterns {
		pattern, ok := value.(string)
		if !ok || strings.ContainsAny(pattern, "*?+[]!\\") || recoveryCIExpression(pattern) {
			return false, false
		}
		match = match || pattern == branch
	}
	return match == (name == "branches"), true
}

func (r *postgresRecoveryCIPreflight) checkPermission(workflow, job map[string]any) {
	permissions, ok := job["permissions"]
	if !ok {
		permissions, ok = workflow["permissions"]
	}
	if !ok {
		r.check(recoveryCIRuntime, "recovery_ci_permission_unverified", "The workflow and job do not declare OIDC permissions.", "Set id-token: write on the recovery job.")
		return
	}
	tokenPermission, _ := permissions.(map[string]any)
	if permissions == "write-all" || tokenPermission["id-token"] == "write" {
		r.check(recoveryCIPass, "recovery_ci_oidc_permission_present", "The workflow grants id-token: write to the recovery job.", "")
		return
	}
	r.check(recoveryCIBlock, "recovery_ci_oidc_permission_missing", "The effective YAML permission does not grant id-token: write.", "Grant id-token: write on the recovery job. A job permission map overrides the workflow map.")
}

func (r *postgresRecoveryCIPreflight) checkEnvironment(value any, expected string) {
	if expected == "" {
		return
	}
	if environment, ok := value.(map[string]any); ok {
		value = environment["name"]
	}
	name, _ := value.(string)
	switch {
	case recoveryCIExpression(name):
		r.check(recoveryCIRuntime, "recovery_ci_environment_runtime", "The job environment is selected by a GitHub expression.", "Confirm that the job resolves to the bound GitHub environment.")
	case name != expected:
		r.check(recoveryCIBlock, "recovery_ci_environment_mismatch", "The job environment differs from the approved GitHub environment.", "Set job.environment to the GitHub environment in the binding.")
	default:
		r.check(recoveryCIPass, "recovery_ci_environment_matches", "The job declares the approved GitHub environment.", "")
	}
}

func (r *postgresRecoveryCIPreflight) checkCondition(value any, where string) {
	if value == nil || value == true || value == "true" {
		return
	}
	if value == false || value == "false" || value == "${{ false }}" {
		r.check(recoveryCIBlock, "recovery_ci_"+where+"_disabled", "The "+where+" is disabled by its condition.", "Review the if condition for the recovery "+where+".")
		return
	}
	r.check(recoveryCIRuntime, "recovery_ci_"+where+"_conditional", "The "+where+" has a condition that GitHub evaluates at runtime.", "Confirm that the recovery "+where+" runs for the approved event.")
}

func (r *postgresRecoveryCIPreflight) checkInput(inputs map[string]any, name string, matches func(string) bool, next string) {
	value, ok := inputs[name].(string)
	check := postgresRecoveryCIPreflightCheck{Input: name, NextStep: next}
	switch {
	case ok && recoveryCIExpression(value):
		check.Status, check.Code = recoveryCIRuntime, "recovery_ci_input_runtime"
		check.Detail = "The " + name + " input is supplied by a GitHub expression."
	case !ok || !matches(value):
		check.Status, check.Code = recoveryCIBlock, "recovery_ci_input_mismatch"
		check.Detail = "The " + name + " input is missing or invalid for this binding."
	default:
		check.Status, check.Code = recoveryCIPass, "recovery_ci_input_valid"
		check.Detail, check.NextStep = "The "+name+" input matches the preflight check.", ""
	}
	r.addCheck(check)
}

func recoveryCIExpression(value string) bool {
	return strings.Contains(value, "${{")
}
