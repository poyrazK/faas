package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/previewconfig"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	previewCreateDefaultTTL = 7 * 24 * time.Hour
	previewCreateMaxTTL     = 30 * 24 * time.Hour
)

// createPreview provisions the stable PR preview row for a production app.
// The source-ref deploy endpoint remains the separate source transport; this
// split lets callers create the environment once and retry a deployment into
// it without accidentally creating another app.
func (s *server) createPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if parent.PreviewOfSlug != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Production app required", "a preview cannot be used as the parent for another preview"))
		return
	}
	req, ttl, prob := decodePreviewCreateRequest(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	slug := fmt.Sprintf("pr-%d-%s", req.PRNumber, parent.Slug)
	if !api.ValidPreviewAppSlug(slug) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Preview slug too long", fmt.Sprintf("the generated preview slug must be at most %d characters", api.PreviewAppSlugMaxLen)))
		return
	}
	expiresAt := time.Now().UTC().Add(ttl)
	created, isNew, prob := s.provisionPreview(r, acct, parent, req, slug, expiresAt)
	if prob == nil {
		prob = s.syncPreviewConfiguration(r.Context(), parent, created)
	}
	if prob == nil {
		prob = previewDatabasesProblem(s.preparePreviewDatabases(r.Context(), acct, acct.Plan, parent, created))
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if isNew {
		s.log.Info("preview created", "app", created.ID, "slug", logsanitize.Field(created.Slug), "parent", logsanitize.Field(parent.Slug), slog.Int("pr", req.PRNumber), "account", acct.ID)
		s.audit.Emit(r.Context(), "preview.created", &acct.ID, map[string]any{
			"app_id": created.ID, "slug": created.Slug, "parent_slug": parent.Slug, "pr_number": req.PRNumber,
			"ttl_hours": int(ttl / time.Hour),
		})
		s.emitAppCreated(r.Context(), created)
	}
	resp := s.appResponseWithContext(r.Context(), created, acct.Plan)
	if isNew {
		resp.Status = api.AppStatusUndeployed
	}
	status := http.StatusOK
	if isNew {
		status = http.StatusCreated
	}
	writeJSON(w, status, s.withParkedDeploymentRef(r.Context(), resp, created))
}

// syncPreviewConfiguration gives a created or reopened preview its production
// app's pr-preview values and secrets (ADR-20261028090000). A change
// invalidates the preview's snapshots, so its next wake starts with them.
func (s *server) syncPreviewConfiguration(ctx context.Context, parent, preview state.App) *api.Problem {
	synced, err := previewconfig.Sync(ctx, s.store, parent, preview)
	if err != nil {
		return api.ErrCapacity("could not apply the app's pr-preview values to the preview")
	}
	if synced.Skipped {
		s.log.Warn("preview values skipped; the project has an environment named pr-preview", "app", preview.ID)
	}
	if synced.Changed() {
		if _, err := s.invalidateAppSnapshots(ctx, preview.ID); err != nil {
			return api.ErrCapacity("could not refresh the preview's snapshots")
		}
	}
	return nil
}

func decodePreviewCreateRequest(r *http.Request) (api.CreatePreviewRequest, time.Duration, *api.Problem) {
	var req api.CreatePreviewRequest
	if err := decodeJSON(r, &req); err != nil {
		return req, 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error())
	}
	if req.PRNumber <= 0 {
		return req, 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid pull request", "pr_number must be greater than zero")
	}
	ttl, prob := previewCreateTTL(req.TTLHours)
	return req, ttl, prob
}

func (s *server) provisionPreview(r *http.Request, acct state.Account, parent state.App, req api.CreatePreviewRequest, slug string, expiresAt time.Time) (state.App, bool, *api.Problem) {
	if existing, err := s.store.AppBySlug(r.Context(), slug); err == nil {
		if !samePreview(existing, parent, req.PRNumber) {
			return state.App{}, false, previewSlugTakenProblem(slug)
		}
		reopen := s.store.RefreshPRPreview
		if reopener, ok := s.store.(state.PRPreviewReopenStore); ok {
			reopen = func(ctx context.Context, id string, expiresAt time.Time) (state.App, error) {
				return reopener.ReopenPRPreview(ctx, id, expiresAt, api.MustLimitsFor(acct.Plan))
			}
		}
		reopened, reopenErr := reopen(r.Context(), existing.ID, expiresAt)
		var qe *state.QuotaError
		switch {
		case reopenErr == nil:
			existing = reopened
		case errors.As(reopenErr, &qe):
			return state.App{}, false, acct.NamePlanOwner(previewQuotaProblem(qe, acct.Plan))
		case !errors.Is(reopenErr, state.ErrNotFound):
			return state.App{}, false, api.ErrCapacity("refresh preview")
		}
		return existing, false, nil
	} else if !errors.Is(err, state.ErrNotFound) {
		return state.App{}, false, api.ErrCapacity("look up preview")
	}
	desired := previewAppFromParent(parent, slug, req.PRNumber, expiresAt)
	created, err := s.store.CreateAppIfUnderQuota(r.Context(), desired, api.MustLimitsFor(acct.Plan))
	if errors.Is(err, state.ErrConflict) {
		// A torn-down preview's tombstone keeps the slug for the restore
		// window; the same preview is re-created as a fresh row instead.
		if releaser, ok := s.store.(state.PreviewTombstoneStore); ok {
			if released, releaseErr := releaser.ReleaseDeletedPreviewSlug(r.Context(), desired); releaseErr == nil && released {
				created, err = s.store.CreateAppIfUnderQuota(r.Context(), desired, api.MustLimitsFor(acct.Plan))
			}
		}
	}
	if err == nil {
		return created, true, nil
	}
	if errors.Is(err, state.ErrOrgAppAdmissionUnavailable) {
		return state.App{}, false, appaccess.AdmissionUnavailableProblem()
	}
	if errors.Is(err, state.ErrConflict) {
		existing, lookupErr := s.store.AppBySlug(r.Context(), slug)
		if lookupErr == nil && samePreview(existing, parent, req.PRNumber) {
			return existing, false, nil
		}
		return state.App{}, false, previewSlugTakenProblem(slug)
	}
	var qe *state.QuotaError
	if errors.As(err, &qe) {
		return state.App{}, false, acct.NamePlanOwner(previewQuotaProblem(qe, acct.Plan))
	}
	return state.App{}, false, api.ErrCapacity("create preview")
}

