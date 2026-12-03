package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/trafficproblem"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) prepareEventLossPromotion(ctx context.Context, accountID string, d state.Deployment, percent int, policy *api.EventLossPromotionPolicy) (context.Context, *api.EventLossPromotionReport, *api.Problem) {
	if policy == nil {
		if percent != 100 || !state.IsProductionScope(d.Scope) {
			return ctx, nil, nil
		}
		ctx, report := state.WithStoredEventLossPromotion(ctx, accountID, d.ID)
		return ctx, report, nil
	}
	if percent != 100 || !state.IsProductionScope(d.Scope) {
		return ctx, nil, api.ErrValidation("event loss policy requires a promotion to 100% production traffic")
	}
	if err := policy.Validate(); err != nil {
		return ctx, nil, api.ErrValidation(err.Error())
	}
	if _, ok := s.store.(state.EventRoutingImpactStore); !ok {
		return ctx, nil, api.ErrCapacity("event loss promotion checks are unavailable")
	}
	ctx, report := state.WithEventLossPromotion(ctx, accountID, d.ID, *policy)
	return ctx, report, nil
}

func (s *server) recordEventLossPromotion(ctx context.Context, acct state.Account, app state.App, report *api.EventLossPromotionReport) {
	if report == nil || report.Gate.Status == "" {
		return
	}
	s.audit.Emit(ctx, "deployment.event_loss_gate_checked", &acct.ID, map[string]any{
		"app": app.ID, "deployment": report.DeploymentID, "event_loss_promotion": report,
	})
}

func eventLossPromotionReceipt(report *api.EventLossPromotionReport) *api.EventLossPromotionReport {
	if report == nil || report.Gate.Status == "" {
		return nil
	}
	return report
}

func eventLossPromotionProblem(err error, report *api.EventLossPromotionReport) *api.Problem {
	if problem := releaseEventSubscriptionQuotaProblem(err); problem != nil {
		return problem
	}
	if report == nil || err == nil {
		return nil
	}
	switch {
	case errors.Is(err, state.ErrEventLossPromotionBlocked):
		problem := api.NewProblem(http.StatusConflict, report.Gate.Code, "Event loss gate blocked promotion", report.Gate.Reason)
		problem.EventLossPromotion = report
		return problem
	case errors.Is(err, state.ErrEventLossPromotionUnavailable):
		return api.NewProblem(http.StatusConflict, "event_loss_promotion_unavailable", "Event loss check unavailable", err.Error())
	case errors.Is(err, state.ErrEventRoutingImpactQuery):
		return api.ErrValidation(err.Error())
	case errors.Is(err, state.ErrEventLossPromotionTimeout):
		return api.NewProblem(http.StatusServiceUnavailable, "event_loss_promotion_timeout", "Event loss check timed out", "Gregale could not finish the retained-event check in time.")
	}
	return nil
}

func projectReleaseEventProblem(err error) *api.Problem {
	var loss *state.ProjectReleaseEventLossError
	if errors.As(err, &loss) {
		return eventLossPromotionProblem(err, loss.Report)
	}
	return trafficproblem.Policy(err, releaseEventSubscriptionQuotaProblem(err))
}

func releaseEventSubscriptionQuotaProblem(err error) *api.Problem {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "release_event_subscription_quota" {
		return nil
	}
	var quota struct {
		Plan     api.Plan
		Scope    string
		Limit    int
		Observed int
	}
	if json.Unmarshal([]byte(pgErr.Detail), &quota) != nil ||
		(quota.Scope != api.PlanQuotaScopeApp && quota.Scope != api.PlanQuotaScopeAccount) ||
		quota.Limit < 0 || quota.Observed <= quota.Limit {
		return nil //nolint:nilerr // A malformed quota detail falls through to generic deployment error handling.
	}
	return api.ErrPlanEventSubscriptionQuota(quota.Plan, quota.Scope, quota.Limit, quota.Observed)
}
