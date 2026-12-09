package mcpmanagement

import (
	"context"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const postgresPromotionTimelineTool = api.PostgresPromotionTimelineTool

type postgresPromotionTimelineArgs = api.PostgresPromotionTimelineArguments

func registerPostgresPromotionTimeline(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) && m.opts.AllowedApps == nil {
		register(s, m, postgresPromotionTimelineTool, "Read the chronological events and evidence coverage for an exact PostgreSQL promotion. Includes saved comparison windows, database-wide compute starts and retained SQLSTATE counts. Timing overlap is an investigation lead. Requires account-wide PostgreSQL read access and consent for both promotion environments.", m.getPostgresPromotionTimeline)
	}
}

func (m *management) getPostgresPromotionTimeline(ctx context.Context, args postgresPromotionTimelineArgs) (any, error) {
	id, err := uuid.Parse(args.PromotionID)
	if err != nil || id == uuid.Nil {
		return nil, invalid("invalid_argument", "provide an exact promotion UUID")
	}
	if m.opts.AllowedApps != nil {
		return nil, invalid("app_access_denied", "the promotion timeline requires account-wide PostgreSQL read access")
	}
	project, dest, err := m.environmentAccess(ctx, args.Project, args.Environment, false, true)
	if err != nil {
		return nil, err
	}
	read := m.client.GetPostgresPromotionTimeline
	if args.ByBinding {
		read = m.client.GetPostgresPromotionTimelineByBinding
	}
	var report api.PostgresPromotionTimeline
	if args.Saved {
		report, err = m.client.GetSavedPostgresPromotionTimeline(ctx, args.Project, args.Environment, id.String(), args.ByBinding)
	} else {
		report, err = read(ctx, args.Project, args.Environment, id.String())
	}
	if err != nil {
		return nil, err
	}
	if report.PromotionID != id.String() || report.Project != project.Slug || report.ProjectID != project.ID ||
		report.Environment != dest.Slug || report.EnvironmentID != dest.ID {
		return nil, invalid("invalid_response", "timeline did not match the selected promotion and destination")
	}
	return m.guardPostgresPromotionEvidence(ctx, project, dest, report.FromEnvironment, report)
}
