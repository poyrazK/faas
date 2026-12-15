package apidserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

func (s *server) getPreviewRequestEvidenceByURL(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if problem := previewRequestDiagnosticKeyProblem(r); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	query, parseErr := url.ParseQuery(r.URL.RawQuery)
	input := api.PreviewRequestURLLookup{URL: query.Get("url"), RequestID: query.Get("request_id"), AllowedAppIDs: query["allowed_app_id"]}
	paramCount := 1
	if len(input.AllowedAppIDs) != 0 {
		paramCount++
	}
	if query.Has("request_id") {
		paramCount++
	}
	if parseErr != nil || len(query["url"]) != 1 || len(query["request_id"]) > 1 || len(query) != paramCount {
		api.WriteProblem(w, api.ErrValidation("supply one signed-in request evidence link or a managed preview URL with its public request ID"))
		return
	}
	var out api.PreviewRequestEvidence
	var problem *api.Problem
	if query.Has("request_id") {
		host, err := input.Host()
		if err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
		out, problem = s.previewRequestEvidenceByHost(r, acct, input, host)
	} else {
		out, problem = s.previewRequestEvidenceByLink(r, acct, input)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) previewRequestEvidenceByLink(r *http.Request, actor state.Account, input api.PreviewRequestURLLookup) (api.PreviewRequestEvidence, *api.Problem) {
	host, lookup, err := api.ParsePreviewRequestEvidenceURL(input.URL)
	if err != nil || !strings.EqualFold(host, s.platformHost()) {
		return api.PreviewRequestEvidence{}, api.ErrValidation("use a request evidence link from this Gregale dashboard")
	}
	record, problem := s.authorizedPreviewRequestRecord(r, actor, lookup, input.AllowedAppIDs)
	if problem != nil {
		return api.PreviewRequestEvidence{}, problem
	}
	return s.projectPreviewRequestEvidence(r.Context(), lookup, record.parent, record.production, record.child, record.deployment, record.event, record.cutoff), nil
}

func previewRequestDiagnosticKeyProblem(r *http.Request) *api.Problem {
	if _, key, _, _ := middleware.PrincipalFrom(r); key != nil && key.AppID != "" {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Diagnostic access required", "app-bound credentials cannot read preview request evidence")
	}
	return nil
}

func (s *server) authorizedPreviewRequestRecord(r *http.Request, actor state.Account, lookup api.PreviewRequestLookup, allowedIDs []string) (previewRequestRecord, *api.Problem) {
	var out previewRequestRecord
	if problem := previewRequestDiagnosticKeyProblem(r); problem != nil {
		return out, problem
	}
	for _, id := range allowedIDs {
		if !api.ValidDeploymentResponseCheckID(id) {
			return out, api.ErrValidation("diagnostic consent must contain production app UUIDs")
		}
	}
	parent, err := s.store.AppBySlug(r.Context(), lookup.App)
	switch {
	case errors.Is(err, state.ErrNotFound), err == nil && (parent.Status == state.AppDeleted || parent.PreviewOfSlug != ""):
		return out, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Preview request evidence not found", "")
	case err != nil:
		return out, api.ErrCapacity("resolve the preview parent app")
	}
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, actor), parent, previewRequestEvidenceRoute)
	if problem != nil {
		return out, problem
	}
	limits := api.MustLimitsFor(owner.Plan)
	if !limits.DebugTelemetryEnabled {
		return out, api.ErrPlanFeatureGated("debugger", owner.Plan)
	}
	return s.readPreviewRequestRecord(r, actor, parent, lookup, time.Duration(limits.DebugTelemetryRetentionDays)*24*time.Hour, allowedIDs)
}

type previewRequestHostTarget struct {
	member, root, parent, production state.App
	revision                         int
	retention                        time.Duration
}

