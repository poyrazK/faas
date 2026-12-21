package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

var recoveryCIDispatchInputRef = regexp.MustCompile(`^\s*\$\{\{\s*(?:github\.event\.)?inputs\.([A-Za-z_][A-Za-z0-9_-]*)\s*\}\}\s*$`)

type postgresRecoveryCIDispatchPlan struct {
	Status            string                             `json:"status"`
	Repository        string                             `json:"repository"`
	Workflow          string                             `json:"workflow"`
	Ref               string                             `json:"ref"`
	ReviewedCommitSHA string                             `json:"reviewed_commit_sha"`
	CurrentCommitSHA  string                             `json:"current_commit_sha,omitempty"`
	RefCheckedAt      *time.Time                         `json:"ref_checked_at,omitempty"`
	SecondsRemaining  int64                              `json:"seconds_remaining"`
	Payload           *postgresRecoveryCIDispatchPayload `json:"payload,omitempty"`
	inputs            map[string]any
}

type postgresRecoveryCIDispatchPayload struct {
	Ref    string         `json:"ref"`
	Inputs map[string]any `json:"inputs"`
}

func newPostgresRecoveryCIDispatchPlan(status mcpmanagement.PostgresRecoveryCIBindingStatus) *postgresRecoveryCIDispatchPlan {
	github := status.GitHub
	workflow := strings.TrimSuffix(strings.TrimPrefix(github.WorkflowRef, github.Repository+"/"), "@"+github.Ref)
	return &postgresRecoveryCIDispatchPlan{
		Repository: github.Repository, Workflow: workflow, Ref: github.Ref,
		ReviewedCommitSHA: status.ReviewedCommitSHA, inputs: make(map[string]any),
	}
}

func (p *postgresRecoveryCIDispatchPlan) finish(outcome string, secondsRemaining int64) {
	p.SecondsRemaining = secondsRemaining
	switch outcome {
	case recoveryCIBlock:
		p.Status = "blocked"
	case recoveryCIRuntime:
		p.Status = "needs_review"
	default:
		p.Status = "ready"
		p.Payload = &postgresRecoveryCIDispatchPayload{Ref: strings.TrimPrefix(p.Ref, "refs/heads/"), Inputs: p.inputs}
	}
}

func (p postgresRecoveryCIDispatchPlan) printText() {
	_, _ = fmt.Fprintf(osStdout, "Dispatch plan %s\nRepository %q\nBranch %q\n", p.Status, p.Repository, p.Ref)
	if p.CurrentCommitSHA != "" {
		_, _ = fmt.Fprintf(osStdout, "Current branch commit %s\n", p.CurrentCommitSHA)
	}
	if p.Payload != nil {
		if payload, err := json.Marshal(p.Payload); err == nil {
			_, _ = fmt.Fprintf(osStdout, "Dispatch payload %s\n", payload)
		}
	}
}

func (r *postgresRecoveryCIPreflight) checkDispatchBranch(ctx context.Context, tokenEnv string, github api.HostingOIDCTrustRules) bool {
	commit, ok := readPostgresRecoveryCIBranchCommit(ctx, tokenEnv, github.Repository, github.Ref)
	if !ok {
		r.check(recoveryCIBlock, "recovery_ci_dispatch_ref_unverified", "Could not verify the current commit of the bound branch.", "Check gh access and confirm that the exact branch still exists.")
		return false
	}
	now := time.Now().UTC()
	r.DispatchPlan.CurrentCommitSHA, r.DispatchPlan.RefCheckedAt = commit, &now
	if commit != r.ReviewedCommitSHA {
		r.check(recoveryCIBlock, "recovery_ci_dispatch_commit_changed", "The bound branch no longer points to the reviewed commit.", "Review the current commit and register a binding for its release record.")
		return false
	}
	r.check(recoveryCIPass, "recovery_ci_dispatch_commit_matches", "The bound branch points to the reviewed commit.", "")
	return true
}

