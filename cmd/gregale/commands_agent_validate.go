package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path"
	"strings"
	"syscall"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
)

type agentValidation struct {
	Plan   api.Plan         `json:"plan"`
	Agents []validatedAgent `json:"agents"`
	Teams  []validatedTeam  `json:"teams,omitempty"`
}

type validatedTeam struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Tasks   int      `json:"tasks"`
	// Triggers are the kinds of event that start the team.
	Triggers []string `json:"triggers,omitempty"`
	// Deliver are the places its result goes to.
	Deliver []string `json:"deliver,omitempty"`
	// Result is the task whose result is the team's.
	Result string `json:"result"`
}

type validatedAgent struct {
	Name        string `json:"name"`
	Code        string `json:"code,omitempty"`
	Preset      string `json:"preset,omitempty"`
	Build       string `json:"build,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	PromptBytes int    `json:"prompt_bytes,omitempty"`
	Tests       int    `json:"tests,omitempty"`
	// OutcomeChecks is how many outcome checks the agent declares, and
	// Warnings how one could pass without the run having done the work.
	OutcomeChecks int      `json:"outcome_checks,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
	// ExposedSecrets are the secrets whose values the agent's code gets.
	ExposedSecrets []string `json:"exposed_secrets,omitempty"`
	// Workflows are the workflows the agent's triggers generate.
	Workflows []string `json:"workflows,omitempty"`
}

// cmdAgentValidate checks the agents section and its prompt files with the
// checks a deploy runs first (ADR-20261223120000 §1). It needs no login.
func cmdAgentValidate(args []string) int {
	fs := newFlagSet("agents validate", flag.ContinueOnError)
	dir := fs.String("path", ".", "directory with gregale.yaml")
	plan := fs.String("plan", string(api.PlanScale), "plan whose limits apply")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale agent validate [--path DIR] [--plan PLAN] [--json]", "agents")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := validateAgentSource(ctx, *dir, api.Plan(*plan), "")
	if err != nil {
		return printErr("Agents are not valid", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	for _, a := range report.Agents {
		if a.Code != "" {
			_, _ = fmt.Fprintf(osStdout, "%s\t%s\n", a.Name, terminalSafe(a.Code))
		} else {
			_, _ = fmt.Fprintf(osStdout, "%s\t%s\t%s (%d bytes)\n", a.Name, terminalSafe(cmp.Or(a.Preset, a.Build)), terminalSafe(a.Prompt), a.PromptBytes)
		}
		for _, workflow := range a.Workflows {
			_, _ = fmt.Fprintf(osStdout, "  starts from %s\n", workflow)
		}
		for _, secret := range a.ExposedSecrets {
			_, _ = fmt.Fprintf(osStdout, "  its code can read the secret %s\n", terminalSafe(secret))
		}
		for _, warning := range a.Warnings {
			PrintWarn(osStdout, "%s: %s", a.Name, warning)
		}
	}
	for _, t := range report.Teams {
		_, _ = fmt.Fprintf(osStdout, "team %s\t%d task(s) for %s, result from %s, triggers: %s, delivers: %s\n", t.Name, t.Tasks, strings.Join(t.Members, ", "), t.Result, listOrNone(t.Triggers), listOrNone(t.Deliver))
	}
	PrintOK(osStdout, "%d agent(s) valid; the deploy checks integration, bucket and endpoint names", len(report.Agents))
	return 0
}

// resolveLocalAgents loads the files the agents section names. The deploy's
// archive holds no links, so this follows none either.
func resolveLocalAgents(dir string, manifest *gregalemanifest.Manifest) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open source directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, build := range manifest.AgentBuilds() {
		if info, err := root.Lstat(path.Join(build, agentimage.Dockerfile)); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("harness.build %s holds no Dockerfile", build)
		}
	}
	return manifest.ResolveAgents(func(file string, limit int) ([]byte, error) {
		body, err := readCustomerOperationSourceFile(root, file, int64(limit))
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return body, err
	})
}

// validateAgentSource checks the agents section. Code agents are built for
// their settings; with only set, no agent but that one is.
func validateAgentSource(ctx context.Context, dir string, plan api.Plan, only string) (agentValidation, error) {
	if _, ok := api.LimitsFor(plan); !ok {
		return agentValidation{}, errors.New("--plan must be free, hobby, pro or scale")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return agentValidation{}, fmt.Errorf("open source directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	manifest, err := readCustomerOperationManifest(root)
	if err != nil {
		return agentValidation{}, err
	}
	if len(manifest.Agents) == 0 && len(manifest.Teams) == 0 {
		return agentValidation{}, errors.New("gregale.yaml declares no agents")
	}
	if err := manifest.ValidateForPlan(plan); err != nil {
		return agentValidation{}, err
	}
	if err := resolveLocalAgents(dir, manifest); err != nil {
		return agentValidation{}, err
	}
	report := agentValidation{Plan: plan, Agents: make([]validatedAgent, 0, len(manifest.Agents))}
	for i := range manifest.Agents {
		a := &manifest.Agents[i]
		code := a.Code
		if code != "" && only != "" && a.Name != only {
			continue
		}
		if code != "" {
			resolved, _, err := localAgentCode(ctx, dir, *a, plan)
			if err != nil {
				return agentValidation{}, err
			}
			a = &resolved
		}
		triggers, err := a.AgentTriggers()
		if err != nil {
			return agentValidation{}, fmt.Errorf("agents.%s: %w", a.Name, err)
		}
		validated := validatedAgent{Name: a.Name, Code: code, Preset: a.Harness.Preset, Build: a.Harness.Build, Prompt: a.Prompt, PromptBytes: len(a.PromptText), Tests: len(a.Tests)}
		for _, t := range triggers {
			validated.Workflows = append(validated.Workflows, t.Workflow.Name)
		}
		for _, s := range a.Egress.Exposed() {
			validated.ExposedSecrets = append(validated.ExposedSecrets, s.String())
		}
		checks, err := a.AgentOutcomeChecks()
		if err != nil {
			return agentValidation{}, fmt.Errorf("agents.%s: %w", a.Name, err)
		}
		validated.OutcomeChecks = len(checks)
		for _, c := range checks {
			for _, warning := range outcomecheck.Warnings(c) {
				validated.Warnings = append(validated.Warnings, fmt.Sprintf("outcome_checks.%s: %s", c.Name, warning))
			}
		}
		report.Agents = append(report.Agents, validated)
	}
	for i := range manifest.Teams {
		t := &manifest.Teams[i]
		def, err := t.Definition(manifest.Agents)
		if err != nil {
			return agentValidation{}, fmt.Errorf("teams.%s: %w", t.Name, err)
		}
		team := validatedTeam{Name: t.Name, Tasks: len(def.Tasks), Result: def.Result, Triggers: teamTriggerKinds(def), Deliver: teamDeliveryTypes(def)}
		for _, m := range def.Members {
			team.Members = append(team.Members, m.Agent)
		}
		report.Teams = append(report.Teams, team)
	}
	return report, nil
}
