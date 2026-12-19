package api

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// ManagedPostgresRestoreDrillSchedulePlanRequest describes a first schedule.
// Checks are validated by the caller's client and kept out of the preview requests.
type ManagedPostgresRestoreDrillSchedulePlanRequest struct {
	EverySeconds int
	MaxAge       time.Duration
	ExpectTable  string
	Checks       []ManagedPostgresRestoreDrillRowCheck
	ChecksFile   string
}

func (r ManagedPostgresRestoreDrillSchedulePlanRequest) Validate() error {
	switch {
	case r.EverySeconds < ManagedPostgresRestoreDrillScheduleMinSeconds || r.EverySeconds > ManagedPostgresRestoreDrillScheduleMaxSeconds:
		return ErrValidation("the schedule cadence must be from 1h to 30d")
	case r.MaxAge <= 0:
		return ErrValidation("max_age is required for the strict recovery freshness check")
	case !ValidManagedPostgresRestoreDrillTable(r.ExpectTable):
		return ErrValidation("expect_table must be an unquoted schema.table name")
	case len(r.Checks) == 0:
		return ErrValidation("strict recovery setup requires at least one row check")
	case strings.IndexFunc(r.ChecksFile, unicode.IsControl) >= 0:
		return ErrValidation("the checks file reference must not contain control characters")
	default:
		return ValidateManagedPostgresRestoreDrillChecks(r.Checks)
	}
}

// ManagedPostgresRestoreDrillScheduleSetupPlan is a read-only setup preview.
type ManagedPostgresRestoreDrillScheduleSetupPlan struct {
	SourceDatabaseID    string                                     `json:"source_database_id"`
	Status              string                                     `json:"status"`
	Code                string                                     `json:"code"`
	Detail              string                                     `json:"detail"`
	NextAction          string                                     `json:"next_action"`
	EverySeconds        int                                        `json:"every_seconds"`
	MaxAgeSeconds       float64                                    `json:"max_age_seconds"`
	ExpectTable         string                                     `json:"expect_table,omitempty"`
	CheckNames          []string                                   `json:"check_names"`
	ExistingRevision    string                                     `json:"existing_schedule_revision,omitempty"`
	EvaluatedAt         time.Time                                  `json:"evaluated_at"`
	ProjectedFirstDueAt *time.Time                                 `json:"projected_first_due_at,omitempty"`
	CanRunImmediately   bool                                       `json:"can_run_immediately"`
	BranchCapacity      *ManagedPostgresRestoreDrillBranchCapacity `json:"branch_capacity,omitempty"`
	RestoreReadiness    *ManagedPostgresRestoreReadiness           `json:"restore_readiness,omitempty"`
	Warnings            []ManagedPostgresRestoreDrillSetupWarning  `json:"warnings,omitempty"`
	Steps               []ManagedPostgresRestoreDrillSetupStep     `json:"steps,omitempty"`
}

type ManagedPostgresRestoreDrillSetupWarning struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type ManagedPostgresRestoreDrillSetupStep struct {
	Code                string   `json:"code"`
	Detail              string   `json:"detail"`
	CommandArgs         []string `json:"command_args,omitempty"`
	CommandArgsTemplate []string `json:"command_args_template,omitempty"`
}

// CommandLine formats a command for display. Templates retain their placeholders.
func (s ManagedPostgresRestoreDrillSetupStep) CommandLine() string {
	args := s.CommandArgs
	if len(args) == 0 {
		args = s.CommandArgsTemplate
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuoteArg(arg)
	}
	return strings.Join(quoted, " ")
}

