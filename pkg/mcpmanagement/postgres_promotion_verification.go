package mcpmanagement

import (
	"context"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const postgresPromotionVerificationTool = "gregale_get_postgres_promotion_verification"

type postgresPromotionVerificationArgs struct {
	Project             string `json:"project" jsonschema:"Project slug"`
	Environment         string `json:"environment" jsonschema:"Named destination environment"`
	PromotionID         string `json:"promotion_id" jsonschema:"Exact promotion UUID"`
	MinSlowdownPercent  *int   `json:"min_slowdown_percent,omitempty" jsonschema:"Minimum slowdown percent between 20 and 10000 (default 30)"`
	MinAddedMSPerMinute *int   `json:"min_added_ms_per_minute,omitempty" jsonschema:"Minimum added execution milliseconds per minute between 1 and 1000000000 (default 1000)"`
	Explain             bool   `json:"explain,omitempty" jsonschema:"Return sample coverage and up to five matching queries ranked by added execution time"`
}

func registerPostgresPromotionVerification(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) && m.opts.AllowedApps == nil {
		register(s, m, postgresPromotionVerificationTool, "Check the query performance budget for an exact promotion using its saved PostgreSQL comparison. Set explain to see the database-wide query evidence behind the verdict. Requires account-wide PostgreSQL read access and source and destination consent. Read-only; returns pending with retry guidance while evidence is collected.", m.getPostgresPromotionVerification)
	}
}

func (m *management) getPostgresPromotionVerification(ctx context.Context, args postgresPromotionVerificationArgs) (any, error) {
	id, err := uuid.Parse(args.PromotionID)
	if err != nil || id == uuid.Nil {
		return nil, invalid("invalid_argument", "provide an exact promotion UUID")
	}
	thresholds, problem := api.DefaultPostgresPromotionQueryAlertThresholds().WithOverrides(args.MinSlowdownPercent, args.MinAddedMSPerMinute)
	if problem != nil {
		return nil, invalid("invalid_argument", problem.Detail)
	}
	if m.opts.AllowedApps != nil {
		return nil, invalid("app_access_denied", "promotion verification requires account-wide PostgreSQL read access")
	}
	project, dest, err := m.environmentAccess(ctx, args.Project, args.Environment, false, true)
	if err != nil {
		return nil, err
	}
	getVerification := m.client.GetPostgresPromotionVerification
	if args.Explain {
		getVerification = m.client.ExplainPostgresPromotionVerification
	}
	report, err := getVerification(ctx, args.Project, args.Environment, id.String(), thresholds)
	if err != nil {
		return nil, err
	}
	if report.PromotionID != id.String() || report.Project != project.Slug || report.ProjectID != project.ID ||
		report.Environment != dest.Slug || report.EnvironmentID != dest.ID || report.Thresholds != thresholds {
		return nil, invalid("invalid_response", "verification response did not match the selected promotion and thresholds")
	}
	return m.guardPostgresPromotionEvidence(ctx, project, dest, report.FromEnvironment, report)
}

func (m *management) guardPostgresPromotionEvidence(ctx context.Context, project api.ProjectResponse, dest api.ProjectEnvironmentResponse, from string, report any) (*guardedRead, error) {
	_, source, err := m.environmentAccess(ctx, project.Slug, from, false, true)
	if err != nil {
		return nil, err
	}
	if source.ProjectID != project.ID {
		return nil, invalid("environment_access_denied", "promotion source is outside the selected project")
	}
	return &guardedRead{value: report, check: func(ctx context.Context) error {
		for _, env := range []api.ProjectEnvironmentResponse{source, dest} {
			_, current, err := m.environmentAccess(ctx, project.Slug, env.Slug, false, true)
			if err != nil {
				return err
			}
			if current.ID != env.ID || current.ProjectID != project.ID {
				return invalid("environment_access_denied", "promotion environment identity changed during evidence inspection")
			}
		}
		return nil
	}}, nil
}
