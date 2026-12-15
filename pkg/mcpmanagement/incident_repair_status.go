package mcpmanagement

import (
	"context"
	"reflect"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

const incidentRepairStatusTool = "gregale_get_incident_repair"

type incidentRepairStatusArgs struct {
	IncidentID string `json:"incident_id" jsonschema:"Production regression incident ID"`
}

type incidentRepairStatusView struct {
	previewrepro.IncidentRepairStatus
	Next           *savedPlanReference `json:"next,omitempty"`
	RequiredAccess string              `json:"required_access,omitempty"`
}

func registerIncidentRepairStatus(s *mcp.Server, m *management) {
	register(s, m, incidentRepairStatusTool, "Read the exact repair release and guarded next action from a regression incident ID.", m.incidentRepairStatus)
}

func (m *management) incidentRepairStatus(ctx context.Context, args incidentRepairStatusArgs) (any, error) {
	id := strings.ToLower(args.IncidentID)
	if _, ok := api.RegressionIncidentKey(id); !ok {
		return nil, invalid("invalid_argument", "use a production regression incident ID")
	}
	detail, err := m.client.GetIncident(ctx, id)
	if err != nil {
		return nil, err
	}
	if detail.Incident.ID != id || detail.Incident.Source != api.IncidentSourceRegression || !api.ValidAppSlug(detail.Incident.App) {
		return nil, api.ErrIncidentNotFound()
	}
	app, err := m.requestApp(ctx, detail.Incident.App)
	if err != nil {
		return nil, err
	}
	status, err := previewrepro.ReadIncidentRepairStatus(ctx, m.client, app, detail)
	if err != nil {
		return nil, err
	}
	out := incidentRepairStatusView{IncidentRepairStatus: status}
	if err := m.continueIncidentRepair(ctx, app, &out); err != nil {
		return nil, err
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, app.Slug, app.ID)
	}}, nil
}

func (m *management) continueIncidentRepair(ctx context.Context, app api.AppResponse, out *incidentRepairStatusView) error {
	switch out.Status {
	case "awaiting_promotion", "awaiting_verification":
		if !m.opts.AllowWrites || m.defaultAccess(true) != nil {
			out.RequiredAccess = "Enable production writes for this app connection to continue."
			return nil //nolint:nilerr // The read succeeds and carries the access requirement.
		}
	default:
		return nil
	}
	release := out.Production
	selection := out.Target.VerificationTarget()
	setNext := func(tool string, arguments any) {
		if m.toolNames[tool] && m.toolListedForContext(ctx, tool) {
			out.Next = &savedPlanReference{Tool: tool, Arguments: arguments}
		} else {
			out.RequiredAccess = "The connection catalog needs the core release recovery tools."
		}
	}
	if out.Status == "awaiting_verification" {
		setNext(productionPromotionVerifyTool, productionPromotionVerifyArgs{App: app.Slug, AttemptID: release.PromotionAttemptID, Repair: &selection})
		return nil
	}

	link := out.Target.TrackingURL(m.client.BaseURL())
	if link == "" {
		return invalid("invalid_response", "could not identify the registered repair link")
	}
	planArgs := planPromotionArgs{App: app.Slug, RepairTrackingURL: link, Reason: "Promote the reviewed production repair"}
	plan := m.retainedIncidentPromotion(app, *release, selection)
	if plan == nil {
		setNext("gregale_plan_promotion", planArgs)
		return nil
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return err
	}
	if account.ID != plan.AccountID {
		return invalid("account_changed", "the saved repair plan belongs to a different account")
	}
	if plan.promotionAttempted {
		out.Status, out.Summary = "promotion_outcome_pending", "Check the original promotion's acceptance before retrying."
		setNext("gregale_get_action_outcome", actionOutcomeArgs{getActionArgs: getActionArgs{App: app.Slug, PlanID: plan.ID}, Phase: "promotion"})
		return nil
	}
	fresh, err := m.client.GetAppReleaseReview(ctx, app.Slug)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(&fresh, plan.review) {
		out.Status, out.Summary = "promotion_review_changed", "Production changed since this plan was reviewed. Review the staged release again."
		setNext("gregale_plan_promotion", planArgs)
		return nil
	}
	if plan.promotionApprovalID != "" {
		approval, err := previewrepro.RepairPromotionApproval(ctx, m.client, plan.promotionApprovalID, release.DeploymentID)
		if err != nil {
			out.Status, out.Summary = "approval_status_unavailable", "Could not read the approval decision. Retry this incident lookup."
			return nil //nolint:nilerr // Return the structured retry status with the incident evidence.
		}
		switch approval.Status {
		case api.AgentApprovalPending:
			out.Status, out.Summary = "awaiting_approval", "A person must approve the reviewed traffic switch. Reopen this incident after the decision."
			setNext(waitForApprovalTool, waitForApprovalArgs{ApprovalID: approval.ID})
			return nil
		case api.AgentApprovalApproved:
			out.Status, out.Summary = "promotion_approved", "Resume the approved traffic switch with the original plan."
		default:
			out.Status, out.Summary = "approval_unavailable", "The recorded approval can no longer be used."
			return nil
		}
	} else {
		out.Status, out.Summary = "promotion_reviewed", "Continue the saved promotion plan through the production approval gate."
	}
	setNext("gregale_promote_deployment", applyArgs{PlanID: plan.ID})
	return nil
}

// Copy the matching plan under the lock. Network reads happen after the
// snapshot and the apply tool rechecks the review before changing traffic.
func (m *management) retainedIncidentPromotion(app api.AppResponse, release previewrepro.ProductionFixRelease, selection api.ProductionRepairVerificationTarget) *releasePlan {
	m.mu.Lock()
	defer m.mu.Unlock()
	var selected *releasePlan
	now := time.Now()
	for _, p := range m.plans {
		if p.Action != "deploy" || p.Scope != api.DefaultEnvScope || p.AppID != app.ID || p.App != app.Slug ||
			p.TargetDeploymentID != release.DeploymentID || p.RepairVerification == nil || *p.RepairVerification != selection ||
			p.RepairPath != release.Path || p.review == nil || p.promoted != nil || !p.ExpiresAt.After(now) {
			continue
		}
		if selected == nil || incidentPromotionPriority(p) > incidentPromotionPriority(selected) ||
			incidentPromotionPriority(p) == incidentPromotionPriority(selected) &&
				(p.ExpiresAt.After(selected.ExpiresAt) || p.ExpiresAt.Equal(selected.ExpiresAt) && p.ID > selected.ID) {
			selected = p
		}
	}
	if selected == nil {
		return nil
	}
	snapshot := *selected
	return &snapshot
}

func incidentPromotionPriority(p *releasePlan) int {
	switch {
	case p.promotionAttempted:
		return 2
	case p.promotionApprovalID != "":
		return 1
	default:
		return 0
	}
}
