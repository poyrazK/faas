package mcpmanagement

import (
	"context"
	"sort"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const environmentPromotionStatusTool = "gregale_get_environment_promotion"

type environmentArgs struct {
	Project     string `json:"project" jsonschema:"Gregale project slug"`
	Environment string `json:"environment" jsonschema:"Registered named environment, such as staging or production"`
}

type environmentPromotionArgs struct {
	Project     string `json:"project" jsonschema:"Gregale project slug"`
	Environment string `json:"environment" jsonschema:"Target named environment"`
	PromotionID string `json:"promotion_id" jsonschema:"Exact durable environment promotion ID"`
}

func registerEnvironments(s *mcp.Server, m *management) {
	register(s, m, "gregale_list_environments", "List consented project environments and whether this connection can write each. Named access pins existing project, environment and workload identities.", m.listEnvironments)
	register(s, m, "gregale_get_environment", "Inspect non-secret release inventory in one named project environment. Only consented workloads are returned; this is release state, not health evidence.", m.getEnvironment)
	register(s, m, "gregale_get_release_review", "Read a copied Changes since last activation review link. Uses its saved workspace, activation, cutoff and filter. Returns recorded changes, net counts, and evidence coverage. Requires project environment and workload read access. If config_details_truncated is set, pass a workload slug to request that workload’s keys. Continue events with next_arguments.", m.getReleaseReview)
	register(s, m, environmentPromotionStatusTool, "Inspect a durable environment promotion and rollback, including schema and writer guidance for polling the same promotion or reviewing evidence. PostgreSQL read access and workload consent control detailed evidence. Requires consent for the source, target, and every project workload.", m.getEnvironmentPromotion)
	register(s, m, "gregale_plan_environment_promotion", "Review an exact source-to-target environment release promotion using immutable artifacts and target configuration. With PostgreSQL read access, includes advisory restore-drill evidence for consented bindings. Supply postgres_schema_baselines to require a reviewed destination schema manifest or postgres_writer_evidence to require a reviewed staged writer rehearsal. Gregale still enforces qualification and protected-environment approval.", m.planEnvironmentPromotion)
	register(s, m, "gregale_plan_environment_rollback", "Review rollback of one exact environment promotion to its captured predecessor. Gregale checks that target releases have not changed.", m.planEnvironmentRollback)
	if m.opts.AllowWrites {
		registerTool(s, m, applyEnvironmentPromotionTool, "Apply an unexpired environment promotion plan with a stable retry key. Changes target traffic and can incur costs. Protected targets return approval_pending with a human review_url. Ask the human to review in Gregale, then retry this same plan_id at the returned interval; approval credentials stay private.", false, m.applyEnvironmentPromotion)
		registerTool(s, m, "gregale_apply_environment_rollback", "Apply a reviewed environment rollback using a stable retry key and Gregale's captured-release guards. Changes target traffic.", false, m.applyEnvironmentRollback)
	}
}

func (m *management) listEnvironments(ctx context.Context, _ noArgs) (any, error) {
	grants := []EnvironmentGrant{}
	if m.opts.Environments != nil {
		for _, g := range m.opts.Environments.Named {
			if _, _, err := m.environmentAccess(ctx, g.Project, g.Environment, false, false); err != nil {
				return nil, err
			}
			g.Write = g.Write && m.opts.AllowWrites
			grants = append(grants, g)
		}
	} else {
		var err error
		grants, err = discoverEnvironments(ctx, m.client, m.opts.Org)
		if err != nil {
			return nil, err
		}
		for i := range grants {
			grants[i].Write = m.opts.AllowWrites
		}
	}
	sort.Slice(grants, func(i, j int) bool {
		return grants[i].Project+"/"+grants[i].Environment < grants[j].Project+"/"+grants[j].Environment
	})
	return map[string]any{"items": grants, "default_write": m.opts.AllowWrites && (m.opts.Environments == nil || m.opts.Environments.DefaultWrite)}, nil
}

func (m *management) getEnvironment(ctx context.Context, args environmentArgs) (any, error) {
	p, e, err := m.environmentAccess(ctx, args.Project, args.Environment, false, false)
	if err != nil {
		return nil, err
	}
	releases, err := m.client.GetProjectEnvironmentReleases(ctx, args.Project, args.Environment)
	if err != nil {
		return nil, err
	}
	if releases.ProjectSlug != args.Project || releases.Environment != args.Environment {
		return nil, invalid("invalid_response", "release inventory environment mismatch")
	}
	items := []api.ProjectEnvironmentReleaseWorkloadResponse{}
	for _, w := range releases.Workloads {
		member := false
		for _, a := range p.Workloads {
			member = member || a.Slug == w.WorkloadSlug
		}
		if !member {
			return nil, invalid("invalid_response", "release inventory workload mismatch")
		}
		if m.opts.AllowedApps != nil && m.opts.AllowedApps[w.WorkloadSlug] == "" {
			continue
		}
		if m.opts.Environments != nil && m.opts.Environments.Named[args.Project+"/"+args.Environment].Apps[w.WorkloadSlug] == "" {
			continue
		}
		a, err := m.client.GetApp(ctx, w.WorkloadSlug)
		if err != nil {
			return nil, err
		}
		if !m.appIDAllowed(a.ID) || (m.opts.Environments != nil && m.opts.Environments.Named[args.Project+"/"+args.Environment].Apps[w.WorkloadSlug] != a.ID) {
			return nil, invalid("app_access_denied", "workload identity changed; reconnect")
		}
		items = append(items, w)
	}
	return map[string]any{"project": p.Slug, "project_id": p.ID, "environment": e.Slug, "environment_id": e.ID, "protected": e.Protected, "workloads": items}, nil
}

func (m *management) getEnvironmentPromotion(ctx context.Context, args environmentPromotionArgs) (any, error) {
	status, err := m.loadEnvironmentPromotionStatus(ctx, args)
	if err != nil {
		return nil, err
	}
	return m.environmentPromotionWithPostgresStatus(ctx, args, status), nil
}

func (m *management) loadEnvironmentPromotionStatus(ctx context.Context, args environmentPromotionArgs) (api.ProjectEnvironmentPromotionStatusResponse, error) {
	var status api.ProjectEnvironmentPromotionStatusResponse
	if validateSegment(args.PromotionID, "promotion_id") != nil {
		return status, invalid("invalid_argument", "invalid promotion ID")
	}
	_, initialTarget, err := m.environmentAccess(ctx, args.Project, args.Environment, false, true)
	if err != nil {
		return status, err
	}
	status, err = m.client.GetProjectEnvironmentPromotionStatus(ctx, args.Project, args.Environment, args.PromotionID)
	if err != nil {
		return status, err
	}
	if status.PromotionID != args.PromotionID || status.ProjectSlug != args.Project || status.ToEnvironment != args.Environment {
		return status, invalid("invalid_response", "promotion identity mismatch")
	}
	sourceProject, source, err := m.environmentAccess(ctx, args.Project, status.FromEnvironment, false, true)
	if err != nil {
		return status, err
	}
	// Recheck destination identity after loading history.
	targetProject, target, err := m.environmentAccess(ctx, args.Project, args.Environment, false, true)
	if err != nil {
		return status, err
	}
	canReadPostgres := m.hasCapability(api.ScopeManagedPostgresRead) || m.hasCapability(api.ScopeAdmin)
	if receipt := status.BackupReceipt; receipt != nil {
		bindings := make([][]api.ProjectPromotionRecoveryBinding, 0, len(receipt.Databases))
		for _, row := range receipt.Databases {
			bindings = append(bindings, row.Bindings)
		}
		if receipt.EnvironmentID != target.ID || !receipt.Valid() ||
			!canReadPostgres ||
			!m.promotionPostgresBindingsConsented(args.Project, args.Environment, bindings) {
			status.BackupReceipt = nil
		}
	}
	if capture := status.PostgresQueryCapture; capture != nil &&
		(m.opts.AllowedApps != nil || !m.hasCapability(api.ScopeManagedPostgresRead) || capture.EnvironmentID != target.ID) {
		status.PostgresQueryCapture = nil
	}
	if receipt := status.WriterReceipt; receipt != nil &&
		(!canReadPostgres ||
			initialTarget.ID != target.ID || initialTarget.ProjectID != target.ProjectID || source.ProjectID != target.ProjectID ||
			!promotionWriterWorkloadConsented(receipt, sourceProject, targetProject)) {
		status.WriterReceipt = nil
	}
	if receipt := status.SchemaReceipt; receipt != nil && !canReadPostgres {
		receipt.Admission.Verdict.Databases = []api.ProjectPromotionPostgresSchemaRow{}
		if receipt.Dispatch != nil {
			receipt.Dispatch.Verdict.Databases = []api.ProjectPromotionPostgresSchemaRow{}
		}
	}
	return status, nil
}
