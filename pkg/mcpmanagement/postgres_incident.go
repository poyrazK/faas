package mcpmanagement

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const postgresIncidentTool = api.PostgresPromotionQueryIncidentTool

type postgresIncidentArgs struct {
	App          string `json:"app" jsonschema:"App slug the database is bound to"`
	Project      string `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment  string `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Database     string `json:"database" jsonschema:"Database name or canonical UUID from gregale_list_databases"`
	Since        string `json:"since,omitempty" jsonschema:"Positive duration of at most 30 days (default 30m)"`
	PromotionID  string `json:"promotion_id,omitempty" jsonschema:"Verified promotion UUID or latest for the serving release in the named destination. Requires account-wide PostgreSQL read access and consent for both environments"`
	LivePressure bool   `json:"live_pressure,omitempty" jsonschema:"Sample live connections and lock waits from a running native primary. Requires account-wide PostgreSQL read access"`
	LockDetails  bool   `json:"lock_details,omitempty" jsonschema:"Include live pressure and group sampled waiters by blocker. Requires account-wide PostgreSQL read access"`
}

type postgresIncidentResult struct {
	postgresdiagnosis.IncidentReport
	LivePressure     *postgresIncidentLivePressure    `json:"live_pressure,omitempty"`
	PromotionQueries *postgresIncidentPromotionResult `json:"promotion_queries,omitempty"`
}

type postgresIncidentLivePressure struct {
	*postgresdiagnosis.IncidentLivePressure
	LockFinding *postgresIncidentLockFinding `json:"lock_finding,omitempty"`
}

type postgresIncidentLockFinding struct {
	*postgresdiagnosis.IncidentLockFinding
	FollowUp *postgresIncidentCall `json:"follow_up,omitempty"`
}

type postgresIncidentCall struct {
	Tool      string                       `json:"tool"`
	Arguments postgresIncidentFollowUpArgs `json:"arguments"`
}

type postgresIncidentFollowUpArgs struct {
	postgresIncidentArgs
	PID          int32      `json:"pid,omitempty"`
	BackendStart *time.Time `json:"backend_start,omitempty"`
}

type postgresIncidentPromotionResult struct {
	*postgresdiagnosis.PromotionQueryImpact
	RetryArguments *postgresIncidentArgs `json:"retry_arguments,omitempty"`
}

type postgresIncidentPromotion struct {
	status      api.ProjectEnvironmentPromotionStatusResponse
	sourceID    string
	unavailable *postgresdiagnosis.PromotionQueryImpact
}

func registerPostgresIncident(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) {
		register(s, m, postgresIncidentTool, "Triage a bound database using release, health, wakes, connection budget and consented app-wide spans. Set live_pressure to sample connections and lock waits, or lock_details to include sampled blocker relationships. A promotion UUID or latest in promotion_id compares database-wide query statistics and requires consent for both promotion environments. These optional reads require account-wide PostgreSQL access and leave parked databases asleep.", m.getPostgresIncident)
		register(s, m, postgresSessionTool, "Read one client session on the running primary of a bound PostgreSQL database. An expected backend start distinguishes the sampled session from a reused PID. Requires account-wide PostgreSQL read access and leaves parked databases asleep.", m.getPostgresSession)
	}
}

