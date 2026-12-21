package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) canReadPostgresPromotionCapture(r *http.Request) bool {
	return postgresAccountWideAccess(r) && s.canReadPromotionPostgres(r)
}

func postgresAccountWideAccess(r *http.Request) bool {
	p, ok := principalFrom(r)
	return ok && (p.Key == nil || (!p.Key.ProjectLimited && p.Key.AppID == ""))
}

func (s *server) postgresPromotionCapturePolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !postgresAccountWideAccess(r) || r.Method == http.MethodGet && !s.canReadPromotionPostgres(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account-wide PostgreSQL access required",
			"query capture covers every app using the selected database"))
		return
	}
	store, ok := s.store.(state.ProjectPostgresPromotionCaptureStore)
	if !ok || s.managedPostgres == nil {
		api.WriteProblem(w, api.ErrCapacity("PostgreSQL promotion capture is unavailable"))
		return
	}
	ctx, env, ok := s.loadPostgresPromotionCaptureEnvironment(w, r, acct)
	if !ok {
		return
	}
	orgID := managedpostgres.Organization(ctx)

	var (
		policy api.PostgresPromotionQueryCapturePolicy
		err    error
	)
	switch r.Method {
	case http.MethodGet:
		check, problem := postgresPromotionCaptureCheckRequested(r)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if check {
			s.checkPostgresPromotionCapture(ctx, w, env, orgID)
			return
		}
		policy, err = store.PostgresPromotionCapturePolicy(ctx, env.ID, orgID)
	case http.MethodPut:
		var request api.SetPostgresPromotionQueryCapturePolicyRequest
		if err := decodeJSONSized(r, &request, 4<<10); err != nil || request.BindingID == nil {
			api.WriteProblem(w, api.ErrValidation("provide binding_id as a binding UUID or an empty string to disable capture"))
			return
		}
		bindingID := *request.BindingID
		if bindingID != "" {
			id, parseErr := uuid.Parse(bindingID)
			if parseErr != nil || id == uuid.Nil {
				api.WriteProblem(w, api.ErrValidation("binding_id must be a binding UUID"))
				return
			}
			bindingID = id.String()
		}
		alert, problem := s.postgresPromotionQueryAlertTarget(r, acct, env.ProjectID, env.Slug, orgID, bindingID, request.RegressionAlert)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		policy, err = store.SetPostgresPromotionCapturePolicy(ctx, env, orgID, bindingID, alert)
	}
	if errors.Is(err, state.ErrPostgresPromotionQueryAlertReceiver) {
		api.WriteProblem(w, projectWebhookUnavailable(api.PostgresPromotionQueryRegressionWebhookEvent))
		return
	}
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Binding cannot be selected",
			"select a ready binding in this environment to a database with Query Insights enabled"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read or update promotion capture policy"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, policy)
}

func (s *server) loadPostgresPromotionCaptureEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account) (context.Context, state.ProjectEnvironment, bool) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return nil, state.ProjectEnvironment{}, false
	}
	env, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, r.PathValue("environment"))
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, r.PathValue("environment")))
		return nil, state.ProjectEnvironment{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load promotion capture environment"))
		return nil, state.ProjectEnvironment{}, false
	}
	ctx, err := postgresaccess.PersonalContext(r.Context(), s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		api.WriteProblem(w, api.ErrCapacity("could not resolve PostgreSQL ownership"))
		return nil, state.ProjectEnvironment{}, false
	}
	return ctx, env, true
}

func postgresPromotionCaptureCheckRequested(r *http.Request) (bool, *api.Problem) {
	values, present := r.URL.Query()["check"]
	switch {
	case !present:
		return false, nil
	case len(values) == 1 && values[0] == "true":
		return true, nil
	case len(values) == 1 && values[0] == "false":
		return false, nil
	default:
		return false, api.ErrValidation("check must be true or false")
	}
}

func (s *server) checkPostgresPromotionCapture(ctx context.Context, w http.ResponseWriter, env state.ProjectEnvironment, orgID string) {
	reader, ok := s.store.(state.PostgresPromotionCaptureReadinessReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("PostgreSQL promotion capture readiness is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	evidence, err := reader.PostgresPromotionCaptureEvidence(ctx, env, orgID, now)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not check PostgreSQL promotion capture readiness"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, promotion.CheckPostgresPromotionCapture(evidence, now))
}

func (s *server) postgresPromotionQueryAlertTarget(r *http.Request, acct state.Account, projectID, environment, orgID, bindingID string,
	request *api.SetPostgresPromotionQueryAlertRequest) (*state.PostgresPromotionQueryAlertTarget, *api.Problem) {
	if request == nil {
		return nil, nil
	}
	policy, err := request.Policy()
	if err != nil {
		return nil, err
	}
	target := &state.PostgresPromotionQueryAlertTarget{PostgresPromotionQueryAlertPolicy: policy}
	if policy.WebhookID == "" {
		return target, nil
	}
	if bindingID == "" {
		return nil, api.ErrValidation("select a capture binding to enable notifications")
	}
	webhookID, parseErr := uuid.Parse(policy.WebhookID)
	if parseErr != nil || webhookID == uuid.Nil {
		return nil, api.ErrValidation("webhook_id must be a webhook UUID")
	}
	ctx := r.Context()
	binding, bindingErr := s.managedPostgres.BindingOwnership(ctx, bindingID)
	missing := projectWebhookUnavailable(api.PostgresPromotionQueryRegressionWebhookEvent)
	if errors.Is(bindingErr, managedpostgres.ErrNotFound) || bindingErr == nil && binding.Scope != environment {
		return nil, missing
	}
	if bindingErr != nil {
		return nil, api.ErrCapacity("could not load the selected capture binding")
	}
	app, appErr := s.store.AppByID(ctx, binding.AppID)
	if errors.Is(appErr, state.ErrNotFound) || appErr == nil && (app.ProjectID != projectID || app.OrgID != orgID) {
		return nil, missing
	}
	if appErr != nil {
		return nil, api.ErrCapacity("could not load the selected capture binding app")
	}
	target.WebhookID = webhookID.String()
	receiver, problem := s.resolveProjectWebhook(r, acct, promotion.PostgresRecoveryTarget{
		ProjectID: projectID, OrganizationID: orgID,
	}, api.BackupScheduleFirstRunWebhookRef{App: app.Slug, WebhookID: target.WebhookID}, api.PostgresPromotionQueryRegressionWebhookEvent)
	if problem != nil {
		return nil, problem
	}
	target.Receiver = receiver
	return target, nil
}

func (s *server) readPostgresPromotionCapture(r *http.Request, acct state.Account, promotionID string) *api.PostgresPromotionQueryCapture {
	store, ok := s.store.(state.ProjectPostgresPromotionCaptureStore)
	if !ok || !s.canReadPostgresPromotionCapture(r) {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		return nil
	}
	capture, err := store.PostgresPromotionCapture(ctx, promotionID, managedpostgres.Organization(ctx))
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		s.log.WarnContext(ctx, "could not read saved PostgreSQL promotion evidence", "promotion_id", promotionID)
	}
	return capture
}
