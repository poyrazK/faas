package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
)

type restoreDrillPolicyPlan struct {
	SchemaVersion     int                            `json:"schema_version"`
	Organization      string                         `json:"organization,omitempty"`
	Project           string                         `json:"project"`
	ProjectID         string                         `json:"project_id"`
	Environment       string                         `json:"environment"`
	EnvironmentID     string                         `json:"environment_id"`
	InventoryComplete bool                           `json:"inventory_complete"`
	Status            string                         `json:"status"`
	Code              string                         `json:"code"`
	Policy            *restoreDrillPolicy            `json:"policy,omitempty"`
	Databases         []restoreDrillPolicyPlanResult `json:"databases"`
}

type restoreDrillPolicyPlanResult struct {
	restoreDrillPolicyBindingRow
	Status              string   `json:"status"`
	Code                string   `json:"code"`
	ScheduleRevision    string   `json:"schedule_revision,omitempty"`
	CheckNames          []string `json:"check_names,omitempty"`
	VerificationReceipt string   `json:"verification_receipt,omitempty"`
	VerifyCommandArgs   []string `json:"verify_command_args,omitempty"`
	FollowUpCommandArgs []string `json:"follow_up_command_args,omitempty"`
}

func cmdPostgresRestoreDrillPolicyCommands(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "plan":
			return cmdPostgresRestoreDrillPolicyPlan(args[1:])
		case "verify":
			return cmdPostgresRestoreDrillPolicyVerify(args[1:])
		}
	}
	PrintUsage(os.Stderr, "usage: gregale postgres drill policy <plan|verify>", "postgres")
	return 1
}