func readPostgresRecoveryCIBranchCommit(ctx context.Context, tokenEnv, repository, ref string) (string, bool) {
	segments := strings.Split(strings.TrimPrefix(ref, "refs/"), "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	endpoint := "repos/" + repository + "/git/ref/" + strings.Join(segments, "/")
	raw, err := readPostgresRecoveryCIGitHub(ctx, tokenEnv, postgresRecoveryCIBodyLimit, "--method", "GET", endpoint)
	var result struct {
		Ref    string `json:"ref"`
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"object"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Ref != ref ||
		result.Object.Type != "commit" || !validGitOpsPlanCommit(result.Object.SHA) {
		return "", false
	}
	return result.Object.SHA, true
}

func (r *postgresRecoveryCIPreflight) checkDispatchDefaultWorkflow(ctx context.Context, tokenEnv string, github api.HostingOIDCTrustRules, path, defaultBranch string) {
	defaultRef := "refs/heads/" + defaultBranch
	if defaultRef == github.Ref {
		return
	}
	defaultTarget := github
	defaultTarget.Ref, defaultTarget.WorkflowRef = defaultRef, github.Repository+"/"+path+"@"+defaultRef
	if validPostgresRecoveryCIGitHub(defaultTarget) {
		if commit, verified := readPostgresRecoveryCIBranchCommit(ctx, tokenEnv, github.Repository, defaultRef); verified {
			body, err := fetchPostgresRecoveryCIWorkflow(ctx, tokenEnv, github.Repository, path, commit)
			if workflow, decoded := decodeRecoveryCIWorkflow(body); err == nil && decoded {
				if _, ok := recoveryCIEventConfig(workflow["on"], "workflow_dispatch"); ok {
					r.check(recoveryCIPass, "recovery_ci_dispatch_default_workflow_matches", "The workflow also declares workflow_dispatch on the default branch.", "")
					return
				}
			}
		}
	}
	r.check(recoveryCIRuntime, "recovery_ci_dispatch_default_workflow_unverified", "Could not verify the manual trigger on the repository default branch.", "Confirm the same workflow declares workflow_dispatch on the current default branch.")
}

func (r *postgresRecoveryCIPreflight) resolveDispatchInputs(workflow, actionInputs map[string]any, mcpURL string, binding mcpmanagement.PostgresRecoveryCIBindingStatus, record postgresRecoveryReleaseRecord) map[string]any {
	config, ok := recoveryCIEventConfig(workflow["on"], "workflow_dispatch")
	if !ok || r.Outcome == recoveryCIBlock {
		return actionInputs
	}
	declared, ok := config["inputs"].(map[string]any)
	if config["inputs"] != nil && !ok {
		r.check(recoveryCIRuntime, "recovery_ci_dispatch_inputs_unverified", "The workflow dispatch input declarations cannot be verified.", "Review the on.workflow_dispatch.inputs mapping.")
		return actionInputs
	}
	if binding.Project == "" {
		r.check(recoveryCIRuntime, "recovery_ci_dispatch_project_unverified", "The binding omitted its original project slug.", "Verify that the workflow uses the original promotion's project slug.")
	}
	releaseRecord, _ := json.Marshal(record)
	verified := []struct{ name, value string }{
		{"oidc-binding-id", binding.BindingID},
		{"project-id", record.ProjectID},
		{"project", binding.Project},
		{"mcp-url", mcpURL},
		{"release-record", string(releaseRecord)},
		{"wait-seconds", ""},
	}
	resolved := maps.Clone(actionInputs)
	for _, input := range verified {
		raw, _ := actionInputs[input.name].(string)
		match := recoveryCIDispatchInputRef.FindStringSubmatch(raw)
		if match == nil {
			continue
		}
		key := match[1]
		definition, _ := declared[key].(map[string]any)
		value, payload, ok := recoveryCIDispatchInputValue(input.name, input.value, definition)
		if !ok {
			r.addCheck(postgresRecoveryCIPreflightCheck{
				Status: recoveryCIRuntime, Code: "recovery_ci_dispatch_input_unverified", Input: key,
				Detail:   "The declaration does not establish a dispatch value for " + input.name + ".",
				NextStep: "Review the workflow input and its use by the recovery Action.",
			})
			continue
		}
		if previous, exists := r.DispatchPlan.inputs[key]; exists && previous != payload {
			r.addCheck(postgresRecoveryCIPreflightCheck{
				Status: recoveryCIBlock, Code: "recovery_ci_dispatch_input_conflict", Input: key,
				Detail: "The workflow input maps to incompatible recovery values.", NextStep: "Give the recovery Action arguments separate workflow inputs.",
			})
			continue
		}
		r.DispatchPlan.inputs[key], resolved[input.name] = payload, value
	}
	for _, key := range slices.Sorted(maps.Keys(declared)) {
		definition, valid := declared[key].(map[string]any)
		required, boolean := definition["required"].(bool)
		_, supplied := r.DispatchPlan.inputs[key]
		if !valid || definition["required"] != nil && !boolean || required && !supplied {
			r.addCheck(postgresRecoveryCIPreflightCheck{
				Status: recoveryCIRuntime, Code: "recovery_ci_dispatch_required_input_unverified", Input: key,
				Detail: "The plan cannot establish a value for this workflow input.", NextStep: "Review the required workflow inputs before dispatch.",
			})
		}
	}
	return resolved
}

func recoveryCIDispatchInputValue(actionInput, expected string, definition map[string]any) (value string, payload any, ok bool) {
	if actionInput != "wait-seconds" {
		return expected, expected, expected != "" && definition["type"] == "string"
	}
	switch defaultValue := definition["default"].(type) {
	case int:
		value = strconv.Itoa(defaultValue)
		return value, defaultValue, definition["type"] == "number" && validRecoveryCIWaitSeconds(value)
	case string:
		return defaultValue, defaultValue, definition["type"] == "string" && validRecoveryCIWaitSeconds(defaultValue)
	default:
		return "", nil, false
	}
}
