package apidserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) previewRouteDigest(parentID, workloadID, path string) string {
	// The keyed digest keeps even guessable routes private. Domain separation
	// and the two immutable app IDs prevent comparison across projects.
	key := s.sessions.BindingKey()
	if len(key) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "gregale:preview-route:v1\x00%s\x00%s\x00%s", parentID, workloadID, path)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *server) verifyPreviewRoute(w http.ResponseWriter, r *http.Request, actor state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var req api.PreviewRouteVerification
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	result, problem := s.runPreviewRouteVerification(r, actor, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) runPreviewRouteVerification(r *http.Request, actor state.Account, req api.PreviewRouteVerification) (api.PreviewRouteComparison, *api.Problem) {
	var out api.PreviewRouteComparison
	lookup, _, err := req.Targets()
	if err != nil {
		return out, api.ErrValidation(err.Error())
	}
	host, _, _ := api.ParsePreviewRequestEvidenceURL(req.EvidenceURL)
	if !strings.EqualFold(host, s.platformHost()) {
		return out, api.ErrValidation("use evidence and deployment links from this Gregale dashboard")
	}
	before, problem := s.authorizedPreviewRequestRecord(r, actor, lookup, req.AllowedAppIDs)
	if problem != nil {
		return out, problem
	}
	if before.event.Method != http.MethodGet || before.event.Status < 400 || before.event.Status > 599 || before.routeDigest == "" {
		return out, previewRouteComparisonUnavailable("capture a failed GET with tracing before comparing another deployment")
	}
	if !hmac.Equal([]byte(before.routeDigest), []byte(s.previewRouteDigest(before.parent.ID, before.production.ID, req.Path))) {
		return out, previewRouteComparisonUnavailable("the confirmed GET path differs from the captured route")
	}
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, actor), before.parent, previewInspectionRoute)
	if problem != nil {
		return out, problem
	}
	if problem := previewInspectionScope(r, before.parent); problem != nil {
		return out, problem
	}
	input := api.PreviewURLInspection{URL: req.TargetURL, Path: req.Path, Trace: true, AllowedWorkloadAppIDs: req.AllowedAppIDs}
	ctx := r.Context()
	member, root, parent, deploymentID, _, problem := s.resolvePreviewURLInspection(ctx, input, host)
	if problem != nil {
		return out, problem
	}
	if parent.ID != before.parent.ID || member.ID != before.child.ID {
		return out, previewRouteComparisonUnavailable("select a later deployment of the same pull request and workload")
	}
	selection := api.PreviewInspection{PRNumber: member.PreviewPrNumber, DeploymentID: deploymentID, Path: req.Path,
		Trace: true, AllowedWorkloadAppIDs: req.AllowedAppIDs}
	if member.ID != root.ID {
		selection.Workload = member.WorkloadName
		if selection.Workload == "" {
			selection.Workload = member.Slug
		}
	}
	target, problem := s.selectPreviewInspection(ctx, parent, selection, input.DashboardPreviewHead())
	if problem != nil {
		return out, problem
	}
	if target.root.ID != root.ID || target.preview.ID != before.child.ID || target.production.ID != before.production.ID ||
		target.deployment.Revision <= before.deployment.Revision {
		return out, previewRouteComparisonUnavailable("select a later deployment of the same pull request and workload")
	}
	result, problem := s.inspectPreviewTarget(r, owner, parent, selection, target)
	if problem != nil {
		return out, problem
	}
	if result.Trace == nil || result.Trace.Lookup == nil {
		return out, previewRouteComparisonUnavailable("the target answered but its trace could not be retained")
	}
	return s.readPreviewRouteComparison(r, actor, api.PreviewRouteComparisonLookup{Before: lookup, After: *result.Trace.Lookup}, req.AllowedAppIDs)
}

func (s *server) getPreviewRouteComparison(w http.ResponseWriter, r *http.Request, actor state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	query, err := url.ParseQuery(r.URL.RawQuery)
	allowedIDs := query["allowed_app_id"]
	if err != nil || len(query["url"]) != 1 || (len(query) != 1 && (len(query) != 2 || len(allowedIDs) == 0)) {
		api.WriteProblem(w, api.ErrValidation("supply an exact preview request comparison link"))
		return
	}
	result, problem := s.previewRouteComparisonByURL(r, actor, query.Get("url"), allowedIDs)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) previewRouteComparisonByURL(r *http.Request, actor state.Account, raw string, allowedIDs []string) (api.PreviewRouteComparison, *api.Problem) {
	host, lookup, err := api.ParsePreviewRouteComparisonURL(raw)
	if err != nil || !strings.EqualFold(host, s.platformHost()) {
		return api.PreviewRouteComparison{}, api.ErrValidation("use a preview request comparison link from this Gregale dashboard")
	}
	return s.readPreviewRouteComparison(r, actor, lookup, allowedIDs)
}

func (s *server) readPreviewRouteComparison(r *http.Request, actor state.Account, lookup api.PreviewRouteComparisonLookup, allowedIDs []string) (api.PreviewRouteComparison, *api.Problem) {
	out, after, problem := s.readPreviewRouteObservations(r, actor, lookup, allowedIDs)
	if problem == nil && out.Recovered {
		out.Production, _, problem = s.previewRouteProduction(r.Context(), after, lookup)
	}
	return out, problem
}

func (s *server) readPreviewRouteObservations(r *http.Request, actor state.Account, lookup api.PreviewRouteComparisonLookup, allowedIDs []string) (api.PreviewRouteComparison, previewRequestRecord, *api.Problem) {
	var out api.PreviewRouteComparison
	before, problem := s.authorizedPreviewRequestRecord(r, actor, lookup.Before, allowedIDs)
	if problem != nil {
		return out, previewRequestRecord{}, problem
	}
	after, problem := s.authorizedPreviewRequestRecord(r, actor, lookup.After, allowedIDs)
	if problem != nil {
		return out, previewRequestRecord{}, problem
	}
	if before.routeDigest == "" || !hmac.Equal([]byte(before.routeDigest), []byte(after.routeDigest)) ||
		before.parent.ID != after.parent.ID || before.production.ID != after.production.ID || before.child.ID != after.child.ID ||
		before.deployment.Revision >= after.deployment.Revision || after.event.OccurredAt.Before(before.event.OccurredAt) ||
		before.event.Method != http.MethodGet || after.event.Method != http.MethodGet ||
		before.event.Status < 400 || before.event.Status > 599 || after.event.Status < 200 || after.event.Status > 599 {
		return out, previewRequestRecord{}, previewRouteComparisonUnavailable("use retained observations of the same GET on the failed release and a later release")
	}
	host := s.platformHost()
	observe := func(record previewRequestRecord) api.PreviewRouteObservation {
		return api.PreviewRouteObservation{PreviewRequestLookup: record.lookup, CommitSHA: record.deployment.CommitSHA,
			HTTPStatus: record.event.Status, ObservedAt: record.event.OccurredAt, EvidenceURL: api.PreviewRequestEvidenceURL(host, record.lookup)}
	}
	return api.PreviewRouteComparison{
		AppID: before.parent.ID, WorkloadAppID: before.production.ID, Before: observe(before), After: observe(after),
		Recovered: after.event.Status < 300, ComparisonURL: api.PreviewRouteComparisonURL(host, lookup),
		Publication: after.deployment.PreviewRoutePublication(lookup),
	}, after, nil
}

func previewRouteComparisonUnavailable(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_route_comparison_unavailable", "Preview request comparison unavailable", detail)
}