func cmdPostgresRestoreDrillPolicyPlan(args []string) int {
	const command = "postgres drill policy plan"
	fs := newFlagSet(command, flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("env", "", "registered destination environment")
	maxAge := fs.String("max-age", "", "freshness limit to put in the draft policy")
	pinBindings := fs.Bool("pin-bindings", false, "require the same environment and bindings when CI checks the policy")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || !api.ValidProjectSlug(*project) || !api.ValidProjectEnvironmentSlug(*environment) {
		return printErr("Invalid restore drill policy plan", invalidRestoreDrillPolicy("Use --project and --env to select a registered destination."))
	}
	age, err := api.ParseManagedPostgresRestoreDrillMaxAge(*maxAge)
	if err != nil {
		return printErr("Invalid restore drill policy plan", invalidRestoreDrillPolicy("Use --max-age with a positive freshness limit such as 48h."))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	inventory, err := readRestoreDrillPolicyInventory(ctx, client, *project, *environment, age)
	if err != nil {
		return printErr("Could not read destination database bindings", err)
	}
	plan := restoreDrillPolicyPlan{
		SchemaVersion: 1, Organization: client.ProjectOrganization(), Project: *project, ProjectID: inventory.ProjectID,
		Environment: *environment, EnvironmentID: inventory.EnvironmentID, InventoryComplete: inventory.Complete,
		Databases: make([]restoreDrillPolicyPlanResult, len(inventory.Databases)),
	}
	switch {
	case !inventory.Complete:
		plan.Status, plan.Code = "blocked", "restore_drill_policy_inventory_incomplete"
	case len(inventory.Databases) == 0:
		plan.Status, plan.Code = "blocked", "restore_drill_policy_no_databases"
	case len(inventory.Databases) > maxRestoreDrillPolicyDatabases:
		plan.Status, plan.Code = "blocked", "restore_drill_policy_too_many_databases"
		for i, row := range inventory.Databases {
			plan.Databases[i] = restoreDrillPolicyPlanResult{restoreDrillPolicyBindingRow: row, Status: "blocked", Code: plan.Code}
		}
	default:
		if err := plan.draft(client, inventory, *maxAge, *pinBindings); err != nil {
			return printErr("Could not draft restore drill policy", err)
		}
	}
	return printRestoreDrillPolicyPlan(plan)
}

func (plan *restoreDrillPolicyPlan) draft(client *api.Client, inventory restoreDrillPolicyInventory, maxAge string, pinBindings bool) error {
	plan.Policy = &restoreDrillPolicy{SchemaVersion: 1, Databases: make([]restoreDrillPolicyTarget, len(inventory.Databases))}
	if pinBindings {
		digest, err := inventory.bindingDigest()
		if err != nil {
			return err
		}
		plan.Policy.Scope = &restoreDrillPolicyScope{
			Organization: plan.Organization, Project: plan.Project, ProjectID: plan.ProjectID,
			Environment: plan.Environment, EnvironmentID: plan.EnvironmentID, BindingsSHA256: digest,
		}
	}
	prefix := []string{"gregale", "--profile", currentProfile()}
	if plan.Organization != "" {
		prefix = append(prefix, "--org", plan.Organization)
	}
	prefix = append(prefix, "postgres", "drill", "schedule")
	var reads errgroup.Group
	reads.SetLimit(4)
	for i, row := range inventory.Databases {
		target := restoreDrillPolicyTarget{
			DatabaseID: row.DatabaseID, VerificationReceipt: "verification-" + row.DatabaseID + ".json", MaxAge: maxAge,
		}
		plan.Policy.Databases[i] = target
		reads.Go(func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			plan.Databases[i] = planRestoreDrillPolicyDatabase(ctx, client, plan.Organization, row, target, prefix)
			return nil
		})
	}
	_ = reads.Wait()
	plan.Status, plan.Code = "ready", "restore_drill_policy_plan_ready"
	if slices.ContainsFunc(plan.Databases, func(row restoreDrillPolicyPlanResult) bool { return row.Status != "ready" }) {
		plan.Status, plan.Code = "blocked", "restore_drill_policy_plan_blocked"
	}
	return nil
}

func planRestoreDrillPolicyDatabase(ctx context.Context, client *api.Client, org string, row restoreDrillPolicyBindingRow, target restoreDrillPolicyTarget, prefix []string) restoreDrillPolicyPlanResult {
	result := restoreDrillPolicyPlanResult{
		restoreDrillPolicyBindingRow: row, Status: "blocked", VerificationReceipt: target.VerificationReceipt,
		FollowUpCommandArgs: append(slices.Clone(prefix), "status", target.DatabaseID, "--json"),
	}
	schedule, err := client.GetManagedPostgresRestoreDrillSchedule(ctx, org, target.DatabaseID)
	if err != nil {
		result.Code = "restore_drill_policy_schedule_unavailable"
		return result
	}
	result.ScheduleRevision, result.CheckNames = schedule.ScheduleRevision, schedule.CheckNames
	switch {
	case !schedule.Enabled:
		result.Code = "restore_drill_schedule_disabled"
	case len(schedule.CheckNames) == 0:
		result.Code = "restore_drill_policy_row_checks_required"
	case !validPostgresRestoreDrillRunID(schedule.ScheduleRevision):
		result.Code = "restore_drill_policy_schedule_unavailable"
	case schedule.Status == "blocked":
		result.Code = schedule.Code
	default:
		result.Status, result.Code = "ready", "restore_drill_policy_receipt_required"
		result.VerifyCommandArgs = append(slices.Clone(prefix), "verify", target.DatabaseID,
			"--schedule-revision", schedule.ScheduleRevision, "--max-age", target.MaxAge, "--receipt-out", target.VerificationReceipt, "--json")
	}
	return result
}

func printRestoreDrillPolicyPlan(plan restoreDrillPolicyPlan) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(plan)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restore drill policy plan for %s/%s %s (%s)\n", plan.Project, plan.Environment, plan.Status, plan.Code)
		for _, database := range plan.Databases {
			_, _ = fmt.Fprintf(osStdout, "  %s  %s (%s)\n", database.DatabaseID, database.Status, database.Code)
			for _, b := range database.Bindings {
				_, _ = fmt.Fprintf(osStdout, "    %s  %s\n", b.WorkloadSlug, b.EnvironmentKey)
			}
			next := database.FollowUpCommandArgs
			if len(database.VerifyCommandArgs) > 0 {
				next = database.VerifyCommandArgs
			}
			if len(next) > 0 {
				_, _ = fmt.Fprintln(osStdout, "    "+devSetupShellCommand(next))
			}
		}
	}
	if plan.Status != "ready" {
		return 1
	}
	return 0
}