// previewQuotaProblem reports a PR preview admission failure with the
// limits of the plan the admission transaction observed.
func previewQuotaProblem(qe *state.QuotaError, plan api.Plan) *api.Problem {
	limits := api.MustLimitsFor(plan)
	if qe.Plan != "" {
		if authoritative, ok := api.LimitsFor(qe.Plan); ok {
			limits = authoritative
		}
	}
	switch qe.Kind {
	case state.QuotaErrorKindPreviewApps:
		limits.PreviewApps = qe.Limit
		return api.ErrPlanLimitPreviewEnvironments(limits, qe.Observed)
	case state.QuotaErrorKindDeveloperApps:
		limits.DeveloperApps = qe.Limit
		return api.ErrPlanLimitDeveloperApps(limits, qe.Observed)
	case state.QuotaErrorKindPreviewWorkloads:
		limits.DeployedApps = qe.Limit
		return api.ErrPlanLimitPreviewWorkloads(limits, qe.Observed)
	default:
		return api.ErrPlanLimitApps(limits, qe.Observed)
	}
}

func previewSlugTakenProblem(slug string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeValidation,
		"Preview slug taken", fmt.Sprintf("generated preview slug %q is already in use", slug))
}

func previewCreateTTL(hours int) (time.Duration, *api.Problem) {
	if hours == 0 {
		return previewCreateDefaultTTL, nil
	}
	if hours < 1 || hours > int(previewCreateMaxTTL/time.Hour) {
		return 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid preview TTL",
			"ttl_hours must be between 1 and 720")
	}
	return time.Duration(hours) * time.Hour, nil
}

func samePreview(app, parent state.App, prNumber int) bool {
	return app.AccountID == parent.AccountID && app.OrgID == parent.OrgID && app.PreviewOfSlug == parent.Slug && app.PreviewPrNumber == prNumber
}

func previewAppFromParent(parent state.App, slug string, prNumber int, expiresAt time.Time) state.App {
	// A PR preview runs unpromoted code, and production env values can hold
	// credentials (ADR-310): keep only the platform-owned service binding URLs,
	// as the GitHub webhook path does. A preview scales to zero: production's
	// warm instances (MinInstances) are not copied, nor is its reserved
	// eviction tier, which the plan caps per account and only a PATCH admits.
	manifest := parent.Manifest
	manifest.Env = api.ServiceBindingEnvForTransport(nil, parent.Manifest.ServiceBindings, parent.Manifest.ServiceBindingTransport)
	return state.App{
		AccountID: parent.AccountID, OrgID: parent.OrgID, Slug: slug, Visibility: parent.Visibility, Type: parent.Type,
		Runtime: parent.Runtime, RAMMB: parent.RAMMB, CPUMillicores: parent.CPUMillicores,
		IdleTimeoutS: parent.IdleTimeoutS, MaxConcurrency: parent.MaxConcurrency,
		EgressAllowlist:       append([]netip.Prefix(nil), parent.EgressAllowlist...),
		PublicAuthIPAllowlist: append([]netip.Prefix(nil), parent.PublicAuthIPAllowlist...),
		ProjectID:             parent.ProjectID, RootDir: parent.RootDir, WorkloadName: parent.WorkloadName,
		WorkloadClass: parent.WorkloadClass, StreamingEnabled: parent.StreamingEnabled,
		WebSocketEnabled: parent.WebSocketEnabled, RouteMetricsEnabled: parent.RouteMetricsEnabled,
		AppProtocol: parent.AppProtocol, MaintenanceMode: parent.MaintenanceMode,
		OnlyAllowDeclaredRoutes: parent.OnlyAllowDeclaredRoutes,
		DeclaredRoutes:          append([]state.DeclaredRoute(nil), parent.DeclaredRoutes...),
		RequireSigned:           parent.RequireSigned, StartCommand: parent.StartCommand, Manifest: manifest,
		PlatformTenantRequired: parent.PlatformTenantRequired, SecurityPolicy: parent.SecurityPolicy,
		WarmSnapshotEnabled: parent.WarmSnapshotEnabled, RequireAuthn: parent.RequireAuthn,
		PublicAuthMode: parent.PublicAuthMode, ConsumerAuthMode: parent.ConsumerAuthMode,
		PublicAuthBasicSealed:   append([]byte(nil), parent.PublicAuthBasicSealed...),
		WarmSnapshotMinRequests: parent.WarmSnapshotMinRequests, WarmSnapshotMinMs: parent.WarmSnapshotMinMs,
		Status:        state.AppActive,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: prNumber, PreviewPrState: state.PreviewPrStateOpen,
		PreviewExpiresAt: &expiresAt,
	}
}
