package apidserver

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) managedPostgresRecoveryInbox(r *http.Request, log *slog.Logger, acct state.Account, organization, path string) *dashboard.ManagedPostgresRecoveryInbox {
	if s.capGate != nil && !s.capGate.Enabled("postgres-restore", flagSubject(r, acct)) {
		return nil
	}
	ctx := r.Context()
	// Account IDs can also be the storage namespace of older shared databases.
	// Both dashboard entry points resolve ownership before reading the report.
	if managedpostgres.Organization(ctx) == "" {
		return &dashboard.ManagedPostgresRecoveryInbox{Unavailable: true}
	}
	report, err := s.managedPostgres.ReadRecoveryReport(s.postgresRecoveryReadContext(r.Context(), r, acct), acct.ID, api.ManagedPostgresRecoveryDefaultMaxAge)
	if err != nil {
		log.Warn("dashboard: read PostgreSQL recovery status", "account_id", acct.ID, "err", err)
		return &dashboard.ManagedPostgresRecoveryInbox{Unavailable: true}
	}
	inbox := &dashboard.ManagedPostgresRecoveryInbox{
		Report: report, Path: path,
		HasPortableBackups: slices.ContainsFunc(report.Items, func(item api.ManagedPostgresRecoveryItem) bool { return item.PortableBackup != nil }),
	}
	if organization != "" && len(report.Items) > 0 {
		inbox.Bindings = s.dashboardRecoveryBindings(ctx, log, acct.ID, report)
	}
	requested := r.URL.Query().Get("recovery")
	if requested == "" {
		return inbox
	}
	for i := range report.Items {
		item := &report.Items[i]
		if item.DatabaseID != requested {
			continue
		}
		inbox.Selected = item
		inbox.AppRehearsals = s.dashboardRecentPostgresAppRehearsals(r, acct, item.DatabaseID)
		attachPostgresBackupAlertActions(item.Alerts, item.DatabaseID, organization)
		if action := item.PortableBackup.ReadOnlyAction(item.DatabaseID, organization); action != nil {
			inbox.BackupFollowUp = strings.Join(action.CommandArgs, " ")
		}
		if action := managedpostgres.RecoveryAction(*item, organization); action != nil {
			inbox.FollowUp = strings.Join(action.CommandArgs, " ")
		}
		return inbox
	}
	inbox.BriefUnavailable = true
	return inbox
}

func (s *server) dashboardRecoveryBindings(ctx context.Context, log *slog.Logger, accountID string, report api.ManagedPostgresRecoveryReport) map[string]dashboard.ManagedPostgresRecoveryBindings {
	rows := make(map[string]dashboard.ManagedPostgresRecoveryBindings, len(report.Items))
	for _, item := range report.Items {
		rows[item.DatabaseID] = dashboard.ManagedPostgresRecoveryBindings{Unavailable: true}
	}
	apps, ok := s.store.(state.OrgAppLister)
	if !ok || s.managedPostgresBindings == nil {
		return rows
	}
	orgID := managedpostgres.Organization(ctx)
	appList, err := apps.ListAppsByOrg(ctx, orgID)
	if err != nil {
		log.Warn("dashboard: read PostgreSQL recovery apps", "err", err)
		return rows
	}
	appNames := make(map[string]string, len(appList))
	for _, app := range appList {
		if app.OrgID == orgID && app.Status != state.AppDeleted {
			appNames[app.ID] = app.Slug
		}
	}

	databases, err := s.managedPostgres.List(ctx, accountID)
	if err != nil {
		log.Warn("dashboard: read PostgreSQL recovery database catalog", "err", err)
		return rows
	}
	for _, db := range databases {
		if _, reported := rows[db.ID]; !reported || db.OrgID != orgID {
			continue
		}
		// Legacy company databases can share the creator's storage namespace.
		bindings, err := s.managedPostgresBindings.List(ctx, db.AccountID, db.ID)
		if err != nil {
			log.Warn("dashboard: read PostgreSQL recovery bindings", "database_id", db.ID, "err", err)
			continue
		}
		var locations []dashboard.ManagedPostgresRecoveryLocation
		seen := make(map[dashboard.ManagedPostgresRecoveryLocation]bool)
		for _, binding := range bindings {
			app := appNames[binding.AppID]
			if app == "" || binding.DatabaseID != db.ID || binding.DatabaseNamespace() != db.AccountID {
				continue
			}
			location := dashboard.ManagedPostgresRecoveryLocation{App: app, Scope: binding.Scope}
			if !seen[location] {
				seen[location] = true
				locations = append(locations, location)
			}
		}
		slices.SortFunc(locations, func(a, b dashboard.ManagedPostgresRecoveryLocation) int {
			return cmp.Or(cmp.Compare(a.App, b.App), cmp.Compare(a.Scope, b.Scope))
		})
		rows[db.ID] = dashboard.ManagedPostgresRecoveryBindings{Locations: locations}
	}
	return rows
}

func (s *server) dashboardRecentPostgresAppRehearsals(r *http.Request, acct state.Account, databaseID string) []api.PostgresAppRehearsal {
	store, storeOK := s.store.(appRehearsalStore)
	history, historyOK := s.store.(state.PostgresAppRehearsalHistoryStore)
	ctx := r.Context()
	orgID := managedpostgres.Organization(ctx)
	if !storeOK || !historyOK || orgID == "" {
		return nil
	}
	copies, err := history.RecentPostgresAppRehearsals(ctx, acct.ID, orgID, databaseID)
	if err != nil {
		return nil
	}
	reports := make([]api.PostgresAppRehearsal, 0, len(copies))
	for _, app := range copies {
		if !state.IsPostgresAppRehearsal(app) {
			continue
		}
		parent, err := s.store.AppByID(ctx, app.Manifest.APISandboxReplay.ParentAppID)
		if err != nil || parent.OrgID != orgID || parent.AccountID != acct.ID || !dashboardAppOwner(r, &acct, parent) {
			continue
		}
		id, err := uuid.Parse(strings.TrimPrefix(app.Slug, api.APISandboxSlugPrefix))
		if err != nil {
			continue
		}
		if receipt, err := s.readPostgresAppRehearsal(ctx, store, parent, app, id.String()); err == nil {
			reports = append(reports, receipt)
		}
	}
	return reports
}
