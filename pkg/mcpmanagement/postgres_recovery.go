package mcpmanagement

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"golang.org/x/sync/errgroup"
)

const listPostgresRecoveryTool = "gregale_list_postgres_recovery"

const (
	maxPostgresRecoveryApps      = 20
	maxPostgresRecoveryBindings  = 100
	maxPostgresRecoveryDatabases = 20
)

type postgresRecoveryListArgs struct {
	Project     string `json:"project" jsonschema:"Project slug"`
	Environment string `json:"environment" jsonschema:"Registered named environment"`
	App         string `json:"app,omitempty" jsonschema:"Optional filter to one consented workload slug"`
	MaxAge      string `json:"max_age,omitempty" jsonschema:"Maximum age of passing evidence, such as 24h or 7d (default 7d)"`
}

type postgresRecoveryList struct {
	Project             string                `json:"project"`
	ProjectID           string                `json:"project_id"`
	Environment         string                `json:"environment"`
	EnvironmentID       string                `json:"environment_id"`
	App                 string                `json:"app,omitempty"`
	EvaluatedAt         time.Time             `json:"evaluated_at"`
	MaxAgeSeconds       float64               `json:"max_age_seconds"`
	Status              string                `json:"status"`
	Code                string                `json:"code"`
	InventoryComplete   bool                  `json:"inventory_complete"`
	NeedsAttentionCount int                   `json:"needs_attention_count"`
	UnknownCount        int                   `json:"unknown_count"`
	Items               []postgresRecoveryRow `json:"items"`
}

type postgresRecoveryRow struct {
	DatabaseID          string                                `json:"database_id"`
	Name                string                                `json:"name"`
	Status              string                                `json:"status"`
	Code                string                                `json:"code"`
	NeedsAttention      bool                                  `json:"needs_attention"`
	LatestRunID         string                                `json:"latest_run_id,omitempty"`
	LastPassingAt       *time.Time                            `json:"last_passing_at,omitempty"`
	Action              *api.ManagedPostgresRecoveryAction    `json:"action,omitempty"`
	PortableBackup      *api.ManagedPostgresRecoveryBackup    `json:"portable_backup,omitempty"`
	BackupAlerts        []api.ManagedPostgresRecoveryAlert    `json:"backup_alerts,omitempty"`
	ScheduledEvidence   *api.ManagedPostgresRestoreDrillCheck `json:"scheduled_evidence,omitempty"`
	ScheduledGraceUntil *time.Time                            `json:"scheduled_grace_until,omitempty"`
	Bindings            []postgresRecoveryBinding             `json:"bindings"`
}

type postgresRecoveryBinding struct {
	App            string `json:"app"`
	AppID          string `json:"app_id"`
	Scope          string `json:"scope"`
	BindingID      string `json:"binding_id"`
	EnvironmentKey string `json:"environment_key"`
	State          string `json:"state"`
}

type postgresRecoveryLink struct {
	DatabaseID, Name string
	Binding          postgresRecoveryBinding
}

type postgresRecoveryInventory struct {
	ProjectID, EnvironmentID string
	Apps                     map[string]string
	Links                    []postgresRecoveryLink
	Complete                 bool
}

func (m *management) listPostgresRecovery(ctx context.Context, args postgresRecoveryListArgs) (any, error) {
	maxAge := api.ManagedPostgresRecoveryDefaultMaxAge
	if args.MaxAge != "" {
		var err error
		maxAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(args.MaxAge)
		if err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
	}
	inventory, err := m.postgresRecoveryInventory(ctx, args)
	if err != nil {
		return nil, err
	}
	rows := make(map[string]*postgresRecoveryRow)
	for _, link := range inventory.Links {
		row := rows[link.DatabaseID]
		if row == nil {
			row = &postgresRecoveryRow{DatabaseID: link.DatabaseID, Name: link.Name}
			rows[link.DatabaseID] = row
		}
		row.Bindings = append(row.Bindings, link.Binding)
	}

	organization := m.client.ProjectOrganization()
	var reads errgroup.Group
	reads.SetLimit(4)
	for i, id := range slices.Sorted(maps.Keys(rows)) {
		row := rows[id]
		row.Status, row.Code = "unknown", "postgres_recovery_scope_limit"
		if i >= maxPostgresRecoveryDatabases {
			continue
		}
		reads.Go(func() error {
			brief, err := m.client.GetManagedPostgresRecoveryStatus(ctx, organization, id, maxAge)
			if err != nil || brief.Database.Name != row.Name || brief.Database.Status == "" {
				row.Status, row.Code = "unknown", "postgres_recovery_evidence_unavailable"
				return err
			}
			item := brief.Database
			row.Status, row.Code, row.NeedsAttention = item.Status, item.Code, item.NeedsAttention
			row.Action = managedpostgres.RecoveryAction(item, organization)
			row.PortableBackup = item.PortableBackup
			row.ScheduledEvidence, row.ScheduledGraceUntil = item.ScheduledEvidence, item.ScheduledGraceUntil
			for _, alert := range item.Alerts {
				if alert.ArchiveID != "" {
					row.BackupAlerts = append(row.BackupAlerts, alert)
				}
			}
			evidence := item.EffectiveEvidence()
			if attempt := evidence.LatestAttempt; attempt != nil {
				row.LatestRunID = attempt.RunID
			}
			if pass := evidence.LastSuccess; pass != nil {
				row.LastPassingAt = pass.CheckedAt
			}
			return nil
		})
	}
	_ = reads.Wait()

	result := postgresRecoveryList{
		Project: args.Project, ProjectID: inventory.ProjectID, Environment: args.Environment, EnvironmentID: inventory.EnvironmentID,
		App: args.App, EvaluatedAt: time.Now().UTC(), MaxAgeSeconds: maxAge.Seconds(), InventoryComplete: inventory.Complete,
		Items: make([]postgresRecoveryRow, 0, len(rows)),
	}
	applicable := false
	for _, row := range rows {
		if row.NeedsAttention {
			result.NeedsAttentionCount++
		}
		if row.Status == "unknown" || row.Code == "restore_drill_evidence_unavailable" {
			result.UnknownCount++
		}
		applicable = applicable || row.Status != "not_applicable"
		result.Items = append(result.Items, *row)
	}
	slices.SortFunc(result.Items, func(a, b postgresRecoveryRow) int {
		if a.NeedsAttention != b.NeedsAttention {
			if a.NeedsAttention {
				return -1
			}
			return 1
		}
		if (a.Status == "unknown") != (b.Status == "unknown") {
			if a.Status == "unknown" {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.DatabaseID, b.DatabaseID))
	})
	switch {
	case !inventory.Complete:
		result.Status, result.Code = "unknown", "postgres_recovery_inventory_incomplete"
	case result.UnknownCount > 0:
		result.Status, result.Code = "unknown", "postgres_recovery_evidence_incomplete"
	case !applicable:
		result.Status, result.Code = "not_applicable", "postgres_recovery_no_applicable_databases"
	case result.NeedsAttentionCount > 0:
		result.Status, result.Code = "attention", "postgres_recovery_needs_attention"
	default:
		result.Status, result.Code = "ready", "postgres_recovery_checked"
	}

	return &guardedRead{value: result, check: func(ctx context.Context) error {
		current, err := m.postgresRecoveryInventory(ctx, args)
		if err != nil {
			return err
		}
		if current.ProjectID != inventory.ProjectID || current.EnvironmentID != inventory.EnvironmentID ||
			current.Complete != inventory.Complete || !maps.Equal(current.Apps, inventory.Apps) ||
			!slices.Equal(current.Links, inventory.Links) || m.client.ProjectOrganization() != organization {
			return invalid("app_access_denied", "the project, environment or database bindings changed while reading recovery")
		}
		return nil
	}}, nil
}

