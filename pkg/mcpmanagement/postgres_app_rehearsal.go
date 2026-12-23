package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const postgresAppRehearsalPlanTool = "gregale_plan_postgres_app_rehearsal"

type postgresAppRehearsalPlanArgs struct {
	App                string `json:"app" jsonschema:"App slug bound to the source database"`
	Project            string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment        string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database           string `json:"database" jsonschema:"Bound database name or ID"`
	PointInTime        string `json:"point_in_time" jsonschema:"Exact RFC3339 restore point or latest for a confirmed suggestion"`
	ProbePath          string `json:"probe_path,omitempty" jsonschema:"Literal app-relative GET path for the database-backed check"`
	ExpectedBodySHA256 string `json:"expected_body_sha256,omitempty" jsonschema:"64 lowercase hexadecimal characters for the expected response body SHA-256"`
	ProbeFromRunID     string `json:"probe_from_run_id,omitempty" jsonschema:"Reuse the probe from this completed passing rehearsal UUID. Omit probe_from and explicit probe fields when supplied"`
	ProbeFrom          string `json:"probe_from,omitempty" jsonschema:"Use last_passing to reuse the last completed passing probe for this target. Omit probe_from_run_id and explicit probe fields when supplied"`
}

type postgresAppRehearsalPlanResult struct {
	postgresdiagnosis.AppRehearsalPlan
	VerifyProbeAction *postgresRecoveryRehearsalFollowUp `json:"verify_probe_action,omitempty"`
}

func (m *management) planPostgresAppRehearsal(ctx context.Context, args postgresAppRehearsalPlanArgs) (any, error) {
	probeSource := args.ProbeFromRunID
	if probeSource != "" && !api.ValidPostgresAppRehearsalID(probeSource) {
		return nil, invalid("invalid_argument", "probe_from_run_id must be a lowercase rehearsal UUID")
	}
	if args.ProbeFrom != "" {
		if args.ProbeFrom != "last_passing" || probeSource != "" {
			return nil, invalid("invalid_argument", "use probe_from with last_passing and omit probe_from_run_id")
		}
		probeSource = postgresdiagnosis.AppRehearsalProbeLastPassing
	}
	req, err := postgresdiagnosis.ParseAppRehearsalRequest(args.PointInTime, args.ProbePath, args.ExpectedBodySHA256, probeSource)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	plan, err := postgresdiagnosis.ReadAppRehearsalPlan(ctx, m.client, target, req)
	if err != nil {
		return nil, err
	}
	out := postgresAppRehearsalPlanResult{AppRehearsalPlan: plan}
	if plan.Status == "ready" {
		out.VerifyProbeAction = &postgresRecoveryRehearsalFollowUp{
			Tool: applicationResponseTool,
			Arguments: applicationResponseArgs{
				App: plan.App, DeploymentID: plan.ServingDeploymentID, Path: plan.ProbePath,
				ExpectSHA256: &plan.ExpectedBodySHA256, Project: args.Project, Environment: args.Environment,
				ProjectID: plan.ProjectID, EnvironmentID: plan.EnvironmentID,
			},
		}
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		current, err := m.resolveBoundPostgresTarget(ctx, args.App, args.Project, args.Environment, target.DatabaseID, true)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed while planning the rehearsal")
		}
		return nil
	}}, nil
}

const postgresAppRehearsalStatusTool = "gregale_get_postgres_app_rehearsal"

type postgresAppRehearsalStatusArgs struct {
	Project     string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Named source environment from the reviewed rehearsal"`
	App         string `json:"app" jsonschema:"App slug from the reviewed rehearsal"`
	Database    string `json:"database" jsonschema:"Consented source database name or ID"`
	RunID       string `json:"run_id" jsonschema:"UUID from the rehearsal receipt"`
}

type postgresRehearsalSwitchFollowUp struct {
	postgresRecoveryRehearsalFollowUp
	RequiredInputs []string `json:"required_inputs"`
}

type postgresAppRehearsalStatusResult struct {
	api.PostgresAppRehearsal
	RestoreSwitchFollowUp *postgresRehearsalSwitchFollowUp `json:"restore_switch_follow_up,omitempty"`
}

func (m *management) getPostgresAppRehearsal(ctx context.Context, args postgresAppRehearsalStatusArgs) (any, error) {
	if !api.ValidPostgresAppRehearsalID(args.RunID) {
		return nil, invalid("invalid_argument", "run_id must be the rehearsal UUID")
	}
	target, err := m.boundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database)
	if err != nil {
		return nil, err
	}
	result, err := m.readBoundPostgresAppRehearsal(ctx, target, args.RunID)
	if err != nil {
		return nil, err
	}
	out := postgresAppRehearsalStatusResult{PostgresAppRehearsal: result}
	if _, err := postgresdiagnosis.RehearsalRestorePoint(result); err == nil &&
		result.NextAction == "review_restore_switch" && result.HTTPCheckPassed() && result.Cleanup == "complete" &&
		result.FinishedAt != nil && !result.FinishedAt.IsZero() &&
		(result.SourceStatus == "current" || result.SourceStatus == "" && target.Scope == api.DefaultEnvScope) {
		arguments := map[string]string{"app": target.App, "database": target.DatabaseID, "rehearsal_run_id": result.ID}
		if args.Environment != "" {
			arguments["project"], arguments["environment"] = args.Project, args.Environment
		}
		out.RestoreSwitchFollowUp = &postgresRehearsalSwitchFollowUp{
			postgresRecoveryRehearsalFollowUp: postgresRecoveryRehearsalFollowUp{Tool: postgresRestoreSwitchPreviewTool, Arguments: arguments},
			RequiredInputs:                    []string{"target_name"},
		}
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		current, err := m.resolveBoundPostgresTarget(ctx, args.App, args.Project, args.Environment, target.DatabaseID, true)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the rehearsal database binding changed while reading status")
		}
		return nil
	}}, nil
}

func (m *management) readBoundPostgresAppRehearsal(ctx context.Context, target postgresdiagnosis.IncidentTarget, id string) (api.PostgresAppRehearsal, error) {
	result, err := m.client.GetPostgresAppRehearsal(ctx, target.App, id)
	if err != nil {
		return api.PostgresAppRehearsal{}, err
	}
	if result.ID != id || result.App != target.App || result.SourceDatabaseID != target.DatabaseID {
		return api.PostgresAppRehearsal{}, invalid("app_access_denied", "the rehearsal does not belong to the selected app and database")
	}
	if normalizedScope(result.Scope) != target.Scope || result.ProjectID != target.ProjectID || result.EnvironmentID != target.EnvironmentID {
		return api.PostgresAppRehearsal{}, invalid("rehearsal_environment_changed", "the rehearsal belongs to a different or replaced environment; select the original consented environment or plan a new rehearsal")
	}
	return result, nil
}