func (m *management) getPostgresIncident(ctx context.Context, args postgresIncidentArgs) (any, error) {
	if (args.LivePressure || args.LockDetails) && m.opts.AllowedApps != nil {
		return nil, invalid("app_access_denied", "live pressure covers the primary and requires account-wide PostgreSQL read access")
	}
	if args.PromotionID != "" {
		selector, err := postgresdiagnosis.PromotionSelector(args.PromotionID)
		if err != nil || !api.ValidProjectEnvironmentSlug(args.Environment) {
			return nil, invalid("invalid_argument", "promotion_id must be a promotion UUID or latest and requires a named destination environment")
		}
		if m.opts.AllowedApps != nil {
			return nil, invalid("app_access_denied", "promotion query statistics cover the whole database and require account-wide PostgreSQL read access")
		}
		args.PromotionID = selector
	}
	lookback, err := postgresdiagnosis.IncidentLookback(args.Since)
	if err != nil {
		return nil, invalid("invalid_argument", "since must be a positive duration up to 30 days, such as 30m or 7d")
	}
	// Canonical UUIDs pin incident reads to an ID even when another
	// database in the binding inventory has that UUID as its name.
	databaseID, parseErr := uuid.Parse(args.Database)
	exactID := parseErr == nil && databaseID.String() == args.Database
	boundTarget := func(ctx context.Context) (postgresdiagnosis.IncidentTarget, error) {
		return m.resolveBoundPostgresTarget(ctx, args.App, args.Project, args.Environment, args.Database, exactID)
	}
	target, err := boundTarget(ctx)
	if err != nil {
		return nil, err
	}
	diagnosticApp, diagnosticErr := m.requestApp(ctx, args.App)
	allowDependencies := diagnosticErr == nil && diagnosticApp.ID == target.AppID
	var promotion postgresIncidentPromotion
	if args.PromotionID != "" {
		promotion, err = m.readPostgresIncidentPromotion(ctx, args, target)
		if err != nil {
			return nil, err
		}
	}
	report := postgresIncidentResult{IncidentReport: postgresdiagnosis.ReadIncidentWithOptions(ctx, m.client, target, lookback, postgresdiagnosis.IncidentReadOptions{
		AllowDependencies: allowDependencies, LivePressure: args.LivePressure, LockDetails: args.LockDetails,
	})}
	report.LivePressure = postgresIncidentPressure(report.IncidentReport.LivePressure, args, target, m.toolListedForContext(ctx, postgresSessionTool))
	if promotion.unavailable != nil {
		report.PromotionQueries = &postgresIncidentPromotionResult{PromotionQueryImpact: promotion.unavailable}
	} else if promotion.sourceID != "" {
		impact := postgresdiagnosis.ComparePromotionQueryImpact(ctx, m.client, target, promotion.status, report.CheckedAt)
		report.PromotionQueries = &postgresIncidentPromotionResult{PromotionQueryImpact: impact}
		if impact.RetryAt != nil {
			retry := args
			retry.PromotionID, retry.Database = impact.PromotionID, target.DatabaseID
			report.PromotionQueries.RetryArguments = &retry
		}
	}
	return &guardedRead{value: report, check: func(ctx context.Context) error {
		if promotion.sourceID != "" {
			_, source, err := m.environmentAccess(ctx, args.Project, promotion.status.FromEnvironment, false, true)
			if err != nil {
				return err
			}
			if source.ID != promotion.sourceID || source.ProjectID != target.ProjectID {
				return invalid("environment_access_denied", "promotion source identity changed during incident inspection")
			}
		}
		current, err := boundTarget(ctx)
		if err != nil {
			return err
		}
		if current != target {
			return invalid("app_access_denied", "the app, environment or database binding changed during incident inspection")
		}
		if allowDependencies {
			app, err := m.requestApp(ctx, args.App)
			if err != nil {
				return err
			}
			if app.ID != target.AppID {
				return invalid("request_access_denied", "diagnostic app identity changed during incident inspection")
			}
		}
		return nil
	}}, nil
}