func (m *management) postgresRecoveryInventory(ctx context.Context, args postgresRecoveryListArgs) (postgresRecoveryInventory, error) {
	var out postgresRecoveryInventory
	if args.App != "" && validateSegment(args.App, "app") != nil {
		return out, invalid("invalid_argument", "app must be a valid workload slug")
	}
	project, env, err := m.environmentAccess(ctx, args.Project, args.Environment, false, false)
	if err != nil {
		return out, err
	}
	grant := map[string]string(nil)
	if m.opts.Environments != nil {
		grant = m.opts.Environments.Named[args.Project+"/"+args.Environment].Apps
	}
	selected := make(map[string]bool)
	for _, workload := range project.Workloads {
		slug := workload.Slug
		if args.App != "" && slug != args.App || m.opts.Environments != nil && grant[slug] == "" ||
			m.opts.AllowedApps != nil && m.opts.AllowedApps[slug] == "" {
			continue
		}
		if validateSegment(slug, "app") != nil {
			return out, invalid("invalid_response", "invalid workload identity")
		}
		selected[slug] = true
	}
	if args.App != "" && !selected[args.App] {
		return out, invalid("app_access_denied", "app is outside the selected environment consent")
	}
	out = postgresRecoveryInventory{ProjectID: project.ID, EnvironmentID: env.ID, Apps: make(map[string]string), Complete: true}
	apps := slices.Sorted(maps.Keys(selected))
	if len(apps) > maxPostgresRecoveryApps {
		out.Complete = false
		apps = apps[:maxPostgresRecoveryApps]
	}
	seen := make(map[string]bool)
	for _, slug := range apps {
		if len(out.Links) >= maxPostgresRecoveryBindings {
			out.Complete = false
			break
		}
		app, err := m.client.GetAppInEnvironment(ctx, slug, args.Environment)
		if err != nil {
			out.Complete = false
			continue
		}
		if app.Slug != slug || app.ID == "" || app.ProjectID != "" && app.ProjectID != project.ID ||
			m.opts.Environments != nil && grant[slug] != app.ID ||
			m.opts.AllowedApps != nil && m.opts.AllowedApps[slug] != app.ID {
			return out, invalid("app_access_denied", "workload identity changed or is outside consent")
		}
		out.Apps[slug] = app.ID
		limit := min(api.AppResourceInventoryMaxPage, maxPostgresRecoveryBindings-len(out.Links))
		page, err := m.client.GetAppResourceInventory(ctx, slug, "databases", args.Environment, limit, 0)
		if err != nil {
			out.Complete = false
			continue
		}
		if !validResourcePage(page, app.ID, project.ID, env.ID, args.Environment, "databases", limit, 0) {
			return out, invalid("invalid_response", "database inventory does not match the selected workload or scope")
		}
		for _, item := range page.Items {
			b := item.Binding
			if seen[b.ID] {
				return out, invalid("invalid_response", "database inventory repeated a binding identity")
			}
			seen[b.ID] = true
			out.Links = append(out.Links, postgresRecoveryLink{DatabaseID: item.ID, Name: item.Name, Binding: postgresRecoveryBinding{
				App: slug, AppID: app.ID, Scope: b.Scope, BindingID: b.ID, EnvironmentKey: b.EnvironmentKey, State: b.State,
			}})
		}
		out.Complete = out.Complete && !page.HasMore
	}
	slices.SortFunc(out.Links, func(a, b postgresRecoveryLink) int {
		return cmp.Or(cmp.Compare(a.DatabaseID, b.DatabaseID), cmp.Compare(a.Binding.App, b.Binding.App), cmp.Compare(a.Binding.BindingID, b.Binding.BindingID))
	})
	return out, nil
}
