package sandboxes

// adr: 20261214155209 §1 — GET /v1/sandboxes/{id}/usage shows a session
// VM's measured use (sandbox_session_usage, ADR-20261027090013 step 11)
// and, since amendment 1, its charge; the overage-rate estimate stays one
// release, deprecated.

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/labels"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxUsageStore reads a session's measured usage. A Store without it
// answers sandbox_unsupported on the usage route.
type SandboxUsageStore interface {
	SandboxSessionUsage(ctx context.Context, accountID, id string) (agentstore.SandboxUsage, bool, error)
}

// Usage handles GET /v1/sandboxes/{id}/usage.
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(SandboxUsageStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("usage", "session usage is not available on this platform"))
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.usage")
	if !ok {
		return
	}
	u, found, err := store.SandboxSessionUsage(r.Context(), acct.ID, sb.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.usage", err))
		return
	}
	out := sandboxUsageView(sb.ID, u, found)
	if h.UsageCharge != nil {
		charge, err := h.UsageCharge(r.Context(), acct, SandboxUsageBilledMBSeconds(u.BillableMBMillis))
		if err != nil {
			api.WriteProblem(w, h.problem(acct, "sandbox.usage", err))
			return
		}
		out.Charge = charge
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// SandboxUsageReportStore groups an account's billed running time by label. A
// Store without it answers sandbox_unsupported on the report route.
type SandboxUsageReportStore interface {
	SandboxRunningUseByLabel(ctx context.Context, accountID, key string, from, to time.Time, limit int) (agentstore.SandboxLabelUses, error)
}

// UsageReport handles GET /v1/sandbox-usage?group_by=&from=&to= (RFC 3339;
// the current UTC month so far when omitted).
func (h *Handler) UsageReport(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(SandboxUsageReportStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("usage", "session usage is not available on this platform"))
		return
	}
	from, to, prob := h.storageWindow(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	groupBy := r.URL.Query().Get("group_by")
	if groupBy != "" {
		if err := labels.ValidateKey(groupBy); err != nil {
			api.WriteProblem(w, resourcelabels.Problem(err))
			return
		}
	}
	uses, err := store.SandboxRunningUseByLabel(r.Context(), acct.ID, groupBy, from, to, api.SandboxUsageGroupsMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.usage.report", err))
		return
	}
	out := api.SandboxUsageReport{From: from, To: to, GroupBy: groupBy, SandboxUsageTotal: usageTotal(uses.MBSeconds, uses.Sessions),
		RateMillicentsPerGBHour: api.OverageMillicentsPerGBHour, Groups: []api.SandboxUsageGroup{}}
	if groupBy != "" {
		for _, g := range uses.Groups {
			out.Groups = append(out.Groups, api.SandboxUsageGroup{Value: g.Value, Unlabelled: !g.Labelled,
				SandboxUsageTotal: usageTotal(g.MBSeconds, g.Sessions)})
		}
		out.GroupsOmitted = uses.GroupCount - int64(len(uses.Groups))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func usageTotal(mbSeconds, sessions int64) api.SandboxUsageTotal {
	return api.SandboxUsageTotal{GBHours: meter.GBHours(mbSeconds), Sessions: sessions,
		ValueMillicents: api.OverageMillicentsForBillableMBSeconds(mbSeconds)}
}

// SandboxUsageBilledMBSeconds is the plan MB-seconds a session's billable
// MiB·ms bill as: whole MB-seconds times api.AgentUsedRAMConversion, as
// the billing sweep meters them.
func SandboxUsageBilledMBSeconds(billableMBMillis int64) int64 {
	if billableMBMillis <= 0 {
		return 0
	}
	return billableMBMillis / 1000 * api.AgentUsedRAMConversion
}

// sandboxUsageView renders a usage record; with none, every figure is zero.
func sandboxUsageView(id string, u agentstore.SandboxUsage, found bool) api.SandboxUsage {
	rate := int64(api.OverageMillicentsPerGBHour)
	//nolint:staticcheck // the estimate is served one more release for older clients
	out := api.SandboxUsage{SandboxID: id, Estimate: api.SandboxUsageEstimate{RateMillicentsPerGBHour: rate,
		Basis: api.SandboxUsageEstimateBasisOverage},
		Charge: api.SandboxUsageCharge{RateMillicentsPerGBHour: rate, Basis: api.SandboxUsageChargeOverage}}
	if !found {
		return out
	}
	const ms = 1000.0
	out.MeasuredSeconds = float64(u.MeasuredMillis) / ms
	out.RunningSeconds = float64(u.MeasuredMillis-u.PausedMillis) / ms
	out.PausedSeconds = float64(u.PausedMillis) / ms
	out.FrozenSeconds = float64(u.FrozenMillis) / ms
	out.GBHours = api.SandboxUsageGBHours(u.BillableMBMillis)
	out.PeakMemoryMB = u.PeakPrivateMB
	out.Final = u.Final
	if !u.UpdatedAt.IsZero() {
		at := u.UpdatedAt.UTC()
		out.UpdatedAt = &at
	}
	out.Estimate.AmountMillicents = api.SandboxUsageEstimateMillicents(u.BillableMBMillis, rate) //nolint:staticcheck // served one more release
	out.Charge.AmountMillicents = api.OverageMillicentsForBillableMBSeconds(SandboxUsageBilledMBSeconds(u.BillableMBMillis))
	return out
}