func postgresIncidentPressure(pressure *postgresdiagnosis.IncidentLivePressure, args postgresIncidentArgs, target postgresdiagnosis.IncidentTarget, canInspectSession bool) *postgresIncidentLivePressure {
	if pressure == nil {
		return nil
	}
	out := &postgresIncidentLivePressure{IncidentLivePressure: pressure}
	if pressure.LockFinding == nil {
		return out
	}
	out.LockFinding = &postgresIncidentLockFinding{IncidentLockFinding: pressure.LockFinding}
	callArgs := postgresIncidentFollowUpArgs{postgresIncidentArgs: postgresIncidentArgs{
		App: target.App, Project: args.Project, Environment: args.Environment, Database: target.DatabaseID,
	}}
	switch pressure.LockFinding.NextAction {
	case "collect_lock_details", "resample_lock_details":
		callArgs.Since, callArgs.LockDetails = args.Since, true
		out.LockFinding.FollowUp = &postgresIncidentCall{Tool: postgresIncidentTool, Arguments: callArgs}
	case "inspect_root_blocker":
		if canInspectSession && pressure.LockDetails != nil && len(pressure.LockDetails.RootBlockers) > 0 {
			pid := pressure.LockDetails.RootBlockers[0].PID
			for _, blocker := range pressure.LockDetails.Blockers {
				if blocker.PID == pid && blocker.Session.BackendStart != nil && !blocker.Session.BackendStart.IsZero() {
					callArgs.PID, callArgs.BackendStart = pid, blocker.Session.BackendStart
					out.LockFinding.FollowUp = &postgresIncidentCall{Tool: postgresSessionTool, Arguments: callArgs}
					break
				}
			}
		}
	}
	return out
}

func (m *management) readPostgresIncidentPromotion(ctx context.Context, args postgresIncidentArgs, target postgresdiagnosis.IncidentTarget) (postgresIncidentPromotion, error) {
	var out postgresIncidentPromotion
	_, destination, err := m.environmentAccess(ctx, args.Project, target.Scope, false, true)
	if err != nil {
		return out, err
	}
	if destination.ID != target.EnvironmentID || destination.ProjectID != target.ProjectID {
		return out, invalid("environment_access_denied", "promotion destination identity changed during incident inspection")
	}
	if args.PromotionID == postgresdiagnosis.LatestPromotion {
		out.status, out.unavailable = postgresdiagnosis.ResolveLatestPromotion(ctx, m.client, target, args.Project)
		if out.unavailable != nil {
			return out, nil
		}
	} else {
		out.status, err = m.client.GetProjectEnvironmentPromotionStatus(ctx, args.Project, target.Scope, args.PromotionID)
		if err != nil {
			return out, err
		}
		if out.status.PromotionID != args.PromotionID || out.status.ProjectSlug != args.Project || out.status.ToEnvironment != target.Scope {
			return out, invalid("invalid_response", "promotion identity did not match the selected project and destination")
		}
	}
	_, source, err := m.environmentAccess(ctx, args.Project, out.status.FromEnvironment, false, true)
	if err != nil {
		return out, err
	}
	if source.ProjectID != target.ProjectID {
		return out, invalid("environment_access_denied", "promotion source is outside the selected project")
	}
	out.sourceID = source.ID
	return out, nil
}

func (m *management) boundPostgresTarget(ctx context.Context, slug, project, environment, database string) (postgresdiagnosis.IncidentTarget, error) {
	return m.resolveBoundPostgresTarget(ctx, slug, project, environment, database, false)
}

func (m *management) resolveBoundPostgresTarget(ctx context.Context, slug, project, environment, database string, exactID bool) (postgresdiagnosis.IncidentTarget, error) {
	app, env, err := m.appEnvironment(ctx, slug, project, environment, false)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	if app.Slug != slug || !m.appIDAllowed(app.ID) || app.ID == "" {
		return postgresdiagnosis.IncidentTarget{}, invalid("app_access_denied", "app identity is outside consent")
	}
	id, err := m.findBoundDatabase(ctx, slug, project, environment, database, exactID)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	return postgresdiagnosis.IncidentTarget{App: slug, AppID: app.ID, Scope: normalizedScope(environment),
		ProjectID: env.ProjectID, EnvironmentID: env.ID, Organization: m.client.ProjectOrganization(), DatabaseID: id}, nil
}
