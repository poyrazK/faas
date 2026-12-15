package apidserver

import (
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/state"
)

// obsCapacity handles GET /v1/admin/obs/capacity. The store projection is
// already aggregate-shaped for node capacity; this handler adds a bounded
// profile roll-up without exposing raw app or instance rows.
func (s *server) obsCapacity(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if allowed, prob := s.adminAllows(acct); !allowed {
		api.WriteProblem(w, prob)
		return
	}
	snapshot, err := s.store.OperatorCapacity(r.Context())
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not aggregate fleet capacity"))
		return
	}
	profiles, err := s.store.OperatorCapacityProfiles(r.Context())
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not aggregate resource profiles"))
		return
	}
	protection, err := s.store.ServiceCapacityProtection(r.Context())
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read service recovery capacity"))
		return
	}
	response := api.ObsCapacityResponse{
		GeneratedAt:       time.Now().UTC(),
		ServiceProtection: protection,
		Summary: api.ObsCapacitySummary{
			TotalNodes:       len(snapshot.Nodes),
			AppsTotal:        snapshot.AppsTotal,
			TenantsTotal:     snapshot.TenantsTotal,
			UnplacedApps:     snapshot.UnplacedApps,
			ResourceProfiles: profiles,
		},
		Nodes: make([]api.ObsCapacityNode, 0, len(snapshot.Nodes)),
	}
	for _, node := range snapshot.Nodes {
		row := api.ObsCapacityNode{
			ID:                   node.ID,
			Name:                 node.Name,
			Active:               node.Active,
			VPCPUs:               node.VPCPUs,
			VCPUBudget:           node.VCPUBudget,
			MemMB:                node.MemMB,
			AdmissionCeilingMB:   node.AdmissionCeilingMB,
			InstancesLive:        node.InstancesLive,
			InstancesRunning:     node.InstancesRunning,
			InstancesWaking:      node.InstancesWaking,
			InstancesColdBooting: node.InstancesColdBooting,
			RAMUsedMB:            node.RAMUsedMB,
			AdmissionMarginMB:    int64(node.AdmissionCeilingMB) - node.RAMUsedMB,
			AppsCount:            node.AppsCount,
			TenantsCount:         node.TenantsCount,
		}
		response.Nodes = append(response.Nodes, row)
		if node.Active {
			response.Summary.ActiveNodes++
		} else {
			response.Summary.InactiveNodes++
		}
		response.Summary.TotalVCPUs += int64(node.VPCPUs)
		response.Summary.TotalVCPUBudget += int64(node.VCPUBudget)
		response.Summary.TotalMemMB += int64(node.MemMB)
		response.Summary.TotalAdmissionCeilingMB += int64(node.AdmissionCeilingMB)
		response.Summary.RAMUsedMB += node.RAMUsedMB
		response.Summary.InstancesLive += node.InstancesLive
		response.Summary.InstancesRunning += node.InstancesRunning
		response.Summary.InstancesWaking += node.InstancesWaking
		response.Summary.InstancesColdBooting += node.InstancesColdBooting
	}
	response.Summary.AdmissionMarginMB =
		response.Summary.TotalAdmissionCeilingMB - response.Summary.RAMUsedMB
	writeJSON(w, http.StatusOK, response)
}

// obsTenant360 handles GET /v1/admin/obs/tenants/{id}/360. It composes the
// existing safe tenant projection with one month of aggregate usage and a
// bounded invoice/credit summary. No raw secrets, invoice URLs, or usage
// minute rows cross this boundary.
func (s *server) obsTenant360(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if allowed, prob := s.adminAllows(acct); !allowed {
		api.WriteProblem(w, prob)
		return
	}
	targetID := r.PathValue("id")
	if _, err := uuid.Parse(targetID); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad account id", "expected UUID"))
		return
	}
	monthText := r.URL.Query().Get("month")
	if monthText == "" {
		monthText = time.Now().UTC().Format("2006-01")
	}
	month, err := time.Parse("2006-01", monthText)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad month", "expected YYYY-MM"))
		return
	}
	includePII, _ := strconv.ParseBool(r.URL.Query().Get("include_pii"))
	if includePII {
		emitPIIAccessed(r, s, acct, "tenants/"+targetID+"/360")
	}
	target, err := s.store.AccountByID(r.Context(), targetID)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Account not found", err.Error()))
		return
	}

	detail, err := buildTenantDetail(r.Context(), s.store, target, includePII)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load tenant detail"))
		return
	}
	usage, err := projectObsTenantUsage(r, s.store, target, month, monthText)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load tenant usage"))
		return
	}
	billing, err := projectObsTenantBilling(r, s.store, s.billingProvider, target, month)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load tenant billing"))
		return
	}
	writeJSON(w, http.StatusOK, api.ObsTenant360Response{
		Account:   detail.Account,
		Apps:      detail.Apps,
		Orgs:      detail.Orgs,
		APIKeys:   detail.APIKeys,
		Sessions:  detail.Sessions,
		Usage:     usage,
		Billing:   billing,
		Diagnosis: s.buildTenantDiagnosis(r.Context(), target, billing),
	})
}

