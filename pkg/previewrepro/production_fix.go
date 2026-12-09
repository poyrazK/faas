package previewrepro

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type ProductionFixTarget struct {
	App                 string
	PromotionAttemptID  string
	IncidentID          string
	PRNumber            int
	CommitSHA           string
	RegisteredPromotion bool
}

func (t ProductionFixTarget) TrackingURL(apiBase string) string {
	preview, err := api.PRPreviewSlug(t.App, t.PRNumber)
	host := DashboardHost(apiBase)
	if err != nil || host == "" || !api.ValidSourceConfigurationCommit(t.CommitSHA) {
		return ""
	}
	values := url.Values{"fix_commit": {t.CommitSHA}}
	if t.IncidentID == "" && api.ValidDeploymentAttemptID(t.PromotionAttemptID) {
		values.Set("promotion_attempt", t.PromotionAttemptID)
	} else if _, valid := api.RegressionIncidentKey(t.IncidentID); valid && t.PromotionAttemptID == "" {
		values.Set("incident_id", strings.ToLower(t.IncidentID))
	} else {
		return ""
	}
	link := url.URL{Scheme: "https", Host: host, Path: "/dashboard/apps/" + preview,
		RawQuery: values.Encode()}
	return link.String()
}

func (t ProductionFixTarget) VerificationTarget() api.ProductionRepairVerificationTarget {
	return api.ProductionRepairVerificationTarget{
		FromPromotion: t.PromotionAttemptID, FromIncident: t.IncidentID, PRNumber: t.PRNumber, FixCommitSHA: t.CommitSHA,
	}
}

// RegisteredIncidentFix selects the approved draft already associated with the incident.
func RegisteredIncidentFix(repair ProductionRepair, recorded *api.RegressionIncidentRepair) (ProductionFixTarget, error) {
	if recorded == nil || !strings.EqualFold(recorded.Repository, repair.Repository) || recorded.FixCommit == repair.CommitSHA {
		return ProductionFixTarget{}, productionRepairUnavailable("Submit a verified fix and register its draft on this incident first.")
	}
	target := ProductionFixTarget{App: repair.App, IncidentID: strings.ToLower(repair.IncidentID),
		PRNumber: recorded.PRNumber, CommitSHA: recorded.FixCommit}
	if !target.VerificationTarget().Valid() {
		return ProductionFixTarget{}, productionRepairUnavailable("The incident's registered fix is invalid.")
	}
	return target, nil
}

func RegisteredPromotionFix(repair ProductionRepair, draft api.RegressionIncidentRepair) (ProductionFixTarget, error) {
	target := ProductionFixTarget{App: repair.App, PromotionAttemptID: repair.PromotionAttemptID,
		PRNumber: draft.PRNumber, CommitSHA: draft.FixCommit, RegisteredPromotion: true}
	if repair.IncidentID != "" || !strings.EqualFold(draft.Repository, repair.Repository) || draft.FixCommit == repair.CommitSHA ||
		!target.VerificationTarget().Valid() {
		return ProductionFixTarget{}, productionRepairUnavailable("The registered draft does not match the original failed promotion.")
	}
	return target, nil
}

// ResolvePromotionFix follows the registered draft when one exists. Old
// tracking links can still verify repairs submitted before draft registration.
func ResolvePromotionFix(ctx context.Context, client *api.Client, repair ProductionRepair, link ProductionFixTarget) (ProductionFixTarget, error) {
	draft, err := client.GetPromotionRepairDraft(ctx, repair.App, repair.PromotionAttemptID)
	if notFound(err) {
		return link, nil
	}
	if err != nil {
		return ProductionFixTarget{}, err
	}
	target, err := RegisteredPromotionFix(repair, draft)
	if err == nil && link.PRNumber != 0 && link.TrackingURL(client.BaseURL()) != target.TrackingURL(client.BaseURL()) {
		return ProductionFixTarget{}, productionRepairUnavailable("The tracking link does not match the registered repair draft.")
	}
	return target, err
}

// ResolveIncidentFix reads the authoritative incident and its currently registered draft.
func ResolveIncidentFix(ctx context.Context, client *api.Client, app api.AppResponse, id string) (ProductionRepair, ProductionFixTarget, error) {
	id = strings.ToLower(id)
	detail, err := client.GetIncident(ctx, id)
	if err != nil {
		return ProductionRepair{}, ProductionFixTarget{}, err
	}
	if app.ID == "" {
		if app.Slug != "" && app.Slug != detail.Incident.App {
			return ProductionRepair{}, ProductionFixTarget{}, api.ErrValidation("the incident belongs to a different app")
		}
		app, err = client.GetApp(ctx, detail.Incident.App)
		if err != nil {
			return ProductionRepair{}, ProductionFixTarget{}, err
		}
	}
	repair, err := ForRegressionIncident(ctx, client, app, id, detail)
	if err != nil {
		return ProductionRepair{}, ProductionFixTarget{}, err
	}
	target, err := RegisteredIncidentFix(repair, detail.Regression.Repair)
	return repair, target, err
}

func ParseProductionFixLink(raw, apiBase string) (ProductionFixTarget, error) {
	invalid := errors.New("use the production repair tracking link from this Gregale connection")
	link, err := url.Parse(raw)
	if err != nil || link.Scheme != "https" || link.Host != DashboardHost(apiBase) || link.Host == "" ||
		link.User != nil || link.Fragment != "" {
		return ProductionFixTarget{}, invalid
	}
	preview, _ := strings.CutPrefix(link.Path, "/dashboard/apps/")
	app, pr := api.ParsePRPreviewSlug(preview)
	query := link.Query()
	target := ProductionFixTarget{App: app, PRNumber: pr, PromotionAttemptID: query.Get("promotion_attempt"),
		IncidentID: query.Get("incident_id"), CommitSHA: query.Get("fix_commit")}
	if canonical := target.TrackingURL(apiBase); canonical == "" || canonical != raw {
		return ProductionFixTarget{}, invalid
	}
	return target, nil
}
