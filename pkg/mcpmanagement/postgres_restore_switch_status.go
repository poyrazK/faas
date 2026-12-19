package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresRestoreSwitchStatusTool = "gregale_get_postgres_restore_switch_status"

type postgresRestoreSwitchStatusArgs struct {
	App            string `json:"app" jsonschema:"App slug from the restore switch receipt"`
	Project        string `json:"project,omitempty" jsonschema:"Project slug, required for a named environment"`
	Environment    string `json:"environment,omitempty" jsonschema:"Named environment of the switch; omit for default"`
	SwitchID       string `json:"switch_id" jsonschema:"Exact UUID from the restore switch receipt"`
	MaxAge         string `json:"max_age,omitempty" jsonschema:"Evaluate a freshness gate with a positive age such as 30m or 1d"`
	RequireCurrent bool   `json:"require_current,omitempty" jsonschema:"With max_age, require the current serving release and restored database binding to match"`
}

type postgresRestoreSwitchStatusView struct {
	api.PostgresRestoreSwitchStatus
	NextAction string `json:"next_action"`
}

func (m *management) getPostgresRestoreSwitchStatus(ctx context.Context, args postgresRestoreSwitchStatusArgs) (any, error) {
	if !api.ValidDeploymentResponseCheckID(args.SwitchID) {
		return nil, invalid("invalid_argument", "switch_id must be an exact restore switch UUID")
	}
	var maxAge time.Duration
	if args.MaxAge != "" {
		var err error
		maxAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(args.MaxAge)
		if err != nil {
			return nil, invalid("invalid_argument", "max_age must be a positive duration such as 30m")
		}
	}
	if args.RequireCurrent && maxAge <= 0 {
		return nil, invalid("invalid_argument", "require_current needs a positive max_age")
	}
	app, env, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
	if err != nil {
		return nil, err
	}
	if app.ID == "" || app.Slug != args.App || !m.appIDAllowed(app.ID) {
		return nil, invalid("app_access_denied", "app identity is outside consent")
	}
	var status api.PostgresRestoreSwitchStatus
	if maxAge > 0 {
		check := m.client.CheckPostgresRestoreSwitch
		if args.RequireCurrent {
			check = m.client.CheckCurrentPostgresRestoreSwitch
		}
		status, err = check(ctx, args.App, args.SwitchID, maxAge)
	} else {
		status, err = m.client.GetPostgresRestoreSwitchStatus(ctx, args.App, args.SwitchID)
	}
	if err != nil {
		return nil, err
	}
	if status.Switch.AppID != app.ID || status.Switch.Scope != normalizedScope(args.Environment) {
		return nil, invalid("environment_access_denied", "switch is outside the selected app or environment")
	}
	if env.ID != "" {
		// The native switch persists a scope name. Reject records that
		// predate the current registry entry for that scope.
		created, switchErr := time.Parse(time.RFC3339Nano, status.Switch.CreatedAt)
		registered, envErr := time.Parse(time.RFC3339Nano, env.CreatedAt)
		if switchErr != nil || envErr != nil || created.Before(registered) {
			return nil, invalid("environment_access_denied", "switch could not be tied to the current environment lifetime")
		}
	}
	status.Switch.RequestedBy = ""
	return &guardedRead{value: postgresRestoreSwitchStatusView{PostgresRestoreSwitchStatus: status, NextAction: postgresRestoreSwitchNextAction(status)}, check: func(ctx context.Context) error {
		currentApp, currentEnv, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
		if err != nil {
			return err
		}
		if currentApp.ID != app.ID || currentApp.Slug != app.Slug || !m.appIDAllowed(currentApp.ID) ||
			currentEnv.ProjectID != env.ProjectID || currentEnv.ID != env.ID || currentEnv.CreatedAt != env.CreatedAt {
			return invalid("environment_access_denied", "app or environment identity changed during the read")
		}
		return nil
	}}, nil
}

func postgresRestoreSwitchNextAction(status api.PostgresRestoreSwitchStatus) string {
	if status.Check != nil {
		return status.Check.NextAction
	}
	switch status.Switch.Phase {
	case "completed":
		attempt := status.LatestAttempt
		if attempt == nil || attempt.Verification.Status == api.RestoreSwitchVerificationPending {
			return "verify_switch"
		}
		if attempt.Verification.Status == api.RestoreSwitchVerificationPassed {
			return "none"
		}
		return attempt.Verification.NextAction
	case "restoring", "staging", "verifying", "fencing", "settling", "draining", "switching", "resuming":
		return "wait_for_switch"
	default:
		return "inspect_switch"
	}
}
