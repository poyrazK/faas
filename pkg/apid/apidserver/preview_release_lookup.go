package apidserver

import (
	"errors"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) lookupPreviewRelease(r *http.Request, acct state.Account, q api.PreviewReleaseSelector, narrow []string, logs api.PreviewBuildLogCursor) (api.PreviewReleaseLookup, error) {
	q.Repository = api.NormalizePreviewReleaseRepository(q.Repository)
	out := api.PreviewReleaseLookup{Status: api.PreviewReleaseWaiting, Repository: q.Repository, CommitSHA: q.CommitSHA}
	if q.DeploymentID != "" {
		out.Status = api.PreviewReleaseNotFound
	}
	parents, err := s.releaseRebuildApps(r, acct, q.App, narrow)
	if err != nil {
		return out, err
	}
	allowed := make([]string, 0, len(parents))
	actor := actorAccount(r, acct)
	for id, parent := range parents {
		if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, "GET /v1/deployments/{id}"); problem == nil {
			allowed = append(allowed, id)
		}
	}
	if len(allowed) == 0 {
		return out, nil
	}
	if q.DeploymentID != "" {
		return s.lookupPinnedPreviewRelease(r, acct, q, allowed, out, logs)
	}
	finder, ok := s.store.(state.PreviewReleaseLookupStore)
	if !ok {
		return out, errors.New("store does not support preview commit lookup")
	}
	ids, err := finder.FindPreviewReleases(r.Context(), allowed, q.Repository, q.CommitSHA, api.PreviewReleaseLimit+1)
	if err != nil {
		return out, err
	}
	out.More = len(ids) > api.PreviewReleaseLimit
	for _, id := range ids[:min(len(ids), api.PreviewReleaseLimit)] {
		p, err := s.readReleasePreview(r, acct, "", id, allowed, &q, "", false, logs)
		if err != nil {
			return out, err
		}
		if p == nil {
			continue
		}
		out.Choices = append(out.Choices, api.PreviewReleaseChoice{App: p.ParentApp, AppID: p.ParentAppID,
			PreviewApp: p.PreviewApp, PRNumber: p.PRNumber, DeploymentID: p.DeploymentID, Status: p.Status})
	}
	if out.More || len(out.Choices) > 1 {
		out.Status = api.PreviewReleaseChoose
		return out, nil
	}
	switch len(out.Choices) {
	case 0:
		return out, nil
	default:
		q.DeploymentID = out.Choices[0].DeploymentID
		out.Choices = nil
		return s.lookupPinnedPreviewRelease(r, acct, q, allowed, out, logs)
	}
}

func (s *server) lookupPinnedPreviewRelease(r *http.Request, acct state.Account, q api.PreviewReleaseSelector, allowed []string, out api.PreviewReleaseLookup, logs api.PreviewBuildLogCursor) (api.PreviewReleaseLookup, error) {
	id := q.DeploymentID
	if u, err := uuid.Parse(id); err == nil && len(id) == 32 {
		id = u.String()
	}
	p, err := s.readReleasePreview(r, acct, "", id, allowed, &q, "", true, logs)
	if err == nil && p == nil && id != q.DeploymentID {
		// Some stores retain compact IDs. The selector still checks UUID identity.
		p, err = s.readReleasePreview(r, acct, "", q.DeploymentID, allowed, &q, "", true, logs)
	}
	if err != nil || p == nil || !slices.Contains(allowed, p.ParentAppID) {
		return out, err
	}
	out.Status, out.Preview = api.PreviewReleaseFound, p
	out.SourceURL = api.PreviewDeploymentReviewURL(dashboardAPIHost(s.platformHost()), p.PreviewApp, p.DeploymentID)
	if p.PRHeadSHA != "" {
		out.SourceURL = api.PreviewVerificationReviewURL(dashboardAPIHost(s.platformHost()), p.PreviewApp, p.DeploymentID, p.PRHeadSHA)
	}
	return out, nil
}