// PlanManagedPostgresRestoreDrillSchedule combines the existing schedule and
// restore-planning reads with client-side checks for the new configuration.
func (c *Client) PlanManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string, req ManagedPostgresRestoreDrillSchedulePlanRequest) (ManagedPostgresRestoreDrillScheduleSetupPlan, error) {
	if err := req.Validate(); err != nil {
		return ManagedPostgresRestoreDrillScheduleSetupPlan{}, err
	}
	id, err := uuid.Parse(databaseID)
	if err != nil || id == uuid.Nil {
		return ManagedPostgresRestoreDrillScheduleSetupPlan{}, ErrValidation("a database UUID is required for schedule setup")
	}
	databaseID = id.String()
	current, err := c.GetManagedPostgresRestoreDrillSchedule(ctx, organization, databaseID)
	if err != nil {
		return ManagedPostgresRestoreDrillScheduleSetupPlan{}, err
	}
	plan := ManagedPostgresRestoreDrillScheduleSetupPlan{
		SourceDatabaseID: databaseID, EverySeconds: req.EverySeconds, MaxAgeSeconds: req.MaxAge.Seconds(),
		ExpectTable: req.ExpectTable, EvaluatedAt: time.Now().UTC(),
	}
	for _, check := range req.Checks {
		plan.CheckNames = append(plan.CheckNames, check.Name)
	}
	prefix := []string{"gregale"}
	if organization != "" {
		prefix = append(prefix, "--org", organization)
	}
	prefix = append(prefix, "postgres", "drill")
	if current.Enabled {
		plan.Status, plan.Code, plan.NextAction = "blocked", "restore_drill_schedule_already_configured", "inspect_schedule"
		plan.Detail = "An active schedule already exists. Review it before changing its cadence or checks."
		plan.ExistingRevision = current.ScheduleRevision
		plan.Steps = []ManagedPostgresRestoreDrillSetupStep{{
			Code: "inspect_schedule", Detail: "Read the active schedule and its saved check names.",
			CommandArgs: append(slices.Clone(prefix), "schedule", "status", databaseID, "--json"),
		}}
		return plan, nil
	}

	drill, err := c.PlanManagedPostgresRestoreDrill(ctx, organization, databaseID, ManagedPostgresRestoreDrillPlanRequest{ExpectTable: req.ExpectTable})
	if err != nil {
		return ManagedPostgresRestoreDrillScheduleSetupPlan{}, err
	}
	plan.EvaluatedAt, plan.BranchCapacity, plan.RestoreReadiness = drill.EvaluatedAt, drill.BranchCapacity, drill.RestoreReadiness
	cadence := time.Duration(req.EverySeconds) * time.Second
	first := drill.EvaluatedAt.Add(cadence)
	plan.ProjectedFirstDueAt = &first
	plan.CanRunImmediately = drill.PointInTime != nil && (drill.Status == "ready" || drill.CanVerifyPolicyPoint())
	switch {
	case cadence > req.MaxAge:
		plan.Warnings = []ManagedPostgresRestoreDrillSetupWarning{{
			Code:   "restore_drill_cadence_exceeds_max_age",
			Detail: "The cadence is longer than the freshness limit. Shorten the cadence or increase the limit.",
		}}
	case cadence == req.MaxAge:
		plan.Warnings = []ManagedPostgresRestoreDrillSetupWarning{{
			Code:   "restore_drill_cadence_has_no_freshness_margin",
			Detail: "The cadence leaves no freshness margin for the restore and checks. Allow extra time between the cadence and limit.",
		}}
	}
	switch {
	case !plan.CanRunImmediately:
		plan.Status, plan.Code, plan.Detail, plan.NextAction = drill.Status, drill.Code, drill.Detail, drill.NextAction
	case len(plan.Warnings) != 0:
		plan.Status, plan.Code, plan.Detail = "attention", plan.Warnings[0].Code, plan.Warnings[0].Detail
		plan.NextAction = "adjust_cadence_or_max_age"
	default:
		plan.Status, plan.Code, plan.NextAction = "ready", "restore_drill_schedule_setup_ready", "set_schedule"
		plan.Detail = "Current restore readiness supports an initial scheduled drill. Complete that drill to verify the rows."
		if drill.CanVerifyPolicyPoint() {
			plan.Detail = "A first drill can verify a point within the provider's reported retention policy and run the proposed checks."
		}
		plan.Steps = restoreDrillScheduleSetupSteps(prefix, databaseID, req, cadence)
	}
	return plan, nil
}

func restoreDrillScheduleSetupSteps(prefix []string, databaseID string, req ManagedPostgresRestoreDrillSchedulePlanRequest, cadence time.Duration) []ManagedPostgresRestoreDrillSetupStep {
	setupArgs := append(slices.Clone(prefix), "schedule", "set", databaseID, "--create-only", "--every", cadence.String())
	if req.ExpectTable != "" {
		setupArgs = append(setupArgs, "--expect-table", req.ExpectTable)
	}
	setup := ManagedPostgresRestoreDrillSetupStep{
		Code: "set_schedule", Detail: "Create the schedule with the reviewed checks and capture its schedule_revision.",
	}
	if req.ChecksFile == "" {
		setup.CommandArgsTemplate = append(setupArgs, "--checks", "<CHECKS_FILE>", "--json")
	} else {
		setup.CommandArgs = append(setupArgs, "--checks", req.ChecksFile, "--json")
	}
	return []ManagedPostgresRestoreDrillSetupStep{
		setup,
		{
			Code: "run_scheduled_drill", Detail: "Use the schedule_revision from the create response and wait for its check and cleanup.",
			CommandArgsTemplate: append(slices.Clone(prefix), "schedule", "run-now", databaseID, "--schedule-revision", "<SCHEDULE_REVISION>", "--wait", "--json"),
		},
		{
			Code: "check_strict_evidence", Detail: "Confirm the passing row checks are fresh for the current schedule revision.",
			CommandArgs: append(slices.Clone(prefix), "check", databaseID, "--max-age", req.MaxAge.String(), "--require-scheduled-checks", "--json"),
		},
	}
}
