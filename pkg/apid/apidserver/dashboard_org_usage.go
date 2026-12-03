package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/costbreakdown"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/state"
)

// orgUsageSuffix ends the /dashboard/orgs/{slug}/usage path.
const orgUsageSuffix = "/usage"

// renderOrgUsage renders /dashboard/orgs/{slug}/usage: the month's attributed
// usage cost by project for every member, and by creator and deployer for
// owners, admins and billing members (ADR-20261203075738). A non-member and a
// personal organization get the standard 404.
func (s *server) renderOrgUsage(w http.ResponseWriter, r *http.Request, log *slog.Logger, acct state.Account, slug string) {
	org, err := s.store.OrgBySlug(r.Context(), slug)
	if errors.Is(err, state.ErrNotFound) || (err == nil && org.Personal) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		renderProblem(w, log, err)
		return
	}
	role, err := resolveCallerRole(r.Context(), s.store, org.ID, acct.ID)
	if errors.Is(err, state.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		renderProblem(w, log, err)
		return
	}
	now := time.Now().UTC()
	data := dashboard.OrgUsageData{OrgSlug: org.Slug, OrgName: org.Name, Month: now.Format("2006-01"),
		ShowMembers: authz.Can(role, authz.OrgActionViewMemberUsage)}
	// An organization that does not own its resources has no usage of its
	// own: reading it would show $0 while its members pay for the apps.
	data.BilledToMembers = !org.ResourceOwnershipEnabled
	if data.BilledToMembers {
		data.ShowMembers = false
	} else if err := s.fillOrgUsage(r.Context(), org, now, &data); err != nil {
		log.Warn("dashboard renderOrgUsage", "org_id", org.ID, "err", err)
		data.Error = "the usage report is unavailable; try again shortly"
	}
	page := dashboard.Page{Title: org.Name + " usage", Body: "org_usage", Account: dashboardAccountView(acct, 0), Data: data}
	if err := dashboard.Render(w, log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, log, err)
	}
}

// fillOrgUsage reads the organization's report for the month and adds a
// section per grouping the caller may see.
func (s *server) fillOrgUsage(ctx context.Context, org state.Org, now time.Time, data *dashboard.OrgUsageData) error {
	target, err := state.BillingResourceAccount(ctx, s.store, org.ID)
	if err != nil {
		return err
	}
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	report, err := billing.ReadFinancialCosts(ctx, s.store, target.ID, start, now)
	if err != nil {
		return err
	}
	data.KnownUsage = dashboardMoney(report.KnownUsageMillicents)
	groupings := []struct{ by, title string }{{api.FinancialCostsByProject, "By project"}}
	if data.ShowMembers {
		groupings = append(groupings,
			struct{ by, title string }{api.FinancialCostsByCreator, "By who created the app"},
			struct{ by, title string }{api.FinancialCostsByDeployer, "By who deployed what ran"})
	}
	for _, g := range groupings {
		breakdown, err := costbreakdown.Build(ctx, s.store, report, g.by)
		if err != nil {
			return err
		}
		data.Sections = append(data.Sections, dashboard.OrgUsageSection{Title: g.title, Rows: orgUsageRows(breakdown, report.KnownUsageMillicents)})
	}
	return nil
}

func orgUsageRows(breakdown *api.FinancialCostBreakdown, known int64) []dashboard.OrgUsageRow {
	rows := make([]dashboard.OrgUsageRow, 0, len(breakdown.Groups))
	for _, group := range breakdown.Groups {
		name := group.Name
		if group.Kind == api.FinancialCostGroupAutomation {
			name = strings.TrimSpace(name + " deploys")
		}
		share := "—"
		if known > 0 {
			share = fmt.Sprintf("%d%%", (group.NetMillicents*100+known/2)/known)
		}
		rows = append(rows, dashboard.OrgUsageRow{Name: name, Kind: group.Kind, NetCost: dashboardMoney(group.NetMillicents), Share: share})
	}
	return rows
}