func (s *server) authorizePreviewRequestHost(r *http.Request, acct state.Account, input api.PreviewRequestURLLookup, host string) (previewRequestHostTarget, *api.Problem) {
	var target previewRequestHostTarget
	ctx := r.Context()
	member, root, parent, revision, problem := s.resolvePreviewHost(ctx, host)
	if problem != nil {
		return target, problem
	}
	actor := actorAccount(r, acct)
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, previewRequestEvidenceRoute)
	if problem != nil {
		return target, problem
	}
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Preview request evidence not found",
		"the exact request is unavailable for this preview; recent telemetry may still be arriving")
	production := parent
	if member.ID != root.ID {
		var err error
		production, err = s.store.AppBySlug(ctx, member.PreviewOfSlug)
		if err != nil {
			return target, previewURLRegistryProblem(err)
		}
		if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, production, previewRequestEvidenceRoute); problem != nil {
			return target, problem
		}
	}
	if !previewInspectionChild(parent, root, member.PreviewPrNumber) ||
		!previewInspectionChild(production, member, member.PreviewPrNumber) ||
		member.AccountID != root.AccountID || member.OrgID != root.OrgID || member.ProjectID != root.ProjectID {
		return target, missing
	}
	if problem := previewEvidenceConsentProblem(input.AllowedAppIDs, parent.ID, production.ID); problem != nil {
		return target, problem
	}
	limits := api.MustLimitsFor(owner.Plan)
	if !limits.DebugTelemetryEnabled {
		return target, api.ErrPlanFeatureGated("debugger", owner.Plan)
	}

	return previewRequestHostTarget{member: member, root: root, parent: parent, production: production,
		revision: revision, retention: time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour}, nil
}

func (s *server) previewRequestEvidenceByHost(r *http.Request, acct state.Account, input api.PreviewRequestURLLookup, host string) (api.PreviewRequestEvidence, *api.Problem) {
	target, problem := s.authorizePreviewRequestHost(r, acct, input, host)
	if problem != nil {
		return api.PreviewRequestEvidence{}, problem
	}
	return s.readPreviewRequestEvidenceByHost(r, input, target)
}

func (s *server) readPreviewRequestEvidenceByHost(r *http.Request, input api.PreviewRequestURLLookup, target previewRequestHostTarget) (api.PreviewRequestEvidence, *api.Problem) {
	var out api.PreviewRequestEvidence
	ctx := r.Context()
	member, parent, production, revision := target.member, target.parent, target.production, target.revision
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Preview request evidence not found",
		"the exact request is unavailable for this preview; recent telemetry may still be arriving")

	now := time.Now().UTC()
	cutoff := now.Add(-target.retention)
	minted, ok := wire.RequestIDMintedAt(input.RequestID)
	until := now.Add(debugRequestJournalSkew)
	if !ok || !minted.Before(until) {
		return out, missing
	}
	filter := state.LogEventFilter{
		AccountID: member.AccountID, AppID: member.ID, RequestID: input.RequestID,
		Source: state.LogEventSourceHTTP, Since: maxTime(cutoff, minted.Add(-debugRequestJournalSkew)),
		Until: until, Limit: state.MaxLogEventPage, Timeout: 2 * time.Second,
	}
	events, more, err := s.store.ListLogEvents(ctx, filter)
	if err != nil {
		return out, api.ErrCapacity("get preview request evidence")
	}
	var observed state.LogEvent
	for _, event := range events {
		var captured previewRequestEventIdentity
		capturedProbe := event.RequestID == input.RequestID && event.SourceEventID == previewRequestEventPrefix+input.RequestID &&
			json.Unmarshal(event.Fields, &captured) == nil && captured.matches(parent.ID, production.ID)
		if !event.HasExactPublicRequestID(input.RequestID) && !capturedProbe {
			continue
		}
		if observed.ID != "" {
			return out, missing
		}
		observed = event
	}
	if more || observed.ID == "" || observed.LatencyMS == nil || observed.DeploymentID == "" ||
		observed.Status < 200 || observed.Status > 599 {
		return out, missing
	}
	dep, err := s.store.DeploymentByID(ctx, observed.DeploymentID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return out, missing
		}
		return out, api.ErrCapacity("resolve the recorded preview deployment")
	}
	if dep.AppID != member.ID || dep.PRNumber != member.PreviewPrNumber || dep.Kind != state.DeploymentKindPreview ||
		(revision != 0 && dep.Revision != revision) || !api.ValidSourceConfigurationCommit(dep.CommitSHA) ||
		dep.CreatedAt.Before(parent.CreatedAt) || dep.CreatedAt.Before(production.CreatedAt) {
		return out, missing
	}
	lookup := api.PreviewRequestLookup{App: parent.Slug, WorkloadApp: production.Slug, DeploymentID: dep.ID, RequestID: input.RequestID}
	return s.projectPreviewRequestEvidence(ctx, lookup, parent, production, member, dep, observed, cutoff), nil
}