func projectObsTenantUsage(r *http.Request, st state.Store, acct state.Account, month time.Time, monthText string) (api.ObsTenantUsage, error) {
	rows, err := st.UsageByMonth(r.Context(), acct.ID, month)
	if err != nil {
		return api.ObsTenantUsage{}, err
	}
	apps, err := st.ListApps(r.Context(), acct.ID)
	if err != nil {
		return api.ObsTenantUsage{}, err
	}
	slugs := make(map[string]string, len(apps))
	appByID := make(map[string]state.App, len(apps))
	for _, app := range apps {
		slugs[app.ID] = app.Slug
		appByID[app.ID] = app
	}
	usage := api.ObsTenantUsage{
		Month:    monthText,
		Apps:     make([]api.ObsTenantUsageApp, 0, len(rows)),
		Profiles: buildObsTenantUsageProfiles(rows, appByID),
	}
	var mbSeconds, cpuUsec int64
	for _, row := range rows {
		mbSeconds += row.MBSeconds
		cpuUsec += row.CPUUsec
		usage.Requests += row.Requests
		// TXBytes is already contained in the canonical interface counter.
		usage.UsedEgressGB += float64(row.NetTxBytes) / (1024 * 1024 * 1024)
		usage.UsedIngressGB += float64(row.NetRxBytes) / (1024 * 1024 * 1024)
		usage.ColdBootTotal += row.ColdBootCount
		app, found := appByID[row.AppID]
		shape := obsProfileShapeForApp(app, found)
		usage.Apps = append(usage.Apps, api.ObsTenantUsageApp{
			AppID:           row.AppID,
			AppSlug:         slugs[row.AppID],
			ResourceProfile: shape.label,
			MemoryMB:        shape.memoryMB,
			CPUMillicores:   shape.cpuMillicores,
			MBSeconds:       row.MBSeconds,
			CPUUsec:         row.CPUUsec,
			Requests:        row.Requests,
			TXBytes:         row.TXBytes,
			NetTxBytes:      row.NetTxBytes,
			NetRxBytes:      row.NetRxBytes,
			ColdBoots:       row.ColdBootCount,
		})
	}
	usage.UsedGBHours = meter.GBHours(mbSeconds)
	usage.UsedCPUHours = float64(cpuUsec) / 3_600_000_000.0
	// The billed figures, as the tenant's own usage pages show them
	// (ADR-20261101113742).
	compute, err := billing.ComputeOverageForMonth(r.Context(), st, acct, month, time.Now(), mbSeconds)
	if err != nil {
		return api.ObsTenantUsage{}, err
	}
	usage.IncludedGBHours = compute.IncludedMBSeconds / api.SecondsPerGBHour
	usage.OverageGBHours = float64(compute.BilledMBSeconds) / float64(api.SecondsPerGBHour)
	usage.OverageCents = api.OverageCentsForBillableMBSeconds(compute.BilledMBSeconds)
	return usage, nil
}

func projectObsTenantBilling(r *http.Request, st state.Store, provider billing.Provider, acct state.Account, month time.Time) (api.ObsTenantBilling, error) {
	billingView := api.ObsTenantBilling{Invoices: make([]api.ObsInvoiceSummary, 0)}
	overage, err := st.CurrentMonthOverageCents(r.Context(), acct.ID)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	eligibleEgressBytes, err := egressUsageBytesForPolicy(r.Context(), st, provider, acct, month)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	billingView.CurrentMonthOverageCents = combinedOverageCents(provider, acct.Plan, eligibleEgressBytes, overage)
	// The spend cap also counts the object-storage charge (ADR-20261027093220).
	storageCents, err := meter.SpendCapObjectStorageCents(r.Context(), st, acct.ID, month)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	billingView.CurrentMonthOverageCents = saturatingAddCents(billingView.CurrentMonthOverageCents, storageCents)
	// And the managed PostgreSQL overage charge (billing review 2026-11-13).
	databaseCents, err := meter.SpendCapManagedPostgresCents(r.Context(), st, acct.ID, month)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	billingView.CurrentMonthOverageCents = saturatingAddCents(billingView.CurrentMonthOverageCents, databaseCents)
	// And paused sandbox storage (ADR-20261122132055 §8 amendment 2).
	sandboxCents, err := meter.SpendCapSandboxStorageCents(r.Context(), st, acct.ID, month)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	billingView.CurrentMonthOverageCents = saturatingAddCents(billingView.CurrentMonthOverageCents, sandboxCents)
	capCents, hasCap, err := st.GetAccountOverageCapCents(r.Context(), acct.ID)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	if hasCap {
		billingView.OverageCapCents = &capCents
	}
	credits, err := st.ListAccountCredits(r.Context(), acct.ID, true)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	for _, credit := range credits {
		billingView.ActiveCreditsCents += credit.CentsRemaining
	}
	invoices, err := st.ListInvoicesForAccount(r.Context(), acct.ID, nil, time.Time{}, 12)
	if err != nil {
		return api.ObsTenantBilling{}, err
	}
	for _, invoice := range invoices {
		billingView.Invoices = append(billingView.Invoices, api.ObsInvoiceSummary{
			ID:              invoice.ID,
			Provider:        invoice.Provider,
			Number:          invoice.Number,
			Status:          invoice.Status,
			Currency:        invoice.Currency,
			PeriodStart:     invoice.PeriodStart,
			PeriodEnd:       invoice.PeriodEnd,
			TotalCents:      invoice.TotalCents,
			AmountPaidCents: invoice.AmountPaidCents,
		})
	}
	return billingView, nil
}
